// Package service is the tick pipeline: ticks build candles, candles feed
// indicators, and every tick is checked against the rules of its own symbol.
// WebSocket ticks and eval ticks go through the same code.
package service

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"alertengine/app/alert"
	"alertengine/app/market/indicator"
	"alertengine/app/record"
	"alertengine/app/rule"
	"alertengine/app/rule/condition"
)

// Store persists the engine state.
type Store interface {
	Commit(ctx context.Context, c *record.Changes) error
	LastTick(ctx context.Context, symbol string) (record.Tick, bool, error)
	Candles(ctx context.Context, symbol, interval string, limit int) ([]record.Candle, error)
	States(ctx context.Context, symbol string) (map[int64]record.RuleState, error)
	State(ctx context.Context, ruleID int64, symbol string) (record.RuleState, bool, error)
}

// Tick is one price observation.
type Tick struct {
	Symbol string
	Price  float64
	// At is the moment of the price: an eval tick's timestamp, or the moment a
	// live event arrived. It becomes the alert's triggered_at.
	At time.Time
	// Minute is the minute a live price belongs to, which decides its candle.
	// Zero means At.
	Minute time.Time
}

func (t Tick) candleTime() time.Time {
	if t.Minute.IsZero() {
		return t.At
	}
	return t.Minute
}

// OrderError reports a tick older than the previous one of its symbol.
type OrderError struct {
	Index  int
	Symbol string
	At     time.Time
}

func (e *OrderError) Error() string {
	return fmt.Sprintf("ticks[%d]: %s timestamp %s is before the previous tick",
		e.Index, e.Symbol, e.At.UTC().Format("2006-01-02T15:04:05.000Z07:00"))
}

// binding is one rule watching one symbol.
type binding struct {
	rule  *rule.Rule
	state condition.State
	seq   int64
}

// symbol holds everything about one instrument. Its mutex serializes ticks,
// so different symbols are processed in parallel.
type symbol struct {
	mu     sync.Mutex
	name   string
	loaded bool
	last   record.Tick
	seen   bool
	minute time.Time // the latest minute a price belonged to
	series map[string]*series
	rules  []*binding // ordered by rule ID
	dirty  bool       // last tick or open candles not yet persisted
}

// Price implements condition.Source.
func (s *symbol) Price() (float64, bool) { return s.last.Price, s.seen }

// Indicator implements condition.Source.
func (s *symbol) Indicator(spec indicator.Spec) (float64, bool) {
	sr := s.series[spec.Interval]
	if sr == nil || !sr.ready {
		return 0, false
	}
	calc := sr.calcs[spec]
	if calc == nil {
		return 0, false
	}
	return calc.Value()
}

// Field implements condition.Source. Fundamentals are not on the tick path.
func (s *symbol) Field(string) (float64, condition.Status) { return 0, condition.Unknown }

// Engine evaluates rules on ticks.
type Engine struct {
	store Store
	now   func() time.Time

	mu      sync.RWMutex
	symbols map[string]*symbol
}

// New returns an empty engine; add the stored rules with AddRule.
func New(store Store) *Engine {
	return &Engine{store: store, now: time.Now, symbols: map[string]*symbol{}}
}

