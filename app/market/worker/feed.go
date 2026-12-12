// Package worker streams live prices from the provider's WebSocket.
package worker

import (
	"context"
	"errors"
	"fmt"
	"hash/maphash"
	"log/slog"
	"math"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"

	engine "alertengine/app/engine/service"
)

const (
	feedURL      = "wss://ws.twelvedata.com/v1/quotes/price"
	heartbeat    = 10 * time.Second
	staleAfter   = 25 * time.Second // heartbeats are answered, so silence means a dead link
	lanes        = 8
	laneBuffer   = 1024
	subscribeMax = 100 // symbols per subscribe message
	gapLimit     = time.Minute
)

// Sink receives live ticks and says which symbols it needs.
type Sink interface {
	LiveSymbols() []string
	ApplyLive(ctx context.Context, t engine.Tick) error
	// Refill is called when the feed was away long enough to miss candles.
	Refill()
}

// Feed keeps one WebSocket connection subscribed to the needed symbols.
type Feed struct {
	key   string
	limit int
	sink  Sink
	seed  maphash.Seed

	lost time.Time // when the last connection ended; used by Run's goroutine only

	mu       sync.Mutex
	rejected map[string]bool // refused on this connection, so they take no slot
	dropped  int             // symbols over the limit at the last check
}

// NewFeed returns a feed that subscribes to at most limit symbols.
func NewFeed(key string, limit int, sink Sink) *Feed {
	return &Feed{key: key, limit: limit, sink: sink, seed: maphash.MakeSeed()}
}

// Run streams until ctx ends, reconnecting after every failure.
func (f *Feed) Run(ctx context.Context) {
	var queues [lanes]chan engine.Tick
	var wg sync.WaitGroup
	for i := range queues {
		// A symbol always uses the same lane, which keeps its ticks in order.
		queues[i] = make(chan engine.Tick, laneBuffer)
		wg.Go(func() { f.consume(ctx, queues[i]) })
	}
	defer wg.Wait()

	backoff := time.Second
	for ctx.Err() == nil {
		if len(f.sink.LiveSymbols()) == 0 {
			sleep(ctx, time.Second)
			continue
		}
		started := time.Now()
		err := f.session(ctx, queues[:])
		if ctx.Err() != nil {
			return
		}
		if f.lost.IsZero() || time.Since(started) > heartbeat {
			f.lost = time.Now()
		}
		if time.Since(started) > time.Minute {
			backoff = time.Second
		}
		slog.Warn("feed disconnected", "error", err, "retry_in", backoff)
		sleep(ctx, backoff)
		backoff = min(backoff*2, 10*time.Second)
	}
}

func (f *Feed) consume(ctx context.Context, queue <-chan engine.Tick) {
	for {
		select {
		case <-ctx.Done():
			return
		case t := <-queue:
			if err := f.sink.ApplyLive(ctx, t); err != nil && ctx.Err() == nil {
				slog.Error("apply live tick", "symbol", t.Symbol, "error", err)
			}
		}
	}
}

type event struct {
	Event     string  `json:"event"`
	Status    string  `json:"status"`
	Symbol    string  `json:"symbol"`
	Price     float64 `json:"price"`
	Timestamp float64 `json:"timestamp"`
	Fails     []struct {
		Symbol string `json:"symbol"`
	} `json:"fails"`
}

type command struct {
	Action string            `json:"action"`
	Params map[string]string `json:"params,omitempty"`
}

