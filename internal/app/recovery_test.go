package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/plugintest"
	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
	"google.golang.org/grpc/codes"
)

func TestConcurrentClaimsAndDrawReplay(t *testing.T) {
	overrides := map[string]any{}
	for index := 1; index <= 6; index++ {
		overrides[fmt.Sprintf("prize%d_weight", index)] = 0
	}
	overrides["prize5_weight"] = 1
	f := newFixture(t, overrides)
	f.consumption.Store(100 * scale)
	input := f.input("concurrent-checkin")
	var wait sync.WaitGroup
	responses := make(chan *httptest.ResponseRecorder, 32)
	for worker := 0; worker < 32; worker++ {
		wait.Add(1)
		go func() { defer wait.Done(); responses <- f.request("POST", "/checkin", input, testUser) }()
	}
	wait.Wait()
	close(responses)
	for response := range responses {
		f.expectCode(response, 200)
	}
	if f.account().Balance != Amount(3*scale) {
		t.Fatal("concurrent claims paid more than once")
	}
	draw := f.input("concurrent-draw-001")
	draw.Count = 5
	responses = make(chan *httptest.ResponseRecorder, 32)
	for worker := 0; worker < 32; worker++ {
		wait.Add(1)
		go func() { defer wait.Done(); responses <- f.request("POST", "/draw", draw, testUser) }()
	}
	wait.Wait()
	close(responses)
	for response := range responses {
		f.expectCode(response, 200)
	}
	if account := f.account(); account.Balance != Amount(550000000) || account.Chances != 5 {
		t.Fatalf("duplicate draw changed funds or chances: %+v", account)
	}
	conflicting := draw
	conflicting.RequestID = "different-request"
	f.expectCode(f.request("POST", "/draw", conflicting, testUser), 409)
	if f.account().Chances != 5 {
		t.Fatal("conflicting reuse consumed chances")
	}
}

func TestHistoryFailureAfterCommitRecovers(t *testing.T) {
	f := newFixture(t, nil)
	input := f.input("interrupted-checkin")
	f.sql("CREATE TRIGGER fail_history BEFORE UPDATE ON records WHEN NEW.collection='history' AND json_array_length(NEW.value_json,'$.rows')>0 BEGIN SELECT RAISE(ABORT,'injected history write failure'); END")
	f.expectCode(f.request("POST", "/checkin", input, testUser), 500)
	if account := f.account(); account.Balance != Amount(3*scale) || account.Outbox == nil {
		t.Fatal("committed balance did not retain its recovery event")
	}
	f.sql("DROP TRIGGER fail_history")
	f.restart()
	f.expectCode(f.request("POST", "/checkin", input, testUser), 200)
	if account := f.account(); account.Balance != Amount(3*scale) || account.Outbox != nil {
		t.Fatal("recovery duplicated or lost the reward")
	}
	event, err := f.plugin.event(context.Background(), 7, input.Sequence)
	if err != nil || event.Amount != Amount(3*scale) {
		t.Fatalf("recovered history: %v %v", event, err)
	}
}

func TestExchangeRecoversAfterCreditBeforeReceipt(t *testing.T) {
	f := newFixture(t, nil)
	input := f.input("exchange-seed-checkin")
	f.expectCode(f.request("POST", "/checkin", input, testUser), 200)
	exchange := f.input("interrupted-exchange")
	exchange.Amount = Amount(3 * scale)
	f.sql("CREATE TRIGGER fail_receipt BEFORE UPDATE ON records WHEN NEW.collection='history' AND EXISTS(SELECT 1 FROM json_each(NEW.value_json,'$.rows') WHERE json_extract(value,'$.type')='exchange' AND json_extract(value,'$.status')='completed') BEGIN SELECT RAISE(ABORT,'injected receipt failure'); END")
	f.expectCode(f.request("POST", "/exchange", exchange, testUser), 202)
	wallet, err := f.host.Env.Host.Wallet.Get(context.Background(), 7)
	if err != nil || wallet.Balance != "103.00000000" {
		t.Fatalf("wallet before recovery: %v %v", wallet, err)
	}
	if f.account().Balance != 0 || f.account().Exchange == nil {
		t.Fatal("pending exchange reservation was not stored")
	}
	f.sql("DROP TRIGGER fail_receipt")
	f.restart()
	f.status()
	f.expectCode(f.request("POST", "/exchange", exchange, testUser), 200)
	wallet, err = f.host.Env.Host.Wallet.Get(context.Background(), 7)
	if err != nil || wallet.Balance != "103.00000000" {
		t.Fatalf("recovery repeated wallet credit: %v %v", wallet, err)
	}
	if f.account().Exchange != nil || f.account().TotalExchanged != Amount(3*scale) {
		t.Fatal("exchange completion was not finalized exactly once")
	}
}

