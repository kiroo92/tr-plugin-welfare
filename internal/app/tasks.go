package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
)

type rankScore struct {
	UserID int64  `json:"user_id"`
	Name   string `json:"name"`
	Amount Amount `json:"amount"`
}

type rankingSnapshot struct {
	Schema    int                    `json:"schema"`
	Day       string                 `json:"day"`
	Month     string                 `json:"month"`
	UpdatedAt int64                  `json:"updated_at"`
	Boards    map[string][]rankScore `json:"boards"`
}

func (p *Plugin) rankCache(ctx context.Context) (*rankingSnapshot, error) {
	value, err := p.store.Get(ctx, "cache", "leaderboards")
	if err != nil {
		return nil, err
	}
	if !value.Found {
		return nil, nil
	}
	var snapshot rankingSnapshot
	if err := json.Unmarshal(value.ValueJson, &snapshot); err != nil {
		return nil, err
	}
	if snapshot.Schema == 1 || snapshot.Schema == 2 {
		return nil, nil
	}
	if snapshot.Schema != 3 || snapshot.Boards == nil {
		return nil, fmt.Errorf("invalid ranking cache")
	}
	return &snapshot, nil
}

func (p *Plugin) rankFresh(snapshot *rankingSnapshot, now time.Time) bool {
	return snapshot != nil && snapshot.Day == now.Format("2006-01-02") && snapshot.Month == now.Format("2006-01") && now.Unix()-snapshot.UpdatedAt < p.settings.Load().RefreshMinutes*60
}

func (p *Plugin) buildRanks(ctx context.Context, accounts []*Account, now time.Time) (*rankingSnapshot, error) {
	snapshot := &rankingSnapshot{Schema: 3, Day: now.Format("2006-01-02"), Month: now.Format("2006-01"), UpdatedAt: now.Unix(), Boards: map[string][]rankScore{"welfare:month": {}, "welfare:all": {}, "lucky:today": {}, "lucky:month": {}}}
	for _, account := range accounts {
		values := map[string]Amount{"welfare:all": account.TotalWelfare}
		if account.Month == snapshot.Month {
			values["welfare:month"] = account.MonthWelfare
			values["lucky:month"] = account.MonthWin
		}
		if account.Day == snapshot.Day {
			values["lucky:today"] = account.DayWin
		}
		for board, amount := range values {
			if amount > 0 {
				snapshot.Boards[board] = append(snapshot.Boards[board], rankScore{UserID: account.UserID, Amount: amount})
			}
		}
	}
	for board, rows := range snapshot.Boards {
		sort.Slice(rows, func(left, right int) bool {
			if rows[left].Amount == rows[right].Amount {
				return rows[left].UserID < rows[right].UserID
			}
			return rows[left].Amount > rows[right].Amount
		})
		snapshot.Boards[board] = rows[:min(10, len(rows))]
	}
	names := make(map[int64]string)
	ids := make([]int64, 0, 40)
	for _, rows := range snapshot.Boards {
		for _, row := range rows {
			if _, found := names[row.UserID]; found {
				continue
			}
			hash := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", p.walletNamespace, row.UserID)))
			names[row.UserID] = fmt.Sprintf("User-%x", hash[:4])
			ids = append(ids, row.UserID)
		}
	}
	if len(ids) > 0 {
		users, err := p.env.Host.Users.LookupIDs(ctx, ids)
		if err != nil {
			return nil, err
		}
		for _, user := range users.Users {
			if user != nil && names[user.Id] != "" && userDisplayName(user) != "" {
				names[user.Id] = maskName(userDisplayName(user))
			}
		}
	}
	for _, rows := range snapshot.Boards {
		for index := range rows {
			rows[index].Name = names[rows[index].UserID]
		}
	}
	_, err := p.store.Put(ctx, "cache", "leaderboards", snapshot)
	if err != nil {
		return nil, err
	}
	return snapshot, nil
}

func (p *Plugin) leaderboard(w http.ResponseWriter, r *http.Request) {
	caller, ok := authenticated(w, r, false)
	if !ok {
		return
	}
	kind, scope := r.URL.Query().Get("board"), r.URL.Query().Get("scope")
	valid := kind == "welfare" && (scope == "month" || scope == "all") || kind == "lucky" && (scope == "today" || scope == "month")
	if !valid {
		writeError(w, sdk.ErrInvalidArgument)
		return
	}
	now := p.now().In(beijing)
	snapshot, err := p.rankCache(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	if !p.rankFresh(snapshot, now) {
		accounts, err := p.scanAccounts(r.Context(), false)
		if err != nil {
			writeError(w, err)
			return
		}
		snapshot, err = p.buildRanks(r.Context(), accounts, now)
		if err != nil {
			writeError(w, err)
			return
		}
	}
	rows := make([]map[string]any, 0)
	for index, row := range snapshot.Boards[kind+":"+scope] {
		rows = append(rows, map[string]any{"rank": index + 1, "name": row.Name, "amount": row.Amount, "is_me": row.UserID == caller.UserID})
	}
	sdk.WriteJSON(w, 200, map[string]any{"rows": rows, "updated_at": time.Unix(snapshot.UpdatedAt, 0).In(beijing).Format(time.RFC3339)})
}

func (p *Plugin) RunTask(ctx context.Context, name string, _ time.Time) error {
	if name != "maintenance" {
		return fmt.Errorf("unknown task %q", name)
	}
	accounts, err := p.scanAccounts(ctx, true)
	if err != nil {
		return err
	}
	now := p.now().In(beijing)
	snapshot, err := p.rankCache(ctx)
	if err != nil {
		return err
	}
	if !p.rankFresh(snapshot, now) {
		_, err = p.buildRanks(ctx, accounts, now)
	}
	return err
}
