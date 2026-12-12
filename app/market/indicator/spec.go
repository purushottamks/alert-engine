// Package indicator describes technical indicators and computes the price-based
// ones incrementally, following the TA-Lib conventions.
package indicator

import (
	"fmt"
	"strings"
)

// Daily is the interval of daily rules.
const Daily = "1day"

// Spec identifies one output series of an indicator. It is comparable, so it
// can be used as a map key and shared between rules.
type Spec struct {
	Name     string
	Interval string
	Output   string // which of several result lines: macd_signal, upper_band, ...
	Period   int
	Fast     int
	Slow     int
	Signal   int
	SD       float64
	// Extra holds the canonical query string of an indicator that is not
	// computed locally and is therefore only available on daily candles.
	Extra string
}

// local lists the indicators computed by the engine and their output lines.
// The first output is the default.
var local = map[string][]string{
	"sma":    {"sma"},
	"ema":    {"ema"},
	"rsi":    {"rsi"},
	"roc":    {"roc"},
	"macd":   {"macd", "macd_signal", "macd_hist"},
	"bbands": {"upper_band", "middle_band", "lower_band"},
}

// IsLocal reports whether the engine computes the named indicator itself.
func IsLocal(name string) bool {
	_, ok := local[name]
	return ok
}

// Outputs returns the result lines of a local indicator.
func Outputs(name string) []string { return local[name] }

// Label is a short human-readable name used in alert values.
func (s Spec) Label() string {
	parts := []string{s.Output, s.Interval}
	if s.Output == "" {
		parts[0] = s.Name
	}
	switch {
	case s.Name == "macd":
		parts = append(parts, fmt.Sprintf("%d_%d_%d", s.Fast, s.Slow, s.Signal))
	case s.Period > 0:
		parts = append(parts, fmt.Sprint(s.Period))
	}
	return strings.Join(parts, "_")
}
