package app

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	pluginpb "github.com/TokenFlux/TokenRouter/plugin-sdk/go/pluginpb/v1"
)

func TestMaskNameKeepsUsefulCharactersByLength(t *testing.T) {
	for _, test := range []struct {
		input string
		want  string
	}{
		{"", "***"},
		{"  ", "***"},
		{"月", "月*"},
		{"李四", "李*"},
		{"花生米", "花*米"},
		{"CyanAI", "C****I"},
		{"  abcdefgh  ", "ab****gh"},
		{"abcdefghijklmnop", "ab******op"},
		{"春夏秋冬风花雪月", "春夏****雪月"},
		{"person@example.test", "p****n@example.test"},
		{"a@example.test", "a*@example.test"},
	} {
		if got := maskName(test.input); got != test.want {
			t.Errorf("maskName(%q) = %q, want %q", test.input, got, test.want)
		}
	}
}

func TestLeaderboardResolvesLegacyNamesAndRebuildsOldCache(t *testing.T) {
	f := newFixture(t, nil)
	now := time.Unix(f.clock.Load(), 0).In(beijing)
	for userID := int64(7); userID <= 10; userID++ {
		account, version, err := f.plugin.load(t.Context(), userID)
		if err != nil {
			t.Fatal(err)
		}
		account.Name = "***"
		account.TotalWelfare = Amount((20 - userID) * scale)
		account.Day = now.Format("2006-01-02")
		account.Month = now.Format("2006-01")
		account.MonthWelfare = account.TotalWelfare
		account.DayWin = account.TotalWelfare
		account.MonthWin = account.TotalWelfare
		if err := f.plugin.save(t.Context(), account, version); err != nil {
			t.Fatal(err)
		}
	}
	oldCache := rankingSnapshot{Schema: 1, Day: now.Format("2006-01-02"), Month: now.Format("2006-01"), UpdatedAt: now.Unix(), Boards: map[string][]rankScore{"welfare:all": {{UserID: 7, Name: "***", Amount: Amount(13 * scale)}}}}
	if _, err := f.plugin.store.Put(t.Context(), "cache", "leaderboards", oldCache); err != nil {
		t.Fatal(err)
	}
	lookupCalls := 0
	username := "CyanAI"
	f.hook = func(_ context.Context, method string, request any) (any, error, bool) {
		if method == "LookupUsers" {
			lookupCalls++
			ids := request.(*pluginpb.LookupUsersRequest).Ids
			if len(ids) != 4 {
				t.Fatalf("lookup must deduplicate users across four boards: %v", ids)
			}
			return &pluginpb.LookupUsersResponse{Users: []*pluginpb.User{{Id: 7, Username: username}, {Id: 8, Username: "花生米"}, {Id: 9, Username: " "}}}, nil, true
		}
		return nil, nil, false
	}
	response := f.request("GET", "/leaderboard?board=welfare&scope=all", nil, testUser)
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
	if len(board.Rows) != 4 || board.Rows[0].Name != "C****I" || board.Rows[1].Name != "花*米" || board.Rows[0].Amount != Amount(13*scale) {
		t.Fatalf("legacy masked names were not repaired: %s", response.Body.String())
	}
	for _, row := range board.Rows[2:] {
		if !strings.HasPrefix(row.Name, "User-") || len(row.Name) != 13 {
			t.Fatalf("missing usernames must have a stable anonymous label: %q", row.Name)
		}
	}
	if board.Rows[2].Name == board.Rows[3].Name {
		t.Fatal("anonymous accounts must not share a single placeholder")
	}
	for _, forbidden := range []string{"CyanAI", "花生米", "user_id"} {
		if strings.Contains(response.Body.String(), forbidden) {
			t.Fatalf("public leaderboard exposed %q", forbidden)
		}
	}
	original := response.Body.String()
	f.restart()
	username = "renamed-user"
	response = f.request("GET", "/leaderboard?board=welfare&scope=all", nil, testUser)
	f.expectCode(response, 200)
	if lookupCalls != 1 || response.Body.String() != original {
		t.Fatal("fresh cache must survive restart without querying names again")
	}
	f.clock.Add(f.plugin.settings.Load().RefreshMinutes*60 + 1)
	response = f.request("GET", "/leaderboard?board=welfare&scope=all", nil, testUser)
	f.expectCode(response, 200)
	var rebuilt struct {
		Rows []struct {
			Name string `json:"name"`
		} `json:"rows"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &rebuilt); err != nil {
		t.Fatal(err)
	}
	if lookupCalls != 2 || rebuilt.Rows[0].Name != maskName(username) || rebuilt.Rows[2].Name != board.Rows[2].Name || rebuilt.Rows[3].Name != board.Rows[3].Name {
		t.Fatal("anonymous labels changed after refresh")
	}
	if f.account().Name != "***" {
		t.Fatal("ranking lookup must not rewrite business accounts")
	}
}

func TestLeaderboardOnlyLooksUpRankedUsers(t *testing.T) {
	f := newFixture(t, nil)
	now := time.Unix(f.clock.Load(), 0).In(beijing)
	accounts := make([]*Account, 0, 50)
	for userID := int64(1); userID <= 50; userID++ {
		accounts = append(accounts, &Account{UserID: userID, TotalWelfare: Amount(userID * scale), MonthWelfare: Amount(userID * scale), MonthWin: Amount(userID * scale), DayWin: Amount(userID * scale), Day: now.Format("2006-01-02"), Month: now.Format("2006-01")})
	}
	lookupCalls := 0
	f.hook = func(_ context.Context, method string, request any) (any, error, bool) {
		if method == "LookupUsers" {
			lookupCalls++
			ids := request.(*pluginpb.LookupUsersRequest).Ids
			if len(ids) != 10 {
				t.Fatalf("lookup must exclude users outside the top ten: %v", ids)
			}
			seen := make(map[int64]bool)
			for _, id := range ids {
				if id < 41 || id > 50 || seen[id] {
					t.Fatalf("unexpected or duplicate ranked user %d", id)
				}
				seen[id] = true
			}
		}
		return nil, nil, false
	}
	if _, err := f.plugin.buildRanks(t.Context(), accounts, now); err != nil {
		t.Fatal(err)
	}
	if lookupCalls != 1 {
		t.Fatalf("four boards should share one name lookup, got %d", lookupCalls)
	}
}
