package condition

import "testing"

func TestOperators(t *testing.T) {
	before := pair{left: 10, right: 10, known: true}
	cases := []struct {
		op          string
		prev        pair
		left, right float64
		want        truth
	}{
		{"gt", pair{}, 11, 10, yes},
		{"gt", pair{}, 10, 10, no},
		{"gte", pair{}, 10, 10, yes},
		{"lt", pair{}, 9, 10, yes},
		{"lt", pair{}, 10, 10, no},
		{"lte", pair{}, 10, 10, yes},
		{"crosses_above", before, 11, 10, yes},
		{"crosses_above", before, 10, 10, no},
		{"crosses_above", pair{left: 11, right: 10, known: true}, 12, 10, no},
		{"crosses_above", pair{}, 11, 10, unknown},
		{"crosses_below", before, 9, 10, yes},
		{"crosses_below", pair{left: 9, right: 10, known: true}, 8, 10, no},
		{"crosses_below", pair{}, 9, 10, unknown},
	}
	for _, c := range cases {
		if got := operators[c.op](c.prev, c.left, c.right); got != c.want {
			t.Errorf("%s(%v, %v, %v) = %v, want %v", c.op, c.prev, c.left, c.right, got, c.want)
		}
	}
}
