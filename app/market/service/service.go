// Package service turns provider responses into candles, indicator series and
// fundamental values, caching each so that credits are spent once.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"alertengine/app/market/indicator"
	"alertengine/app/market/twelvedata"
	"alertengine/app/rule/condition"
)

const (
	dailyOutputSize    = "1000"
	intradayOutputSize = "1000"
	candleTTL          = 30 * time.Minute
	fieldTTL           = 6 * time.Hour
	errorTTL           = time.Hour
	sweepEvery         = 10 * time.Minute
	newsTTL            = 4 * time.Minute
	newsOutputSize     = "10"
)

// Fetcher is the part of the provider client the service needs.
type Fetcher interface {
	Get(ctx context.Context, endpoint string, params url.Values) ([]byte, error)
}

// Bar is the close of one candle.
type Bar struct {
	Time  time.Time // start of the candle, UTC
	Close float64
}

type entry struct {
	value   any
	err     error
	expires time.Time
}

// Service reads market data through a cache.
type Service struct {
	fetcher Fetcher
	now     func() time.Time
	group   singleflight.Group

	mu    sync.Mutex
	cache map[string]entry
	swept time.Time
}

// New returns a service on top of fetcher.
func New(fetcher Fetcher) *Service {
	return &Service{fetcher: fetcher, now: time.Now, cache: map[string]entry{}}
}

// cached returns the cached value of key or loads it once, however many
// callers ask at the same time. "No data" answers are cached as well.
func cached[T any](s *Service, key string, ttl time.Duration, load func() (T, error)) (T, error) {
	s.mu.Lock()
	e, ok := s.cache[key]
	s.mu.Unlock()
	if !ok || !s.now().Before(e.expires) {
		result, _, _ := s.group.Do(key, func() (any, error) {
			v, err := load()
			fresh := entry{value: v, err: err, expires: s.expiry(ttl)}
			switch {
			case twelvedata.IsNoData(err):
				fresh.expires = s.expiry(errorTTL)
			case err != nil:
				return fresh, nil // temporary failure: do not remember it
			}
			s.mu.Lock()
			s.cache[key] = fresh
			s.sweep()
			s.mu.Unlock()
			return fresh, nil
		})
		e = result.(entry)
	}
	v, _ := e.value.(T)
	return v, e.err
}

// sweep drops expired entries now and then, so symbols nobody asks about any
// more do not stay in memory. The caller holds s.mu.
func (s *Service) sweep() {
	now := s.now()
	if now.Sub(s.swept) < sweepEvery {
		return
	}
	s.swept = now
	maps.DeleteFunc(s.cache, func(_ string, e entry) bool { return !now.Before(e.expires) })
}

// expiry never lets an entry outlive the UTC day, when a new candle closes.
func (s *Service) expiry(ttl time.Duration) time.Time {
	now := s.now().UTC()
	midnight := now.Truncate(24 * time.Hour).Add(24*time.Hour + time.Minute)
	if end := now.Add(ttl); end.Before(midnight) {
		return end
	}
	return midnight
}

type series struct {
	Meta struct {
		Zone string `json:"exchange_timezone"`
		Type string `json:"type"`
	} `json:"meta"`
	Values []map[string]string `json:"values"`
}

func (s *Service) series(ctx context.Context, endpoint string, params url.Values) (*series, error) {
	body, err := s.fetcher.Get(ctx, endpoint, params)
	if err != nil {
		return nil, err
	}
	var out series
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode %s: %w", endpoint, err)
	}
	return &out, nil
}

func parseTime(text string) (time.Time, error) {
	if len(text) == len(time.DateOnly) {
		return time.Parse(time.DateOnly, text)
	}
	return time.Parse(time.DateTime, text)
}

