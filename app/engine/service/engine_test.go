package service_test

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"
	"time"

	alertrepository "alertengine/app/alert/repository"
	"alertengine/app/engine/repository"
	"alertengine/app/engine/service"
	"alertengine/app/platform/database"
	"alertengine/app/rule"
)

type harness struct {
	t      *testing.T
	path   string
	engine *service.Engine
	alerts *alertrepository.Repository
	rules  []*rule.Rule
	close  func() error
}

// start opens the engine on the database, as a fresh process would.
func (h *harness) start() {
	h.t.Helper()
	db, err := database.Open(context.Background(), h.path)
	if err != nil {
		h.t.Fatal(err)
	}
	h.close = db.Close
	h.engine = service.New(repository.New(db))
	h.alerts = alertrepository.New(db)
	for _, r := range h.rules {
		if err := h.engine.AddRule(context.Background(), r); err != nil {
			h.t.Fatal(err)
		}
	}
}

func (h *harness) restart() {
	h.t.Helper()
	if err := h.close(); err != nil {
		h.t.Fatal(err)
	}
	h.start()
}

func newHarness(t *testing.T, conditions ...string) *harness {
	t.Helper()
	h := &harness{t: t, path: filepath.Join(t.TempDir(), "test.db")}
	for i, c := range conditions {
		r, err := rule.New("u", "test", []string{"EVAL:A"}, json.RawMessage(c))
		if err != nil {
			t.Fatal(err)
		}
		r.ID = int64(i + 1)
		h.rules = append(h.rules, r)
	}
	h.start()
	t.Cleanup(func() { _ = h.close() })
	return h
}

var base = time.Date(2026, 12, 12, 15, 0, 0, 0, time.UTC)

func tick(second int, price float64) service.Tick {
	return service.Tick{Symbol: "EVAL:A", Price: price, At: base.Add(time.Duration(second) * time.Second)}
}

func (h *harness) feed(ticks ...service.Tick) {
	h.t.Helper()
	if err := h.engine.Apply(context.Background(), ticks); err != nil {
		h.t.Fatal(err)
	}
}

// fired returns the trigger offsets in seconds, per rule.
func (h *harness) fired() map[int64][]int {
	h.t.Helper()
	list, err := h.alerts.Since(context.Background(), "u", time.Time{})
	if err != nil {
		h.t.Fatal(err)
	}
	out := map[int64][]int{}
	for _, a := range list {
		out[a.RuleID] = append(out[a.RuleID], int(a.TriggeredAt.Sub(base).Seconds()))
	}
	return out
}

func (h *harness) expect(id int64, want ...int) {
	h.t.Helper()
	got := h.fired()[id]
	if len(got) != len(want) {
		h.t.Fatalf("rule %d fired at %v, want %v", id, got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			h.t.Fatalf("rule %d fired at %v, want %v", id, got, want)
		}
	}
}

const (
	above   = `{"left":{"price":{}},"op":"gt","right":{"value":10}}`
	crosses = `{"left":{"price":{}},"op":"crosses_above","right":{"value":10}}`
)

func TestFiresOncePerTransitionAcrossRestart(t *testing.T) {
	h := newHarness(t, above, crosses)
	h.feed(tick(0, 11), tick(1, 12))
	h.expect(1, 0)
	h.expect(2) // no previous tick is not a crossing

	h.restart()
	h.feed(tick(2, 13))
	h.expect(1, 0) // still true: no repeat

	h.feed(tick(3, 9))
	h.restart()
	h.feed(tick(4, 11)) // the previous price survived the restart
	h.expect(1, 0, 4)
	h.expect(2, 4)
}

func TestIndicatorOnClosedCandlesSurvivesRestart(t *testing.T) {
	h := newHarness(t, `{"left":{"indicator":{"name":"sma","interval":"1min","time_period":2}},"op":"gt","right":{"value":10}}`)
	h.feed(tick(0, 20), tick(60, 20))
	h.expect(1) // one closed candle only
	h.feed(tick(120, 20))
	h.expect(1, 120)
	h.restart()
	h.feed(tick(121, 20), tick(180, 20))
	h.expect(1, 120) // unknown data must not re-arm the rule
}

