package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"unicode/utf8"

	pluginpb "github.com/TokenFlux/TokenRouter/plugin-sdk/go/pluginpb/v1"
	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
)

func authenticated(w http.ResponseWriter, r *http.Request, admin bool) (sdk.Caller, bool) {
	caller, ok := sdk.CallerFrom(r.Context())
	if !ok || caller.UserID <= 0 {
		sdk.WriteJSON(w, 401, map[string]string{"code": "LOGIN_REQUIRED"})
		return caller, false
	}
	if admin && caller.Role != "admin" {
		sdk.WriteJSON(w, 403, map[string]string{"code": "ADMIN_REQUIRED"})
		return caller, false
	}
	return caller, true
}

func (p *Plugin) status(w http.ResponseWriter, r *http.Request) {
	caller, ok := authenticated(w, r, false)
	if !ok {
		return
	}
	if err := p.recoverExchange(r.Context(), caller.UserID); err != nil {
		p.logError(r.Context(), err)
	}
	settings := p.settings.Load()
	now := p.now().In(beijing)
	spend, err := p.spent(r.Context(), caller.UserID, now)
	if err != nil {
		p.logError(r.Context(), err)
		writeError(w, err)
		return
	}
	account, err := p.syncUsage(r.Context(), caller, settings, now, spend.Balance)
	if err != nil {
		p.logError(r.Context(), err)
		writeError(w, err)
		return
	}
	streak := account.Streak
	if account.LastCheckin != account.Day && account.LastCheckin != now.AddDate(0, 0, -1).Format("2006-01-02") {
		streak = 0
	}
	checked := account.LastCheckin == account.Day
	var lastReward *Event
	if checked {
		lastReward = account.LastReward
	}
	prizes := make([]map[string]any, 0, len(settings.Prizes))
	for slot, prize := range settings.Prizes {
		if prize.Weight > 0 {
			prizes = append(prizes, map[string]any{"slot": slot, "name": prize.Name, "amount": prize.Amount})
		}
	}
	sdk.WriteJSON(w, 200, map[string]any{
		"day": account.Day, "timezone": "UTC+8", "balance": account.Balance, "chances": account.Chances, "next_sequence": account.Sequence + 1,
		"spent": account.Spent, "earned_today": account.EarnedToday, "used_today": account.UsedToday, "streak": streak, "checked_in": checked,
		"subscription_spent": spend.Subscription, "checkin_qualified": settings.allowsCheckin(spend),
		"first_eligible": !account.FirstCampaigns[settings.Campaign], "last_reward": lastReward, "pending_exchange": account.Exchange,
		"exchange_today": account.ExchangeToday, "total_welfare": account.TotalWelfare, "month_welfare": account.MonthWelfare,
		"day_win": account.DayWin, "month_win": account.MonthWin, "last_checkin": account.LastCheckin,
		"rules": map[string]any{
			"enabled": settings.Enabled, "checkin_enabled": settings.CheckinEnabled, "draw_enabled": settings.DrawEnabled, "exchange_enabled": settings.ExchangeEnabled,
			"checkin_balance_enabled": settings.CheckinBalanceEnabled, "checkin_subscription_enabled": settings.CheckinSubscriptionEnabled,
			"subscription_threshold": settings.SubscriptionThreshold,
			"notice":                 settings.Notice, "threshold": settings.Threshold, "first_reward": settings.FirstReward, "random_min": settings.RandomMin, "random_max": settings.RandomMax,
			"bonus7": settings.Bonus7, "bonus15": settings.Bonus15, "bonus30": settings.Bonus30, "chance_step": settings.Step,
			"cap_enabled": settings.CapEnabled, "cap": settings.Cap, "exchange_min": settings.ExchangeMin, "exchange_max": settings.ExchangeMax,
			"exchange_daily_limit": settings.ExchangeDailyLimit, "prizes": prizes,
		},
	})
}

func (p *Plugin) wallet(w http.ResponseWriter, r *http.Request) {
	caller, ok := authenticated(w, r, false)
	if !ok {
		return
	}
	wallet, err := p.env.Host.Wallet.Get(r.Context(), caller.UserID)
	if err != nil {
		writeError(w, err)
		return
	}
	sdk.WriteJSON(w, 200, map[string]string{"balance": wallet.Balance})
}

func decodeOperation(w http.ResponseWriter, r *http.Request) (Operation, error) {
	var input Operation
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil {
		return input, err
	}
	if err := decoder.Decode(new(any)); err != io.EOF {
		return input, errors.New("one JSON object is required")
	}
	if input.Sequence < 1 || !requestPattern.MatchString(input.RequestID) {
		return input, errors.New("invalid operation identity")
	}
	return input, nil
}

