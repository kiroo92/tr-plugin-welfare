package app

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
)

type Settings struct {
	Enabled            bool   `json:"enabled"`
	CheckinEnabled     bool   `json:"checkin_enabled"`
	ExchangeEnabled    bool   `json:"exchange_enabled"`
	Notice             string `json:"notice"`
	RandomMin          Amount `json:"random_min"`
	RandomMax          Amount `json:"random_max"`
	MonthlyBonus7      Amount `json:"monthly_bonus7"`
	MonthlyBonus14     Amount `json:"monthly_bonus14"`
	MonthlyBonus30     Amount `json:"monthly_bonus30"`
	ExchangeMin        Amount `json:"exchange_min"`
	ExchangeMax        Amount `json:"exchange_max"`
	ExchangeDailyLimit Amount `json:"exchange_daily_limit"`
	Hash               string `json:"hash"`
}

func readSettings(config sdk.Config) (*Settings, error) {
	settings := &Settings{
		Enabled: config.Bool("enabled"), CheckinEnabled: config.Bool("checkin_enabled"),
		ExchangeEnabled: config.Bool("exchange_enabled"), Notice: config.String("notice"),
	}
	amounts := map[string]*Amount{
		"random_min": &settings.RandomMin, "random_max": &settings.RandomMax,
		"monthly_bonus7": &settings.MonthlyBonus7, "monthly_bonus14": &settings.MonthlyBonus14,
		"monthly_bonus30": &settings.MonthlyBonus30, "exchange_min": &settings.ExchangeMin,
		"exchange_max": &settings.ExchangeMax, "exchange_daily_limit": &settings.ExchangeDailyLimit,
	}
	for key, target := range amounts {
		amount, err := parseAmount(config.String(key))
		if err != nil || amount < 0 {
			return nil, fmt.Errorf("%s must be a nonnegative decimal with at most 8 decimal places", key)
		}
		*target = amount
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
	hash, err := settingsHash(settings)
	if err != nil {
		return nil, err
	}
	settings.Hash = hash
	return settings, nil
}

func settingsHash(settings any) (string, error) {
	data, err := json.Marshal(settings)
	if err != nil {
		return "", err
	}
	hash := sha256.Sum256(data)
	return hex.EncodeToString(hash[:]), nil
}

func (settings *Settings) monthlyBonus(days int) Amount {
	switch days {
	case 7:
		return settings.MonthlyBonus7
	case 14:
		return settings.MonthlyBonus14
	case 30:
		return settings.MonthlyBonus30
	}
	return 0
}
