// Package worker runs the engine's background jobs: persisting live prices and
// warming up candle series.
package worker

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"alertengine/app/engine/service"
	market "alertengine/app/market/service"
	"alertengine/app/market/twelvedata"
)

const (
	flushEvery  = time.Second
	warmupEvery = time.Second
	retryAfter  = time.Minute
	fetchers    = 8
)

// Flush persists changed prices and candles until ctx ends.
func Flush(ctx context.Context, engine *service.Engine) {
	ticker := time.NewTicker(flushEvery)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := engine.Flush(ctx); err != nil && ctx.Err() == nil {
				slog.Error("flush", "error", err)
			}
		}
	}
}

// History supplies warm-up candles.
type History interface {
	Intraday(ctx context.Context, symbol, interval string, length time.Duration) ([]market.Bar, *market.Bar, error)
}

// Warmup loads the history of every series that rules wait for.
func Warmup(ctx context.Context, engine *service.Engine, history History) {
	ticker := time.NewTicker(warmupEvery)
	defer ticker.Stop()
	var mu sync.Mutex
	failed := map[service.Series]time.Time{}
	for {
		var wg sync.WaitGroup
		slots := make(chan struct{}, fetchers)
		for _, id := range engine.Pending() {
			mu.Lock()
			recent := time.Since(failed[id]) < retryAfter
			mu.Unlock()
			if recent || ctx.Err() != nil {
				continue
			}
			slots <- struct{}{}
			wg.Go(func() {
				defer func() { <-slots }()
				if err := warm(ctx, engine, history, id); err != nil && ctx.Err() == nil {
					slog.Warn("warm-up failed", "symbol", id.Symbol, "interval", id.Interval, "error", err)
					mu.Lock()
					defer mu.Unlock()
					failed[id] = time.Now()
				}
			})
		}
		wg.Wait()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func warm(ctx context.Context, engine *service.Engine, history History, id service.Series) error {
	bars, forming, err := history.Intraday(ctx, id.Symbol, id.Interval, service.IntervalLength(id.Interval))
	// A symbol without history starts from its own ticks.
	if err != nil && !twelvedata.IsNoData(err) {
		return err
	}
	closed := make([]service.Candle, len(bars))
	for i, b := range bars {
		closed[i] = service.Candle{Start: b.Time.Unix(), Close: b.Close}
	}
	var open *service.Candle
	if forming != nil {
		open = &service.Candle{Start: forming.Time.Unix(), Close: forming.Close}
	}
	return engine.Backfill(ctx, id, closed, open)
}
