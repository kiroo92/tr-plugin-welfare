package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/manifest"
	pluginpb "github.com/TokenFlux/TokenRouter/plugin-sdk/go/pluginpb/v1"
	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/plugintest"
	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
	"google.golang.org/grpc/codes"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/reflect/protoreflect"
)

type fixture struct {
	t           *testing.T
	host        *plugintest.Harness
	plugin      *Plugin
	consumption atomic.Int64
	clock       atomic.Int64
	hook        func(context.Context, string, any) (any, error, bool)
	config      map[string]any
}

var testUser = sdk.Caller{UserID: 7, Username: "demo-user", Role: "user"}
var testAdmin = sdk.Caller{UserID: 1, Username: "operator", Role: "admin"}

// newFixture starts a SQLite-backed plugin with normalized settings and a test
// host. Usage responses include separate wallet spending, and cleanup closes
// the plugin database before the host removes its persistent directory.
func newFixture(t *testing.T, overrides map[string]any) *fixture {
	t.Helper()
	data, err := os.ReadFile("../../plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	declaration, err := manifest.Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	values, err := declaration.Config.Normalize(overrides)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, host: plugintest.New(t), config: values}
	t.Cleanup(f.shutdown)
	f.host.Env.Permissions = slices.Clone(declaration.Permissions)
	f.clock.Store(time.Date(2026, 11, 12, 12, 0, 0, 0, beijing).Unix())
	f.consumption.Store(10 * scale)
	f.host.Server.Hook = func(ctx context.Context, method string, request any) (any, error, bool) {
		if f.hook != nil {
			if response, err, handled := f.hook(ctx, method, request); handled {
				return response, err, true
			}
		}
		switch method {
		case "GetWallet":
			if !slices.Contains(f.host.Env.Permissions, "wallet.read") {
				return nil, plugintest.Error(codes.PermissionDenied, "PERMISSION_NOT_GRANTED"), true
			}
		case "GetUsageStats":
			input := request.(*pluginpb.GetUsageStatsRequest)
			cost := Amount(f.consumption.Load()).String()
			return &pluginpb.GetUsageStatsResponse{Stats: []*pluginpb.UserUsageStats{usageWithWalletCost(input.UserIds[0], cost, cost)}}, nil, true
		case "GetUser":
			if !slices.Contains(f.host.Env.Permissions, "user.read") {
				return nil, plugintest.Error(codes.PermissionDenied, "PERMISSION_NOT_GRANTED"), true
			}
			input := request.(*pluginpb.GetUserRequest)
			return &pluginpb.User{Id: input.UserId, Username: fmt.Sprintf("demo-%d", input.UserId), Role: "user"}, nil, true
		case "LookupUsers":
			if !slices.Contains(f.host.Env.Permissions, "user.lookup") {
				return nil, plugintest.Error(codes.PermissionDenied, "PERMISSION_NOT_GRANTED"), true
			}
			input := request.(*pluginpb.LookupUsersRequest)
			result := &pluginpb.LookupUsersResponse{}
			for _, userID := range input.Ids {
				result.Users = append(result.Users, &pluginpb.User{Id: userID, Username: fmt.Sprintf("demo-%d", userID), Role: "user"})
			}
			return result, nil, true
		}
		return nil, nil, false
	}
	if err := f.host.Server.SetBalance(7, "100"); err != nil {
		t.Fatal(err)
	}
	f.restart()
	return f
}

// usageWithWalletCost emulates a patched host response decoded by SDK v0.3.0.
// Its additional wallet field stays in protobuf unknown storage, matching the
// transport behavior of the plugin's published SDK dependency. Newer SDK
// bindings receive the same value through their declared field descriptor.
func usageWithWalletCost(userID int64, total, wallet string) *pluginpb.UserUsageStats {
	stats := &pluginpb.UserUsageStats{UserId: userID, Cost: total}
	if field := stats.ProtoReflect().Descriptor().Fields().ByNumber(walletCostField); field != nil {
		stats.ProtoReflect().Set(field, protoreflect.ValueOfString(wallet))
		return stats
	}
	raw := protowire.AppendTag(nil, walletCostField, protowire.BytesType)
	raw = protowire.AppendString(raw, wallet)
	stats.ProtoReflect().SetUnknown(raw)
	return stats
}

func (f *fixture) restart() {
	f.t.Helper()
	f.shutdown()
	data, err := json.Marshal(f.config)
	if err != nil {
		f.t.Fatal(err)
	}
	config, err := sdk.NewConfig(data)
	if err != nil {
		f.t.Fatal(err)
	}
	f.host.Env.Config = config
	f.host.Env.PluginID = "tokenflux.welfare"
	f.plugin = New()
	f.plugin.now = func() time.Time { return time.Unix(f.clock.Load(), 0) }
	if err := f.plugin.Init(context.Background(), f.host.Env); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) sql(statement string) {
	f.t.Helper()
	if _, err := f.plugin.store.db.ExecContext(f.t.Context(), statement); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) shutdown() {
	f.t.Helper()
	if f.plugin != nil {
		if err := f.plugin.Shutdown(context.Background()); err != nil {
			f.t.Errorf("plugin shutdown: %v", err)
		}
		f.plugin = nil
	}
}

func (f *fixture) request(method, path string, input any, caller sdk.Caller) *httptest.ResponseRecorder {
	f.t.Helper()
	var data []byte
	if input != nil {
		encoded, err := json.Marshal(input)
		if err != nil {
			f.t.Fatal(err)
		}
		data = encoded
	}
	return f.host.Request(f.plugin.Handler(), httptest.NewRequest(method, path, bytes.NewReader(data)), caller)
}

func (f *fixture) account() *Account {
	f.t.Helper()
	account, _, err := f.plugin.load(context.Background(), 7)
	if err != nil {
		f.t.Fatal(err)
	}
	return account
}

func (f *fixture) status() map[string]json.RawMessage {
	f.t.Helper()
	response := f.request(http.MethodGet, "/status", nil, testUser)
	if response.Code != 200 {
		f.t.Fatalf("status: %d %s", response.Code, response.Body.String())
	}
	var result map[string]json.RawMessage
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		f.t.Fatal(err)
	}
	return result
}

