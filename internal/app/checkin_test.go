package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	pluginpb "github.com/TokenFlux/TokenRouter/plugin-sdk/go/pluginpb/v1"
)

func TestRechargeEligibilityUsesCallerAndBeijingPaymentMonth(t *testing.T) {
	f := newFixture(t, nil)
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, beijing).Unix()
	f.clock.Store(start + 1)
	paid := func(kind, status, amount string, when int64) *pluginpb.Order {
		return &pluginpb.Order{Type: kind, Status: status, Amount: amount, PaidUnix: when}
	}
	walletOrder := paid("balance", "COMPLETED", "0.00000001", start)
	walletOrder.CreatedUnix = start - 86400
	for _, test := range []struct {
		name    string
		order   *pluginpb.Order
		allowed bool
	}{
		{"previous month", paid("balance", "COMPLETED", "10", start-1), false},
		{"future payment", paid("balance", "COMPLETED", "10", start+2), false},
		{"subscription purchase", paid("subscription", "COMPLETED", "10", start), false},
		{"pending delivery", paid("balance", "PAID", "10", start), false},
		{"refunded", paid("balance", "REFUNDED", "10", start), false},
		{"zero", paid("balance", "COMPLETED", "0", start), false},
		{"completed recharge on later page", walletOrder, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			calls := 0
			f.hook = func(_ context.Context, method string, request any) (any, error, bool) {
				if method != "ListUserOrders" {
					return nil, nil, false
				}
				input := request.(*pluginpb.ListUserOrdersRequest)
				calls++
				if input.UserId != testUser.UserID || input.Status != "COMPLETED" || input.PageSize != 50 {
					t.Fatalf("incorrect owned order query: %v", input)
				}
				if input.Page == 1 {
					orders := make([]*pluginpb.Order, 50)
					for i := range orders {
						orders[i] = paid("subscription", "COMPLETED", "10", start)
					}
					return &pluginpb.ListUserOrdersResponse{Orders: orders, Total: 51}, nil, true
				}
				return &pluginpb.ListUserOrdersResponse{Orders: []*pluginpb.Order{test.order}, Total: 51}, nil, true
			}
			status := f.request("GET", "/status?user_id=1", nil, testUser)
			f.expectCode(status, http.StatusOK)
			wantStatus, wantCode := "recharge_required", http.StatusConflict
			if test.allowed {
				wantStatus, wantCode = "eligible", http.StatusOK
			}
			if !strings.Contains(status.Body.String(), `"eligibility":"`+wantStatus+`"`) {
				t.Fatalf("incorrect eligibility: %s", status.Body.String())
			}
			input := Operation{Sequence: 1, RequestID: "payment-month-boundary", Day: "2026-12-01"}
			f.expectCode(f.request("POST", "/checkin", input, testUser), wantCode)
			if calls != 4 || (!test.allowed && f.account().Balance != 0) {
				t.Fatalf("unexpected recharge requests or balance: %d, %s", calls, f.account().Balance)
			}
		})
	}
}

