package service

import (
	"context"
	"net/url"
	"testing"

	"alertengine/app/rule/condition"
)

type fixed string

func (f fixed) Get(context.Context, string, url.Values) ([]byte, error) { return []byte(f), nil }

func TestFieldPaths(t *testing.T) {
	const document = `{"statistics":{"valuations_metrics":{"trailing_pe":31.5,"text":"n/a","quoted":"2.5"}},
		"list":[{"v":1},{"v":2}]}`
	service := New(fixed(document))
	for path, want := range map[string]struct {
		value  float64
		status condition.Status
	}{
		"statistics.valuations_metrics.trailing_pe":            {31.5, condition.Known},
		"statistics.statistics.valuations_metrics.trailing_pe": {31.5, condition.Known},
		"statistics.valuations_metrics.quoted":                 {2.5, condition.Known},
		"statistics.list.1.v":                                  {2, condition.Known},
		"statistics.list.2.v":                                  {0, condition.Absent},
		"statistics.valuations_metrics.text":                   {0, condition.Absent},
		"statistics.nope":                                      {0, condition.Absent},
	} {
		value, status, err := service.Field(context.Background(), "AAPL", path)
		if err != nil || value != want.value || status != want.status {
			t.Errorf("%s = %v, %v, %v; want %v, %v", path, value, status, err, want.value, want.status)
		}
	}
}
