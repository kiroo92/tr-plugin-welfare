package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/plugintest"
	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
)

func TestInitRejectsUnavailableDataDir(t *testing.T) {
	cases := []struct {
		name      string
		directory func(*testing.T, *sdk.Env) string
	}{
		{"empty", func(*testing.T, *sdk.Env) string { return "" }},
		{"blank", func(*testing.T, *sdk.Env) string { return "   " }},
		{"relative", func(*testing.T, *sdk.Env) string { return "." }},
		{"missing", func(_ *testing.T, env *sdk.Env) string { return filepath.Join(env.DataDir, "missing") }},
		{"file", func(t *testing.T, env *sdk.Env) string {
			path := filepath.Join(env.DataDir, "not-a-directory")
			if err := os.WriteFile(path, []byte("existing file"), 0600); err != nil {
				t.Fatal(err)
			}
			return path
		}},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			host := plugintest.New(t)
			host.Env.DataDir = testCase.directory(t, host.Env)
			plugin := New()
			t.Cleanup(func() {
				if err := plugin.Shutdown(context.Background()); err != nil {
					t.Error(err)
				}
			})
			err := plugin.Init(context.Background(), host.Env)
			if err == nil || !strings.Contains(err.Error(), "DataDir") {
				t.Fatalf("expected explicit DataDir failure, got %v", err)
			}
			if plugin.env != nil {
				t.Fatal("failed directory validation initialized business state")
			}
			identity, err := host.Env.Host.KV.Get(context.Background(), "metadata", "identity")
			if err != nil || identity.Found {
				t.Fatalf("failed initialization changed persistent identity: %v %v", identity, err)
			}
			cacheFiles, err := os.ReadDir(host.Env.StateDir)
			if err != nil || len(cacheFiles) != 0 {
				t.Fatalf("fell back to StateDir: %v %v", cacheFiles, err)
			}
		})
	}
	if err := New().Init(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "DataDir") {
		t.Fatalf("nil environment accepted: %v", err)
	}
}

func TestInitHonorsCanceledContext(t *testing.T) {
	host := plugintest.New(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	plugin := New()
	t.Cleanup(func() {
		if err := plugin.Shutdown(context.Background()); err != nil {
			t.Error(err)
		}
	})
	if err := plugin.Init(ctx, host.Env); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled initialization: %v", err)
	}
	files, err := os.ReadDir(host.Env.DataDir)
	if err != nil || len(files) != 0 {
		t.Fatalf("canceled initialization wrote files: %v %v", files, err)
	}
}

func TestDataDirAndBusinessStateSurviveRestartAndStayIsolated(t *testing.T) {
	first := newFixture(t, nil)
	second := newFixture(t, nil)
	directories := map[string]bool{}
	for _, path := range []string{first.host.Env.DataDir, first.host.Env.StateDir, second.host.Env.DataDir, second.host.Env.StateDir} {
		if !filepath.IsAbs(path) || directories[path] {
			t.Fatalf("harness directories are not independently allocated: %q", path)
		}
		directories[path] = true
	}
	input := first.input("persistent-directory-checkin")
	response := first.request("POST", "/checkin", input, testUser)
	first.expectCode(response, 200)
	receipt := response.Body.String()
	businessFile := filepath.Join(first.host.Env.DataDir, "fixture-receipt.json")
	if err := os.WriteFile(businessFile, []byte(receipt), 0600); err != nil {
		t.Fatal(err)
	}
	cacheFile := filepath.Join(first.host.Env.StateDir, "disposable-cache")
	if err := os.WriteFile(cacheFile, []byte("cache"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(cacheFile); err != nil {
		t.Fatal(err)
	}
	first.restart()
	stored, err := os.ReadFile(businessFile)
	if err != nil || string(stored) != receipt {
		t.Fatalf("persistent file did not reopen: %q %v", stored, err)
	}
	replay := first.request("POST", "/checkin", input, testUser)
	first.expectCode(replay, 200)
	if replay.Body.String() != receipt {
		t.Fatal("restart changed the stored SQLite receipt")
	}
	if account := first.account(); account.Balance != Amount(3*scale) || account.Chances != 1 || account.Streak != 1 {
		t.Fatalf("restart changed business data: %+v", account)
	}
	if account := second.account(); account.Balance != 0 || account.Chances != 0 || account.Streak != 0 {
		t.Fatalf("independent host leaked business data: %+v", account)
	}
	if _, err := os.Stat(filepath.Join(second.host.Env.DataDir, "fixture-receipt.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file leaked to independent host: %v", err)
	}
	files, err := os.ReadDir(first.host.Env.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if file.Name() != "fixture-receipt.json" && file.Name() != "plugin.sqlite" && file.Name() != "plugin.sqlite-wal" && file.Name() != "plugin.sqlite-shm" {
			t.Fatalf("unexpected persistent file: %s", file.Name())
		}
	}
	cacheFiles, err := os.ReadDir(first.host.Env.StateDir)
	if err != nil || len(cacheFiles) != 0 {
		t.Fatalf("business state depends on cache files: %v %v", cacheFiles, err)
	}
	if strings.Contains(replay.Body.String(), first.host.Env.DataDir) || strings.Contains(replay.Body.String(), first.host.Env.StateDir) {
		t.Fatal("HTTP response exposes server directories")
	}
}
