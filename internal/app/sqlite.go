package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	pluginpb "github.com/TokenFlux/TokenRouter/plugin-sdk/go/pluginpb/v1"
	"github.com/TokenFlux/TokenRouter/plugin-sdk/go/sdk"
	_ "modernc.org/sqlite"
)

type sqliteStore struct {
	db *sql.DB
}

func openStore(ctx context.Context, directory string) (*sqliteStore, error) {
	path := filepath.Join(directory, "plugin.sqlite")
	if info, err := os.Lstat(path); err == nil {
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("DataDir/plugin.sqlite must be a regular file")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	uriPath := filepath.ToSlash(path)
	if !strings.HasPrefix(uriPath, "/") {
		uriPath = "/" + uriPath
	}
	uri := url.URL{Scheme: "file", Path: uriPath}
	query := uri.Query()
	for _, pragma := range []string{"busy_timeout(5000)", "foreign_keys(1)", "synchronous(FULL)"} {
		query.Add("_pragma", pragma)
	}
	query.Set("_txlock", "immediate")
	uri.RawQuery = query.Encode()
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	store := &sqliteStore{db: db}
	if err := store.initialize(ctx); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	if err := os.Chmod(path, 0600); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	return store, nil
}

func (store *sqliteStore) initialize(ctx context.Context) error {
	var version int
	if err := store.db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > 1 {
		return fmt.Errorf("unsupported welfare database version %d", version)
	}
	if _, err := store.db.ExecContext(ctx, "PRAGMA journal_mode=WAL"); err != nil {
		return err
	}
	_, err := store.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS records (
			collection TEXT NOT NULL,
			key TEXT NOT NULL,
			value_json BLOB NOT NULL CHECK(json_valid(value_json)),
			version INTEGER NOT NULL CHECK(version > 0),
			PRIMARY KEY(collection, key)
		) WITHOUT ROWID;
		CREATE TABLE IF NOT EXISTS migration (
			id INTEGER PRIMARY KEY CHECK(id = 1),
			token TEXT NOT NULL
		);
		PRAGMA user_version=1;`)
	return err
}

func (store *sqliteStore) Get(ctx context.Context, collection, key string) (*pluginpb.KVGetResponse, error) {
	result := &pluginpb.KVGetResponse{}
	err := store.db.QueryRowContext(ctx, "SELECT value_json, version FROM records WHERE collection=? AND key=?", collection, key).Scan(&result.ValueJson, &result.Version)
	if errors.Is(err, sql.ErrNoRows) {
		return result, nil
	}
	result.Found = err == nil
	return result, err
}

func (store *sqliteStore) Put(ctx context.Context, collection, key string, value any, options ...sdk.PutOption) (int64, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return 0, err
	}
	request := &pluginpb.KVPutRequest{}
	for _, option := range options {
		option(request)
	}
	if request.TtlSeconds != 0 || request.IfVersion < -1 {
		return 0, fmt.Errorf("unsupported welfare storage option")
	}
	var row *sql.Row
	switch {
	case request.IfVersion == -1:
		row = store.db.QueryRowContext(ctx, "INSERT INTO records VALUES(?,?,?,1) ON CONFLICT DO NOTHING RETURNING version", collection, key, data)
	case request.IfVersion > 0:
		row = store.db.QueryRowContext(ctx, "UPDATE records SET value_json=?, version=version+1 WHERE collection=? AND key=? AND version=? RETURNING version", data, collection, key, request.IfVersion)
	default:
		row = store.db.QueryRowContext(ctx, "INSERT INTO records VALUES(?,?,?,1) ON CONFLICT(collection,key) DO UPDATE SET value_json=excluded.value_json, version=records.version+1 RETURNING version", collection, key, data)
	}
	var version int64
	err = row.Scan(&version)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, sdk.ErrVersionConflict
	}
	return version, err
}

func (store *sqliteStore) List(ctx context.Context, request *pluginpb.KVListRequest) (*pluginpb.KVListResponse, error) {
	limit := int(request.Limit)
	if limit <= 0 || limit > 500 {
		limit = 500
	}
	rows, err := store.db.QueryContext(ctx, "SELECT key, value_json, version FROM records WHERE collection=? AND key>? AND substr(key,1,length(?))=? ORDER BY key LIMIT ?", request.Collection, request.Cursor, request.Prefix, request.Prefix, limit+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := &pluginpb.KVListResponse{}
	for rows.Next() {
		item := &pluginpb.KVItem{}
		if err := rows.Scan(&item.Key, &item.ValueJson, &item.Version); err != nil {
			return nil, err
		}
		if len(result.Items) == limit {
			result.NextCursor = result.Items[limit-1].Key
			break
		}
		result.Items = append(result.Items, item)
	}
	return result, rows.Err()
}
