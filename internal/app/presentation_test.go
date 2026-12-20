package app

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
)

func TestWalletPreviewIsReadOnlyAndCallerScoped(t *testing.T) {
	f := newFixture(t, nil)
	f.status()
	before := *f.account()
	response := f.request("GET", "/wallet?user_id=1", nil, testUser)
	f.expectCode(response, 200)
	var wallet struct {
		Balance string `json:"balance"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &wallet); err != nil {
		t.Fatal(err)
	}
	if wallet.Balance != "100.00000000" {
		t.Fatalf("wrong caller wallet: %s", response.Body.String())
	}
	f.expectCode(f.request("GET", "/wallet", nil, sdk.Caller{}), 401)
	f.host.Env.Permissions = slices.DeleteFunc(f.host.Env.Permissions, func(value string) bool { return value == "wallet.read" })
	f.expectCode(f.request("GET", "/wallet", nil, testUser), 403)
	after := f.account()
	if before.Sequence != after.Sequence || before.Balance != after.Balance || before.Chances != after.Chances {
		t.Fatal("wallet preview changed welfare state")
	}
}

func TestFilteredHistoryKeepsCursorAcrossEmptyScan(t *testing.T) {
	f := newFixture(t, nil)
	account, version, err := f.plugin.load(context.Background(), testUser.UserID)
	if err != nil {
		t.Fatal(err)
	}
	for sequence := int64(1); sequence <= 325; sequence++ {
		event := &Event{UserID: testUser.UserID, Sequence: sequence, RequestID: fmt.Sprintf("ui-history-%d", sequence), Type: "grant", Chances: 1, Status: "completed"}
		switch sequence {
		case 1:
			event.Type = "checkin"
			event.Amount = Amount(scale)
			event.Chances = 0
		case 2:
			event.Type = "chance"
			event.Chances = 3
		case 3:
			event.Type = "draw"
			event.Chances = -1
			event.Results = []DrawResult{{Slot: 5, Name: "No prize", Amount: 0}}
		case 4:
			event.Type = "exchange"
			event.Amount = Amount(-scale)
			event.Chances = 0
		}
		if err := f.plugin.preparePage(context.Background(), testUser.UserID, sequence); err != nil {
			t.Fatal(err)
		}
		if err := f.plugin.appendEvent(context.Background(), event); err != nil {
			t.Fatal(err)
		}
	}
	account.Sequence = 325
	if err := f.plugin.save(context.Background(), account, version); err != nil {
		t.Fatal(err)
	}
	type history struct {
		Rows  []*Event `json:"rows"`
		Next  int64    `json:"next_before"`
		Total int64    `json:"total"`
	}
	read := func(query string) history {
		response := f.request("GET", "/records?"+query, nil, testUser)
		f.expectCode(response, 200)
		var page history
		if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	empty := read("filter=draw&limit=10")
	if len(empty.Rows) != 0 || empty.Next != 26 || empty.Total != 325 {
		t.Fatalf("empty scan lost its cursor: %+v", empty)
	}
	draws := read(fmt.Sprintf("filter=draw&limit=10&before=%d", empty.Next))
	if len(draws.Rows) != 1 || draws.Rows[0].Sequence != 3 || draws.Next != 0 {
		t.Fatalf("draw disappeared behind empty scan: %+v", draws)
	}
	money := read("filter=money&before=6")
	if len(money.Rows) != 3 || money.Rows[0].Sequence != 4 || money.Rows[1].Sequence != 3 || money.Rows[2].Sequence != 1 {
		t.Fatalf("money filter lost exchange or zero-win draw: %+v", money)
	}
	chances := read("filter=chances&before=6")
	if len(chances.Rows) != 3 || chances.Rows[0].Sequence != 5 || chances.Rows[1].Sequence != 3 || chances.Rows[2].Sequence != 2 {
		t.Fatalf("chance changes filtered incorrectly: %+v", chances)
	}
	all := read("filter=all&limit=2")
	if len(all.Rows) != 2 || all.Rows[0].Sequence != 325 || all.Next != 324 {
		t.Fatalf("unfiltered pagination changed: %+v", all)
	}
	f.expectCode(f.request("GET", "/records?filter=unknown", nil, testUser), 400)
	f.expectCode(f.request("GET", "/admin/records?user_id=7&filter=draw&before=26", nil, testAdmin), 200)
}

func TestCalendarPreservesCheckinAcrossMissedDays(t *testing.T) {
	f := newFixture(t, nil)
	input := f.input("ui-checkin-date")
	f.expectCode(f.request("POST", "/checkin", input, testUser), 200)
	f.clock.Add(2 * 86400)
	status := f.status()
	var calendar checkinCalendar
	if err := json.Unmarshal(status["calendar"], &calendar); err != nil {
		t.Fatal(err)
	}
	if len(calendar.Days) != 1 || calendar.Days[0].Day != input.Day || calendar.MonthlyDays != 1 || string(status["checked_in"]) != "false" {
		t.Fatalf("calendar lost a previous check-in: %s", status)
	}
}
