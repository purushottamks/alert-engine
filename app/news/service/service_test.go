package service

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	alertrepository "alertengine/app/alert/repository"
	"alertengine/app/engine/repository"
	market "alertengine/app/market/service"
	"alertengine/app/platform/database"
	"alertengine/app/rule"
)

type feed struct{ items []market.NewsItem }

func (f *feed) News(context.Context, string) ([]market.NewsItem, error) { return f.items, nil }

func TestEachNewReleaseAlertsOnce(t *testing.T) {
	ctx := context.Background()
	db, err := database.Open(ctx, filepath.Join(t.TempDir(), "news.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	r, err := rule.New("u", "n", []string{"AAPL"}, json.RawMessage(`{"news":{"contains":"apple"}}`))
	if err != nil {
		t.Fatal(err)
	}
	r.ID = 1
	at := time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC)
	source := &feed{items: []market.NewsItem{{ID: "old", Time: at, Title: "Apple old"}}}
	service := New(source, repository.New(db))

	evaluate := func() {
		t.Helper()
		if err := service.Evaluate(ctx, r, "AAPL"); err != nil {
			t.Fatal(err)
		}
	}
	evaluate() // baseline
	source.items = append(source.items,
		market.NewsItem{ID: "new", Time: at.Add(time.Hour), Title: "Apple ships"},
		market.NewsItem{ID: "other", Time: at.Add(time.Hour), Title: "Unrelated"})
	evaluate()
	evaluate()

	alerts, err := alertrepository.New(db).Since(ctx, "u", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if len(alerts) != 1 || alerts[0].Values["news_id"] != "new" {
		t.Fatalf("got %+v, want one alert for the new matching release", alerts)
	}
}