// openDay returns the date of the daily candle that is still forming, so that
// it can be left out.
func openDay(zone, kind string, now time.Time) time.Time {
	today := func(t time.Time) time.Time { return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC) }
	if strings.Contains(kind, "Currency") {
		return today(now.UTC())
	}
	location, err := time.LoadLocation(zone)
	if err != nil {
		return today(now.UTC())
	}
	local := now.In(location)
	// Half an hour after the close, today's candle of an exchange is final.
	if local.Hour()*60+local.Minute() >= 16*60+30 {
		return today(local).AddDate(0, 0, 1)
	}
	return today(local)
}

// DailyCloses returns the closed daily candles of a symbol, oldest first.
func (s *Service) DailyCloses(ctx context.Context, symbol string) ([]Bar, error) {
	return cached(s, "daily|"+symbol, candleTTL, func() ([]Bar, error) {
		raw, err := s.series(ctx, "time_series", url.Values{
			"symbol": {symbol}, "interval": {indicator.Daily}, "outputsize": {dailyOutputSize}, "order": {"asc"},
		})
		if err != nil {
			return nil, err
		}
		open := openDay(raw.Meta.Zone, raw.Meta.Type, s.now())
		bars, err := toBars(raw.Values)
		return slices.DeleteFunc(bars, func(b Bar) bool { return !b.Time.Before(open) }), err
	})
}

// Intraday returns recent candles for warm-up: the closed ones and, if the
// provider sent it, the forming one. It is not cached: the result is stored.
func (s *Service) Intraday(ctx context.Context, symbol, interval string, length time.Duration) ([]Bar, *Bar, error) {
	raw, err := s.series(ctx, "time_series", url.Values{
		"symbol": {symbol}, "interval": {interval}, "outputsize": {intradayOutputSize},
		"order": {"asc"}, "timezone": {"UTC"},
	})
	if err != nil {
		return nil, nil, err
	}
	bars, err := toBars(raw.Values)
	if err != nil || len(bars) == 0 {
		return nil, nil, err
	}
	if last := bars[len(bars)-1]; last.Time.Add(length).After(s.now()) {
		return bars[:len(bars)-1], &last, nil
	}
	return bars, nil, nil
}

func toBars(values []map[string]string) ([]Bar, error) {
	bars := make([]Bar, 0, len(values))
	for _, v := range values {
		at, err := parseTime(v["datetime"])
		if err != nil {
			return nil, fmt.Errorf("candle time: %w", err)
		}
		price, err := strconv.ParseFloat(v["close"], 64)
		if err != nil {
			return nil, fmt.Errorf("candle close: %w", err)
		}
		bars = append(bars, Bar{Time: at, Close: price})
	}
	slices.SortFunc(bars, func(a, b Bar) int { return a.Time.Compare(b.Time) })
	return bars, nil
}

// NewsItem is one press release.
type NewsItem struct {
	ID    string
	Time  time.Time
	Title string
	Body  string
}

// News returns the latest press releases of a symbol.
func (s *Service) News(ctx context.Context, symbol string) ([]NewsItem, error) {
	return cached(s, "news|"+symbol, newsTTL, func() ([]NewsItem, error) {
		body, err := s.fetcher.Get(ctx, "press_releases", url.Values{"symbol": {symbol}, "outputsize": {newsOutputSize}})
		if err != nil {
			return nil, err
		}
		var raw struct {
			Releases []struct {
				ID       string    `json:"id"`
				Datetime time.Time `json:"datetime"`
				Title    string    `json:"title"`
				Body     string    `json:"body"`
			} `json:"press_releases"`
		}
		if err := json.Unmarshal(body, &raw); err != nil {
			return nil, fmt.Errorf("decode press releases: %w", err)
		}
		items := make([]NewsItem, len(raw.Releases))
		for i, r := range raw.Releases {
			items[i] = NewsItem{ID: r.ID, Time: r.Datetime.UTC(), Title: r.Title, Body: r.Body}
		}
		return items, nil
	})
}

