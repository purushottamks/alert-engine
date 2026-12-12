// Package database opens the SQLite store.
package database

import (
	"context"
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite" // pure Go SQLite driver
)

const schema = `
CREATE TABLE IF NOT EXISTS rules (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id TEXT NOT NULL,
	name TEXT NOT NULL,
	symbols TEXT NOT NULL,
	condition TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS rules_user ON rules(user_id);

CREATE TABLE IF NOT EXISTS rule_state (
	rule_id INTEGER NOT NULL,
	symbol TEXT NOT NULL,
	active INTEGER NOT NULL,
	seq INTEGER NOT NULL,
	cursor INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (symbol, rule_id)
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS alerts (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id TEXT NOT NULL,
	rule_id INTEGER NOT NULL,
	symbol TEXT NOT NULL,
	seq INTEGER NOT NULL,
	triggered_at INTEGER NOT NULL,
	detected_at INTEGER NOT NULL,
	vals TEXT NOT NULL,
	UNIQUE (rule_id, symbol, seq)
);
CREATE INDEX IF NOT EXISTS alerts_user ON alerts(user_id, detected_at);

CREATE TABLE IF NOT EXISTS ticks (
	symbol TEXT PRIMARY KEY,
	at INTEGER NOT NULL,
	price REAL NOT NULL
) WITHOUT ROWID;

CREATE TABLE IF NOT EXISTS candles (
	symbol TEXT NOT NULL,
	interval TEXT NOT NULL,
	start INTEGER NOT NULL,
	close REAL NOT NULL,
	PRIMARY KEY (symbol, interval, start)
) WITHOUT ROWID;
`

// readers is how many queries may run beside the writer.
const readers = 4

func dsn(path string) string {
	return "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(5000)"
}

// OpenReader opens a read-only pool on a database that Open has created. In WAL
// mode its queries do not wait for the writer, so listing never stalls ticks.
func OpenReader(path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dsn(path)+"&_pragma=query_only(1)")
	if err != nil {
		return nil, fmt.Errorf("open reader: %w", err)
	}
	db.SetMaxOpenConns(readers)
	return db, nil
}

// Open opens the database for writing and applies the schema.
//
// WAL with synchronous=NORMAL keeps committed transactions across a killed
// process without an fsync per commit; only a power loss could lose them.
func Open(ctx context.Context, path string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dsn(path))
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	// One connection serializes writers and avoids SQLITE_BUSY.
	db.SetMaxOpenConns(1)
	if _, err := db.ExecContext(ctx, schema); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	return db, nil
}
