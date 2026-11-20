package app

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAmountPrecisionAndBounds(t *testing.T) {
	for _, text := range []string{"0.00", "0.00000001", "-0.00000001", "92233720368.54775807", "-92233720368.54775808"} {
		value, err := parseAmount(text)
		if err != nil || value.String() != text {
			t.Fatalf("round trip %s: %s %v", text, value, err)
		}
	}
	for _, text := range []string{"92233720368.54775808", "-92233720368.54775809", "0.123456789", "1e2", "+1", "01", "NaN", " 1"} {
		if _, err := parseAmount(text); err == nil {
			t.Fatalf("accepted invalid amount %s", text)
		}
	}
	if _, err := addAmount(Amount(math.MaxInt64), 1); err == nil {
		t.Fatal("overflow accepted")
	}
	if _, err := addAmount(0, Amount(math.MinInt64)); err == nil {
		t.Fatal("underflow accepted")
	}
	var amount Amount
	if err := json.Unmarshal([]byte("0.1"), &amount); err == nil {
		t.Fatal("floating JSON accepted")
	}
}

func TestExchangeNamespaceSurvivesRestartAndChangesAfterPurge(t *testing.T) {
	f := newFixture(t, nil)
	original := f.plugin.walletNamespace
	f.restart()
	if f.plugin.walletNamespace != original {
		t.Fatal("restart changed wallet namespace")
	}
	for cycle := 0; cycle < 2; cycle++ {
		checkin := f.input("namespace-checkin")
		f.expectCode(f.request("POST", "/checkin", checkin, testUser), 200)
		exchange := f.input("namespace-exchange")
		exchange.Amount = Amount(3 * scale)
		f.expectCode(f.request("POST", "/exchange", exchange, testUser), 200)
		if cycle == 0 {
			f.shutdown()
			if err := os.Remove(filepath.Join(f.host.Env.DataDir, "plugin.sqlite")); err != nil {
				t.Fatal(err)
			}
			if _, err := f.host.Env.Host.KV.Delete(t.Context(), "metadata", migrationKey, 0); err != nil {
				t.Fatal(err)
			}
			f.restart()
			if f.plugin.walletNamespace == original {
				t.Fatal("purge reused namespace")
			}
		}
	}
	wallet, err := f.host.Env.Host.Wallet.Get(context.Background(), 7)
	if err != nil || wallet.Balance != "106.00000000" {
		t.Fatalf("new installation collided with old credit: %v %v", wallet, err)
	}
}

func TestDrawBucketsAtomicBatchesAndArchivedConfiguration(t *testing.T) {
	f := newFixture(t, nil)
	grant := Operation{Sequence: 1, RequestID: "draw-boundary-seed", UserID: 7, Chances: 31}
	f.expectCode(f.request("POST", "/admin/grant", grant, testAdmin), 200)
	var total int64
	for _, prize := range f.plugin.settings.Load().Prizes {
		total += prize.Weight
	}
	var lower int64
	for slot, prize := range f.plugin.settings.Load().Prizes {
		for _, roll := range []int64{lower, lower + prize.Weight - 1} {
			f.plugin.random = func(limit int64) (int64, error) {
				if limit != total {
					t.Fatalf("random bound %d", limit)
				}
				return roll, nil
			}
			input := Operation{Sequence: f.account().Sequence + 1, RequestID: fmt.Sprintf("draw-boundary-%d-%d", slot, roll), Count: 1}
			event, err := f.plugin.execute(context.Background(), testUser, "draw", input)
			if err != nil || event.Results[0].Slot != slot || event.Amount != prize.Amount {
				t.Fatalf("bucket %d roll %d: %+v %v", slot, roll, event, err)
			}
		}
		lower += prize.Weight
	}
	before := f.account()
	calls := 0
	f.plugin.random = func(int64) (int64, error) {
		calls++
		if calls == 3 {
			return 0, fmt.Errorf("entropy unavailable")
		}
		return 0, nil
	}
	input := Operation{Sequence: before.Sequence + 1, RequestID: "failed-ten-draw", Count: 10}
	if _, err := f.plugin.execute(context.Background(), testUser, "draw", input); err == nil {
		t.Fatal("random failure accepted")
	}
	if after := f.account(); after.Balance != before.Balance || after.Chances != before.Chances || after.Sequence != before.Sequence {
		t.Fatal("partial batch was committed")
	}
	f.plugin.random = func(int64) (int64, error) { return 0, nil }
	input.RequestID = "successful-ten-draw"
	event, err := f.plugin.execute(context.Background(), testUser, "draw", input)
	if err != nil || len(event.Results) != 10 || event.Amount != Amount(200*scale) {
		t.Fatalf("ten-draw: %+v %v", event, err)
	}
	oldHash := event.ConfigHash
	f.config["prize1_amount"] = "0.01"
	f.restart()
	replay, err := f.plugin.execute(context.Background(), testUser, "draw", input)
	if err != nil || replay.Amount != event.Amount || replay.ConfigHash != oldHash {
		t.Fatal("configuration update changed saved reward")
	}
	archived, err := f.plugin.store.Get(context.Background(), "settings", oldHash)
	if err != nil || !archived.Found {
		t.Fatal("old rule snapshot missing")
	}
	input.Sequence = f.account().Sequence + 1
	input.RequestID = "insufficient-ten-draw"
	f.expectCode(f.request("POST", "/draw", input, testUser), 409)
}

