// Package service alerts on press releases published after a rule was created.
package service

import (
	"context"
	"hash/fnv"
	"math"
	"time"

	"alertengine/app/alert"
	"alertengine/app/engine/repository"
	market "alertengine/app/market/service"
	"alertengine/app/market/twelvedata"
	"alertengine/app/rule"
	"alertengine/app/rule/condition"
)

// Market supplies press releases.
type Market interface {
	News(ctx context.Context, symbol string) ([]market.NewsItem, error)
}

// Store keeps the state of news rules.
type Store interface {
	Commit(ctx context.Context, c *repository.Changes) error
	States(ctx context.Context, symbol string) (map[int64]repository.RuleState, error)
}

// Service evaluates news rules.
type Service struct {
	market Market
	store  Store
	now    func() time.Time
}

// New returns a service.
func New(m Market, store Store) *Service { return &Service{market: m, store: store, now: time.Now} }

// Evaluate alerts once for each release of the symbol that is newer than the
// rule's baseline. The alert's firing number is derived from the release ID,
// so the store's unique key rejects a release that was already alerted.
func (s *Service) Evaluate(ctx context.Context, r *rule.Rule, symbol string) error {
	items, err := s.market.News(ctx, symbol)
	if twelvedata.IsNoData(err) {
		return nil
	}
	if err != nil {
		return err
	}
	states, err := s.store.States(ctx, symbol)
	if err != nil {
		return err
	}
	saved, known := states[r.ID]
	if !known {
		// What was already published when the rule appeared is not news.
		var newest int64
		for _, item := range items {
			newest = max(newest, item.Time.Unix())
		}
		if newest == 0 {
			newest = s.now().Unix()
		}
		return s.store.Commit(ctx, &repository.Changes{States: []repository.RuleState{
			{RuleID: r.ID, Symbol: symbol, Cursor: newest},
		}})
	}
	filter := r.Compiled.Needs().News
	changes := &repository.Changes{}
	for _, item := range items {
		if item.Time.Unix() <= saved.Cursor || !filter.Matches(item.Title, item.Body) {
			continue
		}
		changes.Alerts = append(changes.Alerts, alert.Alert{
			UserID: r.UserID, RuleID: r.ID, Symbol: symbol, Seq: number(item.ID),
			TriggeredAt: item.Time, DetectedAt: s.now(),
			Values: condition.Values{"title": item.Title, "news_id": item.ID},
		})
	}
	if changes.Empty() {
		return nil
	}
	return s.store.Commit(ctx, changes)
}

func number(id string) int64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(id))
	return int64(h.Sum64() & math.MaxInt64)
}
