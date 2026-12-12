// Package worker evaluates daily rules on schedule and right after creation.
package worker

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"alertengine/app/daily/service"
	"alertengine/app/rule"
)

const (
	every       = time.Minute // data is cached, so idle passes cost nothing
	concurrency = 8
)

// Rules lists the daily rules.
type Rules interface{ Daily() []*rule.Rule }

// Scheduler runs one pass at a time, so no rule is evaluated twice at once.
type Scheduler struct {
	rules   Rules
	service *service.Service
	kick    chan struct{}
}

// New returns a scheduler.
func New(rules Rules, s *service.Service) *Scheduler {
	return &Scheduler{rules: rules, service: s, kick: make(chan struct{}, 1)}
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
	ticker := time.NewTicker(every)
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
	for _, r := range s.rules.Daily() {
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
				if err := s.service.Evaluate(ctx, r, symbol); err != nil && ctx.Err() == nil {
					slog.Warn("daily evaluation failed", "rule", r.ID, "symbol", symbol, "error", err)
				}
			})
		}
	}
}