func (p *Plugin) mutate(kind string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		caller, ok := authenticated(w, r, kind == "grant")
		if !ok {
			return
		}
		input, err := decodeOperation(w, r)
		valid := err == nil
		switch kind {
		case "draw":
			valid = valid && (input.Count == 1 || input.Count == 5 || input.Count == 10)
		case "exchange":
			valid = valid && input.Amount > 0
		case "grant":
			valid = valid && input.UserID > 0 && input.Chances > 0 && input.Chances <= 1000000 && utf8.RuneCountInString(input.Note) <= 240
		case "checkin":
			valid = valid && len(input.Day) == 10
		}
		if !valid {
			sdk.WriteJSON(w, 400, map[string]string{"code": "INVALID_OPERATION"})
			return
		}
		if kind == "grant" {
			if _, err := p.lookupUser(r.Context(), input.UserID); err != nil {
				writeError(w, err)
				return
			}
		}
		event, err := p.execute(r.Context(), caller, kind, input)
		if err != nil {
			p.logError(r.Context(), err)
			writeError(w, err)
			return
		}
		if kind == "exchange" {
			if err := p.recoverExchange(r.Context(), caller.UserID); err != nil {
				p.logError(r.Context(), err)
			}
			event, err = p.event(r.Context(), caller.UserID, input.Sequence)
			if err != nil {
				writeError(w, err)
				return
			}
		}
		status := http.StatusOK
		if event.Status == "pending" {
			status = http.StatusAccepted
		}
		sdk.WriteJSON(w, status, map[string]any{"operation": event})
	}
}

func (p *Plugin) history(w http.ResponseWriter, r *http.Request) {
	caller, ok := authenticated(w, r, false)
	if !ok {
		return
	}
	p.writeHistory(w, r, caller.UserID)
}

func positiveQuery(r *http.Request, key string) (int64, error) {
	value, err := strconv.ParseInt(r.URL.Query().Get(key), 10, 64)
	if err != nil || value <= 0 {
		return 0, sdk.ErrInvalidArgument
	}
	return value, nil
}

func (p *Plugin) adminHistory(w http.ResponseWriter, r *http.Request) {
	if _, ok := authenticated(w, r, true); !ok {
		return
	}
	userID, err := positiveQuery(r, "user_id")
	if err != nil {
		writeError(w, err)
		return
	}
	p.writeHistory(w, r, userID)
}

func (p *Plugin) writeHistory(w http.ResponseWriter, r *http.Request, userID int64) {
	account, _, err := p.flush(r.Context(), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	before := account.Sequence + 1
	if value := r.URL.Query().Get("before"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil || parsed < 1 || parsed > before {
			writeError(w, sdk.ErrInvalidArgument)
			return
		}
		before = parsed
	}
	limit := int64(30)
	if value := r.URL.Query().Get("limit"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil || parsed < 1 || parsed > 100 {
			writeError(w, sdk.ErrInvalidArgument)
			return
		}
		limit = parsed
	}
	filter := r.URL.Query().Get("filter")
	if filter != "" && filter != "all" && filter != "money" && filter != "chances" && filter != "draw" {
		writeError(w, sdk.ErrInvalidArgument)
		return
	}
	rows := make([]*Event, 0, limit)
	var cached *historyPage
	cachedPage := int64(-1)
	sequence := before - 1
	for scanned := 0; sequence > 0 && int64(len(rows)) < limit && scanned < 300; scanned++ {
		pageNumber := (sequence - 1) / pageSize
		if pageNumber != cachedPage {
			page, version, err := p.loadPage(r.Context(), userID, sequence)
			if err != nil {
				writeError(w, err)
				return
			}
			if version == 0 {
				writeError(w, errors.New("committed history page is missing"))
				return
			}
			cached = page
			cachedPage = pageNumber
		}
		offset := int((sequence - 1) % pageSize)
		if offset >= len(cached.Rows) {
			writeError(w, errors.New("committed history record is missing"))
			return
		}
		event := cached.Rows[offset]
		if filter == "" || filter == "all" || filter == "money" && (event.Amount != 0 || event.Type == "draw") || filter == "chances" && event.Chances != 0 || filter == "draw" && event.Type == "draw" {
			rows = append(rows, event)
		}
		sequence--
	}
	next := int64(0)
	if sequence > 0 {
		next = sequence + 1
	}
	sdk.WriteJSON(w, 200, map[string]any{"rows": rows, "next_before": next, "total": account.Sequence})
}

type adminAccount struct {
	*Account
	UserFound bool `json:"user_found"`
}

func (p *Plugin) users(w http.ResponseWriter, r *http.Request) {
	if _, ok := authenticated(w, r, true); !ok {
		return
	}
	limit := int64(20)
	if value := r.URL.Query().Get("limit"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 32)
		if err != nil || parsed < 1 || parsed > 100 {
			writeError(w, sdk.ErrInvalidArgument)
			return
		}
		limit = parsed
	}
	result, err := p.store.List(r.Context(), &pluginpb.KVListRequest{Collection: "accounts", Cursor: r.URL.Query().Get("cursor"), Limit: int32(limit)})
	if err != nil {
		writeError(w, err)
		return
	}
	rows := make([]*adminAccount, 0, len(result.Items))
	ids := make([]int64, 0, len(result.Items))
	byID := make(map[int64]*adminAccount, len(result.Items))
	for _, item := range result.Items {
		var account Account
		if err := json.Unmarshal(item.ValueJson, &account); err != nil {
			writeError(w, err)
			return
		}
		account.Name = ""
		row := &adminAccount{Account: &account}
		rows = append(rows, row)
		ids = append(ids, account.UserID)
		byID[account.UserID] = row
	}
	if len(ids) > 0 {
		users, err := p.env.Host.Users.LookupIDs(r.Context(), ids)
		if err != nil {
			writeError(w, err)
			return
		}
		for _, user := range users.Users {
			if user != nil && byID[user.Id] != nil {
				byID[user.Id].Name = userDisplayName(user)
				byID[user.Id].UserFound = true
			}
		}
	}
	sdk.WriteJSON(w, 200, map[string]any{"rows": rows, "next_cursor": result.NextCursor})
}

