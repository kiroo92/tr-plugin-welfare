package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	pluginpb "github.com/TokenFlux/TokenRouter/plugin-sdk/go/pluginpb/v1"
	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
	"modernc.org/sqlite"
)

var beijing = time.FixedZone("Asia/Shanghai", 8*60*60)

type Plugin struct {
	env             *sdk.Env
	store           *sqliteStore
	walletNamespace string
	mux             *http.ServeMux
	settings        atomic.Pointer[Settings]
	now             func() time.Time
	random          func(int64) (int64, error)
}

func New() *Plugin {
	return &Plugin{mux: http.NewServeMux(), now: time.Now, random: func(limit int64) (int64, error) {
		result, err := rand.Int(rand.Reader, big.NewInt(limit))
		if err != nil {
			return 0, err
		}
		return result.Int64(), nil
	}}
}

func (p *Plugin) Init(ctx context.Context, env *sdk.Env) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if env == nil || strings.TrimSpace(env.DataDir) == "" {
		return fmt.Errorf("persistent DataDir is required; use TokenRouter-plugin-data v0.7.3 or later")
	}
	if !filepath.IsAbs(env.DataDir) {
		return fmt.Errorf("persistent DataDir must be an absolute directory")
	}
	directory, err := os.Stat(env.DataDir)
	if err != nil {
		return fmt.Errorf("persistent DataDir is unavailable: %w", err)
	}
	if !directory.IsDir() {
		return fmt.Errorf("persistent DataDir must be a directory")
	}
	probe, err := os.CreateTemp(env.DataDir, ".welfare-write-check-*")
	if err != nil {
		return fmt.Errorf("persistent DataDir is not writable: %w", err)
	}
	_, writeErr := probe.WriteString("welfare")
	if err := errors.Join(writeErr, probe.Close(), os.Remove(probe.Name())); err != nil {
		return fmt.Errorf("persistent DataDir write check failed: %w", err)
	}
	if p.store != nil {
		return fmt.Errorf("plugin already initialized")
	}
	p.env = env
	store, err := openStore(ctx, env.DataDir)
	if err != nil {
		return fmt.Errorf("open welfare database: %w", err)
	}
	p.store = store
	initialized := false
	defer func() {
		if !initialized {
			_ = p.Shutdown(context.Background())
		}
	}()
	if err := p.migrateLegacy(ctx); err != nil {
		return fmt.Errorf("migrate welfare data: %w", err)
	}
	if err := p.loadIdentity(ctx); err != nil {
		return err
	}
	if err := p.applyConfig(ctx, env.Config); err != nil {
		return err
	}
	initialized = true
	p.mux.HandleFunc("GET /status", p.status)
	p.mux.HandleFunc("GET /wallet", p.wallet)
	p.mux.HandleFunc("POST /checkin", p.mutate("checkin"))
	p.mux.HandleFunc("POST /draw", p.mutate("draw"))
	p.mux.HandleFunc("POST /exchange", p.mutate("exchange"))
	p.mux.HandleFunc("GET /records", p.history)
	p.mux.HandleFunc("GET /leaderboard", p.leaderboard)
	p.mux.HandleFunc("GET /admin/overview", p.overview)
	p.mux.HandleFunc("GET /admin/users", p.users)
	p.mux.HandleFunc("GET /admin/user", p.adminUser)
	p.mux.HandleFunc("GET /admin/records", p.adminHistory)
	p.mux.HandleFunc("POST /admin/grant", p.mutate("grant"))
	return nil
}

func (p *Plugin) Handler() http.Handler { return p.mux }

func (p *Plugin) Shutdown(context.Context) error {
	if p.store == nil {
		return nil
	}
	return p.store.db.Close()
}

func (p *Plugin) ConfigChanged(ctx context.Context, config sdk.Config) error {
	return p.applyConfig(ctx, config)
}

func (p *Plugin) applyConfig(ctx context.Context, config sdk.Config) error {
	settings, err := readSettings(config)
	if err != nil {
		return err
	}
	_, err = p.store.Put(ctx, "settings", settings.Hash, settings, sdk.IfAbsent())
	if err != nil && !errors.Is(err, sdk.ErrVersionConflict) {
		return err
	}
	p.settings.Store(settings)
	return nil
}

