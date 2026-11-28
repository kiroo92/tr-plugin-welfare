package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
	"math/big"
	"strings"
)

type Prize struct {
	Name   string `json:"name"`
	Amount Amount `json:"amount"`
	Weight int64  `json:"weight"`
}

type Settings struct {
	Enabled                    bool    `json:"enabled"`
	CheckinEnabled             bool    `json:"checkin_enabled"`
	DrawEnabled                bool    `json:"draw_enabled"`
	ExchangeEnabled            bool    `json:"exchange_enabled"`
	Notice                     string  `json:"notice"`
	Campaign                   string  `json:"campaign_id"`
	Threshold                  Amount  `json:"checkin_threshold"`
	FirstReward                Amount  `json:"first_reward"`
	RandomMin                  Amount  `json:"random_min"`
	RandomMax                  Amount  `json:"random_max"`
	Bonus7                     Amount  `json:"bonus7"`
	Bonus15                    Amount  `json:"bonus15"`
	Bonus30                    Amount  `json:"bonus30"`
	Step                       Amount  `json:"chance_step"`
	CapEnabled                 bool    `json:"draw_cap_enabled"`
	Cap                        int64   `json:"draw_cap"`
	ExchangeMin                Amount  `json:"exchange_min"`
	ExchangeMax                Amount  `json:"exchange_max"`
	ExchangeDailyLimit         Amount  `json:"exchange_daily_limit"`
	RefreshMinutes             int64   `json:"leaderboard_refresh_minutes"`
	Prizes                     []Prize `json:"prizes"`
	Hash                       string  `json:"hash"`
	CheckinBalanceEnabled      bool    `json:"checkin_balance_enabled,omitempty"`
	CheckinSubscriptionEnabled bool    `json:"checkin_subscription_enabled,omitempty"`
	SubscriptionThreshold      Amount  `json:"checkin_subscription_threshold,omitempty"`
}

func readSettings(config sdk.Config) (*Settings, error) {
	settings := &Settings{
		Enabled: config.Bool("enabled"), CheckinEnabled: config.Bool("checkin_enabled"),
		DrawEnabled: config.Bool("draw_enabled"), ExchangeEnabled: config.Bool("exchange_enabled"),
		Notice: config.String("notice"), Campaign: config.String("campaign_id"),
		CapEnabled: config.Bool("draw_cap_enabled"), Cap: config.Int("draw_cap"),
		RefreshMinutes:             config.Int("leaderboard_refresh_minutes"),
		CheckinBalanceEnabled:      config.Bool("checkin_balance_enabled"),
		CheckinSubscriptionEnabled: config.Bool("checkin_subscription_enabled"),
	}
	subscriptionThreshold := config.String("checkin_subscription_threshold")
	if subscriptionThreshold == "" {
		subscriptionThreshold = "10"
		settings.CheckinBalanceEnabled = true
		settings.CheckinSubscriptionEnabled = true
	}
	amount, err := parseAmount(subscriptionThreshold)
	if err != nil || amount < Amount(scale/100) {
		return nil, fmt.Errorf("checkin_subscription_threshold must be a decimal of at least 0.01 with at most 8 decimal places")
	}
	settings.SubscriptionThreshold = amount
	amounts := map[string]*Amount{
		"checkin_threshold": &settings.Threshold, "first_reward": &settings.FirstReward,
		"random_min": &settings.RandomMin, "random_max": &settings.RandomMax,
		"bonus7": &settings.Bonus7, "bonus15": &settings.Bonus15, "bonus30": &settings.Bonus30,
		"chance_step": &settings.Step, "exchange_min": &settings.ExchangeMin,
		"exchange_max": &settings.ExchangeMax, "exchange_daily_limit": &settings.ExchangeDailyLimit,
	}
	for key, target := range amounts {
		amount, err := parseAmount(config.String(key))
		if err != nil || amount < 0 {
			return nil, fmt.Errorf("%s must be a nonnegative decimal with at most 8 decimal places", key)
		}
		*target = amount
	}
	if settings.Threshold < Amount(scale/100) || settings.Step < Amount(scale/100) {
		return nil, fmt.Errorf("consumption thresholds must be at least 0.01")
	}
	if settings.RandomMin > settings.RandomMax {
		return nil, fmt.Errorf("random_min must not exceed random_max")
	}
	if settings.RandomMin%Amount(scale/100) != 0 || settings.RandomMax%Amount(scale/100) != 0 {
		return nil, fmt.Errorf("random reward bounds must use whole cents")
	}
	if settings.ExchangeMin <= 0 {
		return nil, fmt.Errorf("exchange_min must be positive")
	}
	if settings.ExchangeMax > 0 && settings.ExchangeMax < settings.ExchangeMin {
		return nil, fmt.Errorf("exchange_max must be zero or at least exchange_min")
	}
	if settings.Cap < 1 || settings.Cap > 1000000 {
		return nil, fmt.Errorf("draw_cap must be between 1 and 1000000")
	}
	if settings.RefreshMinutes < 1 || settings.RefreshMinutes > 1440 {
		return nil, fmt.Errorf("leaderboard_refresh_minutes must be between 1 and 1440")
	}
	if strings.TrimSpace(settings.Campaign) == "" || len(settings.Campaign) > 80 {
		return nil, fmt.Errorf("campaign_id must contain 1 to 80 bytes")
	}
	var total int64
	for index := 1; index <= 6; index++ {
		prefix := fmt.Sprintf("prize%d_", index)
		prize := Prize{Name: strings.TrimSpace(config.String(prefix + "name")), Weight: config.Int(prefix + "weight")}
		amount, err := parseAmount(config.String(prefix + "amount"))
		if err != nil || amount < 0 || amount > Amount(1000000*scale) {
			return nil, fmt.Errorf("%samount must be between 0 and 1000000", prefix)
		}
		prize.Amount = amount
		if prize.Name == "" || len(prize.Name) > 120 {
			return nil, fmt.Errorf("%sname must contain 1 to 120 bytes", prefix)
		}
		if prize.Weight < 0 || prize.Weight > 1000000 {
			return nil, fmt.Errorf("%sweight must be between 0 and 1000000", prefix)
		}
		total += prize.Weight
		settings.Prizes = append(settings.Prizes, prize)
	}
	if total == 0 {
		return nil, fmt.Errorf("at least one prize must have a positive weight")
	}
	data, err := json.Marshal(settings)
	if err != nil {
		return nil, err
	}
	hash := sha256.Sum256(data)
	settings.Hash = hex.EncodeToString(hash[:])
	return settings, nil
}

func (settings *Settings) allowsCheckin(spend usageSpend) bool {
	return (settings.CheckinBalanceEnabled && spend.Balance >= settings.Threshold) ||
		(settings.CheckinSubscriptionEnabled && spend.Subscription >= settings.SubscriptionThreshold)
}

func (settings *Settings) bonus(day int) Amount {
	switch day {
	case 7:
		return settings.Bonus7
	case 15:
		return settings.Bonus15
	case 30:
		return settings.Bonus30
	}
	return 0
}

func (settings *Settings) expectation() string {
	numerator, denominator := new(big.Int), new(big.Int)
	for _, prize := range settings.Prizes {
		numerator.Add(numerator, new(big.Int).Mul(big.NewInt(int64(prize.Amount)), big.NewInt(prize.Weight)))
		denominator.Add(denominator, big.NewInt(prize.Weight))
	}
	denominator.Mul(denominator, big.NewInt(scale))
	return new(big.Rat).SetFrac(numerator, denominator).FloatString(8)
}