func (p *Plugin) lookupUser(ctx context.Context, userID int64) (*pluginpb.User, error) {
	result, err := p.env.Host.Users.LookupIDs(ctx, []int64{userID})
	if err != nil {
		return nil, err
	}
	if result == nil || len(result.Users) != 1 || result.Users[0] == nil || result.Users[0].Id != userID {
		return nil, sdk.ErrUserNotFound
	}
	return result.Users[0], nil
}

func (p *Plugin) adminUser(w http.ResponseWriter, r *http.Request) {
	if _, ok := authenticated(w, r, true); !ok {
		return
	}
	userID, err := positiveQuery(r, "user_id")
	if err != nil {
		writeError(w, err)
		return
	}
	user, err := p.lookupUser(r.Context(), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	account, _, err := p.flush(r.Context(), userID)
	if err != nil {
		writeError(w, err)
		return
	}
	account.Name = userDisplayName(user)
	sdk.WriteJSON(w, 200, map[string]any{"account": &adminAccount{Account: account, UserFound: true}, "name": account.Name, "next_sequence": account.Sequence + 1})
}

func (p *Plugin) overview(w http.ResponseWriter, r *http.Request) {
	if _, ok := authenticated(w, r, true); !ok {
		return
	}
	accounts, err := p.scanAccounts(r.Context(), false)
	if err != nil {
		writeError(w, err)
		return
	}
	var balance Amount
	var pending, users int64
	for _, account := range accounts {
		next, err := addAmount(balance, account.Balance)
		if err != nil {
			writeError(w, err)
			return
		}
		balance = next
		users++
		if account.Exchange != nil {
			pending++
		}
	}
	settings := p.settings.Load()
	sdk.WriteJSON(w, 200, map[string]any{"users": users, "welfare_liability": balance, "pending_exchanges": pending, "settings": settings, "expected_reward": settings.expectation(), "storage": map[string]any{"backend": "SQLite", "page_size": pageSize, "history_retention": "permanent"}})
}

func (p *Plugin) scanAccounts(ctx context.Context, recoverPending bool) ([]*Account, error) {
	rows := make([]*Account, 0)
	cursor := ""
	for {
		page, err := p.store.List(ctx, &pluginpb.KVListRequest{Collection: "accounts", Cursor: cursor, Limit: 500})
		if err != nil {
			return nil, err
		}
		for _, item := range page.Items {
			var account Account
			if err := json.Unmarshal(item.ValueJson, &account); err != nil {
				return nil, err
			}
			if account.Schema != 1 || account.UserID <= 0 {
				return nil, errors.New("invalid persisted account schema")
			}
			if recoverPending && (account.Outbox != nil || account.Exchange != nil) {
				if err := p.recoverExchange(ctx, account.UserID); err != nil {
					p.logError(ctx, err)
				}
				latest, _, err := p.load(ctx, account.UserID)
				if err != nil {
					return nil, err
				}
				rows = append(rows, latest)
			} else {
				rows = append(rows, &account)
			}
		}
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return rows, nil
}
