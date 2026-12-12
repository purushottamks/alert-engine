package service

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
	"time"

	"alertengine/app/market/indicator"
	"alertengine/app/rule"
	"alertengine/app/rule/condition"
)

type publicCase struct {
	ID   string `json:"id"`
	Rule struct {
		Symbols   []string        `json:"symbols"`
		Condition json.RawMessage `json:"condition"`
	} `json:"rule"`
	Days     int `json:"days"`
	Expected []struct {
		Symbol string `json:"symbol"`
		Date   string `json:"date"`
	} `json:"expected"`
}

type fixtures struct {
	Candles map[string][]struct {
		Date  string  `json:"date"`
		Close float64 `json:"close"`
		RSI   float64 `json:"rsi_14"`
		SMA   float64 `json:"sma_20"`
	} `json:"candles"`
	Earnings map[string]any `json:"earnings"`
}

func read(t *testing.T, path string, into any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatal(err)
	}
}

// field resolves an earnings path in the fixtures.
func field(fx fixtures, symbol, path string) fieldValue {
	doc, ok := fx.Earnings[symbol].(map[string]any)
	if !ok {
		return fieldValue{status: condition.Absent}
	}
	key := path[len("earnings.earnings.0."):]
	latest := doc["earnings"].([]any)[0].(map[string]any)
	if v, ok := latest[key].(float64); ok {
		return fieldValue{v, condition.Known}
	}
	return fieldValue{status: condition.Absent}
}

// The indicator values are the provider's own, so this checks the rule
// semantics independently of the indicator math.
func TestPublicDailyCases(t *testing.T) {
	var cases struct {
		Daily        []publicCase `json:"daily"`
		Fundamentals []publicCase `json:"fundamentals"`
	}
	var fx fixtures
	read(t, "testdata/public_cases.json", &cases)
	read(t, "testdata/public_candles.json", &fx)

	for _, c := range append(cases.Daily, cases.Fundamentals...) {
		t.Run(c.ID, func(t *testing.T) {
			r, err := rule.New("u", c.ID, c.Rule.Symbols, c.Rule.Condition)
			if err != nil {
				t.Fatal(err)
			}
			var got, want []string
			for _, symbol := range r.Symbols {
				candles := fx.Candles[symbol]
				frames := make([]frame, len(candles))
				for i, k := range candles {
					date, err := time.Parse(time.DateOnly, k.Date)
					if err != nil {
						t.Fatal(err)
					}
					f := frame{date: date, close: k.Close, values: map[indicator.Spec]float64{}, fields: map[string]fieldValue{}}
					for _, spec := range r.Compiled.Needs().Indicators {
						f.values[spec] = map[string]float64{"rsi": k.RSI, "sma": k.SMA}[spec.Name]
					}
					for _, path := range r.Compiled.Needs().Fields {
						f.fields[path] = field(fx, symbol, path)
					}
					frames[i] = f
				}
				first := max(0, len(frames)-c.Days)
				var state condition.State
				replay(r.Compiled, frames, max(0, first-lead), first, &state, func(f *frame) {
					got = append(got, symbol+" "+f.date.Format(time.DateOnly))
				})
			}
			for _, e := range c.Expected {
				want = append(want, e.Symbol+" "+e.Date)
			}
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("got %v\nwant %v", got, want)
			}
		})
	}
}
