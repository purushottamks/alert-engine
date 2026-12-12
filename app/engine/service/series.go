package service

import (
	"cmp"
	"slices"
	"time"

	"alertengine/app/market/indicator"
)

// maxCandles bounds the history kept per series. It is far more than any
// indicator needs to converge.
const maxCandles = 1000

// intervalLength lists the candle intervals built from ticks.
var intervalLength = map[string]int64{
	"1min":          int64(time.Minute / time.Second),
	"5min":          int64(5 * time.Minute / time.Second),
	"15min":         int64(15 * time.Minute / time.Second),
	"30min":         int64(30 * time.Minute / time.Second),
	"1h":            int64(time.Hour / time.Second),
	indicator.Daily: int64(24 * time.Hour / time.Second),
}

// Candle is the close of one interval starting at Start (unix seconds).
type Candle struct {
	Start int64
	Close float64
}

// series builds the candles of one interval from ticks and feeds the
// indicators each candle once, when it closes.
type series struct {
	length  int64
	closed  []Candle
	open    Candle
	hasOpen bool
	// ready is false while a live symbol still waits for its warm-up history.
	ready bool
	calcs map[indicator.Spec]indicator.Calculator
}

func newSeries(length int64, ready bool) *series {
	return &series{length: length, ready: ready, calcs: map[indicator.Spec]indicator.Calculator{}}
}

func (s *series) bucket(at time.Time) int64 {
	sec := at.Unix()
	return sec - sec%s.length
}

// add applies a tick and returns the candle it closed, if any.
func (s *series) add(at time.Time, price float64) (Candle, bool) {
	start := s.bucket(at)
	var done Candle
	closed := s.hasOpen && start > s.open.Start
	if closed {
		done = s.open
		s.push(done)
	}
	s.open, s.hasOpen = Candle{Start: start, Close: price}, true
	return done, closed
}

// correct replaces the close of a finished candle with a late price of its last
// minute; earlier minutes of a longer candle do not decide its close.
func (s *series) correct(at time.Time, price float64) (Candle, bool) {
	start := s.bucket(at)
	if at.Truncate(time.Minute).Unix() != start+s.length-60 && s.length > 60 {
		return Candle{}, false
	}
	i, found := slices.BinarySearchFunc(s.closed, start, func(c Candle, t int64) int { return cmp.Compare(c.Start, t) })
	if !found {
		return Candle{}, false
	}
	s.closed[i].Close = price
	s.rebuild()
	return s.closed[i], true
}

func (s *series) push(c Candle) {
	s.closed = append(s.closed, c)
	// Trim in bulk so that the copy is amortized over many candles.
	if len(s.closed) >= maxCandles*2 {
		s.closed = append(s.closed[:0], s.closed[len(s.closed)-maxCandles:]...)
	}
	for _, c2 := range s.calcs {
		c2.Update(c.Close)
	}
}

// track starts computing an indicator, replaying the history.
func (s *series) track(spec indicator.Spec) {
	if _, ok := s.calcs[spec]; ok {
		return
	}
	calc, ok := indicator.New(spec)
	if !ok {
		return // remote indicators have no tick-driven form
	}
	for _, c := range s.closed {
		calc.Update(c.Close)
	}
	s.calcs[spec] = calc
}

// rebuild recomputes every indicator after the history changed.
func (s *series) rebuild() {
	specs := make([]indicator.Spec, 0, len(s.calcs))
	for spec := range s.calcs {
		specs = append(specs, spec)
	}
	clear(s.calcs)
	for _, spec := range specs {
		s.track(spec)
	}
}

// IntervalLength returns the duration of a candle interval.
func IntervalLength(interval string) time.Duration {
	return time.Duration(intervalLength[interval]) * time.Second
}
