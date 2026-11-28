package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"time"

	pluginpb "github.com/TokenFlux/TokenRouter/plugin-sdk/go/pluginpb/v1"
	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// operations.go settles daily API consumption and applies check-in, draw,
// exchange, and administrator chance operations to welfare accounts. Account day and
// month counters follow the Beijing calendar, while consumption observations
// come from the host's usage aggregates. Both status refreshes and check-in
// requests use the same precision conversion before evaluating reward rules.
//
// Account versions coordinate competing requests. Each accepted operation saves
// its sequence and pending history event with the account, and flushing that
// event completes the recorded history. Repeated operation identities return
// their saved results. Exchanges retain a stable wallet key for recovery, and
// random rewards remain fixed across an operation's version-conflict retries.

// walletCostField identifies the additive host funding field while the plugin
// retains the published SDK version required for persistent DataDir support.
const walletCostField protowire.Number = 5

type Operation struct {
	Sequence  int64  `json:"sequence"`
	RequestID string `json:"request_id"`
	Day       string `json:"day,omitempty"`
	Count     int    `json:"count,omitempty"`
	Amount    Amount `json:"amount,omitempty"`
	UserID    int64  `json:"user_id,omitempty"`
	Chances   int64  `json:"chances,omitempty"`
	Note      string `json:"note,omitempty"`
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

type usageSpend struct {
	Balance      Amount
	Subscription Amount
}

// spent reads one user's API consumption within the current Beijing day.
// Callers pass a Beijing-local observation time, and the query includes its
// current second while stopping at midnight. Missing aggregate rows mean zero
// consumption; a returned row must belong to the requested user. High-precision
// totals are truncated to whole account units before check-in and draw rules
// consume them. Mixed requests contribute to their respective thresholds. A host missing
// the funding field fails before reward settlement. Host errors, invalid decimals,
// and storage overflow prevent settlement and propagate to the request handler.
func (p *Plugin) spent(ctx context.Context, userID int64, now time.Time) (usageSpend, error) {
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, beijing)
	// Usage ranges have an exclusive end. Include the observation's current
	// second while keeping the query inside the same Beijing calendar day.
	end := min(now.Unix()+1, start.AddDate(0, 0, 1).Unix())
	result, err := p.env.Host.Usage.Stats(ctx, &pluginpb.GetUsageStatsRequest{UserIds: []int64{userID}, StartUnix: start.Unix(), EndUnix: end})
	if err != nil {
		return usageSpend{}, err
	}
	if len(result.Stats) == 0 {
		return usageSpend{}, nil
	}
	if len(result.Stats) != 1 || result.Stats[0].GetUserId() != userID {
		return usageSpend{}, fmt.Errorf("unexpected usage aggregate identity")
	}
	row := result.Stats[0]
	cost, err := walletCost(row)
	if err != nil {
		return usageSpend{}, err
	}
	balance, err := parseConsumption(cost)
	if err != nil {
		return usageSpend{}, fmt.Errorf("invalid wallet consumption amount: %w", err)
	}
	total, err := parseConsumption(row.GetCost())
	if err != nil {
		return usageSpend{}, fmt.Errorf("invalid total consumption amount: %w", err)
	}
	return usageSpend{Balance: balance, Subscription: max(0, total-balance)}, nil
}

