package service

import (
	"cmp"
	"context"
	"slices"

	"alertengine/app/engine/repository"
)

// Series identifies a candle series that waits for its history.
type Series struct {
	Symbol   string
	Interval string
}

// Pending lists the live series that rules need but that are not warmed up.
func (e *Engine) Pending() []Series {
	var out []Series
	for _, s := range e.all() {
		s.mu.Lock()
		for interval, sr := range s.series {
			if !sr.ready && len(sr.calcs) > 0 && len(s.rules) > 0 {
				out = append(out, Series{Symbol: s.name, Interval: interval})
			}
		}
		s.mu.Unlock()
	}
	slices.SortFunc(out, func(a, b Series) int {
		return cmp.Or(cmp.Compare(a.Symbol, b.Symbol), cmp.Compare(a.Interval, b.Interval))
	})
	return out
}

// Backfill merges provider history into a series. closed holds finished
// candles; forming is the still-open one, if the provider returned it.
func (e *Engine) Backfill(ctx context.Context, id Series, closed []Candle, forming *Candle) error {
	s := e.symbol(id.Symbol)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := e.load(ctx, s); err != nil {
		return err
	}
	sr := s.series[id.Interval]
	if sr == nil {
		return nil
	}

	merged := make(map[int64]float64, len(sr.closed)+len(closed))
	for _, c := range sr.closed {
		merged[c.Start] = c.Close
	}
	for _, c := range closed {
		merged[c.Start] = c.Close // the provider's candle is authoritative
	}
	switch {
	case sr.hasOpen:
		if _, finished := merged[sr.open.Start]; finished {
			sr.hasOpen = false
		}
	case forming != nil:
		if _, finished := merged[forming.Start]; !finished {
			sr.open, sr.hasOpen = *forming, true
		}
	}

	changes := &repository.Changes{}
	sr.closed = sr.closed[:0]
	for start, value := range merged {
		if sr.hasOpen && start >= sr.open.Start {
			continue
		}
		sr.closed = append(sr.closed, Candle{Start: start, Close: value})
	}
	slices.SortFunc(sr.closed, func(a, b Candle) int { return cmp.Compare(a.Start, b.Start) })
	sr.closed = sr.closed[max(0, len(sr.closed)-maxCandles):]
	for _, c := range sr.closed {
		changes.Candles = append(changes.Candles,
			repository.Candle{Symbol: id.Symbol, Interval: id.Interval, Start: c.Start, Close: c.Close})
	}
	sr.ready = true
	sr.rebuild()
	for _, b := range s.rules {
		b.rule.Compiled.Prime(s, &b.state)
	}
	return e.commit(ctx, changes, []*symbol{s})
}
