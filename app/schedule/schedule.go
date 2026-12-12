// Package schedule polls rules that are not driven by ticks.
package schedule

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"alertengine/app/rule"
)

const concurrency = 8

// Scheduler evaluates every symbol of its rules, one pass at a time, so no
// rule is evaluated twice at once.
type Scheduler struct {
	name     string
	every    time.Duration
	rules    func() []*rule.Rule
	evaluate func(ctx context.Context, r *rule.Rule, symbol string) error
	kick     chan struct{}
}

// New returns a scheduler.
func New(name string, every time.Duration, rules func() []*rule.Rule,
	evaluate func(context.Context, *rule.Rule, string) error) *Scheduler {
	return &Scheduler{name: name, every: every, rules: rules, evaluate: evaluate, kick: make(chan struct{}, 1)}
}

// Kick asks for a pass soon, without blocking.
func (s *Scheduler) Kick() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// Run evaluates until ctx ends.
func (s *Scheduler) Run(ctx context.Context) {
	ticker := time.NewTicker(s.every)
	defer ticker.Stop()
	for {
		s.pass(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.kick:
		}
	}
}

func (s *Scheduler) pass(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	slots := make(chan struct{}, concurrency)
	for _, r := range s.rules() {
		for _, symbol := range r.Symbols {
			if rule.IsEval(symbol) {
				continue // driven by ticks
			}
			select {
			case <-ctx.Done():
				return
			case slots <- struct{}{}:
			}
			wg.Go(func() {
				defer func() { <-slots }()
				if err := s.evaluate(ctx, r, symbol); err != nil && ctx.Err() == nil {
					slog.Warn("evaluation failed", "kind", s.name, "rule", r.ID, "symbol", symbol, "error", err)
				}
			})
		}
	}
}
