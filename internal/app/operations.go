package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
)

// A welfare operation saves its balance and outbox in the same account CAS.
// Retries replay the saved receipt and exchanges reuse their stored wallet key.

// Retain the old request fields and ordering for existing receipt fingerprints.
type Operation struct {
	Sequence      int64  `json:"sequence"`
	RequestID     string `json:"request_id"`
	Day           string `json:"day,omitempty"`
	Count         int    `json:"count,omitempty"`
	Amount        Amount `json:"amount,omitempty"`
	UserID        int64  `json:"user_id,omitempty"`
	Chances       int64  `json:"chances,omitempty"`
	Note          string `json:"note,omitempty"`
	Month         string `json:"month,omitempty"`
	MilestoneDays int    `json:"milestone_days,omitempty"`
}

var requestPattern = regexp.MustCompile("^[A-Za-z0-9._:-]{8,100}$")

func fingerprint(kind string, actor int64, input Operation) string {
	data, _ := json.Marshal(struct {
		Kind  string
		Actor int64
		Input Operation
	}{kind, actor, input})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func rollAccount(account *Account, now time.Time) error {
	day := now.Format("2006-01-02")
	month := now.Format("2006-01")
	if account.Day > day {
		return conflict("DAY_CHANGED")
	}
	if account.Day != day {
		account.Day = day
		account.Spent = 0
		account.EarnedToday = 0
		account.UsedToday = 0
		account.ExchangeToday = 0
		account.DayWin = 0
	}
	if account.Month != month {
		account.Month = month
		account.MonthWelfare = 0
		account.MonthWin = 0
	}
	return nil
}

func creditReward(account *Account, amount Amount) error {
	for _, target := range []*Amount{&account.Balance, &account.TotalWelfare, &account.MonthWelfare} {
		value, err := addAmount(*target, amount)
		if err != nil {
			return err
		}
		*target = value
	}
	return nil
}

func (p *Plugin) commit(ctx context.Context, account *Account, version int64, event *Event) error {
	if err := p.preparePage(ctx, account.UserID, event.Sequence); err != nil {
		return err
	}
	event.BalanceAfter = account.Balance
	event.ChancesAfter = account.Chances
	account.Sequence = event.Sequence
	account.Outbox = event
	return p.save(ctx, account, version)
}

func (p *Plugin) execute(ctx context.Context, caller sdk.Caller, kind string, input Operation) (*Event, error) {
	userID := caller.UserID
	hash := fingerprint(kind, userID, input)
	now := p.now().In(beijing)
	settings := p.settings.Load()
	var randomBase Amount
	rewardReady := false
	for attempt := 0; attempt < maxRetries; attempt++ {
		account, version, err := p.flush(ctx, userID)
		if err != nil {
			return nil, err
		}
		if input.Sequence <= account.Sequence {
			event, err := p.event(ctx, userID, input.Sequence)
			if err != nil {
				return nil, err
			}
			if event.RequestID != input.RequestID || event.Fingerprint != hash {
				return nil, conflict("STALE_OPERATION")
			}
			return event, nil
		}
		if input.Sequence != account.Sequence+1 {
			return nil, conflict("STALE_OPERATION")
		}
		if !settings.Enabled || ((kind == "checkin" || kind == "claim") && !settings.CheckinEnabled) || (kind == "exchange" && !settings.ExchangeEnabled) {
			return nil, conflict("ACTIVITY_DISABLED")
		}
		if err := rollAccount(account, now); err != nil {
			return nil, err
		}
		event := &Event{Sequence: input.Sequence, RequestID: input.RequestID, Fingerprint: hash, UserID: userID, ActorID: caller.UserID, Type: kind, Day: account.Day, At: now.Format(time.RFC3339), Status: "completed", ConfigHash: settings.Hash}
		switch kind {
		case "checkin":
			if input.Day != account.Day {
				return nil, conflict("DAY_CHANGED")
			}
			if account.LastCheckin == account.Day {
				return nil, conflict("ALREADY_CHECKED_IN")
			}
			if !rewardReady {
				eligible, err := p.rechargedThisMonth(ctx, userID, now)
				if err != nil {
					return nil, err
				}
				if !eligible {
					return nil, conflict("RECHARGE_REQUIRED")
				}
				const cent = Amount(scale / 100)
				offset, err := p.random(int64((settings.RandomMax-settings.RandomMin)/cent) + 1)
				if err != nil {
					return nil, err
				}
				randomBase = settings.RandomMin + Amount(offset)*cent
				rewardReady = true
			}
			calendar, err := p.calendarFor(ctx, account, monthStart(now))
			if err != nil {
				return nil, err
			}
			event.MonthlyDay = calendar.MonthlyDays + 1
			event.Base = randomBase
			event.Amount = randomBase
			// Store the entitlement with the qualifying check-in. Only a
			// separate claim receipt credits this amount to the balance.
			event.UnlockedBonus = settings.monthlyBonus(event.MonthlyDay)
			if err := creditReward(account, event.Amount); err != nil {
				return nil, err
			}
			if p.now().In(beijing).Format(dayLayout) != account.Day {
				return nil, conflict("DAY_CHANGED")
			}
			account.LastCheckin = account.Day
			account.LastReward = event
		case "claim":
			if input.Month != account.Month {
				return nil, conflict("MONTH_CHANGED")
			}
			calendar, err := p.calendarFor(ctx, account, monthStart(now))
			if err != nil {
				return nil, err
			}
			award, ok := calendar.awards[input.MilestoneDays]
			if !ok {
				return nil, conflict("MILESTONE_NOT_REACHED")
			}
			if award.claimed {
				return nil, conflict("MILESTONE_ALREADY_CLAIMED")
			}
			event.MilestoneDays = input.MilestoneDays
			event.Amount = award.amount
			if err := creditReward(account, event.Amount); err != nil {
				return nil, err
			}
			if p.now().In(beijing).Format(monthLayout) != input.Month {
				return nil, conflict("MONTH_CHANGED")
			}
		case "exchange":
			if _, err := sdk.ParseAmount(input.Amount.String()); err != nil {
				return nil, conflict("EXCHANGE_ABOVE_HOST_MAXIMUM")
			}
			if account.Exchange != nil {
				return nil, conflict("EXCHANGE_PENDING")
			}
			if input.Amount < settings.ExchangeMin {
				return nil, conflict("EXCHANGE_BELOW_MINIMUM")
			}
			if settings.ExchangeMax > 0 && input.Amount > settings.ExchangeMax {
				return nil, conflict("EXCHANGE_ABOVE_MAXIMUM")
			}
			total, err := addAmount(account.ExchangeToday, input.Amount)
			if err != nil {
				return nil, err
			}
			if settings.ExchangeDailyLimit > 0 && total > settings.ExchangeDailyLimit {
				return nil, conflict("EXCHANGE_DAILY_LIMIT")
			}
			if input.Amount > account.Balance {
				return nil, conflict("INSUFFICIENT_WELFARE")
			}
			account.Balance -= input.Amount
			account.ExchangeToday = total
			account.Exchange = &PendingExchange{Sequence: event.Sequence, Amount: input.Amount, Day: account.Day, WalletKey: fmt.Sprintf("exchange:%s:%d:%d", p.walletNamespace, userID, event.Sequence)}
			event.Amount = -input.Amount
			event.Status = "pending"
		default:
			return nil, fmt.Errorf("unknown activity operation")
		}
		err = p.commit(ctx, account, version, event)
		if errors.Is(err, sdk.ErrVersionConflict) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if _, _, err := p.flush(ctx, userID); err != nil {
			return nil, err
		}
		return event, nil
	}
	return nil, sdk.ErrVersionConflict
}