// walletCost reads the host's balance_cost field from a usage response.
// SDK v0.3.0 retains additive protocol fields as unknown bytes, so the plugin
// can keep its published DataDir dependency while consuming the companion host
// patch. A later SDK may expose the field directly; that descriptor takes
// precedence. Missing, mistyped, or malformed funding data returns an error
// because total cost may include subscription spending and cannot determine
// reward eligibility.
func walletCost(stats *pluginpb.UserUsageStats) (string, error) {
	message := stats.ProtoReflect()
	if field := message.Descriptor().Fields().ByNumber(walletCostField); field != nil {
		if field.Name() != "balance_cost" || field.Kind() != protoreflect.StringKind {
			return "", fmt.Errorf("unexpected wallet consumption field descriptor")
		}
		if cost := message.Get(field).String(); cost != "" {
			return cost, nil
		}
		return "", fmt.Errorf("host does not report wallet consumption; install the balance_cost host patch")
	}
	// Older SDK bindings preserve new host fields during decoding. Read the
	// declared string tag and skip other additive fields using their wire types.
	raw := message.GetUnknown()
	cost := ""
	for len(raw) > 0 {
		number, kind, size := protowire.ConsumeTag(raw)
		if size < 0 {
			return "", fmt.Errorf("invalid wallet consumption field: %w", protowire.ParseError(size))
		}
		raw = raw[size:]
		if number == walletCostField {
			if kind != protowire.BytesType {
				return "", fmt.Errorf("wallet consumption field must contain a decimal string")
			}
			value, consumed := protowire.ConsumeString(raw)
			if consumed < 0 {
				return "", fmt.Errorf("invalid wallet consumption field: %w", protowire.ParseError(consumed))
			}
			cost = value
			raw = raw[consumed:]
			continue
		}
		consumed := protowire.ConsumeFieldValue(number, kind, raw)
		if consumed < 0 {
			return "", fmt.Errorf("invalid usage funding data: %w", protowire.ParseError(consumed))
		}
		raw = raw[consumed:]
	}
	if cost == "" {
		return "", fmt.Errorf("host does not report wallet consumption; install the balance_cost host patch")
	}
	return cost, nil
}

func creditReward(account *Account, amount Amount, draw bool) error {
	targets := []*Amount{&account.Balance, &account.TotalWelfare, &account.MonthWelfare}
	if draw {
		targets = append(targets, &account.DayWin, &account.MonthWin)
	}
	for _, target := range targets {
		value, err := addAmount(*target, amount)
		if err != nil {
			return err
		}
		*target = value
	}
	return nil
}

func addChances(account *Account, delta int64) error {
	if delta > 0 && account.Chances > math.MaxInt64-delta {
		return fmt.Errorf("chance count overflow")
	}
	if delta < 0 && account.Chances < -delta {
		return conflict("NOT_ENOUGH_CHANCES")
	}
	account.Chances += delta
	return nil
}

func (p *Plugin) commit(ctx context.Context, account *Account, version int64, event *Event) error {
	if err := p.preparePage(ctx, account.UserID, event.Sequence); err != nil {
		return err
	}
	event.Spent = account.Spent
	event.BalanceAfter = account.Balance
	event.ChancesAfter = account.Chances
	account.Sequence = event.Sequence
	account.Outbox = event
	return p.save(ctx, account, version)
}

func (p *Plugin) syncUsage(ctx context.Context, caller sdk.Caller, settings *Settings, now time.Time, spent Amount) (*Account, error) {
	for attempt := 0; attempt < maxRetries; attempt++ {
		account, version, err := p.flush(ctx, caller.UserID)
		if err != nil {
			return nil, err
		}
		prior, _ := json.Marshal(account)
		if err := rollAccount(account, now); err != nil {
			return nil, err
		}
		account.Name = maskName(caller.Username)
		account.Spent = spent
		entitled := int64(spent / settings.Step)
		if settings.CapEnabled {
			entitled = min(entitled, settings.Cap)
		}
		gained := max(int64(0), entitled-account.EarnedToday)
		if !settings.Enabled || !settings.DrawEnabled {
			gained = 0
		}
		if gained > 0 {
			if err := addChances(account, gained); err != nil {
				return nil, err
			}
			account.EarnedToday = entitled
			event := &Event{Sequence: account.Sequence + 1, RequestID: fmt.Sprintf("usage:%s:%d", account.Day, entitled), UserID: account.UserID, Type: "chance", Day: account.Day, At: now.Format(time.RFC3339), Chances: gained, Status: "completed", ConfigHash: settings.Hash}
			event.Fingerprint = fingerprint("chance", account.UserID, Operation{Sequence: event.Sequence, RequestID: event.RequestID, Chances: gained})
			err = p.commit(ctx, account, version, event)
		} else {
			next, _ := json.Marshal(account)
			if string(prior) == string(next) {
				return account, nil
			}
			err = p.save(ctx, account, version)
		}
		if errors.Is(err, sdk.ErrVersionConflict) {
			continue
		}
		if err != nil {
			return nil, err
		}
		result, _, err := p.flush(ctx, caller.UserID)
		return result, err
	}
	return nil, sdk.ErrVersionConflict
}

