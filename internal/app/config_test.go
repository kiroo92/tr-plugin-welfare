package app

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
)

func TestConfigurationValidationAndRandomCentBoundaries(t *testing.T) {
	f := newFixture(t, map[string]any{"random_min": "0.10", "random_max": "1.00"})
	original := f.plugin.settings.Load().Hash
	for _, change := range []map[string]any{
		{"random_min": "1.01", "random_max": "1.00"},
		{"random_min": "0.001"},
		{"exchange_min": "2", "exchange_max": "1"},
		{"monthly_bonus7": "1e3"},
		{"monthly_bonus14": "-1"},
		{"monthly_bonus30": ""},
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