// RemoteSeries returns a daily indicator computed by the provider, by date.
func (s *Service) RemoteSeries(ctx context.Context, symbol string, spec indicator.Spec) (map[time.Time]float64, error) {
	key := strings.Join([]string{"remote", symbol, spec.Name, spec.Output, spec.Extra}, "|")
	return cached(s, key, candleTTL, func() (map[time.Time]float64, error) {
		params, err := url.ParseQuery(spec.Extra)
		if err != nil {
			return nil, fmt.Errorf("indicator parameters: %w", err)
		}
		params.Set("symbol", symbol)
		params.Set("interval", indicator.Daily)
		params.Set("outputsize", dailyOutputSize)
		raw, err := s.series(ctx, spec.Name, params)
		if err != nil {
			return nil, err
		}
		out := make(map[time.Time]float64, len(raw.Values))
		for _, row := range raw.Values {
			at, err := parseTime(row["datetime"])
			if err != nil {
				return nil, fmt.Errorf("indicator time: %w", err)
			}
			if v, err := strconv.ParseFloat(row[outputColumn(row, spec)], 64); err == nil {
				out[at] = v
			}
		}
		return out, nil
	})
}

// mainColumn is the default line of indicators whose response has several and
// none named after the indicator.
var mainColumn = map[string]string{
	"aroon": "aroon_up", "ichimoku": "tenkan_sen", "keltner": "middle_line",
	"stoch": "slow_k", "stochf": "fast_k", "stochrsi": "k",
}

func outputColumn(row map[string]string, spec indicator.Spec) string {
	if spec.Output != "" {
		return spec.Output
	}
	for _, name := range []string{spec.Name, mainColumn[spec.Name]} {
		if _, ok := row[name]; ok {
			return name
		}
	}
	for _, key := range slices.Sorted(maps.Keys(row)) {
		if key != "datetime" {
			return key
		}
	}
	return ""
}

// routes lists the endpoints whose URL differs from their name in a path.
var routes = map[string]string{"analyst_ratings": "analyst_ratings/us_equities"}

// Field reads a value such as "earnings.earnings.0.surprise_prc". A path that
// does not exist is Absent; a failed request is returned as an error.
func (s *Service) Field(ctx context.Context, symbol, path string) (float64, condition.Status, error) {
	endpoint, rest, _ := strings.Cut(path, ".")
	document, err := cached(s, "field|"+symbol+"|"+endpoint, fieldTTL, func() (any, error) {
		route := endpoint
		if sub, ok := routes[endpoint]; ok {
			route = sub
		}
		body, err := s.fetcher.Get(ctx, route, url.Values{"symbol": {symbol}})
		if err != nil {
			return nil, err
		}
		var out any
		if err := json.Unmarshal(body, &out); err != nil {
			return nil, fmt.Errorf("decode %s: %w", endpoint, err)
		}
		return out, nil
	})
	var api *twelvedata.APIError
	switch {
	case twelvedata.IsNoData(err):
		return 0, condition.Absent, nil
	case errors.As(err, &api):
		return 0, condition.Unknown, api
	case err != nil:
		return 0, condition.Unknown, err
	}
	// Most paths follow the endpoint name (earnings.earnings.0), but the task
	// also writes statistics.valuations_metrics, where the name is the key that
	// wraps the response.
	for _, candidate := range []string{rest, path} {
		if v, ok := lookup(document, candidate); ok {
			return v, condition.Known, nil
		}
	}
	return 0, condition.Absent, nil
}

func lookup(document any, path string) (float64, bool) {
	for part := range strings.SplitSeq(path, ".") {
		switch node := document.(type) {
		case map[string]any:
			document = node[part]
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(node) {
				return 0, false
			}
			document = node[i]
		default:
			return 0, false
		}
	}
	switch v := document.(type) {
	case float64:
		return v, true
	case string:
		n, err := strconv.ParseFloat(v, 64)
		return n, err == nil
	}
	return 0, false
}