func (f *fixture) input(id string) Operation {
	f.t.Helper()
	f.status()
	account := f.account()
	return Operation{Sequence: account.Sequence + 1, RequestID: id, Day: time.Unix(f.clock.Load(), 0).In(beijing).Format("2006-01-02")}
}

func (f *fixture) expectCode(response *httptest.ResponseRecorder, status int) {
	f.t.Helper()
	if response.Code != status {
		f.t.Fatalf("response: got %d want %d: %s", response.Code, status, response.Body.String())
	}
}

func TestCheckinSurvivesRestartAndPermanentReplay(t *testing.T) {
	f := newFixture(t, nil)
	input := f.input("first-request")
	response := f.request("POST", "/checkin", input, testUser)
	f.expectCode(response, 200)
	original := response.Body.String()
	if f.account().Balance != Amount(3*scale) {
		t.Fatal("first reward was not persisted")
	}
	f.restart()
	response = f.request("POST", "/checkin", input, testUser)
	f.expectCode(response, 200)
	if response.Body.String() != original {
		t.Fatal("replay changed the original receipt")
	}
	if f.account().Balance != Amount(3*scale) || f.account().Streak != 1 || f.account().Chances != 1 {
		t.Fatal("restart changed account state")
	}
	f.clock.Add(86400)
	input = f.input("second-request")
	f.expectCode(f.request("POST", "/checkin", input, testUser), 200)
	if balance := f.account().Balance; balance < Amount(310000000) || balance > Amount(4*scale) {
		t.Fatalf("later reward out of bounds: %s", balance)
	}
}

