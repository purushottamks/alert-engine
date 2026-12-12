package indicator

import (
	"math"
	"slices"
)

// Calculator consumes closed candle prices one at a time and yields the value
// of one indicator output. Update and Value are O(1) except for the windowed
// indicators, which are O(period).
type Calculator interface {
	Update(close float64)
	// Value returns false until enough candles have been seen.
	Value() (float64, bool)
}

// New builds the calculator for a local indicator spec.
func New(s Spec) (Calculator, bool) {
	switch s.Name {
	case "sma":
		return &sma{w: newWindow(s.Period)}, true
	case "ema":
		return &emaCalc{newEMA(s.Period)}, true
	case "rsi":
		return &rsi{period: s.Period}, true
	case "roc":
		return &roc{w: newWindow(s.Period + 1)}, true
	case "macd":
		return &macd{
			output: s.Output, fast: newEMA(s.Fast), slow: newEMA(s.Slow), signal: newEMA(s.Signal),
			// TA-Lib starts both averages on the same candle.
			skip: max(s.Slow-s.Fast, 0),
		}, true
	case "bbands":
		return &bbands{output: s.Output, sd: s.SD, w: newWindow(s.Period)}, true
	}
	return nil, false
}

// window keeps the last n values in a ring buffer.
type window struct {
	buf  []float64
	next int
	full bool
}

func newWindow(n int) window { return window{buf: make([]float64, max(n, 1))} }

func (w *window) push(v float64) {
	w.buf[w.next] = v
	w.next++
	if w.next == len(w.buf) {
		w.next, w.full = 0, true
	}
}

// oldest is valid only when the window is full.
func (w *window) oldest() float64 { return w.buf[w.next] }

func (w *window) newest() float64 {
	return w.buf[(w.next+len(w.buf)-1)%len(w.buf)]
}

// mean sums on demand, which avoids the drift of a running sum.
func (w *window) mean() float64 {
	sum := 0.0
	for _, v := range w.buf {
		sum += v
	}
	return sum / float64(len(w.buf))
}

type sma struct{ w window }

func (c *sma) Update(v float64) { c.w.push(v) }

func (c *sma) Value() (float64, bool) {
	if !c.w.full {
		return 0, false
	}
	return c.w.mean(), true
}

// ema is seeded with the simple mean of its first period values.
type ema struct {
	period, seen int
	value        float64
}

func newEMA(period int) ema { return ema{period: max(period, 1)} }

func (e *ema) update(v float64) {
	e.seen++
	switch {
	case e.seen < e.period:
		e.value += v
	case e.seen == e.period:
		e.value = (e.value + v) / float64(e.period)
	default:
		e.value += (v - e.value) * 2 / float64(e.period+1)
	}
}

func (e *ema) ready() bool { return e.seen >= e.period }

type emaCalc struct{ e ema }

func (c *emaCalc) Update(v float64)       { c.e.update(v) }
func (c *emaCalc) Value() (float64, bool) { return c.e.value, c.e.ready() }

// rsi uses Wilder's smoothing.
type rsi struct {
	period, changes  int
	prev, gain, loss float64
	started          bool
}

func (c *rsi) Update(v float64) {
	if !c.started {
		c.prev, c.started = v, true
		return
	}
	up, down := math.Max(v-c.prev, 0), math.Max(c.prev-v, 0)
	c.prev = v
	c.changes++
	n := float64(c.period)
	switch {
	case c.changes < c.period:
		c.gain += up
		c.loss += down
	case c.changes == c.period:
		c.gain = (c.gain + up) / n
		c.loss = (c.loss + down) / n
	default:
		c.gain = (c.gain*(n-1) + up) / n
		c.loss = (c.loss*(n-1) + down) / n
	}
}

func (c *rsi) Value() (float64, bool) {
	if c.changes < c.period {
		return 0, false
	}
	if c.gain+c.loss == 0 {
		return 0, true
	}
	return 100 * c.gain / (c.gain + c.loss), true
}

// roc is the percentage change over period candles.
type roc struct{ w window }

func (c *roc) Update(v float64) { c.w.push(v) }

func (c *roc) Value() (float64, bool) {
	if !c.w.full || c.w.oldest() == 0 {
		return 0, false
	}
	return (c.w.newest()/c.w.oldest() - 1) * 100, true
}

type macd struct {
	output             string
	fast, slow, signal ema
	skip               int
}

func (c *macd) Update(v float64) {
	c.slow.update(v)
	if c.skip > 0 {
		c.skip--
		return
	}
	c.fast.update(v)
	if c.fast.ready() && c.slow.ready() {
		c.signal.update(c.fast.value - c.slow.value)
	}
}

func (c *macd) Value() (float64, bool) {
	if !c.signal.ready() {
		return 0, false
	}
	line := c.fast.value - c.slow.value
	switch c.output {
	case "macd_signal":
		return c.signal.value, true
	case "macd_hist":
		return line - c.signal.value, true
	}
	return line, true
}

// bbands uses a simple moving average and the population standard deviation.
type bbands struct {
	output string
	sd     float64
	w      window
}

func (c *bbands) Update(v float64) { c.w.push(v) }

func (c *bbands) Value() (float64, bool) {
	if !c.w.full {
		return 0, false
	}
	mean := c.w.mean()
	if c.output == "middle_band" {
		return mean, true
	}
	sum := 0.0
	for _, v := range c.w.buf {
		sum += (v - mean) * (v - mean)
	}
	band := c.sd * math.Sqrt(sum/float64(len(c.w.buf)))
	if c.output == "lower_band" {
		return mean - band, true
	}
	return mean + band, true
}

// Series computes the value of a local indicator after each close. Entries are
// NaN while there is not enough history.
func Series(s Spec, closes []float64) []float64 {
	calc, ok := New(s)
	out := slices.Repeat([]float64{math.NaN()}, len(closes))
	if !ok {
		return out
	}
	for i, c := range closes {
		calc.Update(c)
		if v, ready := calc.Value(); ready {
			out[i] = v
		}
	}
	return out
}
