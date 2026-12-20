package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
)

func (f *fixture) signDays(user sdk.Caller, start time.Time, days int) {
	f.t.Helper()
	for i := range days {
		now := start.AddDate(0, 0, i)
		f.clock.Store(now.Unix())
		input := Operation{Sequence: int64(i + 1), RequestID: fmt.Sprintf("daily-checkin-%02d", i+1), Day: now.Format(dayLayout)}
		f.expectCode(f.request("POST", "/checkin", input, user), http.StatusOK)
	}
}

func (f *fixture) claimInput(id string, days int) Operation {
	f.t.Helper()
	return Operation{Sequence: f.account().Sequence + 1, RequestID: id, Month: f.plugin.now().In(beijing).Format(monthLayout), MilestoneDays: days}
}

func (f *fixture) expectTier(days int, state string, amount Amount) {
	f.t.Helper()
	var rules struct {
		Milestones []milestone `json:"milestones"`
	}
	if err := json.Unmarshal(f.status()["rules"], &rules); err != nil {
		f.t.Fatal(err)
	}
	for _, tier := range rules.Milestones {
		if tier.Days == days {
			if tier.State != state || tier.Amount != amount {
				f.t.Fatalf("got %+v, want %s %s", tier, state, amount)
			}
			return
		}
	}
	if state != "hidden" {
		f.t.Fatalf("missing tier %d in %+v", days, rules)
	}
}

func TestClaimChecksAuthMonthTierAndStoredAmount(t *testing.T) {
	f := newFixture(t, map[string]any{"monthly_bonus7": "1.23456789", "monthly_bonus14": "0"})
	f.expectTier(7, "locked", 123456789)
	f.expectTier(14, "hidden", 0)
	early := f.claimInput("early-claim", 7)
	f.expectCode(f.request("POST", "/claim", early, sdk.Caller{}), 401)
	f.expectCode(f.request("POST", "/claim", early, testUser), 409)
	f.signDays(testUser, time.Date(2026, 12, 1, 12, 0, 0, 0, beijing), 14)
	f.config["monthly_bonus7"] = "500"
	f.config["monthly_bonus14"] = "1"
	f.config["checkin_enabled"] = false
	f.restart()
	input := f.claimInput("valid-claim", 7)
	f.expectTier(7, "paused", 123456789)
	f.expectCode(f.request("POST", "/claim", input, testUser), 409)
	f.config["checkin_enabled"] = true
	f.restart()
	f.expectTier(7, "claimable", 123456789)
	f.expectTier(14, "hidden", 0)
	f.expectCode(f.request("POST", "/claim", f.claimInput("disabled-claim", 14), testUser), 409)
	f.expectCode(f.request("POST", "/claim", f.claimInput("invalid-claim", 15), testUser), 400)
	tampered := input
	tampered.Amount = Amount(100 * scale)
	f.expectCode(f.request("POST", "/claim", tampered, testUser), 400)
	tampered = input
	tampered.UserID = testUser.UserID
	f.expectCode(f.request("POST", "/claim", tampered, testAdmin), 400)
	other := input
	other.Sequence = 1
	f.expectCode(f.request("POST", "/claim", other, testAdmin), 409)
	before := f.account()
	f.clock.Add(86400)
	f.expectCode(f.request("POST", "/claim", input, testUser), 200)
	f.expectTier(7, "claimed", 123456789)
	after := f.account()
	if after.Balance != before.Balance+123456789 || after.LastCheckin != before.LastCheckin || after.Sequence != before.Sequence+1 {
		t.Fatalf("claim affected other account data: %+v", after)
	}
	for _, request := range []struct {
		path   string
		caller sdk.Caller
	}{{"/records?filter=money", testUser}, {"/admin/records?user_id=7", testAdmin}} {
		response := f.request("GET", request.path, nil, request.caller)
		f.expectCode(response, 200)
		var history struct{ Rows []Event }
		if err := json.Unmarshal(response.Body.Bytes(), &history); err != nil {
			t.Fatal(err)
		}
		if row := history.Rows[0]; row.Type != "claim" || row.MilestoneDays != 7 || row.Amount != 123456789 {
			t.Fatalf("wrong claim history: %+v", row)
		}
	}
	f.expectCode(f.request("POST", "/checkin", f.input("still-can-sign-today"), testUser), 200)
	if f.account().LastReward.MonthlyDay != 15 {
		t.Fatal("claim incorrectly counted as a check-in")
	}
}

