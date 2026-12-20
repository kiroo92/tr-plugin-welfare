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
)

type fixture struct {
	t      *testing.T
	host   *plugintest.Harness
	plugin *Plugin
	clock  atomic.Int64
	hook   func(context.Context, string, any) (any, error, bool)
	config map[string]any
}

var testUser = sdk.Caller{UserID: 7, Username: "demo-user", Role: "user"}
var testAdmin = sdk.Caller{UserID: 1, Username: "operator", Role: "admin"}

// newFixture starts a SQLite-backed plugin with normalized settings and a test
// host. Order responses include a successful recharge, and cleanup closes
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
	settings := map[string]any{"random_min": "3", "random_max": "3"}
	for key, value := range overrides {
		settings[key] = value
	}
	values, err := declaration.Config.Normalize(settings)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, host: plugintest.New(t), config: values}
	t.Cleanup(f.shutdown)
	f.host.Env.Permissions = slices.Clone(declaration.Permissions)
	f.clock.Store(time.Date(2026, 11, 12, 12, 0, 0, 0, beijing).Unix())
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
		case "ListUserOrders":
			if !slices.Contains(f.host.Env.Permissions, "payment.read") {
				return nil, plugintest.Error(codes.PermissionDenied, "PERMISSION_NOT_GRANTED"), true
			}
			input := request.(*pluginpb.ListUserOrdersRequest)
			if input.UserId <= 0 || input.Status != "COMPLETED" {
				return nil, plugintest.Error(codes.InvalidArgument, "INVALID_ORDER_QUERY"), true
			}
			return &pluginpb.ListUserOrdersResponse{Orders: []*pluginpb.Order{{
				Type: "balance", Status: "COMPLETED", PaidUnix: f.clock.Load(), Amount: "1",
			}}, Total: 1}, nil, true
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
	if f.account().Balance != Amount(3*scale) || f.account().LastReward.MonthlyDay != 1 {
		t.Fatal("restart changed account state")
	}
	f.clock.Add(86400)
	input = f.input("second-request")
	f.expectCode(f.request("POST", "/checkin", input, testUser), 200)
	if balance := f.account().Balance; balance != Amount(6*scale) {
		t.Fatalf("later reward out of bounds: %s", balance)
	}
}

// addLegacyGrant seeds old history without reopening the removed grant endpoint.
func (f *fixture) addLegacyGrant(sequence int64, prefix string) {
	f.t.Helper()
	ctx := f.t.Context()
	account, version, err := f.plugin.flush(ctx, testUser.UserID)
	if err != nil {
		f.t.Fatal(err)
	}
	if account.Sequence+1 != sequence {
		f.t.Fatalf("expected next sequence %d, got %d", sequence, account.Sequence+1)
	}
	account.Chances++
	now := f.plugin.now().In(beijing)
	event := &Event{
		Sequence: sequence, RequestID: fmt.Sprintf("%s-%03d", prefix, sequence), Type: "grant", Status: "completed",
		UserID: testUser.UserID, ActorID: testAdmin.UserID, Day: now.Format(dayLayout), At: now.Format(time.RFC3339),
		Chances: 1, ConfigHash: f.plugin.settings.Load().Hash,
	}
	if err := f.plugin.commit(ctx, account, version, event); err != nil {
		f.t.Fatal(err)
	}
	if _, _, err := f.plugin.flush(ctx, account.UserID); err != nil {
		f.t.Fatal(err)
	}
}
