package db

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"

	"modernc.org/sqlite"
)

const busyTimeout = 5000

type connector struct {
	driver *sqlite.Driver
	dsn    string
}

func (c connector) Connect(ctx context.Context) (driver.Conn, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return c.driver.Open(c.dsn)
}

func (c connector) Driver() driver.Driver {
	return c.driver
}

// Open opens an app database with the connection policy applied to every
// physical connection.
func Open(path string) (*sql.DB, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve database path: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o777); err != nil {
		return nil, fmt.Errorf("create database directory: %w", err)
	}

	driver := &sqlite.Driver{}
	driver.RegisterConnectionHook(func(conn sqlite.ExecQuerierContext, _ string) error {
		ctx := context.Background()
		if _, err := conn.ExecContext(ctx, fmt.Sprintf("PRAGMA busy_timeout=%d", busyTimeout), nil); err != nil {
			return fmt.Errorf("set busy timeout: %w", err)
		}
		if _, err := conn.ExecContext(ctx, "PRAGMA journal_mode=WAL", nil); err != nil {
			return fmt.Errorf("enable WAL: %w", err)
		}

		registerer, ok := conn.(sqlite.AuthorizerRegisterer)
		if !ok {
			return errors.New("sqlite connection does not support an authorizer")
		}
		if err := registerer.RegisterAuthorizer(denyAttachDetach); err != nil {
			return fmt.Errorf("install authorizer: %w", err)
		}
		return nil
	})

	// Escape the filesystem path so URI delimiters in it cannot become DSN options.
	uri := url.URL{Scheme: "file", Path: filepath.ToSlash(path), OmitHost: true}
	return sql.OpenDB(connector{driver: driver, dsn: uri.String()}), nil
}

func denyAttachDetach(action sqlite.AuthorizerActionCode, _, _, _, _ string) sqlite.AuthorizerReturnCode {
	switch action {
	case sqlite.AuthAttach, sqlite.AuthDetach:
		return sqlite.AuthorizerDeny
	default:
		return sqlite.AuthorizerOK
	}
}