func TestClaimExpiryAndReplayAtBeijingMidnight(t *testing.T) {
	f := newFixture(t, nil)
	f.signDays(testUser, time.Date(2026, 12, 18, 23, 59, 59, 0, beijing), 14)
	input := f.claimInput("before-rollover", 7)
	first := f.request("POST", "/claim", input, testUser)
	f.expectCode(first, 200)
	expired := f.claimInput("last-month-claim", 14)
	f.clock.Add(1)
	f.expectTier(7, "locked", Amount(scale))
	f.expectTier(14, "locked", Amount(3*scale))
	replay := f.request("POST", "/claim", input, testUser)
	if replay.Body.String() != first.Body.String() {
		t.Fatal("a saved claim could not be confirmed after midnight")
	}
	rejected := f.request("POST", "/claim", expired, testUser)
	f.expectCode(rejected, 409)
	if !strings.Contains(rejected.Body.String(), "MONTH_CHANGED") {
		t.Fatal("a stale month was not detected")
	}
	f.expectCode(f.request("POST", "/claim", f.claimInput("new-month-claim", 14), testUser), 409)
	if f.account().Balance != Amount(43*scale) {
		t.Fatal("an unclaimed reward was paid at rollover")
	}
}

func TestClaimConcurrentReplayAndOutboxRecovery(t *testing.T) {
	f := newFixture(t, nil)
	f.signDays(testUser, time.Date(2026, 11, 1, 12, 0, 0, 0, beijing), 14)
	input := f.claimInput("claim-retry-concurrent", 7)
	var group sync.WaitGroup
	responses := make(chan *httptest.ResponseRecorder, 16)
	for range cap(responses) {
		group.Go(func() { responses <- f.request("POST", "/claim", input, testUser) })
	}
	group.Wait()
	close(responses)
	for response := range responses {
		f.expectCode(response, 200)
	}
	again := f.request("POST", "/claim", f.claimInput("different-request", 7), testUser)
	f.expectCode(again, 409)
	if !strings.Contains(again.Body.String(), "MILESTONE_ALREADY_CLAIMED") || f.account().Balance != Amount(43*scale) {
		t.Fatal("duplicate claim was not rejected")
	}
	input = f.claimInput("interrupted-claim", 14)
	f.sql("CREATE TRIGGER fail_claim BEFORE UPDATE ON records WHEN NEW.collection='history' BEGIN SELECT RAISE(ABORT,'interrupted claim'); END")
	f.expectCode(f.request("POST", "/claim", input, testUser), 500)
	if account := f.account(); account.Outbox == nil || account.Balance != Amount(46*scale) {
		t.Fatal("missing committed claim or its outbox")
	}
	f.sql("DROP TRIGGER fail_claim")
	f.restart()
	f.expectCode(f.request("POST", "/claim", input, testUser), 200)
	f.expectTier(14, "claimed", Amount(3*scale))
	if account := f.account(); account.Outbox != nil || account.Sequence != 16 || account.Balance != Amount(46*scale) {
		t.Fatal("recovery duplicated the bonus")
	}
}

func TestAutoPaidMilestoneCannotBeClaimedAgain(t *testing.T) {
	f := newFixture(t, nil)
	f.signDays(testUser, time.Date(2026, 11, 1, 12, 0, 0, 0, beijing), 6)
	// Reproduce the 0.2.0 on-disk receipt, where the bonus was part of Amount.
	ctx := t.Context()
	account, version, err := f.plugin.flush(ctx, testUser.UserID)
	if err != nil {
		t.Fatal(err)
	}
	event := &Event{Sequence: 7, Type: "checkin", Status: "completed", UserID: testUser.UserID,
		Day: "2026-11-07", MonthlyDay: 7, Base: 300000000, Bonus: 250000000, Amount: 550000000}
	account.Day, account.LastCheckin, account.LastReward = event.Day, event.Day, event
	if err := creditReward(account, event.Amount); err != nil {
		t.Fatal(err)
	}
	if err := f.plugin.commit(ctx, account, version, event); err != nil {
		t.Fatal(err)
	}
	f.clock.Add(86400)
	f.restart()
	f.expectTier(7, "claimed", event.Bonus)
	var calendar checkinCalendar
	if err := json.Unmarshal(f.status()["calendar"], &calendar); err != nil {
		t.Fatal(err)
	}
	if calendar.ClaimedBonus != event.Bonus || calendar.Reward != account.Balance {
		t.Fatalf("incorrect historical payout breakdown: %+v", calendar)
	}
	f.expectCode(f.request("POST", "/claim", f.claimInput("legacy-double-payment", 7), testUser), 409)
	if f.account().Balance != 2350000000 {
		t.Fatal("legacy welfare balance changed")
	}
}
