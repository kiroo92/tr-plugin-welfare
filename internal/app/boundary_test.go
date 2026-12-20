package app

import (
	"context"
	"encoding/json"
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

func TestMaintenanceRecoversPendingExchange(t *testing.T) {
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
	f.expectCode(f.request("GET", "/leaderboard", nil, testUser), 404)
}