func TestOutOfOrderBatchAppliesNothing(t *testing.T) {
	h := newHarness(t, above)
	h.feed(tick(10, 5))
	err := h.engine.Apply(context.Background(), []service.Tick{tick(11, 50), tick(9, 50)})
	var order *service.OrderError
	if !errors.As(err, &order) || order.Index != 1 {
		t.Fatalf("got %v, want an order error for tick 1", err)
	}
	h.expect(1)
	h.feed(tick(11, 5))
}

// Splitting the same ticks into different batches, with restarts in between,
// must not change what fires.
func TestBatchingAndRestartsDoNotChangeAlerts(t *testing.T) {
	conditions := []string{
		above, crosses,
		`{"left":{"price":{}},"op":"crosses_below","right":{"indicator":{"name":"ema","interval":"1min","time_period":3}}}`,
		`{"any":[{"left":{"indicator":{"name":"rsi","interval":"1min","time_period":3}},"op":"lt","right":{"value":30}},
			{"all":[{"left":{"price":{}},"op":"gte","right":{"value":12}},
			{"left":{"indicator":{"name":"roc","interval":"1min","time_period":2}},"op":"gt","right":{"value":0}}]}]}`,
	}
	var ticks []service.Tick
	price, seed := 10.0, 7
	for i := range 600 {
		seed = (seed*1103515245 + 12345) % (1 << 31)
		price += float64(seed%9-4) * 0.25
		ticks = append(ticks, tick(i*7, max(price, 1)))
	}

	whole := newHarness(t, conditions...)
	whole.feed(ticks...)
	want := whole.fired()

	split := newHarness(t, conditions...)
	for i := 0; i < len(ticks); {
		n := min(1+i%13, len(ticks)-i)
		split.feed(ticks[i : i+n]...)
		i += n
		if i%5 == 0 {
			split.restart()
		}
	}
	for _, r := range split.rules {
		split.expect(r.ID, want[r.ID]...)
		if len(want[r.ID]) == 0 {
			t.Errorf("rule %d never fired: the test is too weak", r.ID)
		}
	}
}

func TestIndicatorCrossingFiresOnlyOnTheClosingTick(t *testing.T) {
	h := newHarness(t, `{"left":{"indicator":{"name":"sma","interval":"1min","time_period":1}},"op":"crosses_above","right":{"value":10}}`)
	h.feed(tick(0, 9), tick(60, 12)) // closes 9
	h.expect(1)
	h.feed(tick(61, 13), tick(120, 14)) // closes 13: the crossing
	h.feed(tick(121, 14), tick(180, 15))
	h.expect(1, 120)
}

func TestLiveAlertsUseArrivalTimeAndOldMinutesCorrectCandles(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	r, err := rule.New("u", "live", []string{"X/USD"},
		json.RawMessage(`{"left":{"indicator":{"name":"sma","interval":"1min","time_period":1}},"op":"gt","right":{"value":100}}`))
	if err != nil {
		t.Fatal(err)
	}
	r.ID = 1
	if err := h.engine.AddRule(ctx, r); err != nil {
		t.Fatal(err)
	}
	if err := h.engine.Backfill(ctx, service.Series{Symbol: "X/USD", Interval: "1min"}, nil, nil); err != nil {
		t.Fatal(err)
	}
	live := func(arrival, minute int, price float64) {
		t.Helper()
		err := h.engine.ApplyLive(ctx, service.Tick{Symbol: "X/USD", Price: price,
			At: base.Add(time.Duration(arrival) * time.Second), Minute: base.Add(time.Duration(minute) * time.Second)})
		if err != nil {
			t.Fatal(err)
		}
	}

	live(1, 0, 10)
	live(61, 60, 10) // closes minute 0 at 10
	live(62, 0, 200) // corrects it to 200; not a new price
	h.expect(1)
	live(63, 60, 10)
	h.expect(1, 63)
}
