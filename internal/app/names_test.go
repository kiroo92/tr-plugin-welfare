package app

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	pluginpb "github.com/TokenFlux/TokenRouter/plugin-sdk/go/pluginpb/v1"
)

func TestEmailFallbackDistinguishesExistingAccounts(t *testing.T) {
	f := newFixture(t, nil)
	if !slices.Contains(f.host.Env.Permissions, "user.email") {
		t.Fatal("manifest must request user.email or the host removes email from lookup results")
	}
	profiles := map[int64]*pluginpb.User{
		7: {Id: 7, Username: " ", Email: "person@example.test"},
		8: {Id: 8, Username: " 花生 ", Email: "other@example.test"},
		9: {Id: 9},
	}
	f.hook = func(_ context.Context, method string, request any) (any, error, bool) {
		if method != "LookupUsers" {
			return nil, nil, false
		}
		result := &pluginpb.LookupUsersResponse{}
		for _, id := range request.(*pluginpb.LookupUsersRequest).Ids {
			if user := profiles[id]; user != nil {
				resultUser := &pluginpb.User{Id: user.Id, Username: user.Username}
				if slices.Contains(f.host.Env.Permissions, "user.email") {
					resultUser.Email = user.Email
				}
				result.Users = append(result.Users, resultUser)
			}
		}
		return result, nil, true
	}
	for id := int64(7); id <= 10; id++ {
		account, version, err := f.plugin.load(t.Context(), id)
		if err != nil {
			t.Fatal(err)
		}
		account.Name = "***"
		account.TotalWelfare = Amount((20 - id) * scale)
		if err := f.plugin.save(t.Context(), account, version); err != nil {
			t.Fatal(err)
		}
	}
	type namedAccount struct {
		UserID    int64  `json:"user_id"`
		Name      string `json:"name"`
		UserFound bool   `json:"user_found"`
	}
	var lookup struct {
		Account namedAccount `json:"account"`
		Name    string       `json:"name"`
	}
	response := f.request("GET", "/admin/user?user_id=7", nil, testAdmin)
	f.expectCode(response, 200)
	if err := json.Unmarshal(response.Body.Bytes(), &lookup); err != nil {
		t.Fatal(err)
	}
	if lookup.Name != "person@example.test" || lookup.Account.Name != lookup.Name || !lookup.Account.UserFound {
		t.Fatalf("admin lookup must use full email for existing unnamed user: %s", response.Body.String())
	}
	var page struct {
		Rows []namedAccount `json:"rows"`
	}
	response = f.request("GET", "/admin/users", nil, testAdmin)
	f.expectCode(response, 200)
	if err := json.Unmarshal(response.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	rows := make(map[int64]namedAccount)
	for _, row := range page.Rows {
		rows[row.UserID] = row
	}
	if len(rows) != 4 || rows[7].Name != "person@example.test" || !rows[7].UserFound || rows[8].Name != "花生" || !rows[9].UserFound || rows[10].UserFound {
		t.Fatalf("empty username must not imply deleted account: %s", response.Body.String())
	}
	now := f.plugin.now().In(beijing)
	oldCache := rankingSnapshot{Schema: 2, Day: now.Format("2006-01-02"), Month: now.Format("2006-01"), UpdatedAt: now.Unix(), Boards: map[string][]rankScore{"welfare:all": {{UserID: 7, Name: "User-oldalias", Amount: Amount(13 * scale)}}}}
	if _, err := f.plugin.store.Put(t.Context(), "cache", "leaderboards", oldCache); err != nil {
		t.Fatal(err)
	}
	response = f.request("GET", "/leaderboard?board=welfare&scope=all", nil, testUser)
	f.expectCode(response, 200)
	if !strings.Contains(response.Body.String(), "p****n@example.test") || strings.Contains(response.Body.String(), "person@example.test") || strings.Contains(response.Body.String(), "other@example.test") || strings.Contains(response.Body.String(), "User-oldalias") {
		t.Fatalf("public board must prefer username and mask fallback email: %s", response.Body.String())
	}
	if f.account().Name != "***" {
		t.Fatal("full email must not be saved to the business account")
	}
	f.host.Env.Permissions = slices.DeleteFunc(f.host.Env.Permissions, func(permission string) bool { return permission == "user.email" })
	response = f.request("GET", "/admin/user?user_id=7", nil, testAdmin)
	f.expectCode(response, 200)
	if err := json.Unmarshal(response.Body.Bytes(), &lookup); err != nil {
		t.Fatal(err)
	}
	if lookup.Name != "" || !lookup.Account.UserFound {
		t.Fatalf("missing email permission must not mark a returned user deleted: %s", response.Body.String())
	}
	f.expectCode(f.request("GET", "/admin/users", nil, testUser), 403)
}