func TestMonthlyCheckinsUnlockSeparateClaims(t *testing.T) {
	f := newFixture(t, map[string]any{"random_min": "0.10", "random_max": "0.10"})
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, beijing)
	bonuses := map[int]Amount{7: Amount(scale), 14: Amount(3 * scale), 30: Amount(5 * scale)}
	var decemberBalance Amount
	for count := 1; count <= 30; count++ {
		offset := count - 1
		if count >= 6 {
			offset++ // Missing December 6 still permits all milestones.
		}
		f.clock.Store(start.AddDate(0, 0, offset).Unix())
		input := Operation{Sequence: int64(count), RequestID: fmt.Sprintf("month-checkin-%02d", count), Day: start.AddDate(0, 0, offset).Format(dayLayout)}
		response := f.request("POST", "/checkin", input, testUser)
		f.expectCode(response, http.StatusOK)
		last := f.account().LastReward
		if last.MonthlyDay != count || last.Base != Amount(scale/10) || last.Bonus != 0 || last.Amount != last.Base {
			t.Fatalf("day %d has incorrect reward: %+v", count, last)
		}
		decemberBalance += last.Amount
		if count == 14 {
			f.restart()
			replay := f.request("POST", "/checkin", input, testUser)
			if replay.Body.String() != response.Body.String() || f.account().Balance != decemberBalance {
				t.Fatal("reopening SQLite changed the milestone receipt")
			}
			input.Sequence++
			input.RequestID = "second-checkin-same-day"
			f.expectCode(f.request("POST", "/checkin", input, testUser), http.StatusConflict)
		}
	}
	if f.account().Balance != Amount(3*scale) || f.account().TotalWelfare != decemberBalance {
		t.Fatal("a milestone was paid automatically")
	}
	for _, days := range []int{14, 30, 7} {
		input := map[string]any{
			"sequence": f.account().Sequence + 1, "request_id": fmt.Sprintf("manual-claim-%d", days),
			"month": "2026-12", "milestone_days": days,
		}
		receipt := f.request("POST", "/claim", input, testUser)
		f.expectCode(receipt, http.StatusOK)
		decemberBalance += bonuses[days]
		account := f.account()
		if account.Balance != decemberBalance || account.TotalWelfare != decemberBalance || account.MonthWelfare != decemberBalance ||
			account.LastReward.MonthlyDay != 30 || account.LastReward.Amount != Amount(scale/10) {
			t.Fatalf("claim for %d days changed check-in or posted an incorrect amount: %+v", days, account)
		}
		f.restart()
		replay := f.request("POST", "/claim", input, testUser)
		if replay.Body.String() != receipt.Body.String() || f.account().Balance != decemberBalance {
			t.Fatal("claim replay did not return the original receipt")
		}
	}
	f.clock.Store(start.AddDate(0, 1, 0).Unix())
	status := f.status()
	var january checkinCalendar
	if err := json.Unmarshal(status["calendar"], &january); err != nil {
		t.Fatal(err)
	}
	if len(january.Days) != 0 || january.MonthlyDays != 0 || decemberBalance != Amount(12*scale) || f.account().Balance != decemberBalance {
		t.Fatalf("month rollover changed balance or progress: %+v", january)
	}
	f.expectCode(f.request("POST", "/checkin", f.input("january-checkin"), testUser), http.StatusOK)
	if reward := f.account().LastReward; reward.MonthlyDay != 1 || reward.Bonus != 0 {
		t.Fatal("January did not start a new cumulative count")
	}
	response := f.request("GET", "/calendar?month=2026-12", nil, testUser)
	f.expectCode(response, http.StatusOK)
	var december checkinCalendar
	if err := json.Unmarshal(response.Body.Bytes(), &december); err != nil {
		t.Fatal(err)
	}
	if december.MonthlyDays != 30 || len(december.Days) != 30 || december.Days[5].Day != "2026-12-07" ||
		december.Reward != decemberBalance || december.ClaimedBonus != Amount(9*scale) {
		t.Fatalf("incorrect historical month: %+v", december)
	}
	f.expectCode(f.request("GET", "/calendar?month=2026-02-01", nil, testUser), http.StatusBadRequest)
	f.expectCode(f.request("GET", "/calendar?month=2027-02", nil, testUser), http.StatusBadRequest)
}

func TestUpgradePreservesLegacyBalanceAndExchangeWithoutPaymentPermission(t *testing.T) {
	f := newFixture(t, nil)
	ctx := t.Context()
	account, version, err := f.plugin.load(ctx, testUser.UserID)
	if err != nil {
		t.Fatal(err)
	}
	legacyBalance := Amount(123456789)
	account.Balance, account.TotalWelfare, account.Chances = legacyBalance, legacyBalance, 8
	account.LastCheckin = "2026-11-11"
	account.Streak = 7
	account.FirstCampaigns["default"] = true
	input := Operation{Sequence: 1, RequestID: "existing-checkin", Day: account.LastCheckin}
	event := &Event{Type: "checkin", Status: "completed", UserID: testUser.UserID,
		Sequence: input.Sequence, RequestID: input.RequestID, Day: input.Day, First: true, Amount: legacyBalance,
		Fingerprint: fingerprint("checkin", testUser.UserID, input), ConfigHash: f.plugin.settings.Load().Hash,
	}
	account.LastReward = event
	if err := f.plugin.commit(ctx, account, version, event); err != nil {
		t.Fatal(err)
	}
	f.restart()
	f.host.Env.Permissions = slices.DeleteFunc(f.host.Env.Permissions, func(permission string) bool { return permission == "payment.read" })
	status := f.status()
	var calendar checkinCalendar
	if err := json.Unmarshal(status["calendar"], &calendar); err != nil {
		t.Fatal(err)
	}
	if string(status["eligibility"]) != `"unavailable"` || calendar.MonthlyDays != 0 || len(calendar.Days) != 1 || calendar.Reward != legacyBalance {
		t.Fatalf("lost legacy calendar or displayed the wrong eligibility: %s", status)
	}
	f.expectCode(f.request("POST", "/checkin", input, testUser), http.StatusOK)
	f.expectCode(f.request("POST", "/checkin", f.input("new-checkin-needs-recharge"), testUser), http.StatusForbidden)
	exchange := f.input("exchange-legacy-balance")
	exchange.Amount = legacyBalance
	f.expectCode(f.request("POST", "/exchange", exchange, testUser), http.StatusOK)
	wallet, err := f.host.Env.Host.Wallet.Get(ctx, testUser.UserID)
	if err != nil || wallet.Balance != "101.23456789" || f.account().Balance != 0 || f.account().Chances != 8 {
		t.Fatalf("legacy balance could not be redeemed: %v %v", wallet, err)
	}
}
