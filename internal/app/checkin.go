package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	pluginpb "github.com/TokenFlux/TokenRouter/plugin-sdk/go/pluginpb/v1"
	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
)

const monthLayout = "2006-01"
const dayLayout = "2006-01-02"

var monthlyMilestones = [...]int{7, 14, 30}

func monthStart(now time.Time) time.Time {
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
}

// The host filters by status and sorts by creation time. Even older orders
// can have been paid this month, so eligibility uses the payment timestamp.
func (p *Plugin) rechargedThisMonth(ctx context.Context, userID int64, now time.Time) (bool, error) {
	const pageSize int32 = 50
	start := monthStart(now).Unix()
	for page := int32(1); ; page++ {
		result, err := p.env.Host.Orders.ListForUser(ctx, &pluginpb.ListUserOrdersRequest{
			UserId: userID, Page: page, PageSize: pageSize, Status: "COMPLETED",
		})
		if err != nil {
			return false, err
		}
		for _, order := range result.GetOrders() {
			if order.GetStatus() != "COMPLETED" || order.GetType() != "balance" ||
				order.GetPaidUnix() < start || order.GetPaidUnix() > now.Unix() {
				continue
			}
			amount, err := parseHostAmount(order.GetAmount())
			if err != nil {
				return false, fmt.Errorf("invalid recharge order amount: %w", err)
			}
			if amount > 0 {
				return true, nil
			}
		}
		if len(result.GetOrders()) == 0 || int64(page)*int64(pageSize) >= result.GetTotal() {
			return false, nil
		}
	}
}

type checkinDay struct {
	Day        string `json:"day"`
	Amount     Amount `json:"amount"`
	Bonus      Amount `json:"bonus"`
	MonthlyDay int    `json:"monthly_day,omitempty"`
}

type checkinCalendar struct {
	Month        string       `json:"month"`
	Days         []checkinDay `json:"days"`
	MonthlyDays  int          `json:"monthly_days"`
	Reward       Amount       `json:"reward"`
	ClaimedBonus Amount       `json:"claimed_bonus"`
	awards       map[int]monthlyAward
}

type monthlyAward struct {
	amount  Amount
	claimed bool
}

type milestone struct {
	Days   int    `json:"days"`
	Amount Amount `json:"amount"`
	State  string `json:"state"`
}

func (c *checkinCalendar) milestones(settings *Settings) []milestone {
	tiers := make([]milestone, 0, len(monthlyMilestones))
	for _, days := range monthlyMilestones {
		tier := milestone{Days: days, Amount: settings.monthlyBonus(days), State: "locked"}
		if award, ok := c.awards[days]; ok {
			tier.Amount = award.amount
			switch {
			case award.claimed:
				tier.State = "claimed"
			case !settings.Enabled || !settings.CheckinEnabled:
				tier.State = "paused"
			default:
				tier.State = "claimable"
			}
		} else if days <= c.MonthlyDays || tier.Amount == 0 {
			// A tier disabled when the user reached it cannot unlock later.
			continue
		}
		tiers = append(tiers, tier)
	}
	return tiers
}

// The ledger remains the source of truth for both calendars and progress.
// Use the sequence from the flushed account to exclude concurrent writes.
func (p *Plugin) calendarFor(ctx context.Context, account *Account, month time.Time) (checkinCalendar, error) {
	calendar := checkinCalendar{Month: month.Format(monthLayout), Days: []checkinDay{}, awards: make(map[int]monthlyAward)}
	if account.Sequence == 0 {
		return calendar, nil
	}
	rows, err := p.store.db.QueryContext(ctx, `
		SELECT entry.value
		FROM records AS history, json_each(history.value_json, '$.rows') AS entry
		WHERE history.collection = 'history' AND history.key BETWEEN ? AND ?
		  AND json_extract(entry.value, '$.type') IN ('checkin', 'claim')
		  AND json_extract(entry.value, '$.sequence') <= ?
		  AND json_extract(entry.value, '$.day') >= ? AND json_extract(entry.value, '$.day') < ?
		ORDER BY json_extract(entry.value, '$.sequence')`,
		historyKey(account.UserID, 1), historyKey(account.UserID, account.Sequence), account.Sequence,
		month.Format(dayLayout), month.AddDate(0, 1, 0).Format(dayLayout))
	if err != nil {
		return calendar, err
	}
	defer rows.Close()
	for rows.Next() {
		var data []byte
		if err := rows.Scan(&data); err != nil {
			return calendar, err
		}
		var event Event
		if err := json.Unmarshal(data, &event); err != nil {
			return calendar, err
		}
		if event.UserID != account.UserID || event.Status != "completed" || event.Amount < 0 {
			return calendar, fmt.Errorf("invalid check-in receipt")
		}
		calendar.Reward, err = addAmount(calendar.Reward, event.Amount)
		if err != nil {
			return calendar, err
		}
		if event.Type == "claim" {
			award, ok := calendar.awards[event.MilestoneDays]
			if !ok || award.claimed || award.amount != event.Amount {
				return calendar, fmt.Errorf("invalid monthly claim receipt")
			}
			award.claimed = true
			calendar.awards[event.MilestoneDays] = award
			continue
		}
		if len(calendar.Days) != 0 && calendar.Days[len(calendar.Days)-1].Day >= event.Day {
			return calendar, fmt.Errorf("invalid check-in date order")
		}
		if event.MonthlyDay != 0 {
			if event.MonthlyDay != calendar.MonthlyDays+1 {
				return calendar, fmt.Errorf("invalid monthly check-in sequence")
			}
			calendar.MonthlyDays++
			if slices.Contains(monthlyMilestones[:], event.MonthlyDay) {
				switch {
				case event.Bonus > 0:
					// 0.2.0 already included this bonus in the check-in amount.
					calendar.awards[event.MonthlyDay] = monthlyAward{amount: event.Bonus, claimed: true}
				case event.UnlockedBonus > 0:
					calendar.awards[event.MonthlyDay] = monthlyAward{amount: event.UnlockedBonus}
				}
			}
		}
		calendar.Days = append(calendar.Days, checkinDay{event.Day, event.Amount, event.Bonus, event.MonthlyDay})
	}
	// Include both historical automatic awards and manual claims in the
	// bonus breakdown. Their receipts already contributed to Reward above.
	for _, award := range calendar.awards {
		if award.claimed {
			calendar.ClaimedBonus, err = addAmount(calendar.ClaimedBonus, award.amount)
			if err != nil {
				return calendar, err
			}
		}
	}
	return calendar, rows.Err()
}

func (p *Plugin) calendar(w http.ResponseWriter, r *http.Request) {
	caller, ok := authenticated(w, r, false)
	if !ok {
		return
	}
	now := p.now().In(beijing)
	text := r.URL.Query().Get("month")
	month, err := time.ParseInLocation(monthLayout, text, beijing)
	if err != nil || text != month.Format(monthLayout) || month.Year() < 1 || month.After(monthStart(now)) {
		sdk.WriteJSON(w, http.StatusBadRequest, map[string]string{"code": "INVALID_MONTH"})
		return
	}
	account, _, err := p.flush(r.Context(), caller.UserID)
	if err != nil {
		writeError(w, err)
		return
	}
	calendar, err := p.calendarFor(r.Context(), account, month)
	if err != nil {
		writeError(w, err)
		return
	}
	sdk.WriteJSON(w, http.StatusOK, calendar)
}
