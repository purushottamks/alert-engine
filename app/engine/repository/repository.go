// Package repository persists the engine state. Everything one batch changes is
// written in a single transaction, so a killed process never holds an alert
// without the matching rule state, or the reverse.
package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"alertengine/app/alert"
)

// Tick is the latest observed price of a symbol.
type Tick struct {
	Symbol string
	At     time.Time
	Price  float64
}

// Candle is the close of one interval, open or finished.
type Candle struct {
	Symbol   string
	Interval string
	Start    int64 // unix seconds
	Close    float64
}

// RuleState is the edge-detection state of one rule on one symbol.
type RuleState struct {
	RuleID int64
	Symbol string
	Active bool
	Seq    int64
	Cursor int64 // last evaluated daily candle, unix seconds
}

// Changes is everything to commit atomically.
type Changes struct {
	Ticks   []Tick
	Candles []Candle
	States  []RuleState
	Alerts  []alert.Alert
}

// Empty reports whether there is nothing to write.
func (c *Changes) Empty() bool {
	return len(c.Ticks)+len(c.Candles)+len(c.States)+len(c.Alerts) == 0
}

// Repository is the SQLite implementation.
type Repository struct{ db *sql.DB }

// New returns a repository on db.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

// Commit writes the changes in one transaction.
func (r *Repository) Commit(ctx context.Context, c *Changes) (err error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	err = execEach(ctx, tx, `INSERT INTO ticks(symbol, at, price) VALUES (?, ?, ?)
		ON CONFLICT(symbol) DO UPDATE SET at = excluded.at, price = excluded.price`,
		c.Ticks, func(t Tick) ([]any, error) { return []any{t.Symbol, t.At.UnixNano(), t.Price}, nil })
	if err != nil {
		return err
	}
	err = execEach(ctx, tx, `INSERT INTO candles(symbol, interval, start, close) VALUES (?, ?, ?, ?)
		ON CONFLICT(symbol, interval, start) DO UPDATE SET close = excluded.close`,
		c.Candles, func(k Candle) ([]any, error) { return []any{k.Symbol, k.Interval, k.Start, k.Close}, nil })
	if err != nil {
		return err
	}
	err = execEach(ctx, tx, `INSERT INTO rule_state(rule_id, symbol, active, seq, cursor) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(symbol, rule_id) DO UPDATE SET active = excluded.active, seq = excluded.seq, cursor = excluded.cursor`,
		c.States, func(s RuleState) ([]any, error) {
			return []any{s.RuleID, s.Symbol, s.Active, s.Seq, s.Cursor}, nil
		})
	if err != nil {
		return err
	}
	err = execEach(ctx, tx, `INSERT OR IGNORE INTO alerts(user_id, rule_id, symbol, seq, triggered_at, detected_at, vals)
		VALUES (?, ?, ?, ?, ?, ?, ?)`,
		c.Alerts, func(a alert.Alert) ([]any, error) {
			values, err := json.Marshal(a.Values)
			return []any{a.UserID, a.RuleID, a.Symbol, a.Seq, a.TriggeredAt.UnixNano(), a.DetectedAt.UnixNano(), string(values)}, err
		})
	if err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit: %w", err)
	}
	return nil
}

func execEach[T any](ctx context.Context, tx *sql.Tx, query string, rows []T, args func(T) ([]any, error)) error {
	if len(rows) == 0 {
		return nil
	}
	stmt, err := tx.PrepareContext(ctx, query)
	if err != nil {
		return fmt.Errorf("prepare: %w", err)
	}
	defer func() { _ = stmt.Close() }()
	for _, row := range rows {
		values, err := args(row)
		if err != nil {
			return fmt.Errorf("encode: %w", err)
		}
		if _, err := stmt.ExecContext(ctx, values...); err != nil {
			return fmt.Errorf("write: %w", err)
		}
	}
	return nil
}

// LastTick returns the stored latest price of a symbol, if any.
func (r *Repository) LastTick(ctx context.Context, symbol string) (Tick, bool, error) {
	var at int64
	t := Tick{Symbol: symbol}
	err := r.db.QueryRowContext(ctx, `SELECT at, price FROM ticks WHERE symbol = ?`, symbol).Scan(&at, &t.Price)
	if errors.Is(err, sql.ErrNoRows) {
		return Tick{}, false, nil
	}
	if err != nil {
		return Tick{}, false, fmt.Errorf("load tick of %s: %w", symbol, err)
	}
	t.At = time.Unix(0, at).UTC()
	return t, true, nil
}

// Candles returns the newest limit candles of a series, oldest first.
func (r *Repository) Candles(ctx context.Context, symbol, interval string, limit int) ([]Candle, error) {
	return query(ctx, r.db, `SELECT start, close FROM (
			SELECT start, close FROM candles WHERE symbol = ? AND interval = ? ORDER BY start DESC LIMIT ?
		) ORDER BY start`,
		func(rows *sql.Rows) (Candle, error) {
			k := Candle{Symbol: symbol, Interval: interval}
			return k, rows.Scan(&k.Start, &k.Close)
		}, symbol, interval, limit)
}

// States returns the stored rule states of a symbol, keyed by rule ID.
func (r *Repository) States(ctx context.Context, symbol string) (map[int64]RuleState, error) {
	list, err := query(ctx, r.db, `SELECT rule_id, active, seq, cursor FROM rule_state WHERE symbol = ?`,
		func(rows *sql.Rows) (RuleState, error) {
			s := RuleState{Symbol: symbol}
			return s, rows.Scan(&s.RuleID, &s.Active, &s.Seq, &s.Cursor)
		}, symbol)
	out := make(map[int64]RuleState, len(list))
	for _, s := range list {
		out[s.RuleID] = s
	}
	return out, err
}

// State returns the stored state of one rule on one symbol. Looking up one row
// keeps restoring and checking many rules on a symbol linear.
func (r *Repository) State(ctx context.Context, ruleID int64, symbol string) (RuleState, bool, error) {
	s := RuleState{RuleID: ruleID, Symbol: symbol}
	err := r.db.QueryRowContext(ctx, `SELECT active, seq, cursor FROM rule_state WHERE symbol = ? AND rule_id = ?`,
		symbol, ruleID).Scan(&s.Active, &s.Seq, &s.Cursor)
	if errors.Is(err, sql.ErrNoRows) {
		return s, false, nil
	}
	if err != nil {
		return s, false, fmt.Errorf("load state of rule %d on %s: %w", ruleID, symbol, err)
	}
	return s, true, nil
}

func query[T any](ctx context.Context, db *sql.DB, text string, scan func(*sql.Rows) (T, error), args ...any) ([]T, error) {
	rows, err := db.QueryContext(ctx, text, args...)
	if err != nil {
		return nil, fmt.Errorf("query: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []T
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, fmt.Errorf("scan: %w", err)
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