func (p *Plugin) execute(ctx context.Context, caller sdk.Caller, kind string, input Operation) (*Event, error) {
	userID := caller.UserID
	if kind == "grant" {
		userID = input.UserID
	}
	hash := fingerprint(kind, caller.UserID, input)
	now := p.now().In(beijing)
	settings := p.settings.Load()
	var consumed usageSpend
	usageRead := false
	var results []DrawResult
	var randomBase Amount
	randomReady := false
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
		if kind != "grant" && (!settings.Enabled || kind == "checkin" && !settings.CheckinEnabled || kind == "draw" && !settings.DrawEnabled || kind == "exchange" && !settings.ExchangeEnabled) {
			return nil, conflict("ACTIVITY_DISABLED")
		}
		if err := rollAccount(account, now); err != nil {
			return nil, err
		}
		if kind != "grant" {
			account.Name = maskName(caller.Username)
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
			if !settings.CheckinBalanceEnabled && !settings.CheckinSubscriptionEnabled {
				return nil, conflict("ACTIVITY_DISABLED")
			}
			if !usageRead {
				consumed, err = p.spent(ctx, userID, now)
				if err != nil {
					return nil, err
				}
				usageRead = true
			}
			if !settings.allowsCheckin(consumed) {
				return nil, conflict("CHECKIN_THRESHOLD_NOT_MET")
			}
			account.Spent = consumed.Balance
			if account.LastCheckin == now.AddDate(0, 0, -1).Format("2006-01-02") {
				account.Streak++
			} else {
				account.Streak = 1
			}
			first := !account.FirstCampaigns[settings.Campaign]
			base := settings.FirstReward
			if !first {
				if !randomReady {
					offset, err := p.random(int64((settings.RandomMax-settings.RandomMin)/Amount(scale/100)) + 1)
					if err != nil {
						return nil, err
					}
					randomBase = settings.RandomMin + Amount(offset)*Amount(scale/100)
					randomReady = true
				}
				base = randomBase
			}
			bonus := settings.bonus(int((account.Streak-1)%30) + 1)
			total, err := addAmount(base, bonus)
			if err != nil {
				return nil, err
			}
			if err := creditReward(account, total, false); err != nil {
				return nil, err
			}
			account.LastCheckin = account.Day
			account.FirstCampaigns[settings.Campaign] = true
			event.Amount = total
			event.Base = base
			event.Bonus = bonus
			event.First = first
			account.LastReward = event
		case "draw":
			if err := addChances(account, -int64(input.Count)); err != nil {
				return nil, err
			}
			if results == nil {
				var totalWeight int64
				for _, prize := range settings.Prizes {
					totalWeight += prize.Weight
				}
				for draw := 0; draw < input.Count; draw++ {
					roll, err := p.random(totalWeight)
					if err != nil {
						return nil, err
					}
					for slot, prize := range settings.Prizes {
						roll -= prize.Weight
						if roll < 0 {
							results = append(results, DrawResult{Slot: slot, Name: prize.Name, Amount: prize.Amount})
							break
						}
					}
				}
			}
			for _, result := range results {
				total, err := addAmount(event.Amount, result.Amount)
				if err != nil {
					return nil, err
				}
				event.Amount = total
			}
			if err := creditReward(account, event.Amount, true); err != nil {
				return nil, err
			}
			account.UsedToday += int64(input.Count)
			event.Chances = -int64(input.Count)
			event.Results = results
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
		case "grant":
			if err := addChances(account, input.Chances); err != nil {
				return nil, err
			}
			event.Chances = input.Chances
			event.Note = input.Note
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
