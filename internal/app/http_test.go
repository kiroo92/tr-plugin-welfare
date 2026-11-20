package app

import (
	"context"
	"net/http"
	"strings"
	"testing"

	pluginpb "github.com/TokenFlux/TokenRouter/plugin-sdk/go/pluginpb/v1"
)

// TestStatusAcceptsHostConsumptionPrecision reproduces high-precision host
// aggregates through the HTTP handler. Status requests must succeed and repeated
// refreshes must grant only the earned whole consumption chances.
func TestStatusAcceptsHostConsumptionPrecision(t *testing.T) {
	tests := []struct {
		name        string // host aggregate scenario label
		cost        string // raw host consumption amount
		wantSpent   Amount // truncated persisted consumption units
		wantChances int64  // consumption chances granted once
	}{
		{name: "production failure", cost: "0.737426255", wantSpent: 73742625},
		{name: "below draw threshold", cost: "9.999999999999998", wantSpent: 999999999},
		{name: "above draw threshold", cost: "10.000000000000002", wantSpent: 1000000000, wantChances: 1},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t, map[string]any{"chance_step": "10"})
			f.hook = func(_ context.Context, method string, request any) (any, error, bool) {
				if method != "GetUsageStats" {
					return nil, nil, false
				}
				input := request.(*pluginpb.GetUsageStatsRequest)
				return &pluginpb.GetUsageStatsResponse{
					Stats: []*pluginpb.UserUsageStats{usageWithWalletCost(input.UserIds[0], test.cost, test.cost)},
				}, nil, true
			}
			for range 2 {
				f.expectCode(f.request(http.MethodGet, "/status", nil, testUser), http.StatusOK)
				account := f.account()
				if account.Spent != test.wantSpent || account.Chances != test.wantChances || account.EarnedToday != test.wantChances {
					t.Fatalf("unexpected consumption settlement: spent=%s chances=%d earned=%d", account.Spent, account.Chances, account.EarnedToday)
				}
			}
		})
	}
}

// TestCheckinUsesTruncatedHostConsumption exercises high-precision consumption
// on both sides of the check-in threshold. A partial monetary unit must not
// unlock a reward before the host total reaches the configured threshold.
func TestCheckinUsesTruncatedHostConsumption(t *testing.T) {
	f := newFixture(t, map[string]any{"checkin_threshold": "1"})
	cost := "0.999999999"
	f.hook = func(_ context.Context, method string, request any) (any, error, bool) {
		if method != "GetUsageStats" {
			return nil, nil, false
		}
		input := request.(*pluginpb.GetUsageStatsRequest)
		return &pluginpb.GetUsageStatsResponse{
			Stats: []*pluginpb.UserUsageStats{usageWithWalletCost(input.UserIds[0], cost, cost)},
		}, nil, true
	}
	input := f.input("precision-checkin")
	response := f.request(http.MethodPost, "/checkin", input, testUser)
	f.expectCode(response, http.StatusConflict)
	if !strings.Contains(response.Body.String(), "CHECKIN_THRESHOLD_NOT_MET") || f.account().Balance != 0 {
		t.Fatal("consumption below the threshold granted a check-in reward")
	}
	cost = "1.0000000000000002"
	f.expectCode(f.request(http.MethodPost, "/checkin", input, testUser), http.StatusOK)
	if account := f.account(); account.Spent != Amount(scale) || account.Balance <= 0 {
		t.Fatalf("check-in at threshold did not persist its reward: %+v", account)
	}
}