func (f *Feed) session(ctx context.Context, queues []chan engine.Tick) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	dialCtx, dialCancel := context.WithTimeout(ctx, 10*time.Second)
	defer dialCancel()
	conn, _, err := websocket.Dial(dialCtx, feedURL+"?apikey="+url.QueryEscape(f.key), nil)
	if err != nil {
		// The dial error quotes the URL, which contains the key.
		return fmt.Errorf("dial: %s", strings.ReplaceAll(err.Error(), url.QueryEscape(f.key), "REDACTED"))
	}
	defer func() { _ = conn.CloseNow() }()
	conn.SetReadLimit(1 << 20)
	slog.Info("feed connected")
	if !f.lost.IsZero() && time.Since(f.lost) > gapLimit {
		f.sink.Refill()
	}
	f.mu.Lock()
	f.rejected = map[string]bool{}
	f.mu.Unlock()

	writeErr := make(chan error, 1)
	go func() {
		writeErr <- f.maintain(ctx, conn)
		cancel()
	}()

	for {
		var e event
		readCtx, readCancel := context.WithTimeout(ctx, staleAfter)
		err := wsjson.Read(readCtx, conn, &e)
		readCancel()
		if err != nil {
			cancel()
			return errors.Join(fmt.Errorf("read: %w", err), <-writeErr)
		}
		switch {
		case e.Event == "price" && e.Price > 0 && e.Timestamp > 0:
			sec, frac := math.Modf(e.Timestamp)
			// The provider's timestamp is the minute the price belongs to; the
			// moment of the price is when the event arrives.
			t := engine.Tick{Symbol: e.Symbol, Price: e.Price, At: time.Now().UTC(), Minute: time.Unix(int64(sec), int64(frac*1e9)).UTC()}
			select {
			case queues[maphash.String(f.seed, t.Symbol)%uint64(len(queues))] <- t:
			case <-ctx.Done():
				return ctx.Err()
			}
		case e.Event == "subscribe-status" && len(e.Fails) > 0:
			for _, failed := range e.Fails {
				f.mu.Lock()
				f.rejected[failed.Symbol] = true
				f.mu.Unlock()
				slog.Warn("symbol not available on the feed", "symbol", failed.Symbol)
			}
		}
	}
}

// maintain subscribes new symbols, drops unused ones and sends heartbeats.
func (f *Feed) maintain(ctx context.Context, conn *websocket.Conn) error {
	subscribed := map[string]bool{}
	poll := time.NewTicker(time.Second)
	defer poll.Stop()
	beat := time.NewTicker(heartbeat)
	defer beat.Stop()
	for {
		if err := f.resubscribe(ctx, conn, subscribed); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return nil
		case <-beat.C:
			if err := wsjson.Write(ctx, conn, command{Action: "heartbeat"}); err != nil {
				return fmt.Errorf("heartbeat: %w", err)
			}
		case <-poll.C:
		}
	}
}

func (f *Feed) resubscribe(ctx context.Context, conn *websocket.Conn, subscribed map[string]bool) error {
	wanted := f.wanted()
	keep := make(map[string]bool, len(wanted))
	var added, removed []string
	for _, s := range wanted {
		keep[s] = true
		if !subscribed[s] {
			added = append(added, s)
		}
	}
	for s := range subscribed {
		if !keep[s] {
			removed = append(removed, s)
		}
	}
	for action, symbols := range map[string][]string{"subscribe": added, "unsubscribe": removed} {
		for len(symbols) > 0 {
			chunk := symbols[:min(len(symbols), subscribeMax)]
			symbols = symbols[len(chunk):]
			cmd := command{Action: action, Params: map[string]string{"symbols": strings.Join(chunk, ",")}}
			if err := wsjson.Write(ctx, conn, cmd); err != nil {
				return fmt.Errorf("%s: %w", action, err)
			}
			for _, s := range chunk {
				if action == "subscribe" {
					subscribed[s] = true
				} else {
					delete(subscribed, s)
				}
			}
		}
	}
	return nil
}

// wanted is what to subscribe: the live symbols that were not refused, up to
// the limit.
func (f *Feed) wanted() []string {
	symbols := f.sink.LiveSymbols()
	f.mu.Lock()
	defer f.mu.Unlock()
	symbols = slices.DeleteFunc(symbols, func(s string) bool { return f.rejected[s] })
	over := max(len(symbols)-f.limit, 0)
	if over != f.dropped {
		f.dropped = over
		if over > 0 {
			slog.Warn("over the feed's symbol limit, least watched symbols are not streamed", "limit", f.limit, "not_streamed", over)
		}
	}
	return symbols[:len(symbols)-over]
}

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}