func TestExchangeLimitsRejectBeforeReservation(t *testing.T) {
	f := newFixture(t, map[string]any{"exchange_max": "2", "exchange_daily_limit": "2"})
	checkin := f.input("limit-checkin-seed")
	f.expectCode(f.request("POST", "/checkin", checkin, testUser), 200)
	exchange := f.input("over-operation-limit")
	exchange.Amount = Amount(3 * scale)
	f.expectCode(f.request("POST", "/exchange", exchange, testUser), 409)
	if account := f.account(); account.Balance != Amount(3*scale) || account.Exchange != nil {
		t.Fatal("rejected exchange reserved funds")
	}
	exchange.RequestID = "within-operation-limit"
	exchange.Amount = Amount(2 * scale)
	f.expectCode(f.request("POST", "/exchange", exchange, testUser), 200)
	exchange = f.input("over-daily-limit")
	exchange.Amount = Amount(scale)
	f.expectCode(f.request("POST", "/exchange", exchange, testUser), 409)
	f.config["exchange_max"] = "0"
	f.config["exchange_daily_limit"] = "0"
	f.restart()
	exchange = f.input("over-host-maximum")
	exchange.Amount = Amount(math.MaxInt64)
	response := f.request("POST", "/exchange", exchange, testUser)
	f.expectCode(response, 409)
	if !strings.Contains(response.Body.String(), "EXCHANGE_ABOVE_HOST_MAXIMUM") || f.account().Exchange != nil {
		t.Fatal("host-invalid exchange was reserved")
	}
}

func TestMaintenanceRecoveryAndRealLeaderboard(t *testing.T) {
	f := newFixture(t, nil)
	checkin := f.input("maintenance-checkin")
	f.expectCode(f.request("POST", "/checkin", checkin, testUser), 200)
	account, version, err := f.plugin.load(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	account.Name = "u***7"
	if err := f.plugin.save(context.Background(), account, version); err != nil {
		t.Fatal(err)
	}
	exchange := f.input("maintenance-exchange")
	exchange.Amount = Amount(scale)
	if _, err := f.plugin.execute(context.Background(), testUser, "exchange", exchange); err != nil {
		t.Fatal(err)
	}
	f.restart()
	if err := f.plugin.RunTask(context.Background(), "maintenance", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if f.account().Exchange != nil || f.account().TotalExchanged != Amount(scale) {
		t.Fatal("maintenance did not finish saved exchange")
	}
	response := f.request("GET", "/leaderboard?board=welfare&scope=month", nil, testUser)
	f.expectCode(response, 200)
	var board struct {
		Rows []struct {
			Name   string `json:"name"`
			Amount Amount `json:"amount"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &board); err != nil {
		t.Fatal(err)
	}
	if len(board.Rows) != 1 || board.Rows[0].Name != maskName("demo-7") || board.Rows[0].Amount != Amount(3*scale) {
		t.Fatal("leaderboard contains fabricated or wrong totals")
	}
	f.clock.Add(32 * 86400)
	if err := f.plugin.RunTask(context.Background(), "maintenance", time.Time{}); err != nil {
		t.Fatal(err)
	}
	response = f.request("GET", "/leaderboard?board=welfare&scope=month", nil, testUser)
	f.expectCode(response, 200)
	if err := json.Unmarshal(response.Body.Bytes(), &board); err != nil {
		t.Fatal(err)
	}
	if len(board.Rows) != 0 {
		t.Fatal("previous month leaked into current month")
	}

}
