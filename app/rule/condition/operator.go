package condition

// operator compares the current operand values, optionally with the previous
// observation. To add an operator, add one entry to operators.
type operator func(prev pair, left, right float64) truth

var operators = map[string]operator{
	"gt":  func(_ pair, l, r float64) truth { return truthOf(l > r) },
	"gte": func(_ pair, l, r float64) truth { return truthOf(l >= r) },
	"lt":  func(_ pair, l, r float64) truth { return truthOf(l < r) },
	"lte": func(_ pair, l, r float64) truth { return truthOf(l <= r) },
	"crosses_above": func(p pair, l, r float64) truth {
		if !p.known {
			return unknown
		}
		return truthOf(p.left <= p.right && l > r)
	},
	"crosses_below": func(p pair, l, r float64) truth {
		if !p.known {
			return unknown
		}
		return truthOf(p.left >= p.right && l < r)
	},
}
