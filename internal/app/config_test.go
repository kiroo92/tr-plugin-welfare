package app

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
)

func TestConfigurationValidationAndRandomCentBoundaries(t *testing.T) {
	f := newFixture(t, nil)
	original := f.plugin.settings.Load().Hash
	for _, change := range []map[string]any{
		{"checkin_threshold": "0"},
		{"checkin_subscription_threshold": "0"},
		{"checkin_subscription_threshold": "-10"},
		{"checkin_subscription_threshold": "invalid"},
		{"random_min": "1.01", "random_max": "1.00"},
		{"random_min": "0.001"},
		{"chance_step": "0"},
		{"exchange_min": "2", "exchange_max": "1"},
		{"first_reward": "1e3"},
		{"draw_cap": 0},
		{"campaign_id": ""},
		{"prize1_weight": 0, "prize2_weight": 0, "prize3_weight": 0, "prize4_weight": 0, "prize5_weight": 0, "prize6_weight": 0},
	} {
		values := map[string]any{}
		for key, value := range f.config {
			values[key] = value
		}
		for key, value := range change {
			values[key] = value
		}
		data, err := json.Marshal(values)
		if err != nil {
			t.Fatal(err)
		}
		config, err := sdk.NewConfig(data)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.plugin.ConfigChanged(context.Background(), config); err == nil {
			t.Fatalf("accepted invalid config: %v", change)
		}
		if f.plugin.settings.Load().Hash != original {
			t.Fatal("invalid config replaced active rules")
		}
	}
	first := f.input("cent-first-checkin")
	f.expectCode(f.request("POST", "/checkin", first, testUser), 200)
	for index, roll := range []int64{0, 90} {
		f.clock.Add(86400)
		f.plugin.random = func(limit int64) (int64, error) {
			if limit != 91 {
				t.Fatalf("random reward range %d", limit)
			}
			return roll, nil
		}
		input := f.input([]string{"cent-min-checkin", "cent-max-checkin"}[index])
		f.expectCode(f.request("POST", "/checkin", input, testUser), 200)
		want := Amount(scale/10) + Amount(roll)*Amount(scale/100)
		if f.account().LastReward.Base != want {
			t.Fatal("random cent boundary incorrect")
		}
	}
}

func TestLegacyCheckinConfigKeepsBalanceThreshold(t *testing.T) {
	f := newFixture(t, map[string]any{"checkin_threshold": "12.00000001"})
	delete(f.config, "checkin_subscription_threshold")
	delete(f.config, "checkin_balance_enabled")
	delete(f.config, "checkin_subscription_enabled")
	f.restart()
	settings := f.plugin.settings.Load()
	if settings.Threshold != Amount(12*scale+1) || settings.SubscriptionThreshold != Amount(10*scale) {
		t.Fatalf("unexpected upgraded thresholds: balance=%s subscription=%s", settings.Threshold, settings.SubscriptionThreshold)
	}
	if !settings.CheckinBalanceEnabled || !settings.CheckinSubscriptionEnabled {
		t.Fatal("legacy configuration did not receive the default check-in channels")
	}
}
