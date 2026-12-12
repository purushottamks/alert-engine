// Package condition parses rule conditions and evaluates them with three-valued
// logic. It is the single place where "does this rule fire" is decided: live
// ticks, eval ticks, daily candles and backtests all call Step.
package condition

import "alertengine/app/market/indicator"

// Status tells whether an operand has a value.
type Status uint8

const (
	// Unknown means the data is not available yet. It never changes the
	// state of a rule, so a restart or a warm-up cannot re-arm it.
	Unknown Status = iota
	Known
	// Absent means the data does not exist: every comparison with it is false.
	Absent
)

// Source supplies the market data of one symbol at one moment.
type Source interface {
	Price() (float64, bool)
	Indicator(indicator.Spec) (float64, bool)
	Field(path string) (float64, Status)
}

type truth uint8

const (
	unknown truth = iota
	no
	yes
)

func truthOf(b bool) truth {
	if b {
		return yes
	}
	return no
}

type pair struct {
	left, right float64
	known       bool
}

// State is what a condition remembers about one symbol between observations.
type State struct {
	// Active is true while the condition has held without turning false.
	Active bool
	prev   []pair
}

// Condition is a compiled, immutable rule condition.
type Condition struct {
	root   node
	leaves int
	needs  Needs
}

// Needs lists the data a condition reads.
type Needs struct {
	Indicators []indicator.Spec
	Fields     []string
	// News is set when the rule is about press releases, not market values.
	News *News
}

// Needs returns the data requirements of the condition.
func (c *Condition) Needs() Needs { return c.needs }

// Values are the operand values at the moment of an observation.
type Values map[string]any

// Step observes src, updates st and reports whether the condition has just
// become true.
func (c *Condition) Step(src Source, st *State) bool {
	switch c.observe(src, st) {
	case yes:
		fired := !st.Active
		st.Active = true
		return fired
	case no:
		st.Active = false
	}
	return false
}

// Prime records src as the previous observation without changing whether the
// condition is active. It is used for new rules and after a restart.
func (c *Condition) Prime(src Source, st *State) { c.observe(src, st) }

func (c *Condition) observe(src Source, st *State) truth {
	if st.prev == nil {
		st.prev = make([]pair, c.leaves)
	}
	return c.root.eval(src, st.prev)
}

// Values collects the operand values of src, for alert payloads.
func (c *Condition) Values(src Source) Values {
	out := make(Values, c.leaves)
	c.root.collect(src, out)
	return out
}

type node interface {
	// eval must visit every child so that all previous values stay current.
	eval(src Source, prev []pair) truth
	collect(src Source, out Values)
}

type group struct {
	children []node
	// decisive is the child result that settles the group: no for all,
	// yes for any.
	decisive truth
}

func (g *group) eval(src Source, prev []pair) truth {
	decided, sawUnknown := false, false
	for _, child := range g.children {
		switch child.eval(src, prev) {
		case g.decisive:
			decided = true
		case unknown:
			sawUnknown = true
		}
	}
	switch {
	case decided:
		return g.decisive
	case sawUnknown:
		return unknown
	case g.decisive == no:
		return yes
	}
	return no
}

func (g *group) collect(src Source, out Values) {
	for _, child := range g.children {
		child.collect(src, out)
	}
}

type comparison struct {
	left, right operand
	op          operator
	slot        int
}

func (c *comparison) eval(src Source, prev []pair) truth {
	l, ls := c.left.value(src)
	r, rs := c.right.value(src)
	before := prev[c.slot]
	prev[c.slot] = pair{left: l, right: r, known: ls == Known && rs == Known}
	switch {
	case ls == Absent || rs == Absent:
		return no
	case ls == Unknown || rs == Unknown:
		return unknown
	}
	return c.op(before, l, r)
}

func (c *comparison) collect(src Source, out Values) {
	for _, o := range [...]operand{c.left, c.right} {
		if label := o.label(); label != "" {
			if v, s := o.value(src); s == Known {
				out[label] = v
			}
		}
	}
}
