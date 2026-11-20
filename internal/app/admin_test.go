package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"testing"
	"time"

	pluginpb "github.com/TokenFlux/TokenRouter/plugin-sdk/go/pluginpb/v1"
	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
)

func TestAdminLookupAndGrantUseDeclaredPermission(t *testing.T) {
	f := newFixture(t, nil)
	if !slices.Contains(f.host.Env.Permissions, "user.lookup") || slices.Contains(f.host.Env.Permissions, "user.read") {
		t.Fatal("fixture must use the plugin's lookup-only user permission")
	}
	f.expectCode(f.request("GET", "/admin/user?user_id=7", nil, testAdmin), 200)
	grant := Operation{Sequence: 1, RequestID: "lookup-permission-grant", UserID: 7, Chances: 5, Note: "permission regression"}
	f.expectCode(f.request("POST", "/admin/grant", grant, testAdmin), 200)
	f.restart()
	f.expectCode(f.request("POST", "/admin/grant", grant, testAdmin), 200)
	f.clock.Add(86400)
	f.consumption.Store(0)
	f.status()
	if f.account().Chances != 5 {
		t.Fatalf("grant was lost or repeated across restart/day: %d", f.account().Chances)
	}
	response := f.request("GET", "/admin/user?user_id=7", nil, testAdmin)
	f.expectCode(response, 200)
	var result struct {
		Account      *Account `json:"account"`
		Name         string   `json:"name"`
		NextSequence int64    `json:"next_sequence"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Account == nil || result.Account.UserID != 7 || result.Account.Chances != 5 || result.NextSequence != result.Account.Sequence+1 {
		t.Fatalf("lookup returned wrong account: %s", response.Body.String())
	}
	if result.Name != "demo-7" || result.Account.Name != "demo-7" {
		t.Fatalf("admin lookup must show the full username: %s", response.Body.String())
	}
}

func TestAdminLookupRejectsUnknownUsers(t *testing.T) {
	f := newFixture(t, nil)
	f.hook = func(_ context.Context, method string, request any) (any, error, bool) {
		if method == "LookupUsers" {
			return &pluginpb.LookupUsersResponse{}, nil, true
		}
		return nil, nil, false
	}
	f.expectCode(f.request("GET", "/admin/user?user_id=99", nil, testAdmin), 404)
	grant := Operation{Sequence: 1, RequestID: "unknown-user-grant", UserID: 99, Chances: 5}
	f.expectCode(f.request("POST", "/admin/grant", grant, testAdmin), 404)
	_, version, err := f.plugin.load(context.Background(), 99)
	if err != nil || version != 0 {
		t.Fatalf("unknown user acquired a welfare account: %d %v", version, err)
	}
	f.expectCode(f.request("GET", "/admin/user?user_id=7", nil, testUser), 403)
	f.expectCode(f.request("GET", "/admin/users", nil, testUser), 403)
	f.expectCode(f.request("POST", "/admin/grant", grant, testUser), 403)
}

func TestAdminAccountCursorPagination(t *testing.T) {
	f := newFixture(t, nil)
	for userID := int64(1); userID <= 45; userID++ {
		account, version, err := f.plugin.load(context.Background(), userID)
		if err != nil {
			t.Fatal(err)
		}
		account.Name = maskName(fmt.Sprintf("demo-%d", userID))
		account.Chances = userID
		if err := f.plugin.save(context.Background(), account, version); err != nil {
			t.Fatal(err)
		}
	}
	type accountPage struct {
		Rows       []*Account `json:"rows"`
		NextCursor string     `json:"next_cursor"`
	}
	firstResponse := f.request("GET", "/admin/users", nil, testAdmin)
	f.expectCode(firstResponse, 200)
	var first accountPage
	if err := json.Unmarshal(firstResponse.Body.Bytes(), &first); err != nil {
		t.Fatal(err)
	}
	if len(first.Rows) != 20 || first.NextCursor == "" {
		t.Fatalf("default page must contain 20 accounts: %s", firstResponse.Body.String())
	}
	seen := make(map[int64]bool)
	cursor := ""
	for pageNumber := 1; pageNumber <= 3; pageNumber++ {
		response := f.request("GET", "/admin/users?limit=20&cursor="+url.QueryEscape(cursor), nil, testAdmin)
		f.expectCode(response, 200)
		var page accountPage
		if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		expectedRows := 20
		if pageNumber == 3 {
			expectedRows = 5
		}
		if len(page.Rows) != expectedRows {
			t.Fatalf("page %d has %d rows, want %d", pageNumber, len(page.Rows), expectedRows)
		}
		for _, account := range page.Rows {
			if seen[account.UserID] || account.Chances != account.UserID || account.Name != fmt.Sprintf("demo-%d", account.UserID) {
				t.Fatalf("duplicate or changed account on page %d: %+v", pageNumber, account)
			}
			seen[account.UserID] = true
		}
		cursor = page.NextCursor
		if (cursor == "") != (pageNumber == 3) {
			t.Fatalf("incorrect cursor at page %d: %q", pageNumber, cursor)
		}
	}
	if len(seen) != 45 {
		t.Fatalf("pagination lost accounts: %d", len(seen))
	}
	back := f.request("GET", "/admin/users", nil, testAdmin)
	f.expectCode(back, 200)
	if back.Body.String() != firstResponse.Body.String() {
		t.Fatal("returning to the first cursor changed the page")
	}
	for _, limit := range []string{"0", "-1", "101", "invalid", "1.5"} {
		f.expectCode(f.request("GET", "/admin/users?limit="+url.QueryEscape(limit), nil, testAdmin), 400)
	}
	limited := f.request("GET", "/admin/users?limit=7", nil, testAdmin)
	f.expectCode(limited, 200)
	var page accountPage
	if err := json.Unmarshal(limited.Body.Bytes(), &page); err != nil || len(page.Rows) != 7 {
		t.Fatalf("custom page size ignored: %v %s", err, limited.Body.String())
	}
	f.expectCode(f.request("GET", "/admin/users", nil, sdk.Caller{}), 401)
}

func TestAdminNamesDoNotChangeStoredOrPublicNames(t *testing.T) {
	f := newFixture(t, nil)
	account, version, err := f.plugin.load(t.Context(), 7)
	if err != nil {
		t.Fatal(err)
	}
	account.Name = maskName("demo-7")
	account.TotalWelfare = Amount(scale)
	if err := f.plugin.save(t.Context(), account, version); err != nil {
		t.Fatal(err)
	}
	f.expectCode(f.request("GET", "/admin/user?user_id=7", nil, testAdmin), 200)
	lookupCalls := 0
	f.hook = func(_ context.Context, method string, request any) (any, error, bool) {
		if method == "LookupUsers" {
			lookupCalls++
		}
		return nil, nil, false
	}
	response := f.request("GET", "/admin/users", nil, testAdmin)
	f.expectCode(response, 200)
	var page struct {
		Rows []*Account `json:"rows"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Rows) != 1 || page.Rows[0].Name != "demo-7" || lookupCalls != 1 {
		t.Fatalf("full names must use one batch lookup per page: %s, calls=%d", response.Body.String(), lookupCalls)
	}
	if stored := f.account(); stored.Name != maskName("demo-7") {
		t.Fatalf("admin lookup exposed full username in persistence: %q", stored.Name)
	}
	response = f.request("GET", "/leaderboard?board=welfare&scope=all", nil, testUser)
	f.expectCode(response, 200)
	var board struct {
		Rows []rankScore `json:"rows"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &board); err != nil {
		t.Fatal(err)
	}
	if len(board.Rows) != 1 || board.Rows[0].Name != maskName("demo-7") {
		t.Fatalf("public names must stay masked: %s", response.Body.String())
	}
	f.hook = func(_ context.Context, method string, request any) (any, error, bool) {
		if method == "LookupUsers" {
			return &pluginpb.LookupUsersResponse{}, nil, true
		}
		return nil, nil, false
	}
	response = f.request("GET", "/admin/users", nil, testAdmin)
	f.expectCode(response, 200)
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Rows) != 1 || page.Rows[0].UserID != 7 || page.Rows[0].Name != "" {
		t.Fatalf("a deleted host user must keep its historical account with an unavailable name: %s", response.Body.String())
	}
}

func TestConsumptionChancesSettleOnDemand(t *testing.T) {
	f := newFixture(t, nil)
	usageCalls := 0
	f.hook = func(_ context.Context, method string, request any) (any, error, bool) {
		if method == "GetUsageStats" {
			usageCalls++
		}
		return nil, nil, false
	}
	f.consumption.Store(29 * scale)
	if err := f.plugin.RunTask(t.Context(), "maintenance", time.Unix(f.clock.Load(), 0)); err != nil {
		t.Fatal(err)
	}
	if usageCalls != 0 || f.account().Chances != 0 {
		t.Fatal("maintenance must not query usage or grant consumption chances")
	}
	f.status()
	if usageCalls != 1 || f.account().Chances != 2 || f.account().EarnedToday != 2 {
		t.Fatal("entering welfare must settle whole consumption steps")
	}
	f.status()
	if f.account().Chances != 2 {
		t.Fatal("refresh issued duplicate chances")
	}
	f.consumption.Store(31 * scale)
	f.status()
	if f.account().Chances != 3 || f.account().EarnedToday != 3 {
		t.Fatal("refresh must only issue the new consumption difference")
	}
	draw := Operation{Sequence: f.account().Sequence + 1, RequestID: "on-demand-draw", Count: 1}
	f.expectCode(f.request("POST", "/draw", draw, testUser), 200)
	f.status()
	if f.account().Chances != 2 || f.account().EarnedToday != 3 {
		t.Fatal("drawing must reduce remaining chances without changing earned chances")
	}
}
