package app

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	pluginpb "github.com/TokenFlux/TokenRouter/plugin-sdk/go/pluginpb/v1"
	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
	"modernc.org/sqlite"
)

func TestSQLiteConditionalWritesAndPrefixPagination(t *testing.T) {
	f := newFixture(t, nil)
	store := f.plugin.store
	version, err := store.Put(t.Context(), "test", "ab%_1", map[string]int{"value": 1}, sdk.IfAbsent())
	if err != nil || version != 1 {
		t.Fatalf("insert: %d %v", version, err)
	}
	if _, err := store.Put(t.Context(), "test", "ab%_1", 2, sdk.IfAbsent()); !errors.Is(err, sdk.ErrVersionConflict) {
		t.Fatalf("absence conflict: %v", err)
	}
	if _, err := store.Put(t.Context(), "test", "ab%_1", 2, sdk.IfVersion(99)); !errors.Is(err, sdk.ErrVersionConflict) {
		t.Fatalf("version conflict: %v", err)
	}
	version, err = store.Put(t.Context(), "test", "ab%_1", 2, sdk.IfVersion(version))
	if err != nil || version != 2 {
		t.Fatalf("update: %d %v", version, err)
	}
	for _, key := range []string{"ab%_2", "ab%_3", "abZZ4"} {
		if _, err := store.Put(t.Context(), "test", key, 1); err != nil {
			t.Fatal(err)
		}
	}
	first, err := store.List(t.Context(), &pluginpb.KVListRequest{Collection: "test", Prefix: "ab%_", Limit: 2})
	if err != nil || len(first.Items) != 2 || first.NextCursor != "ab%_2" {
		t.Fatalf("first page: %v %v", first, err)
	}
	last, err := store.List(t.Context(), &pluginpb.KVListRequest{Collection: "test", Prefix: "ab%_", Cursor: first.NextCursor, Limit: 2})
	if err != nil || len(last.Items) != 1 || last.Items[0].Key != "ab%_3" || last.NextCursor != "" {
		t.Fatalf("last page: %v %v", last, err)
	}
}

func TestSQLiteFullKeepsCommittedBusinessData(t *testing.T) {
	f := newFixture(t, nil)
	f.expectCode(f.request("POST", "/checkin", f.input("sqlite-full-seed"), testUser), 200)
	var pages int64
	if err := f.plugin.store.db.QueryRowContext(t.Context(), "PRAGMA page_count").Scan(&pages); err != nil {
		t.Fatal(err)
	}
	f.sql(fmt.Sprintf("PRAGMA max_page_count=%d", pages))
	_, err := f.plugin.store.Put(t.Context(), "cache", "oversized", strings.Repeat("x", 1024*1024))
	var sqliteErr *sqlite.Error
	if !errors.As(err, &sqliteErr) || sqliteErr.Code() != 13 {
		t.Fatalf("expected actual SQLITE_FULL, got %v", err)
	}
	response := httptest.NewRecorder()
	writeError(response, err)
	if response.Code != 507 || !strings.Contains(response.Body.String(), "STORAGE_FULL") || strings.Contains(response.Body.String(), f.host.Env.DataDir) {
		t.Fatalf("unsafe storage error response: %s", response.Body.String())
	}
	if f.account().Balance != Amount(3*scale) {
		t.Fatal("full database lost committed funds")
	}
	f.sql("PRAGMA max_page_count=4294967294")
	f.restart()
	if f.account().Balance != Amount(3*scale) {
		t.Fatal("full database changed persisted funds")
	}
}

func TestSQLiteRejectsCorruptAndNewerDatabases(t *testing.T) {
	for _, testCase := range []string{"corrupt", "newer", "directory"} {
		t.Run(testCase, func(t *testing.T) {
			f := newFixture(t, nil)
			if testCase == "newer" {
				f.sql("PRAGMA user_version=99")
			}
			f.shutdown()
			path := filepath.Join(f.host.Env.DataDir, "plugin.sqlite")
			if testCase != "newer" {
				if err := os.Remove(path); err != nil {
					t.Fatal(err)
				}
				if testCase == "directory" {
					if err := os.Mkdir(path, 0700); err != nil {
						t.Fatal(err)
					}
				} else if err := os.WriteFile(path, []byte("invalid sqlite database"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			f.failedInit("open welfare database")
		})
	}
}

func TestSQLiteEscapesPersistentPath(t *testing.T) {
	f := newFixture(t, nil)
	f.expectCode(f.request("POST", "/checkin", f.input("special-path-checkin"), testUser), 200)
	f.shutdown()
	directory := filepath.Join(f.host.Env.DataDir, "福利 #100% space")
	if err := os.Mkdir(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(f.host.Env.DataDir, "plugin.sqlite"), filepath.Join(directory, "plugin.sqlite")); err != nil {
		t.Fatal(err)
	}
	f.host.Env.DataDir = directory
	f.restart()
	if f.account().Balance != Amount(3*scale) {
		t.Fatal("escaped database path lost data")
	}
}
