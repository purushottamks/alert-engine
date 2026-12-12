// Package repository persists rules.
package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
)

// Record is a stored rule.
type Record struct {
	ID        int64
	UserID    string
	Name      string
	Symbols   []string
	Condition json.RawMessage
}

// Repository is the SQLite implementation.
type Repository struct{ db *sql.DB }

// New returns a repository on db.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

// Insert stores a rule and returns its ID. IDs are never reused.
func (r *Repository) Insert(ctx context.Context, rec Record) (int64, error) {
	symbols, err := json.Marshal(rec.Symbols)
	if err != nil {
		return 0, fmt.Errorf("encode symbols: %w", err)
	}
	res, err := r.db.ExecContext(ctx, `INSERT INTO rules(user_id, name, symbols, condition) VALUES (?, ?, ?, ?)`,
		rec.UserID, rec.Name, string(symbols), string(rec.Condition))
	if err != nil {
		return 0, fmt.Errorf("insert rule: %w", err)
	}
	return res.LastInsertId()
}

// All returns every stored rule.
func (r *Repository) All(ctx context.Context) ([]Record, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, user_id, name, symbols, condition FROM rules ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("list rules: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Record
	for rows.Next() {
		var rec Record
		var symbols, condition string
		if err := rows.Scan(&rec.ID, &rec.UserID, &rec.Name, &symbols, &condition); err != nil {
			return nil, fmt.Errorf("scan rule: %w", err)
		}
		if err := json.Unmarshal([]byte(symbols), &rec.Symbols); err != nil {
			return nil, fmt.Errorf("decode symbols of rule %d: %w", rec.ID, err)
		}
		rec.Condition = json.RawMessage(condition)
		out = append(out, rec)
	}
	return out, rows.Err()
}

// Delete removes a rule and its state. Its past alerts are kept.
func (r *Repository) Delete(ctx context.Context, id int64) (err error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("delete rule: %w", err)
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, tx.Rollback())
		}
	}()
	if _, err := tx.ExecContext(ctx, `DELETE FROM rules WHERE id = ?`, id); err != nil {
		return fmt.Errorf("delete rule: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM rule_state WHERE rule_id = ?`, id); err != nil {
		return fmt.Errorf("delete rule state: %w", err)
	}
	return tx.Commit()
}
