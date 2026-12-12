// Package record holds what the evaluators persist: the tick pipeline and the
// daily and news jobs all produce these, and the engine repository writes them.
package record

import (
	"time"

	"alertengine/app/alert"
)

// Tick is the latest observed price of a symbol.
type Tick struct {
	Symbol string
	At     time.Time
	Price  float64
}

// Candle is the close of one interval, open or finished.
type Candle struct {
	Symbol   string
	Interval string
	Start    int64 // unix seconds
	Close    float64
}

// RuleState is the edge-detection state of one rule on one symbol.
type RuleState struct {
	RuleID int64
	Symbol string
	Active bool
	Seq    int64
	Cursor int64 // last evaluated daily candle, unix seconds
}

// Changes is everything to commit atomically.
type Changes struct {
	Ticks   []Tick
	Candles []Candle
	States  []RuleState
	Alerts  []alert.Alert
}

// Empty reports whether there is nothing to write.
func (c *Changes) Empty() bool {
	return len(c.Ticks)+len(c.Candles)+len(c.States)+len(c.Alerts) == 0
}
