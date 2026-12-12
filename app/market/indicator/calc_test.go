package indicator

import (
	"math"
	"testing"
)

// The expected values are worked out by hand from the closes 1, 2, 3, 2, 4.
func TestLocalIndicators(t *testing.T) {
	closes := []float64{1, 2, 3, 2, 4}
	cases := map[string]struct {
		spec Spec
		want float64
	}{
		"sma":   {Spec{Name: "sma", Period: 3}, 3},
		"ema":   {Spec{Name: "ema", Period: 3}, 3},
		"roc":   {Spec{Name: "roc", Period: 2}, 100.0 / 3},
		"rsi":   {Spec{Name: "rsi", Period: 2}, 100 * 1.25 / 1.5},
		"upper": {Spec{Name: "bbands", Output: "upper_band", Period: 3, SD: 2}, 3 + 2*math.Sqrt(2.0/3)},
		"lower": {Spec{Name: "bbands", Output: "lower_band", Period: 3, SD: 2}, 3 - 2*math.Sqrt(2.0/3)},
	}
	for name, c := range cases {
		out := Series(c.spec, closes)
		if got := out[len(out)-1]; math.Abs(got-c.want) > 1e-9 {
			t.Errorf("%s = %v, want %v", name, got, c.want)
		}
		if !math.IsNaN(out[0]) {
			t.Errorf("%s has a value before it has enough candles", name)
		}
	}
}

func TestBandsDefaultToUpper(t *testing.T) {
	if got := Outputs("bbands")[0]; got != "upper_band" {
		t.Fatalf("default bbands output %q", got)
	}
}
