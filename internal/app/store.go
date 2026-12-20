package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
)

const pageSize int64 = 16
const maxRetries = 64

type DrawResult struct {
	Slot   int    `json:"slot"`
	Name   string `json:"name"`
	Amount Amount `json:"amount"`
}

type Event struct {
	Sequence      int64        `json:"sequence"`
	RequestID     string       `json:"request_id"`
	Fingerprint   string       `json:"fingerprint"`
	UserID        int64        `json:"user_id"`
	ActorID       int64        `json:"actor_id,omitempty"`
	Type          string       `json:"type"`
	Day           string       `json:"day"`
	At            string       `json:"at"`
	Amount        Amount       `json:"amount"`
	Base          Amount       `json:"base,omitempty"`
	Bonus         Amount       `json:"bonus,omitempty"`
	MonthlyDay    int          `json:"monthly_day,omitempty"`
	UnlockedBonus Amount       `json:"unlocked_bonus,omitempty"`
	MilestoneDays int          `json:"milestone_days,omitempty"`
	First         bool         `json:"first,omitempty"`
	Chances       int64        `json:"chances"`
	Results       []DrawResult `json:"results,omitempty"`
	Note          string       `json:"note,omitempty"`
	Status        string       `json:"status"`
	ConfigHash    string       `json:"config_hash"`
	Spent         Amount       `json:"spent"`
	BalanceAfter  Amount       `json:"balance_after"`
	ChancesAfter  int64        `json:"chances_after"`
}

type PendingExchange struct {
	WalletKey   string `json:"wallet_key"`
	Sequence    int64  `json:"sequence"`
	Amount      Amount `json:"amount"`
	Day         string `json:"day"`
	Error       string `json:"error,omitempty"`
	LastAttempt int64  `json:"last_attempt,omitempty"`
}

type Account struct {
	Schema         int              `json:"schema"`
	UserID         int64            `json:"user_id"`
	Name           string           `json:"name"`
	Sequence       int64            `json:"sequence"`
	Balance        Amount           `json:"balance"`
	Chances        int64            `json:"chances"`
	Day            string           `json:"day"`
	Spent          Amount           `json:"spent"`
	EarnedToday    int64            `json:"earned_today"`
	UsedToday      int64            `json:"used_today"`
	ExchangeToday  Amount           `json:"exchange_today"`
	LastCheckin    string           `json:"last_checkin"`
	Streak         int64            `json:"streak"`
	FirstCampaigns map[string]bool  `json:"first_campaigns"`
	LastReward     *Event           `json:"last_reward,omitempty"`
	Month          string           `json:"month"`
	MonthWelfare   Amount           `json:"month_welfare"`
	TotalWelfare   Amount           `json:"total_welfare"`
	DayWin         Amount           `json:"day_win"`
	MonthWin       Amount           `json:"month_win"`
	TotalExchanged Amount           `json:"total_exchanged"`
	Outbox         *Event           `json:"outbox,omitempty"`
	Exchange       *PendingExchange `json:"pending_exchange,omitempty"`
}

type historyPage struct {
	Schema int      `json:"schema"`
	UserID int64    `json:"user_id"`
	Page   int64    `json:"page"`
	Rows   []*Event `json:"rows"`
}

func (p *Plugin) load(ctx context.Context, userID int64) (*Account, int64, error) {
	value, err := p.store.Get(ctx, "accounts", strconv.FormatInt(userID, 10))
	if err != nil {
		return nil, 0, err
	}
	if !value.Found {
		return &Account{Schema: 1, UserID: userID, FirstCampaigns: map[string]bool{}}, 0, nil
	}
	account, err := decodeAccount(value.ValueJson, userID)
	return account, value.Version, err
}

func decodeAccount(data []byte, userID int64) (*Account, error) {
	var account Account
	if err := json.Unmarshal(data, &account); err != nil {
		return nil, fmt.Errorf("decode account: %w", err)
	}
	if account.Schema != 1 || account.UserID != userID || account.Balance < 0 || account.Chances < 0 || account.Sequence < 0 || account.FirstCampaigns == nil {
		return nil, fmt.Errorf("invalid persisted account schema")
	}
	if account.Outbox != nil && (account.Outbox.UserID != userID || account.Outbox.Sequence < 1 || account.Outbox.Sequence != account.Sequence) {
		return nil, fmt.Errorf("invalid persisted outbox identity")
	}
	if account.Exchange != nil && (account.Exchange.Sequence < 1 || account.Exchange.Sequence > account.Sequence || account.Exchange.Amount <= 0 || account.Exchange.WalletKey == "") {
		return nil, fmt.Errorf("invalid persisted exchange reservation")
	}
	return &account, nil
}

func (p *Plugin) save(ctx context.Context, account *Account, version int64) error {
	option := sdk.IfAbsent()
	if version > 0 {
		option = sdk.IfVersion(version)
	}
	_, err := p.store.Put(ctx, "accounts", strconv.FormatInt(account.UserID, 10), account, option)
	return err
}

func historyKey(userID, sequence int64) string {
	return fmt.Sprintf("%020d:%020d", userID, (sequence-1)/pageSize)
}

