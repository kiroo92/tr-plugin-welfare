package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pluginpb "github.com/TokenFlux/TokenRouter/plugin-sdk/go/pluginpb/v1"
	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
)

func (f *fixture) legacySnapshot() {
	f.t.Helper()
	for _, collection := range []string{"metadata", "settings", "accounts", "history"} {
		cursor := ""
		for {
			page, err := f.plugin.store.List(f.t.Context(), &pluginpb.KVListRequest{Collection: collection, Cursor: cursor, Limit: 500})
			if err != nil {
				f.t.Fatal(err)
			}
			for _, item := range page.Items {
				if _, err := f.host.Env.Host.KV.Put(f.t.Context(), collection, item.Key, json.RawMessage(item.ValueJson)); err != nil {
					f.t.Fatal(err)
				}
			}
			if page.NextCursor == "" {
				break
			}
			cursor = page.NextCursor
		}
	}
	f.shutdown()
	if err := os.Remove(filepath.Join(f.host.Env.DataDir, "plugin.sqlite")); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.host.Env.Host.KV.Delete(f.t.Context(), "metadata", migrationKey, 0); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) failedInit(message string) {
	f.t.Helper()
	f.shutdown()
	f.plugin = New()
	err := f.plugin.Init(f.t.Context(), f.host.Env)
	if err == nil || !strings.Contains(err.Error(), message) {
		f.t.Fatalf("expected %q, got %v", message, err)
	}
	if f.plugin.store != nil {
		if err := f.plugin.store.db.PingContext(f.t.Context()); err == nil {
			f.t.Fatal("failed Init left database open")
		}
	}
}

func TestMigrationAcceptsSettingsWithoutCheckinChannels(t *testing.T) {
	f := newFixture(t, nil)
	legacy := *f.plugin.settings.Load()
	legacy.CheckinBalanceEnabled = false
	legacy.CheckinSubscriptionEnabled = false
	legacy.SubscriptionThreshold = 0
	legacy.Hash = ""
	data, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "checkin_subscription") || strings.Contains(string(data), "checkin_balance_enabled") {
		t.Fatal("new settings fields affect legacy configuration hashes")
	}
	legacy.Hash = fmt.Sprintf("%x", sha256.Sum256(data))
	if _, err := f.plugin.store.Put(t.Context(), "settings", legacy.Hash, legacy, sdk.IfAbsent()); err != nil {
		t.Fatal(err)
	}
	f.legacySnapshot()
	f.restart()
	row, err := f.plugin.store.Get(t.Context(), "settings", legacy.Hash)
	if err != nil || !row.Found {
		t.Fatalf("legacy configuration snapshot not migrated: %v", err)
	}
}

