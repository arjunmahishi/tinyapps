package db

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCheckSingleStatement(t *testing.T) {
	tests := []struct {
		query   string
		wantErr error
	}{
		{"SELECT 1", nil},
		{"SELECT 1;", nil},
		{"SELECT 1; -- comment\n", nil},
		{"SELECT 1; /* comment */", nil},
		{"SELECT ';'", nil},
		{"SELECT 1 /* ; */", nil},
		{"CREATE TRIGGER tr AFTER INSERT ON t BEGIN SELECT 1; SELECT 2; END", nil},
		{"CREATE TRIGGER tr AFTER INSERT ON t BEGIN SELECT CASE WHEN 1 THEN 2 END; END", nil},
		{"EXPLAIN CREATE TRIGGER tr AFTER INSERT ON t BEGIN SELECT 1; END;", nil},
		{"EXPLAIN QUERY PLAN CREATE TRIGGER tr AFTER INSERT ON t BEGIN SELECT 1; END;", nil},
		{"SELECT 1; SELECT 2", ErrMultipleStatements},
		{"SELECT 1;;", ErrMultipleStatements},
		{"SELECT 1; -- comment\nSELECT 2", ErrMultipleStatements},
		{"SELECT 1; /* comment */ SELECT 2", ErrMultipleStatements},
		{"CREATE TRIGGER tr AFTER INSERT ON t BEGIN SELECT 1; END; SELECT 2", ErrMultipleStatements},
		{"EXPLAIN CREATE TRIGGER tr AFTER INSERT ON t BEGIN SELECT 1; END; SELECT 2", ErrMultipleStatements},
		{"SELECT 1\x00; SELECT 2", ErrNullCharacter},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			err := CheckSingleStatement(tt.query)
			if tt.wantErr == nil && err != nil {
				t.Fatalf("CheckSingleStatement(%q) = %v, want nil", tt.query, err)
			}
			if tt.wantErr != nil && !errors.Is(err, tt.wantErr) {
				t.Fatalf("CheckSingleStatement(%q) = %v, want %v", tt.query, err, tt.wantErr)
			}
		})
	}
}

func TestQuery(t *testing.T) {
	ctx := context.Background()
	home := "home # %"
	if filepath.Separator == '/' {
		home = "home? # %"
	}
	path := filepath.Join(t.TempDir(), home, "app.sqlite")
	database := openTestDB(t, path)

	if _, err := Query(ctx, database, "CREATE TABLE should_not_exist(x); INSERT INTO should_not_exist VALUES(1)"); !errors.Is(err, ErrMultipleStatements) {
		t.Fatalf("Query returned %v, want ErrMultipleStatements", err)
	}

	var count int
	err := database.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'should_not_exist'").Scan(&count)
	if err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Errorf("multiple statement created %d tables, want 0", count)
	}

	if _, err := database.ExecContext(ctx, "CREATE TABLE values_check(i INTEGER, r REAL, s TEXT, b BLOB, n)"); err != nil {
		t.Fatal(err)
	}
	want := []any{int64(9007199254740993), 1.25, "text", []byte{0, 255}, nil}
	for _, tt := range []struct {
		name   string
		params string
		args   []any
	}{
		{"positional", "?, ?, ?, ?, ?", want},
		{"named", ":i, @r, $s, :b, :n", []any{
			sql.Named("n", want[4]), sql.Named("b", want[3]), sql.Named("s", want[2]),
			sql.Named("r", want[1]), sql.Named("i", want[0]),
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			rows, err := Query(ctx, database, "INSERT INTO values_check VALUES ("+tt.params+") RETURNING i, r, s, b, n", tt.args...)
			if err != nil {
				t.Fatal(err)
			}
			defer rows.Close()
			if !rows.Next() {
				t.Fatalf("no result row: %v", rows.Err())
			}
			got := make([]any, len(want))
			if err := rows.Scan(&got[0], &got[1], &got[2], &got[3], &got[4]); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("row = %#v, want %#v", got, want)
			}
			if rows.Next() {
				t.Error("unexpected second result row")
			}
			if err := rows.Err(); err != nil {
				t.Fatal(err)
			}
		})
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("database missing at requested path: %v", err)
	}
}

func TestOpenDeniesAttachDetachOnEveryConnection(t *testing.T) {
	ctx := context.Background()
	database := openTestDB(t, filepath.Join(t.TempDir(), "app.sqlite"))
	conn1, err := database.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn1.Close()
	conn2, err := database.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn2.Close()

	for i, conn := range []*sql.Conn{conn1, conn2} {
		if _, err := conn.ExecContext(ctx, "ATTACH DATABASE ':memory:' AS other"); err == nil || !strings.Contains(err.Error(), "not authorized") {
			t.Errorf("connection %d ATTACH error = %v, want not authorized", i, err)
		}
		if _, err := conn.ExecContext(ctx, "DETACH DATABASE main"); err == nil || !strings.Contains(err.Error(), "not authorized") {
			t.Errorf("connection %d DETACH error = %v, want not authorized", i, err)
		}
	}

	if _, err := conn1.ExecContext(ctx, "CREATE TABLE policy_check(x)"); err != nil {
		t.Fatalf("normal statement failed: %v", err)
	}
}

func openTestDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	database, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}