func TestPendingExchangeDoesNotBlockOtherRewards(t *testing.T) {
	f := newFixture(t, nil)
	input := f.input("pending-wallet-seed")
	f.expectCode(f.request("POST", "/checkin", input, testUser), 200)
	f.host.Server.Fail("WalletCredit", plugintest.Error(codes.ResourceExhausted, "LIMIT_EXCEEDED"))
	exchange := f.input("wallet-limit-exchange")
	exchange.Amount = Amount(scale)
	f.expectCode(f.request("POST", "/exchange", exchange, testUser), 202)
	f.restart()
	f.status()
	if pending := f.account().Exchange; pending == nil || pending.Amount != Amount(scale) || pending.Error != "WALLET_LIMIT_EXCEEDED" {
		t.Fatal("pending wallet failure was lost")
	}
	draw := f.input("draw-with-pending-wallet")
	draw.Count = 1
	f.expectCode(f.request("POST", "/draw", draw, testUser), 200)
	f.host.Server.Fail("WalletCredit", nil)
	f.status()
	if f.account().Exchange != nil {
		t.Fatal("pending exchange did not recover after limits were fixed")
	}
}

func TestFullHistoryAndOldReplayBeyondThreeHundred(t *testing.T) {
	f := newFixture(t, nil)
	first := Operation{Sequence: 1, RequestID: "permanent-grant-001", UserID: 7, Chances: 1}
	for sequence := int64(1); sequence <= 321; sequence++ {
		input := Operation{Sequence: sequence, RequestID: fmt.Sprintf("permanent-grant-%03d", sequence), UserID: 7, Chances: 1}
		f.expectCode(f.request("POST", "/admin/grant", input, testAdmin), 200)
	}
	f.restart()
	before := int64(0)
	total := 0
	for {
		query := "/records?limit=100"
		if before > 0 {
			query += fmt.Sprintf("&before=%d", before)
		}
		response := f.request("GET", query, nil, testUser)
		f.expectCode(response, 200)
		var page struct {
			Rows []*Event `json:"rows"`
			Next int64    `json:"next_before"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		for _, event := range page.Rows {
			if event.Sequence != 321-int64(total) {
				t.Fatal("history has a gap or duplicate")
			}
			total++
		}
		before = page.Next
		if before == 0 {
			break
		}
	}
	if total != 321 {
		t.Fatalf("history was truncated: %d", total)
	}
	f.expectCode(f.request("POST", "/admin/grant", first, testAdmin), 200)
	if f.account().Chances != 321 {
		t.Fatal("old replay was applied twice")
	}
}

func TestSQLiteReservationFailureBeforeCommitKeepsAccountUnchanged(t *testing.T) {
	f := newFixture(t, nil)
	for sequence := int64(1); sequence <= pageSize; sequence++ {
		input := Operation{Sequence: sequence, RequestID: fmt.Sprintf("quota-fill-%03d", sequence), UserID: 7, Chances: 1}
		f.expectCode(f.request("POST", "/admin/grant", input, testAdmin), 200)
	}
	f.sql("CREATE TRIGGER fail_reservation BEFORE INSERT ON records WHEN NEW.collection='history' BEGIN SELECT RAISE(ABORT,'injected full database'); END")
	input := Operation{Sequence: pageSize + 1, RequestID: "quota-rejected-grant", UserID: 7, Chances: 5}
	f.expectCode(f.request("POST", "/admin/grant", input, testAdmin), 500)
	if account := f.account(); account.Sequence != pageSize || account.Chances != pageSize || account.Outbox != nil {
		t.Fatal("quota failure changed the account")
	}
}

func TestPrivacyAndAuthorization(t *testing.T) {
	f := newFixture(t, nil)
	f.expectCode(f.request("GET", "/status", nil, sdk.Caller{}), 401)
	grant := Operation{Sequence: 1, RequestID: "unauthorized-grant", UserID: 7, Chances: 10}
	f.expectCode(f.request("POST", "/admin/grant", grant, testUser), 403)
	response := f.request("GET", "/status", nil, testUser)
	f.expectCode(response, 200)
	var status map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(status["rules"])
	var rules map[string]any
	if err := json.Unmarshal(data, &rules); err != nil {
		t.Fatal(err)
	}
	for _, value := range rules["prizes"].([]any) {
		if _, exists := value.(map[string]any)["weight"]; exists {
			t.Fatal("public response disclosed prize weights")
		}
	}
	response = f.request("GET", "/leaderboard?board=welfare&scope=month", nil, testUser)
	f.expectCode(response, 200)
	if response.Body.String() == "" {
		t.Fatal("missing leaderboard response")
	}
}