func (p *Plugin) loadIdentity(ctx context.Context) error {
	for attempt := 0; attempt < maxRetries; attempt++ {
		value, err := p.store.Get(ctx, "metadata", "identity")
		if err != nil {
			return err
		}
		if value.Found {
			var identity struct {
				Namespace string `json:"namespace"`
			}
			if err := json.Unmarshal(value.ValueJson, &identity); err != nil {
				return err
			}
			decoded, err := hex.DecodeString(identity.Namespace)
			if err != nil || len(decoded) != 16 {
				return fmt.Errorf("invalid persisted wallet namespace")
			}
			p.walletNamespace = identity.Namespace
			return nil
		}
		nonce := make([]byte, 16)
		if _, err := rand.Read(nonce); err != nil {
			return err
		}
		namespace := hex.EncodeToString(nonce)
		_, err = p.store.Put(ctx, "metadata", "identity", map[string]string{"namespace": namespace}, sdk.IfAbsent())
		if errors.Is(err, sdk.ErrVersionConflict) {
			continue
		}
		if err != nil {
			return err
		}
		p.walletNamespace = namespace
		return nil
	}
	return sdk.ErrVersionConflict
}

type activityError struct {
	Code   string
	Status int
}

func (err *activityError) Error() string { return err.Code }
func conflict(code string) error         { return &activityError{Code: code, Status: http.StatusConflict} }

func writeError(w http.ResponseWriter, err error) {
	var storage *sqlite.Error
	if errors.As(err, &storage) && storage.Code()&255 == 13 {
		sdk.WriteJSON(w, http.StatusInsufficientStorage, map[string]string{"code": "STORAGE_FULL"})
		return
	}
	var activity *activityError
	if errors.As(err, &activity) {
		sdk.WriteJSON(w, activity.Status, map[string]string{"code": activity.Code})
		return
	}
	sdk.WriteError(w, err)
}

func (p *Plugin) logError(ctx context.Context, err error) {
	if p.env.Logger != nil {
		p.env.Logger.ErrorContext(ctx, "Welfare operation requires recovery", "error", err)
	}
}

func userDisplayName(user *pluginpb.User) string {
	if name := strings.TrimSpace(user.Username); name != "" {
		return name
	}
	return strings.TrimSpace(user.Email)
}

func maskName(name string) string {
	name = strings.TrimSpace(name)
	if local, domain, email := strings.Cut(name, "@"); email && local != "" && domain != "" {
		return maskName(local) + "@" + domain
	}
	runes := []rune(name)
	if len(runes) == 0 {
		return "***"
	}
	if len(runes) <= 2 {
		return string(runes[0]) + "*"
	}
	visible := 1
	if len(runes) >= 8 {
		visible = 2
	}
	return string(runes[:visible]) + strings.Repeat("*", min(len(runes)-2*visible, 6)) + string(runes[len(runes)-visible:])
}

func (p *Plugin) recoverExchange(ctx context.Context, userID int64) error {
	account, _, err := p.flush(ctx, userID)
	if err != nil {
		return err
	}
	pending := account.Exchange
	if pending == nil {
		return nil
	}
	_, creditErr := p.env.Host.Wallet.Credit(ctx, sdk.CreditRequest{
		UserID: userID, Amount: pending.Amount.String(), IdempotencyKey: pending.WalletKey, Reason: "Welfare balance exchange",
	})
	if creditErr == nil {
		if err := p.completeReceipt(ctx, userID, pending); err != nil {
			return err
		}
	}
	for attempt := 0; attempt < maxRetries; attempt++ {
		current, version, err := p.load(ctx, userID)
		if err != nil {
			return err
		}
		if current.Exchange == nil || current.Exchange.Sequence != pending.Sequence {
			return creditErr
		}
		if creditErr == nil {
			total, err := addAmount(current.TotalExchanged, pending.Amount)
			if err != nil {
				return err
			}
			current.TotalExchanged = total
			current.Exchange = nil
		} else {
			current.Exchange.Error = "WALLET_CREDIT_PENDING"
			if errors.Is(creditErr, sdk.ErrLimitExceeded) {
				current.Exchange.Error = "WALLET_LIMIT_EXCEEDED"
			}
			current.Exchange.LastAttempt = p.now().Unix()
		}
		if err := p.save(ctx, current, version); errors.Is(err, sdk.ErrVersionConflict) {
			continue
		} else if err != nil {
			return err
		}
		return creditErr
	}
	return sdk.ErrVersionConflict
}
