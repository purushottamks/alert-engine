// Package twelvedata is the REST client of the data provider. Every request is
// paid from a per-minute credit budget.
package twelvedata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sync"
	"time"
)

const (
	defaultBaseURL = "https://api.twelvedata.com"
	maxBody        = 16 << 20
)

// APIError is an error reported by the provider.
type APIError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *APIError) Error() string { return fmt.Sprintf("twelvedata %d: %s", e.Code, e.Message) }

// IsNoData reports whether the provider has nothing for the request, as
// opposed to a temporary failure.
func IsNoData(err error) bool {
	var api *APIError
	return errors.As(err, &api) && (api.Code == http.StatusBadRequest || api.Code == http.StatusNotFound)
}

// Limiter spends at most capacity credits per calendar minute.
type Limiter struct {
	mu       sync.Mutex
	capacity int
	used     int
	window   time.Time
	now      func() time.Time
}

// NewLimiter returns a limiter with a budget of capacity credits per minute.
func NewLimiter(capacity int) *Limiter { return &Limiter{capacity: capacity, now: time.Now} }

// reserve takes one credit, or returns how long to wait for the next minute.
func (l *Limiter) reserve() time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if window := now.Truncate(time.Minute); window.After(l.window) {
		l.window, l.used = window, 0
	}
	if l.used < l.capacity {
		l.used++
		return 0
	}
	return l.window.Add(time.Minute + 200*time.Millisecond).Sub(now)
}

// Wait blocks until one credit is available.
func (l *Limiter) Wait(ctx context.Context) error {
	for {
		delay := l.reserve()
		if delay <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

// Exhaust marks the current minute as used up, after the provider said so.
func (l *Limiter) Exhaust() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.window, l.used = l.now().Truncate(time.Minute), l.capacity
}

// Client calls the REST API.
type Client struct {
	key     string
	baseURL string
	http    *http.Client
	limiter *Limiter
}

// New returns a client that spends at most creditsPerMinute.
func New(key string, creditsPerMinute int) *Client {
	return &Client{
		key:     key,
		baseURL: defaultBaseURL,
		http:    &http.Client{Timeout: 20 * time.Second},
		limiter: NewLimiter(creditsPerMinute),
	}
}

// Get requests an endpoint and returns its body. On 429 it waits for the next
// minute instead of retrying right away.
func (c *Client) Get(ctx context.Context, endpoint string, params url.Values) ([]byte, error) {
	if c.key == "" {
		return nil, errors.New("twelvedata: TWELVEDATA_API_KEY is not set")
	}
	for {
		if err := c.limiter.Wait(ctx); err != nil {
			return nil, fmt.Errorf("wait for credits: %w", err)
		}
		body, err := c.do(ctx, endpoint, params)
		var api *APIError
		if errors.As(err, &api) && api.Code == http.StatusTooManyRequests {
			slog.Warn("out of credits, waiting for the next minute", "endpoint", endpoint)
			c.limiter.Exhaust()
			continue
		}
		return body, err
	}
}

func (c *Client) do(ctx context.Context, endpoint string, params url.Values) ([]byte, error) {
	target := c.baseURL + "/" + url.PathEscape(endpoint) + "?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	// The key travels in a header so that it never appears in logged URLs.
	req.Header.Set("Authorization", "apikey "+c.key)
	res, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request %s: %w", endpoint, err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, maxBody))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", endpoint, err)
	}
	var status struct {
		APIError
		Status string `json:"status"`
	}
	if json.Unmarshal(body, &status) == nil && status.Status == "error" {
		return nil, &status.APIError
	}
	if res.StatusCode != http.StatusOK {
		return nil, &APIError{Code: res.StatusCode, Message: http.StatusText(res.StatusCode)}
	}
	return body, nil
}
