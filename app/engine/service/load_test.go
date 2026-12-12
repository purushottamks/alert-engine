package service_test

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"

	"alertengine/app/engine/repository"
	"alertengine/app/engine/service"
	"alertengine/app/platform/database"
	"alertengine/app/rule"
)

// TestLoad feeds live ticks to hundreds of users' rules and reports how long a
// tick takes. Run with -v to see the numbers.
func TestLoad(t *testing.T) {
	if testing.Short() {
		t.Skip("load test")
	}
	const symbols, rules, ticks = 500, 5000, 50000
	ctx := context.Background()
	db, err := database.Open(ctx, filepath.Join(t.TempDir(), "load.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	engine := service.New(repository.New(db))

	name := func(i int) string { return fmt.Sprintf("SYM%03d/USD", i%symbols) }
	for i := range rules {
		cond := fmt.Sprintf(`{"all":[{"left":{"price":{}},"op":"crosses_above","right":{"value":%d}},
			{"left":{"indicator":{"name":"rsi","interval":"1min","time_period":14}},"op":"lt","right":{"value":90}}]}`, 90+i%20)
		r, err := rule.New(fmt.Sprintf("user%d", i%300), "load", []string{name(i)}, json.RawMessage(cond))
		if err != nil {
			t.Fatal(err)
		}
		r.ID = int64(i + 1)
		if err := engine.AddRule(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	took := make([]time.Duration, ticks)
	start := time.Now()
	for i := range ticks {
		tick := service.Tick{Symbol: name(i), Price: 80 + float64((i*7)%40), At: base.Add(time.Duration(i) * 5 * time.Millisecond)}
		began := time.Now()
		if err := engine.ApplyLive(ctx, tick); err != nil {
			t.Fatal(err)
		}
		took[i] = time.Since(began)
		if i%10000 == 9999 {
			began = time.Now()
			if err := engine.Flush(ctx); err != nil {
				t.Fatal(err)
			}
			t.Logf("flush of %d symbols: %v", symbols, time.Since(began))
		}
	}
	total := time.Since(start)
	slices.Sort(took)
	var memory runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&memory)
	t.Logf("%d rules, %d symbols: %.0f ticks/s, p50 %v, p99 %v, max %v, heap %d MB",
		rules, symbols, ticks/total.Seconds(), took[ticks/2], took[ticks*99/100], took[ticks-1], memory.HeapAlloc>>20)
	runtime.KeepAlive(engine)
}

// TestLoadFiring is the expensive case: every tick flips the rules of its
// symbol, so half of the ticks write an alert for each of them.
func TestLoadFiring(t *testing.T) {
	if testing.Short() {
		t.Skip("load test")
	}
	const symbols, rules, ticks = 500, 5000, 10000
	ctx := context.Background()
	db, err := database.Open(ctx, filepath.Join(t.TempDir(), "firing.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	engine := service.New(repository.New(db))

	name := func(i int) string { return fmt.Sprintf("SYM%03d/USD", i%symbols) }
	for i := range rules {
		r, err := rule.New(fmt.Sprintf("user%d", i%300), "load", []string{name(i)},
			json.RawMessage(`{"left":{"price":{}},"op":"gt","right":{"value":100}}`))
		if err != nil {
			t.Fatal(err)
		}
		r.ID = int64(i + 1)
		if err := engine.AddRule(ctx, r); err != nil {
			t.Fatal(err)
		}
	}

	took := make([]time.Duration, ticks)
	start := time.Now()
	for i := range ticks {
		price := 90.0
		if (i/symbols)%2 == 1 {
			price = 110
		}
		began := time.Now()
		tick := service.Tick{Symbol: name(i), Price: price, At: base.Add(time.Duration(i) * 5 * time.Millisecond)}
		if err := engine.ApplyLive(ctx, tick); err != nil {
			t.Fatal(err)
		}
		took[i] = time.Since(began)
	}
	total := time.Since(start)
	slices.Sort(took)
	var alerts int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM alerts`).Scan(&alerts); err != nil {
		t.Fatal(err)
	}
	if alerts != rules*ticks/symbols/2 {
		t.Fatalf("%d alerts, want %d", alerts, rules*ticks/symbols/2)
	}
	t.Logf("%d alerts written: %.0f ticks/s, %.0f alerts/s, p50 %v, p99 %v, max %v",
		alerts, ticks/total.Seconds(), float64(alerts)/total.Seconds(), took[ticks/2], took[ticks*99/100], took[ticks-1])
}