func (p *Plugin) loadPage(ctx context.Context, userID, sequence int64) (*historyPage, int64, error) {
	value, err := p.store.Get(ctx, "history", historyKey(userID, sequence))
	if err != nil {
		return nil, 0, err
	}
	if !value.Found {
		return &historyPage{Schema: 1, UserID: userID, Page: (sequence - 1) / pageSize, Rows: []*Event{}}, 0, nil
	}
	page, err := decodePage(value.ValueJson, userID, sequence)
	return page, value.Version, err
}

func decodePage(data []byte, userID, sequence int64) (*historyPage, error) {
	var page historyPage
	if err := json.Unmarshal(data, &page); err != nil {
		return nil, fmt.Errorf("decode history: %w", err)
	}
	if page.Schema != 1 || page.UserID != userID || page.Page != (sequence-1)/pageSize || len(page.Rows) > int(pageSize) {
		return nil, fmt.Errorf("invalid persisted history schema")
	}
	for offset, event := range page.Rows {
		if event == nil || event.UserID != userID || event.Sequence != page.Page*pageSize+int64(offset)+1 || event.BalanceAfter < 0 || event.ChancesAfter < 0 {
			return nil, fmt.Errorf("invalid persisted history event")
		}
	}
	return &page, nil
}

func (p *Plugin) preparePage(ctx context.Context, userID, sequence int64) error {
	_, version, err := p.loadPage(ctx, userID, sequence)
	if err != nil || version > 0 {
		return err
	}
	page := historyPage{Schema: 1, UserID: userID, Page: (sequence - 1) / pageSize, Rows: []*Event{}}
	_, err = p.store.Put(ctx, "history", historyKey(userID, sequence), page, sdk.IfAbsent())
	if errors.Is(err, sdk.ErrVersionConflict) {
		return nil
	}
	return err
}

func equalEvent(left, right *Event) bool {
	first, second := *left, *right
	first.Status = ""
	second.Status = ""
	firstJSON, _ := json.Marshal(first)
	secondJSON, _ := json.Marshal(second)
	return bytes.Equal(firstJSON, secondJSON)
}

func (p *Plugin) appendEvent(ctx context.Context, event *Event) error {
	for attempt := 0; attempt < maxRetries; attempt++ {
		page, version, err := p.loadPage(ctx, event.UserID, event.Sequence)
		if err != nil {
			return err
		}
		if version == 0 {
			return fmt.Errorf("reserved history page is missing")
		}
		offset := int((event.Sequence - 1) % pageSize)
		if offset < len(page.Rows) {
			if !equalEvent(page.Rows[offset], event) {
				return fmt.Errorf("conflicting persisted event")
			}
			return nil
		}
		if offset != len(page.Rows) {
			return fmt.Errorf("history sequence has a gap")
		}
		page.Rows = append(page.Rows, event)
		_, err = p.store.Put(ctx, "history", historyKey(event.UserID, event.Sequence), page, sdk.IfVersion(version))
		if errors.Is(err, sdk.ErrVersionConflict) {
			continue
		}
		return err
	}
	return sdk.ErrVersionConflict
}

func (p *Plugin) flush(ctx context.Context, userID int64) (*Account, int64, error) {
	for attempt := 0; attempt < maxRetries; attempt++ {
		account, version, err := p.load(ctx, userID)
		if err != nil {
			return nil, 0, err
		}
		if account.Outbox == nil {
			return account, version, nil
		}
		if err := p.appendEvent(ctx, account.Outbox); err != nil {
			return nil, 0, err
		}
		account.Outbox = nil
		if err := p.save(ctx, account, version); errors.Is(err, sdk.ErrVersionConflict) {
			continue
		} else if err != nil {
			return nil, 0, err
		}
	}
	return nil, 0, sdk.ErrVersionConflict
}

func (p *Plugin) event(ctx context.Context, userID, sequence int64) (*Event, error) {
	page, version, err := p.loadPage(ctx, userID, sequence)
	if err != nil {
		return nil, err
	}
	offset := int((sequence - 1) % pageSize)
	if version == 0 || offset >= len(page.Rows) {
		return nil, fmt.Errorf("committed event is missing")
	}
	event := page.Rows[offset]
	if event.Sequence != sequence || event.UserID != userID {
		return nil, fmt.Errorf("invalid event identity")
	}
	return event, nil
}

func (p *Plugin) completeReceipt(ctx context.Context, userID int64, pending *PendingExchange) error {
	for attempt := 0; attempt < maxRetries; attempt++ {
		page, version, err := p.loadPage(ctx, userID, pending.Sequence)
		if err != nil {
			return err
		}
		offset := int((pending.Sequence - 1) % pageSize)
		if version == 0 || offset >= len(page.Rows) {
			return fmt.Errorf("pending exchange receipt is missing")
		}
		event := page.Rows[offset]
		if event.Type != "exchange" || event.Amount != -pending.Amount {
			return fmt.Errorf("exchange receipt does not match reservation")
		}
		if event.Status == "completed" {
			return nil
		}
		event.Status = "completed"
		_, err = p.store.Put(ctx, "history", historyKey(userID, pending.Sequence), page, sdk.IfVersion(version))
		if errors.Is(err, sdk.ErrVersionConflict) {
			continue
		}
		return err
	}
	return sdk.ErrVersionConflict
}
