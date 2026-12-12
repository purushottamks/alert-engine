package repository_test

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"alertengine/app/alert"
	"alertengine/app/alert/repository"
	enginerepository "alertengine/app/engine/repository"
	"alertengine/app/platform/database"
	"alertengine/app/record"
)

func TestSinceKeepsTheNewestAlerts(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "alerts.db")
	db, err := database.Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	reader, err := database.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = reader.Close() }()

	const stored = 10005
	changes := &record.Changes{}
	for i := range stored {
		at := time.Unix(int64(i), 0).UTC()
		changes.Alerts = append(changes.Alerts, alert.Alert{
			UserID: "alice", RuleID: 1, Symbol: "BTC/USD", Seq: int64(i + 1), TriggeredAt: at, DetectedAt: at,
		})
	}
	if err := enginerepository.New(db).Commit(ctx, changes); err != nil {
		t.Fatal(err)
	}

	got, err := repository.New(reader).Since(ctx, "alice", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 10000 || got[0].TriggeredAt.Unix() != 5 || got[len(got)-1].TriggeredAt.Unix() != stored-1 {
		t.Fatalf("got %d alerts, from %v to %v", len(got), got[0].TriggeredAt, got[len(got)-1].TriggeredAt)
	}
}