func TestLegacyMigrationPreservesHistoryAndPendingCredit(t *testing.T) {
	f := newFixture(t, nil)
	for sequence := int64(1); sequence <= 321; sequence++ {
		input := Operation{Sequence: sequence, RequestID: fmt.Sprintf("legacy-grant-%03d", sequence), UserID: 7, Chances: 1}
		f.expectCode(f.request("POST", "/admin/grant", input, testAdmin), 200)
	}
	checkin := f.input("legacy-first-checkin")
	receipt := f.request("POST", "/checkin", checkin, testUser)
	f.expectCode(receipt, 200)
	exchange := f.input("legacy-pending-credit")
	exchange.Amount = Amount(scale)
	f.sql("CREATE TRIGGER fail_legacy_receipt BEFORE UPDATE ON records WHEN NEW.collection='history' BEGIN SELECT RAISE(ABORT,'legacy interruption'); END")
	if _, err := f.plugin.execute(t.Context(), testUser, "exchange", exchange); err == nil || !strings.Contains(err.Error(), "legacy interruption") {
		t.Fatalf("expected interrupted legacy receipt, got %v", err)
	}
	f.sql("DROP TRIGGER fail_legacy_receipt")
	before := f.account()
	if before.Outbox == nil || before.Exchange == nil {
		t.Fatal("missing legacy recovery state")
	}
	namespace := f.plugin.walletNamespace
	_, err := f.host.Env.Host.Wallet.Credit(t.Context(), sdk.CreditRequest{UserID: 7, Amount: Amount(scale).String(), IdempotencyKey: before.Exchange.WalletKey, Reason: "Welfare balance exchange"})
	if err != nil {
		t.Fatal(err)
	}
	f.legacySnapshot()
	f.restart()
	after := f.account()
	firstJSON, _ := json.Marshal(before)
	secondJSON, _ := json.Marshal(after)
	if string(firstJSON) != string(secondJSON) || f.plugin.walletNamespace != namespace {
		t.Fatal("migration changed account or wallet identity")
	}
	for sequence := int64(1); sequence <= 321; sequence++ {
		event, err := f.plugin.event(t.Context(), 7, sequence)
		if err != nil || event.RequestID != fmt.Sprintf("legacy-grant-%03d", sequence) {
			t.Fatalf("lost old history %d: %v", sequence, err)
		}
	}
	f.status()
	if account := f.account(); account.Exchange != nil || account.Outbox != nil || account.Balance != Amount(2*scale) || account.TotalExchanged != Amount(scale) {
		t.Fatalf("migration recovery failed: %+v", account)
	}
	wallet, err := f.host.Env.Host.Wallet.Get(t.Context(), 7)
	if err != nil || wallet.Balance != "101.00000000" {
		t.Fatalf("duplicate or lost credit: %v %v", wallet, err)
	}
	replay := f.request("POST", "/checkin", checkin, testUser)
	f.expectCode(replay, 200)
	if replay.Body.String() != receipt.Body.String() {
		t.Fatal("legacy replay changed receipt")
	}
	old, err := f.host.Env.Host.KV.Get(t.Context(), "accounts", "7")
	if err != nil || string(old.ValueJson) != string(firstJSON) {
		t.Fatal("migration modified legacy account backup")
	}
	f.hook = func(_ context.Context, method string, _ any) (any, error, bool) {
		if strings.HasPrefix(method, "KV") {
			return nil, errors.New("business must use SQLite"), true
		}
		return nil, nil, false
	}
	grant := Operation{Sequence: f.account().Sequence + 1, RequestID: "database-only-grant", UserID: 7, Chances: 5}
	f.expectCode(f.request("POST", "/admin/grant", grant, testAdmin), 200)
	f.hook = nil
	f.restart()
	if f.account().Chances != before.Chances+5 {
		t.Fatal("database-only changes did not survive reopen")
	}
}

func TestLegacyMigrationPaginationAndOnlyOnce(t *testing.T) {
	f := newFixture(t, nil)
	for index := int64(1000); index < 1503; index++ {
		if err := f.plugin.save(t.Context(), &Account{Schema: 1, UserID: index, Chances: index, FirstCampaigns: map[string]bool{}}, 0); err != nil {
			t.Fatal(err)
		}
	}
	f.legacySnapshot()
	f.restart()
	for index := int64(1000); index < 1503; index++ {
		account, _, err := f.plugin.load(t.Context(), index)
		if err != nil || account.Chances != index {
			t.Fatalf("lost paginated account %d: %v", index, err)
		}
	}
	if _, err := f.host.Env.Host.KV.Put(t.Context(), "accounts", "1000", &Account{Schema: 1, UserID: 1000, Chances: 9999, FirstCampaigns: map[string]bool{}}); err != nil {
		t.Fatal(err)
	}
	f.restart()
	account, _, err := f.plugin.load(t.Context(), 1000)
	if err != nil || account.Chances != 1000 {
		t.Fatal("reimported frozen KV backup")
	}
}

