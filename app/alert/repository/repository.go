// Package repository reads stored alerts. They are written by the engine
// repository, in the same transaction as the state that produced them.
package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	"alertengine/app/alert"
)

const maxAlerts = 10000

// Repository is the SQLite implementation.
type Repository struct{ db *sql.DB }

// New returns a repository on db.
func New(db *sql.DB) *Repository { return &Repository{db: db} }

// Since returns a user's alerts detected at or after since, oldest first. Past
// maxAlerts the oldest are left out, so new alerts are always listed.
func (r *Repository) Since(ctx context.Context, userID string, since time.Time) ([]alert.Alert, error) {
	var from int64
	if !since.IsZero() {
		from = since.UnixNano()
	}
	rows, err := r.db.QueryContext(ctx, `SELECT id, rule_id, symbol, triggered_at, detected_at, vals FROM (
			SELECT * FROM alerts WHERE user_id = ? AND detected_at >= ? ORDER BY detected_at DESC, id DESC LIMIT ?
		) ORDER BY detected_at, id`, userID, from, maxAlerts)
	if err != nil {
		return nil, fmt.Errorf("list alerts: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []alert.Alert
	for rows.Next() {
		a := alert.Alert{UserID: userID}
		var triggered, detected int64
		var values string
		if err := rows.Scan(&a.ID, &a.RuleID, &a.Symbol, &triggered, &detected, &values); err != nil {
			return nil, fmt.Errorf("scan alert: %w", err)
		}
		a.TriggeredAt, a.DetectedAt = time.Unix(0, triggered).UTC(), time.Unix(0, detected).UTC()
		if err := json.Unmarshal([]byte(values), &a.Values); err != nil {
			return nil, fmt.Errorf("decode alert %d: %w", a.ID, err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