func TestActualConsumptionAndBeijingDay(t *testing.T) {
	f := newFixture(t, nil)
	f.clock.Store(time.Date(2026, 11, 12, 16, 0, 0, 0, time.UTC).Unix())
	f.consumption.Store(0)
	var start, end int64
	f.hook = func(_ context.Context, method string, request any) (any, error, bool) {
		if method == "GetUsageStats" {
			input := request.(*pluginpb.GetUsageStatsRequest)
			start = input.StartUnix
			end = input.EndUnix
		}
		return nil, nil, false
	}
	input := f.input("below-threshold")
	if input.Day != "2026-11-13" {
		t.Fatalf("wrong Beijing day: %s", input.Day)
	}
	f.expectCode(f.request("POST", "/checkin", input, testUser), 409)
	if f.account().Balance != 0 || f.account().Chances != 0 {
		t.Fatal("recharge was counted as consumption")
	}
	wantStart := time.Date(2026, 11, 13, 0, 0, 0, 0, beijing).Unix()
	if start != wantStart || end != wantStart+1 {
		t.Fatalf("usage interval %d..%d", start, end)
	}
}

func TestConsumptionCapRolloverAndGrants(t *testing.T) {
	f := newFixture(t, nil)
	f.consumption.Store(150 * scale)
	f.status()
	if f.account().Chances != 15 || f.account().EarnedToday != 15 {
		t.Fatal("default cap was not disabled")
	}
	f.config["draw_cap_enabled"] = true
	f.restart()
	f.status()
	if f.account().Chances != 15 {
		t.Fatal("enabling cap clawed back earned chances")
	}
	grant := Operation{Sequence: f.account().Sequence + 1, RequestID: "admin-grant-001", UserID: 7, Chances: 5, Note: "test"}
	f.expectCode(f.request("POST", "/admin/grant", grant, testAdmin), 200)
	f.clock.Add(86400)
	f.consumption.Store(150 * scale)
	f.status()
	if f.account().EarnedToday != 10 || f.account().Chances != 30 {
		t.Fatalf("cross-day cap and grant retention: %+v", f.account())
	}
	f.consumption.Store(0)
	f.status()
	if f.account().Chances != 30 || f.account().EarnedToday != 10 {
		t.Fatal("usage rollback removed previously earned chances")
	}
}

func TestMilestonesBreakAndCampaignReplay(t *testing.T) {
	f := newFixture(t, map[string]any{"random_min": "0.10", "random_max": "0.10"})
	for day := 1; day <= 31; day++ {
		if day > 1 {
			f.clock.Add(86400)
		}
		input := f.input(fmt.Sprintf("checkin-day-%03d", day))
		f.expectCode(f.request("POST", "/checkin", input, testUser), 200)
		event := f.account().LastReward
		if event.Bonus != f.plugin.settings.Load().bonus((day-1)%30+1) {
			t.Fatalf("day %d bonus %s", day, event.Bonus)
		}
		if day == 1 && (!event.First || event.Amount != Amount(3*scale)) {
			t.Fatal("first check-in reward incorrect")
		}
	}
	if f.account().Streak != 31 {
		t.Fatal("30-day cycle reset cumulative streak")
	}
	f.clock.Add(2 * 86400)
	input := f.input("after-break-checkin")
	f.expectCode(f.request("POST", "/checkin", input, testUser), 200)
	if f.account().Streak != 1 || f.account().LastReward.First {
		t.Fatal("break reset first reward eligibility")
	}
	f.config["campaign_id"] = "second-campaign"
	f.restart()
	f.clock.Add(86400)
	input = f.input("new-campaign-first")
	f.expectCode(f.request("POST", "/checkin", input, testUser), 200)
	if !f.account().LastReward.First {
		t.Fatal("new campaign did not grant first reward")
	}
	f.config["campaign_id"] = "default"
	f.restart()
	f.clock.Add(86400)
	input = f.input("old-campaign-revisit")
	f.expectCode(f.request("POST", "/checkin", input, testUser), 200)
	if f.account().LastReward.First {
		t.Fatal("switching back paid first reward twice")
	}
}