func TestMigrationRollbackAndRetry(t *testing.T) {
	f := newFixture(t, nil)
	checkin := f.input("migration-rollback-seed")
	f.expectCode(f.request("POST", "/checkin", checkin, testUser), 200)
	f.legacySnapshot()
	f.hook = func(_ context.Context, method string, request any) (any, error, bool) {
		if method == "KVList" && request.(*pluginpb.KVListRequest).Collection == "history" {
			return nil, errors.New("interrupted import"), true
		}
		return nil, nil, false
	}
	f.failedInit("interrupted import")
	store, err := openStore(t.Context(), f.host.Env.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	err = store.db.QueryRowContext(t.Context(), "SELECT count(*) FROM records").Scan(&count)
	closeErr := store.db.Close()
	if err != nil || closeErr != nil || count != 0 {
		t.Fatalf("partial import survived rollback: %d %v %v", count, err, closeErr)
	}
	f.hook = nil
	f.restart()
	if f.account().Balance != Amount(3*scale) {
		t.Fatal("retry lost reward")
	}
}

func TestMigrationResumesAfterDatabaseCommit(t *testing.T) {
	f := newFixture(t, nil)
	f.expectCode(f.request("POST", "/checkin", f.input("migration-marker-seed"), testUser), 200)
	f.legacySnapshot()
	f.hook = func(_ context.Context, method string, request any) (any, error, bool) {
		if method == "KVPut" {
			put := request.(*pluginpb.KVPutRequest)
			var marker migrationMarker
			if put.Key == migrationKey && json.Unmarshal(put.ValueJson, &marker) == nil && marker.Phase == "complete" {
				return nil, errors.New("marker unavailable"), true
			}
		}
		return nil, nil, false
	}
	f.failedInit("marker unavailable")
	f.hook = nil
	if _, err := f.host.Env.Host.KV.Delete(t.Context(), "accounts", "7", 0); err != nil {
		t.Fatal(err)
	}
	f.restart()
	if f.account().Balance != Amount(3*scale) {
		t.Fatal("committed import was repeated")
	}
}

func TestDatabaseLossRefusesStaleKV(t *testing.T) {
	f := newFixture(t, nil)
	f.expectCode(f.request("POST", "/checkin", f.input("loss-seed-checkin"), testUser), 200)
	f.legacySnapshot()
	f.restart()
	f.shutdown()
	if err := os.Remove(filepath.Join(f.host.Env.DataDir, "plugin.sqlite")); err != nil {
		t.Fatal(err)
	}
	f.failedInit("refusing stale KV import")
}

func TestMigrationRejectsDamagedLegacyData(t *testing.T) {
	for _, damage := range []string{"identity", "account", "history", "settings", "outbox", "pending"} {
		t.Run(damage, func(t *testing.T) {
			f := newFixture(t, nil)
			f.expectCode(f.request("POST", "/checkin", f.input("damaged-legacy-seed"), testUser), 200)
			account := f.account()
			f.legacySnapshot()
			var damageErr error
			switch damage {
			case "identity":
				_, damageErr = f.host.Env.Host.KV.Delete(t.Context(), "metadata", "identity", 0)
			case "account":
				account.Balance = -1
				_, damageErr = f.host.Env.Host.KV.Put(t.Context(), "accounts", "7", account)
			case "outbox":
				account.Sequence = 0
				account.Outbox = &Event{UserID: 7, Sequence: 0}
				_, damageErr = f.host.Env.Host.KV.Put(t.Context(), "accounts", "7", account)
			case "pending":
				account.Exchange = &PendingExchange{Sequence: 1, Amount: 1, WalletKey: "wrong-key"}
				_, damageErr = f.host.Env.Host.KV.Put(t.Context(), "accounts", "7", account)
			case "history":
				_, damageErr = f.host.Env.Host.KV.Delete(t.Context(), "history", historyKey(7, 1), 0)
			case "settings":
				page, err := f.host.Env.Host.KV.List(t.Context(), &pluginpb.KVListRequest{Collection: "settings", Limit: 500})
				if err != nil {
					t.Fatal(err)
				}
				for _, item := range page.Items {
					if _, err := f.host.Env.Host.KV.Delete(t.Context(), "settings", item.Key, 0); err != nil {
						t.Fatal(err)
					}
				}
			}
			if damageErr != nil {
				t.Fatal(damageErr)
			}
			f.failedInit("legacy data validation")
		})
	}
}
