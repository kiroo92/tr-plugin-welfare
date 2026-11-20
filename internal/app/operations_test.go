package app

import (
	"context"
	"net/http"
	"strings"
	"testing"

	pluginpb "github.com/TokenFlux/TokenRouter/plugin-sdk/go/pluginpb/v1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// TestRewardsUseWalletConsumption supplies subscription and wallet totals that
// cross reward thresholds differently. Status refreshes and check-in use only
// wallet spending, and repeated refreshes grant each earned chance once.
func TestRewardsUseWalletConsumption(t *testing.T) {
	for _, test := range []struct {
		name        string // funding scenario name
		total       string // all funding charges
		wallet      string // eligible wallet charge
		chances     int64  // expected earned chances
		checkinCode int    // expected check-in status
	}{
		{"subscription", "100", "0", 0, http.StatusConflict},
		{"mixed below threshold", "109.99", "9.99", 0, http.StatusConflict},
		{"mixed at threshold", "110", "10", 1, http.StatusOK},
		{"wallet", "30", "30", 3, http.StatusOK},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t, nil)
			f.hook = func(_ context.Context, method string, request any) (any, error, bool) {
				if method != "GetUsageStats" {
					return nil, nil, false
				}
				input := request.(*pluginpb.GetUsageStatsRequest)
				return &pluginpb.GetUsageStatsResponse{Stats: []*pluginpb.UserUsageStats{
					usageWithWalletCost(input.UserIds[0], test.total, test.wallet),
				}}, nil, true
			}
			for range 2 {
				f.status()
				account := f.account()
				if account.Chances != test.chances || account.EarnedToday != test.chances {
					t.Fatalf("unexpected wallet reward progress: chances=%d earned=%d", account.Chances, account.EarnedToday)
				}
			}
			f.expectCode(f.request(http.MethodPost, "/checkin", f.input("wallet-only-checkin"), testUser), test.checkinCode)
			before := f.account().Chances
			f.restart()
			f.status()
			if account := f.account(); account.Chances != before || account.EarnedToday != test.chances {
				t.Fatalf("SQLite reopen changed wallet reward progress: %+v", account)
			}
		})
	}
}

// TestRewardsRejectMissingWalletSplit emulates an older host that returns only
// total charges. The plugin refuses reward settlement before subscription
// spending can issue chances or satisfy a check-in threshold.
func TestRewardsRejectMissingWalletSplit(t *testing.T) {
	f := newFixture(t, nil)
	f.hook = func(_ context.Context, method string, request any) (any, error, bool) {
		if method != "GetUsageStats" {
			return nil, nil, false
		}
		input := request.(*pluginpb.GetUsageStatsRequest)
		return &pluginpb.GetUsageStatsResponse{Stats: []*pluginpb.UserUsageStats{{UserId: input.UserIds[0], Cost: "100"}}}, nil, true
	}
	response := f.request(http.MethodGet, "/status", nil, testUser)
	f.expectCode(response, http.StatusInternalServerError)
	account := f.account()
	if account.Chances != 0 || account.EarnedToday != 0 || account.Balance != 0 {
		t.Fatal("missing funding split issued rewards")
	}
	_, err := f.plugin.spent(t.Context(), testUser.UserID, f.plugin.now().In(beijing))
	if err == nil || !strings.Contains(err.Error(), "wallet consumption") {
		t.Fatalf("missing funding split error: %v", err)
	}
}

// TestWalletCostSurvivesPublishedSDKRoundTrip encodes the additive funding field
// and decodes it with the published SDK bindings. Unknown unrelated fields and
// repeated wallet fields retain protobuf's last-value behavior for reward costs.
func TestWalletCostSurvivesPublishedSDKRoundTrip(t *testing.T) {
	row := usageWithWalletCost(testUser.UserID, "100", "10")
	raw := append([]byte(nil), row.ProtoReflect().GetUnknown()...)
	raw = protowire.AppendTag(raw, 42, protowire.VarintType)
	raw = protowire.AppendVarint(raw, 99)
	raw = protowire.AppendTag(raw, walletCostField, protowire.BytesType)
	raw = protowire.AppendString(raw, "9.999999999")
	row.ProtoReflect().SetUnknown(raw)
	encoded, err := proto.Marshal(row)
	if err != nil {
		t.Fatal(err)
	}
	decoded := new(pluginpb.UserUsageStats)
	if err := proto.Unmarshal(encoded, decoded); err != nil {
		t.Fatal(err)
	}
	cost, err := walletCost(decoded)
	if err != nil || cost != "9.999999999" {
		t.Fatalf("wallet cost after SDK round trip = %q, error = %v", cost, err)
	}
}

// TestWalletCostRejectsMalformedFields supplies missing, mistyped, and truncated
// protocol additions. Invalid host funding data must fail before total usage
// can be substituted into the welfare reward calculations.
func TestWalletCostRejectsMalformedFields(t *testing.T) {
	wrongType := protowire.AppendTag(nil, walletCostField, protowire.VarintType)
	wrongType = protowire.AppendVarint(wrongType, 100)
	truncated := protowire.AppendTag(nil, walletCostField, protowire.BytesType)
	truncated = append(truncated, 10, '0')
	for _, raw := range [][]byte{nil, {0x80}, wrongType, truncated} {
		row := &pluginpb.UserUsageStats{UserId: testUser.UserID, Cost: "100"}
		row.ProtoReflect().SetUnknown(raw)
		if cost, err := walletCost(row); err == nil {
			t.Fatalf("invalid wallet field accepted: cost=%q wire=%x", cost, raw)
		}
	}
}
