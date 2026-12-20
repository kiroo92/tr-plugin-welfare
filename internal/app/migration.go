package app

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	pluginpb "github.com/TokenFlux/TokenRouter/plugin-sdk/go/pluginpb/v1"
	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
)

const migrationKey = "sqlite_migration_v1"

type migrationMarker struct {
	Token string `json:"token"`
	Phase string `json:"phase"`
}

func (p *Plugin) migrateLegacy(ctx context.Context) error {
	tx, err := p.store.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var localToken string
	err = tx.QueryRowContext(ctx, "SELECT token FROM migration WHERE id=1").Scan(&localToken)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	guard, err := p.env.Host.KV.Get(ctx, "metadata", migrationKey)
	if err != nil {
		return err
	}
	var marker migrationMarker
	if guard.Found {
		if err := json.Unmarshal(guard.ValueJson, &marker); err != nil {
			return err
		}
		token, err := hex.DecodeString(marker.Token)
		if err != nil || len(token) != 16 || (marker.Phase != "importing" && marker.Phase != "complete") {
			return fmt.Errorf("invalid SQLite migration marker; restore a consistent backup")
		}
	}
	if localToken != "" {
		if !guard.Found || marker.Token != localToken {
			return fmt.Errorf("SQLite database and host migration marker do not match; restore a consistent backup")
		}
	} else {
		if marker.Phase == "complete" {
			return fmt.Errorf("SQLite database is missing after migration; restore DataDir/plugin.sqlite from backup; refusing stale KV import")
		}
		var count int
		if err := tx.QueryRowContext(ctx, "SELECT count(*) FROM records").Scan(&count); err != nil {
			return err
		}
		if count != 0 {
			return fmt.Errorf("unrecognized nonempty SQLite database; refusing to overwrite")
		}
		if !guard.Found {
			nonce := make([]byte, 16)
			if _, err := rand.Read(nonce); err != nil {
				return err
			}
			marker = migrationMarker{Token: hex.EncodeToString(nonce), Phase: "importing"}
			guard.Version, err = p.env.Host.KV.Put(ctx, "metadata", migrationKey, marker, sdk.IfAbsent())
			if err != nil {
				return err
			}
		}
		for _, collection := range []string{"metadata", "settings", "accounts", "history"} {
			if err := p.importCollection(ctx, tx, collection); err != nil {
				return fmt.Errorf("import %s: %w", collection, err)
			}
		}
		if err := validateImport(ctx, tx); err != nil {
			return fmt.Errorf("legacy data validation: %w", err)
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO migration(id, token) VALUES(1,?)", marker.Token); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if marker.Phase == "complete" {
		return nil
	}
	marker.Phase = "complete"
	_, err = p.env.Host.KV.Put(ctx, "metadata", migrationKey, marker, sdk.IfVersion(guard.Version))
	return err
}

func (p *Plugin) importCollection(ctx context.Context, tx *sql.Tx, collection string) error {
	cursor := ""
	for {
		page, err := p.env.Host.KV.List(ctx, &pluginpb.KVListRequest{Collection: collection, Cursor: cursor, Limit: 500})
		if err != nil {
			return err
		}
		for _, item := range page.Items {
			if collection == "metadata" && item.Key == migrationKey {
				continue
			}
			if collection == "metadata" && item.Key != "identity" {
				return fmt.Errorf("unknown legacy metadata key")
			}
			if _, err := tx.ExecContext(ctx, "INSERT INTO records VALUES(?,?,?,?)", collection, item.Key, item.ValueJson, item.Version); err != nil {
				return err
			}
		}
		if page.NextCursor == "" {
			return nil
		}
		if page.NextCursor <= cursor {
			return fmt.Errorf("legacy pagination did not advance")
		}
		cursor = page.NextCursor
	}
}

func validateImport(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, "SELECT collection, key, value_json FROM records ORDER BY collection,key")
	if err != nil {
		return err
	}
	defer rows.Close()
	accounts := map[int64]*Account{}
	settings := map[string]bool{}
	history := map[string]*historyPage{}
	var namespace string
	for rows.Next() {
		var collection, key string
		var data []byte
		if err := rows.Scan(&collection, &key, &data); err != nil {
			return err
		}
		switch collection {
		case "metadata":
			var identity struct {
				Namespace string `json:"namespace"`
			}
			if err := json.Unmarshal(data, &identity); err != nil {
				return err
			}
			nonce, err := hex.DecodeString(identity.Namespace)
			if err != nil || len(nonce) != 16 {
				return fmt.Errorf("invalid legacy wallet namespace")
			}
			namespace = identity.Namespace
		case "settings":
			if err := validateSettingsSnapshot(key, data); err != nil {
				return err
			}
			settings[key] = true
		case "accounts":
			userID, err := strconv.ParseInt(key, 10, 64)
			if err != nil || userID <= 0 || strconv.FormatInt(userID, 10) != key {
				return fmt.Errorf("invalid legacy account key")
			}
			account, err := decodeAccount(data, userID)
			if err != nil {
				return err
			}
			accounts[userID] = account
		case "history":
			var header historyPage
			if err := json.Unmarshal(data, &header); err != nil {
				return err
			}
			if header.UserID <= 0 || header.Page < 0 || header.Page > (1<<63-2)/pageSize || historyKey(header.UserID, header.Page*pageSize+1) != key {
				return fmt.Errorf("invalid legacy history key")
			}
			page, err := decodePage(data, header.UserID, header.Page*pageSize+1)
			if err != nil {
				return err
			}
			history[key] = page
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if (len(accounts) > 0 || len(history) > 0) && namespace == "" {
		return fmt.Errorf("legacy business data has no wallet namespace")
	}
	for _, page := range history {
		account := accounts[page.UserID]
		for _, event := range page.Rows {
			if account == nil || event.Sequence > account.Sequence || !settings[event.ConfigHash] {
				return fmt.Errorf("orphan legacy history event or missing settings")
			}
		}
	}
	for _, account := range accounts {
		if account.Sequence > 0 {
			page := history[historyKey(account.UserID, account.Sequence)]
			offset := int((account.Sequence - 1) % pageSize)
			latest := account.Outbox
			if page != nil && offset < len(page.Rows) {
				latest = page.Rows[offset]
			}
			if latest == nil || latest.BalanceAfter != account.Balance || latest.ChancesAfter != account.Chances {
				return fmt.Errorf("legacy account balance or chances do not match latest receipt")
			}
		}
		for sequence := int64(1); sequence <= account.Sequence; {
			page := history[historyKey(account.UserID, sequence)]
			expected := min(pageSize, account.Sequence-sequence+1)
			if page == nil {
				return fmt.Errorf("legacy history page is missing")
			}
			if int64(len(page.Rows)) != expected {
				if account.Outbox == nil || sequence+expected-1 != account.Sequence || int64(len(page.Rows)) != expected-1 {
					return fmt.Errorf("legacy history is incomplete")
				}
			}
			if account.Sequence-sequence < pageSize {
				break
			}
			sequence += pageSize
		}
		if event := account.Outbox; event != nil {
			page := history[historyKey(account.UserID, event.Sequence)]
			offset := int((event.Sequence - 1) % pageSize)
			if page == nil || !settings[event.ConfigHash] || (offset < len(page.Rows) && !equalEvent(page.Rows[offset], event)) {
				return fmt.Errorf("legacy outbox does not match history")
			}
		}
		if pending := account.Exchange; pending != nil {
			page := history[historyKey(account.UserID, pending.Sequence)]
			offset := int((pending.Sequence - 1) % pageSize)
			var event *Event
			if page != nil && offset < len(page.Rows) {
				event = page.Rows[offset]
			} else {
				event = account.Outbox
			}
			if event == nil || event.Sequence != pending.Sequence || event.Type != "exchange" || event.Amount != -pending.Amount || pending.WalletKey != fmt.Sprintf("exchange:%s:%d:%d", namespace, account.UserID, pending.Sequence) {
				return fmt.Errorf("legacy pending exchange identity mismatch")
			}
		}
	}
	return nil
}

func validateSettingsSnapshot(key string, data []byte) error {
	var format struct {
		MonthlyBonus7 *Amount `json:"monthly_bonus7"`
	}
	if err := json.Unmarshal(data, &format); err != nil {
		return err
	}
	var snapshot any
	var savedHash string
	if format.MonthlyBonus7 == nil {
		var legacy legacySettings
		if err := json.Unmarshal(data, &legacy); err != nil {
			return err
		}
		savedHash, legacy.Hash = legacy.Hash, ""
		snapshot = legacy
	} else {
		var current Settings
		if err := json.Unmarshal(data, &current); err != nil {
			return err
		}
		savedHash, current.Hash = current.Hash, ""
		snapshot = current
	}
	if savedHash != key {
		return fmt.Errorf("legacy settings key mismatch")
	}
	hash, err := settingsHash(snapshot)
	if err != nil {
		return err
	}
	if hash != key {
		return fmt.Errorf("legacy settings hash mismatch")
	}
	return nil
}
