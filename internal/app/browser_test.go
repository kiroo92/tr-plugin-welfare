package app

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	pluginpb "github.com/TokenFlux/TokenRouter/plugin-sdk/go/pluginpb/v1"
	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
)

func TestBrowserServer(t *testing.T) {
	if os.Getenv("WELFARE_BROWSER_TEST") != "1" {
		t.Skip("opt-in local browser integration server")
	}
	f := newFixture(t, nil)
	previewMilestones := os.Getenv("WELFARE_BROWSER_MILESTONES") == "1"
	if previewMilestones {
		f.clock.Store(time.Date(2026, 12, 1, 12, 0, 0, 0, beijing).Unix())
		f.config["random_min"], f.config["random_max"] = "0.10", "1.00"
		f.restart()
	}
	previewNames := map[int64]string{1: "", 2: "CyanAI", 3: "", 4: "", 5: "LYT"}
	previewEmails := map[int64]string{1: "person@example.test", 2: "hidden@example.test", 3: "second@example.test", 4: "third@example.test"}
	f.hook = func(_ context.Context, method string, request any) (any, error, bool) {
		if method != "LookupUsers" {
			return nil, nil, false
		}
		response := &pluginpb.LookupUsersResponse{}
		for _, userID := range request.(*pluginpb.LookupUsersRequest).Ids {
			if userID == 10 {
				continue
			}
			username, found := previewNames[userID]
			if !found {
				username = "demo-" + strconv.FormatInt(userID, 10)
			}
			if userID == 9 {
				username = ""
			}
			response.Users = append(response.Users, &pluginpb.User{Id: userID, Username: username, Email: previewEmails[userID], Role: "user"})
		}
		return response, nil, true
	}
	previewRewards := map[int64]Amount{1: Amount(7 * scale), 2: 650000000, 3: 150000000, 4: 150000000, 5: Amount(scale)}
	now := time.Unix(f.clock.Load(), 0).In(beijing)
	for userID := int64(1); userID <= 45; userID++ {
		account, version, err := f.plugin.load(t.Context(), userID)
		if err != nil {
			t.Fatal(err)
		}
		account.Name = "***"
		account.TotalWelfare = previewRewards[userID]
		account.MonthWelfare = account.TotalWelfare
		account.Day = now.Format("2006-01-02")
		account.Month = now.Format("2006-01")
		if err := f.plugin.save(t.Context(), account, version); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.host.Server.SetBalance(1, "100"); err != nil {
		t.Fatal(err)
	}
	if previewMilestones {
		caller := sdk.Caller{UserID: 1, Username: "Developer", Role: "admin"}
		f.signDays(caller, now, 13)
		input := Operation{Sequence: 14, RequestID: "preview-claim-7", Month: now.Format(monthLayout), MilestoneDays: 7}
		f.expectCode(f.request("POST", "/claim", input, caller), 200)
		f.clock.Store(now.AddDate(0, 0, 18).Unix())
	}
	stop := make(chan struct{})
	var once sync.Once
	mux := http.NewServeMux()
	mux.HandleFunc("POST /__test/stop", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200); once.Do(func() { close(stop) }) })
	mux.HandleFunc("GET /__test/wallet", func(w http.ResponseWriter, r *http.Request) {
		wallet, err := f.host.Env.Host.Wallet.Get(r.Context(), 1)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(wallet)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		response := f.host.Request(f.plugin.Handler(), r, sdk.Caller{UserID: 1, Username: "Developer", Role: "admin"})
		for key, values := range response.Header() {
			for _, value := range values {
				w.Header().Add(key, value)
			}
		}
		w.WriteHeader(response.Code)
		_, _ = w.Write(response.Body.Bytes())
	})
	listener, err := net.Listen("tcp", "127.0.0.1:18189")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: mux}
	t.Cleanup(func() { _ = server.Close() })
	go func() { _ = server.Serve(listener) }()
	t.Log("Local SDK test host listening on http://127.0.0.1:18189; business data is fixture-only")
	select {
	case <-stop:
	case <-t.Context().Done():
	}
}
