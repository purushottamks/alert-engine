// Package service evaluates rules on closed daily candles, for backtests and
// for the live alerts of daily rules. Both go through condition.Step.
package service

import (
	"cmp"
	"context"
	"math"
	"slices"
	"time"

	"alertengine/app/alert"
	"alertengine/app/market/indicator"
	market "alertengine/app/market/service"
	"alertengine/app/market/twelvedata"
	"alertengine/app/record"
	"alertengine/app/rule"
	"alertengine/app/rule/condition"
)

// lead is how many candles are replayed before a window to set the state the
// window starts from.
const lead = 5

// Market supplies daily data.
type Market interface {
	DailyCloses(ctx context.Context, symbol string) ([]market.Bar, error)
	RemoteSeries(ctx context.Context, symbol string, spec indicator.Spec) (map[time.Time]float64, error)
	Field(ctx context.Context, symbol, path string) (float64, condition.Status, error)
}

// Store keeps the state of daily rules.
type Store interface {
	Commit(ctx context.Context, c *record.Changes) error
	State(ctx context.Context, ruleID int64, symbol string) (record.RuleState, bool, error)
}

// Service evaluates daily data.
type Service struct {
	market Market
	store  Store
	now    func() time.Time
}

// New returns a service.
func New(m Market, store Store) *Service { return &Service{market: m, store: store, now: time.Now} }

type fieldValue struct {
	value  float64
	status condition.Status
}

// frame is the data of one symbol on one day; it implements condition.Source.
type frame struct {
	date   time.Time
	close  float64
	values map[indicator.Spec]float64
	fields map[string]fieldValue
}

func (f *frame) Price() (float64, bool) { return f.close, true }

func (f *frame) Indicator(spec indicator.Spec) (float64, bool) {
	v, ok := f.values[spec]
	return v, ok
}

func (f *frame) Field(path string) (float64, condition.Status) {
	v := f.fields[path]
	return v.value, v.status
}

// frames loads what a condition needs, one frame per closed candle.
func (s *Service) frames(ctx context.Context, symbol string, needs condition.Needs) ([]frame, error) {
	if rule.IsEval(symbol) {
		return nil, nil
	}
	bars, err := s.market.DailyCloses(ctx, symbol)
	if twelvedata.IsNoData(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	// A field is the current value, so it is the same on every day.
	fields := make(map[string]fieldValue, len(needs.Fields))
	for _, path := range needs.Fields {
		v, status, err := s.market.Field(ctx, symbol, path)
		if err != nil {
			return nil, err
		}
		fields[path] = fieldValue{v, status}
	}
	frames := make([]frame, len(bars))
	closes := make([]float64, len(bars))
	for i, b := range bars {
		frames[i] = frame{date: b.Time, close: b.Close, fields: fields, values: map[indicator.Spec]float64{}}
		closes[i] = b.Close
	}
	for _, spec := range needs.Indicators {
		if indicator.IsLocal(spec.Name) && spec.Extra == "" {
			for i, v := range indicator.Series(spec, closes) {
				if !math.IsNaN(v) {
					frames[i].values[spec] = v
				}
			}
			continue
		}
		byDate, err := s.market.RemoteSeries(ctx, symbol, spec)
		if err != nil && !twelvedata.IsNoData(err) {
			return nil, err
		}
		for i := range frames {
			if v, ok := byDate[frames[i].date]; ok {
				frames[i].values[spec] = v
			}
		}
	}
	return frames, nil
}

// Firing is a day on which a rule fired.
type Firing struct {
	Symbol string
	Date   time.Time
	Values condition.Values
}

// replay steps a condition through frames[from:] and calls fire for the
// firings at or after first. Earlier frames only establish the state.
func replay(c *condition.Condition, frames []frame, from, first int, state *condition.State, fire func(*frame)) {
	for i := from; i < len(frames); i++ {
		if c.Step(&frames[i], state) && i >= first {
			fire(&frames[i])
		}
	}
}

// Backtest returns what would have fired over the last days candles.
func (s *Service) Backtest(ctx context.Context, r *rule.Rule, days int) ([]Firing, error) {
	out := []Firing{}
	for _, symbol := range r.Symbols {
		frames, err := s.frames(ctx, symbol, r.Compiled.Needs())
		if err != nil {
			return nil, err
		}
		first := max(0, len(frames)-days)
		var state condition.State
		replay(r.Compiled, frames, max(0, first-lead), first, &state, func(f *frame) {
			out = append(out, Firing{Symbol: symbol, Date: f.date, Values: r.Compiled.Values(f)})
		})
	}
	slices.SortStableFunc(out, func(a, b Firing) int { return a.Date.Compare(b.Date) })
	return out, nil
}

// Evaluate checks a daily rule on the candles closed since the last check and
// stores the alerts together with the new state.
func (s *Service) Evaluate(ctx context.Context, r *rule.Rule, symbol string) error {
	saved, known, err := s.store.State(ctx, r.ID, symbol)
	if err != nil {
		return err
	}
	// Most passes find no new candle. Checking that first costs two lookups
	// instead of rebuilding every indicator of every rule each minute.
	if known {
		closes, err := s.market.DailyCloses(ctx, symbol)
		if err != nil {
			return err
		}
		if len(closes) == 0 || closes[len(closes)-1].Time.Unix() <= saved.Cursor {
			return nil
		}
	}
	frames, err := s.frames(ctx, symbol, r.Compiled.Needs())
	if err != nil || len(frames) == 0 {
		return err
	}
	// A new rule looks only at the latest candle; later, at those not yet seen.
	first := len(frames) - 1
	if known {
		first, _ = slices.BinarySearchFunc(frames, saved.Cursor+1, func(f frame, t int64) int {
			return cmp.Compare(f.date.Unix(), t)
		})
	}
	if first >= len(frames) {
		return nil
	}
	state := condition.State{Active: saved.Active}
	if first > 0 {
		r.Compiled.Prime(&frames[first-1], &state)
	}
	changes := &record.Changes{}
	seq := saved.Seq
	replay(r.Compiled, frames, first, first, &state, func(f *frame) {
		seq++
		changes.Alerts = append(changes.Alerts, alert.Alert{
			UserID: r.UserID, RuleID: r.ID, Symbol: symbol, Seq: seq,
			TriggeredAt: f.date, DetectedAt: s.now(), Values: r.Compiled.Values(f),
		})
	})
	changes.States = []record.RuleState{{
		RuleID: r.ID, Symbol: symbol, Active: state.Active, Seq: seq, Cursor: frames[len(frames)-1].date.Unix(),
	}}
	return s.store.Commit(ctx, changes)
}