func (e *Engine) symbol(name string) *symbol {
	e.mu.RLock()
	s := e.symbols[name]
	e.mu.RUnlock()
	if s != nil {
		return s
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if s = e.symbols[name]; s == nil {
		s = &symbol{name: name}
		e.symbols[name] = s
	}
	return s
}

func (e *Engine) all() []*symbol {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return slices.Collect(maps.Values(e.symbols))
}

// load restores a symbol from the store. The caller holds s.mu.
func (e *Engine) load(ctx context.Context, s *symbol) error {
	if s.loaded {
		return nil
	}
	last, seen, err := e.store.LastTick(ctx, s.name)
	if err != nil {
		return err
	}
	restored := map[string]*series{}
	for interval, length := range intervalLength {
		candles, err := e.store.Candles(ctx, s.name, interval, maxCandles)
		if err != nil {
			return err
		}
		sr := newSeries(length, rule.IsEval(s.name))
		for i, k := range candles {
			c := Candle{Start: k.Start, Close: k.Close}
			// A live price can arrive just after the minute it belongs to, so
			// the newest candle may start one bucket before the arrival.
			late := i == len(candles)-1 && !rule.IsEval(s.name) && k.Start == sr.bucket(last.At.Add(-time.Minute))
			if seen && (late || k.Start == sr.bucket(last.At)) {
				sr.open, sr.hasOpen = c, true
			} else {
				sr.push(c)
			}
		}
		restored[interval] = sr
	}
	states, err := e.store.States(ctx, s.name)
	if err != nil {
		return err
	}
	s.last, s.seen, s.series, s.dirty, s.loaded = last, seen, restored, false, true
	s.minute = last.At.Truncate(time.Minute)
	for _, b := range s.rules {
		s.attach(b, states[b.rule.ID])
	}
	return nil
}

// attach restores the state of a binding and records the current values as its
// previous observation.
func (s *symbol) attach(b *binding, st record.RuleState) {
	for _, spec := range b.rule.Compiled.Needs().Indicators {
		if sr := s.series[spec.Interval]; sr != nil {
			sr.track(spec)
		}
	}
	b.seq = st.Seq
	b.state = condition.State{Active: st.Active}
	b.rule.Compiled.Prime(s, &b.state)
}

// AddRule starts watching the symbols of a stored rule.
func (e *Engine) AddRule(ctx context.Context, r *rule.Rule) error {
	for _, name := range r.Symbols {
		if !r.OnTicks(name) {
			continue
		}
		if err := e.addBinding(ctx, name, r); err != nil {
			return fmt.Errorf("watch %s: %w", name, err)
		}
	}
	return nil
}

func (e *Engine) addBinding(ctx context.Context, name string, r *rule.Rule) error {
	s := e.symbol(name)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := e.load(ctx, s); err != nil {
		return err
	}
	state, _, err := e.store.State(ctx, r.ID, name)
	if err != nil {
		return err
	}
	b := &binding{rule: r}
	s.attach(b, state)
	i, found := slices.BinarySearchFunc(s.rules, r.ID, func(b *binding, id int64) int { return int(b.rule.ID - id) })
	if !found {
		s.rules = slices.Insert(s.rules, i, b)
	}
	return nil
}

// RemoveRule stops watching a rule.
func (e *Engine) RemoveRule(r *rule.Rule) {
	for _, name := range r.Symbols {
		s := e.symbol(name)
		s.mu.Lock()
		s.rules = slices.DeleteFunc(s.rules, func(b *binding) bool { return b.rule.ID == r.ID })
		s.mu.Unlock()
	}
}

// Apply processes a batch of eval ticks, all or nothing. It returns only after
// the resulting alerts and state are committed.
func (e *Engine) Apply(ctx context.Context, ticks []Tick) error {
	names := make([]string, 0, len(ticks))
	for _, t := range ticks {
		names = append(names, t.Symbol)
	}
	slices.Sort(names) // a fixed lock order prevents deadlocks between batches
	names = slices.Compact(names)

	locked := make(map[string]*symbol, len(names))
	defer func() {
		for _, s := range locked {
			s.mu.Unlock()
		}
	}()
	for _, name := range names {
		s := e.symbol(name)
		s.mu.Lock()
		locked[name] = s
		if err := e.load(ctx, s); err != nil {
			return err
		}
	}

	latest := make(map[string]time.Time, len(names))
	for i, t := range ticks {
		prev, ok := latest[t.Symbol]
		if s := locked[t.Symbol]; !ok && s.seen {
			prev = s.last.At
		}
		if t.At.Before(prev) {
			return &OrderError{Index: i, Symbol: t.Symbol, At: t.At}
		}
		latest[t.Symbol] = t.At
	}

	changes := &record.Changes{}
	for _, t := range ticks {
		e.process(locked[t.Symbol], t, changes)
	}
	for _, s := range locked {
		s.snapshot(changes)
	}
	return e.commit(ctx, changes, slices.Collect(maps.Values(locked)))
}

// ApplyLive processes one tick from the live feed. An event for an older minute
// corrects the close of that candle and is not evaluated as a new price. Price and open candles are persisted by Flush, so
// only alerts, state changes and closed candles cost a write here.
func (e *Engine) ApplyLive(ctx context.Context, t Tick) error {
	s := e.symbol(t.Symbol)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := e.load(ctx, s); err != nil {
		return err
	}
	changes := &record.Changes{}
	switch {
	case s.seen && t.candleTime().Truncate(time.Minute).Before(s.minute):
		s.correct(t, changes)
	case s.seen && t.At.Before(s.last.At):
		return nil
	default:
		e.process(s, t, changes)
	}
	if changes.Empty() {
		return nil
	}
	s.snapshot(changes)
	return e.commit(ctx, changes, []*symbol{s})
}

// process advances one symbol by one tick and collects what changed.
func (e *Engine) process(s *symbol, t Tick, changes *record.Changes) {
	s.last = record.Tick{Symbol: s.name, At: t.At, Price: t.Price}
	s.seen, s.dirty = true, true
	s.minute = t.candleTime().Truncate(time.Minute)
	for interval, sr := range s.series {
		if c, closed := sr.add(t.candleTime(), t.Price); closed {
			changes.Candles = append(changes.Candles,
				record.Candle{Symbol: s.name, Interval: interval, Start: c.Start, Close: c.Close})
		}
	}
	for _, b := range s.rules {
		wasActive := b.state.Active
		fired := b.rule.Compiled.Step(s, &b.state)
		if fired {
			b.seq++
			changes.Alerts = append(changes.Alerts, alert.Alert{
				UserID: b.rule.UserID, RuleID: b.rule.ID, Symbol: s.name, Seq: b.seq,
				TriggeredAt: t.At, DetectedAt: e.now(), Values: b.rule.Compiled.Values(s),
			})
		}
		if fired || wasActive != b.state.Active {
			changes.States = append(changes.States, record.RuleState{
				RuleID: b.rule.ID, Symbol: s.name, Active: b.state.Active, Seq: b.seq,
			})
		}
	}
}

// correct applies a late price to the closed candles it was the close of, and
// makes the corrected indicator values the ones crossings compare against.
func (s *symbol) correct(t Tick, changes *record.Changes) {
	for interval, sr := range s.series {
		if c, ok := sr.correct(t.candleTime(), t.Price); ok {
			changes.Candles = append(changes.Candles,
				record.Candle{Symbol: s.name, Interval: interval, Start: c.Start, Close: c.Close})
		}
	}
	for _, b := range s.rules {
		b.rule.Compiled.Prime(s, &b.state)
	}
}

// snapshot adds the latest price and open candles of s to changes.
func (s *symbol) snapshot(changes *record.Changes) {
	if !s.seen {
		return
	}
	changes.Ticks = append(changes.Ticks, s.last)
	for interval, sr := range s.series {
		if sr.hasOpen {
			changes.Candles = append(changes.Candles,
				record.Candle{Symbol: s.name, Interval: interval, Start: sr.open.Start, Close: sr.open.Close})
		}
	}
}

// commit persists changes. On failure the affected symbols are dropped from
// memory and reloaded from the store, so memory never runs ahead of disk.
func (e *Engine) commit(ctx context.Context, changes *record.Changes, affected []*symbol) error {
	if err := e.store.Commit(context.WithoutCancel(ctx), changes); err != nil {
		for _, s := range affected {
			s.loaded = false
		}
		return fmt.Errorf("save batch: %w", err)
	}
	for _, s := range affected {
		s.dirty = false
	}
	return nil
}

// flushChunk bounds how many symbols one flush transaction holds locked, so
// ticks never wait for the whole market to be written.
const flushChunk = 50

// Flush persists the latest price and open candles of the symbols that changed.
func (e *Engine) Flush(ctx context.Context) error {
	// Locked in name order, like Apply, so the two cannot deadlock.
	symbols := e.all()
	slices.SortFunc(symbols, func(a, b *symbol) int { return strings.Compare(a.name, b.name) })
	for chunk := range slices.Chunk(symbols, flushChunk) {
		if err := e.flush(ctx, chunk); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) flush(ctx context.Context, symbols []*symbol) error {
	changes := &record.Changes{}
	var dirty []*symbol
	defer func() {
		for _, s := range dirty {
			s.mu.Unlock()
		}
	}()
	for _, s := range symbols {
		s.mu.Lock()
		if !s.loaded || !s.dirty {
			s.mu.Unlock()
			continue
		}
		dirty = append(dirty, s)
		s.snapshot(changes)
	}
	if changes.Empty() {
		return nil
	}
	return e.commit(ctx, changes, dirty)
}

// LiveSymbols lists the symbols the WebSocket feed must deliver, those with the
// most rules first, so a subscription limit drops the least watched.
func (e *Engine) LiveSymbols() []string {
	watched := map[string]int{}
	for _, s := range e.all() {
		s.mu.Lock()
		if len(s.rules) > 0 && !rule.IsEval(s.name) {
			watched[s.name] = len(s.rules)
		}
		s.mu.Unlock()
	}
	return slices.SortedFunc(maps.Keys(watched), func(a, b string) int {
		return cmp.Or(cmp.Compare(watched[b], watched[a]), strings.Compare(a, b))
	})
}

// Refill marks the history of live symbols as incomplete, after the feed was
// away. Their indicators are unknown until the missed candles are fetched.
func (e *Engine) Refill() {
	for _, s := range e.all() {
		if rule.IsEval(s.name) {
			continue
		}
		s.mu.Lock()
		for _, sr := range s.series {
			sr.ready = false
		}
		s.mu.Unlock()
	}
}
