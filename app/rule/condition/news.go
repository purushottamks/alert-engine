package condition

import (
	"encoding/json"
	"fmt"
	"strings"
)

// News filters press releases. It is an event, not a comparison, so it can
// only be a whole condition.
type News struct {
	// Contains, if set, must appear in the title or body, ignoring case.
	Contains string `json:"contains"`
}

// Matches reports whether a release passes the filter.
func (n *News) Matches(title, body string) bool {
	want := strings.ToLower(n.Contains)
	return strings.Contains(strings.ToLower(title), want) || strings.Contains(strings.ToLower(body), want)
}

// eval never decides: press releases are not market observations.
func (*News) eval(Source, []pair) truth { return unknown }
func (*News) collect(Source, Values)    {}

func (p *parser) news(raw json.RawMessage, path string) (node, error) {
	obj, err := object(raw, path)
	if err != nil {
		return nil, err
	}
	filter := &News{}
	for key, value := range obj {
		if key != "contains" {
			return nil, fmt.Errorf(`%s: unknown key %q, use {} or {"contains": "text"}`, path, key)
		}
		if err := json.Unmarshal(value, &filter.Contains); err != nil {
			return nil, fmt.Errorf("%s.contains: must be a string", path)
		}
	}
	p.c.needs.News = filter
	return filter, nil
}
