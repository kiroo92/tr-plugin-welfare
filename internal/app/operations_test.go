package app

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"

	pluginpb "github.com/TokenFlux/TokenRouter/plugin-sdk/go/pluginpb/v1"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func TestCheckinAcceptsEitherFundingThreshold(t *testing.T) {
	for _, test := range []struct {
		name                string
		total               string
		wallet              string
		subscription        string
		balanceEnabled      bool
		subscriptionEnabled bool
		chances             int64
		checkinCode         int
	}{
		{"subscription only", "25", "0", "25.00", true, true, 0, http.StatusOK},
		{"wallet only", "12", "12", "0.00", true, true, 1, http.StatusOK},
		{"mixed below both thresholds", "36.99", "11.99999999", "24.99000001", true, true, 1, http.StatusConflict},
		{"mixed subscription meets threshold", "36.99", "11.99", "25.00", true, true, 1, http.StatusOK},
		{"mixed wallet meets threshold", "36.99", "12", "24.99", true, true, 1, http.StatusOK},
		{"both meet thresholds", "47", "22", "25.00", true, true, 2, http.StatusOK},
		{"subscription subunit below threshold", "29.999999999", "5", "24.99999999", true, true, 0, http.StatusConflict},
		{"host total below wallet", "11.99", "12", "0.00", true, true, 1, http.StatusOK},
		{"ignore disabled wallet", "36.99", "12", "24.99", false, true, 1, http.StatusConflict},
		{"ignore disabled subscription", "36.99", "11.99", "25.00", true, false, 1, http.StatusConflict},
		{"subscription enabled alone", "36.99", "11.99", "25.00", false, true, 1, http.StatusOK},
		{"wallet enabled alone", "36.99", "12", "24.99", true, false, 1, http.StatusOK},
		{"both disabled", "47", "22", "25.00", false, false, 2, http.StatusConflict},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newFixture(t, map[string]any{
				"checkin_threshold": "12", "checkin_subscription_threshold": "25",
				"checkin_balance_enabled": test.balanceEnabled, "checkin_subscription_enabled": test.subscriptionEnabled,
			})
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
				status := f.status()
				if got := string(status["subscription_spent"]); got != strconv.Quote(test.subscription) {
					t.Fatalf("subscription_spent = %s, want %s", got, test.subscription)
				}
				if got := string(status["checkin_qualified"]); got != strconv.FormatBool(test.checkinCode == http.StatusOK) {
					t.Fatalf("checkin_qualified = %s, want status %d", got, test.checkinCode)
				}
				account := f.account()
				if account.Chances != test.chances || account.EarnedToday != test.chances {
					t.Fatalf("unexpected wallet reward progress: chances=%d earned=%d", account.Chances, account.EarnedToday)
				}
			}
			input := f.input("funding-checkin")
			f.expectCode(f.request(http.MethodPost, "/checkin", input, testUser), test.checkinCode)
			if test.checkinCode == http.StatusOK {
				f.expectCode(f.request(http.MethodPost, "/checkin", input, testUser), http.StatusOK)
				f.expectCode(f.request(http.MethodPost, "/checkin", f.input("duplicate-checkin"), testUser), http.StatusConflict)
				if f.account().Balance != Amount(3*scale) {
					t.Fatal("check-in did not grant exactly one first reward")
				}
			}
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
	input := Operation{Sequence: 1, RequestID: "missing-wallet-split", Day: f.plugin.now().In(beijing).Format("2006-01-02")}
	f.expectCode(f.request(http.MethodPost, "/checkin", input, testUser), http.StatusInternalServerError)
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
