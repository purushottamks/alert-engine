package condition

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const (
	maxDepth = 32
	maxNodes = 500
)

type parser struct {
	c     Condition
	nodes int
}

// Parse compiles the JSON form of a condition. Errors name the offending path
// and say what to fix.
func Parse(raw json.RawMessage) (*Condition, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, errors.New(`condition: is required: {"all": [...]}, {"any": [...]} or {"left": ..., "op": ..., "right": ...}`)
	}
	p := &parser{}
	root, err := p.node(raw, "condition", 1)
	if err != nil {
		return nil, err
	}
	p.c.root = root
	return &p.c, nil
}

func (p *parser) node(raw json.RawMessage, path string, depth int) (node, error) {
	if p.nodes++; p.nodes > maxNodes || depth > maxDepth {
		return nil, fmt.Errorf("%s: condition is too large (at most %d nodes and %d levels)", path, maxNodes, maxDepth)
	}
	obj, err := object(raw, path)
	if err != nil {
		return nil, err
	}
	if body, ok := obj["news"]; ok {
		if depth != 1 || len(obj) != 1 {
			return nil, fmt.Errorf(`%s: "news" must be the whole condition: {"news": {}}`, path)
		}
		return p.news(body, path+".news")
	}
	all, isAll := obj["all"]
	anyOf, isAny := obj["any"]
	switch {
	case isAll && len(obj) == 1:
		return p.group(all, path+".all", depth, no)
	case isAny && len(obj) == 1:
		return p.group(anyOf, path+".any", depth, yes)
	case isAll || isAny:
		return nil, fmt.Errorf(`%s: "all" or "any" must be the only key of its object`, path)
	}
	return p.comparison(obj, path)
}

func (p *parser) group(raw json.RawMessage, path string, depth int, decisive truth) (node, error) {
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil || len(items) == 0 {
		return nil, fmt.Errorf("%s: must be a non-empty array of conditions", path)
	}
	g := &group{decisive: decisive, children: make([]node, len(items))}
	for i, item := range items {
		child, err := p.node(item, fmt.Sprintf("%s[%d]", path, i), depth+1)
		if err != nil {
			return nil, err
		}
		g.children[i] = child
	}
	return g, nil
}

func (p *parser) comparison(obj map[string]json.RawMessage, path string) (node, error) {
	for _, key := range slices.Sorted(maps.Keys(obj)) {
		if key != "left" && key != "op" && key != "right" {
			return nil, fmt.Errorf(`%s: unknown key %q, expected "all", "any" or "left", "op", "right"`, path, key)
		}
	}
	var name string
	if err := json.Unmarshal(obj["op"], &name); err != nil {
		return nil, fmt.Errorf("%s.op: is required, one of %s", path, operatorNames())
	}
	op, ok := operators[name]
	if !ok {
		return nil, fmt.Errorf("%s.op: unknown operator %q, use one of %s", path, name, operatorNames())
	}
	left, err := p.operand(obj["left"], path+".left")
	if err != nil {
		return nil, err
	}
	right, err := p.operand(obj["right"], path+".right")
	if err != nil {
		return nil, err
	}
	c := &comparison{left: left, right: right, op: op, slot: p.c.leaves}
	p.c.leaves++
	return c, nil
}

func (p *parser) operand(raw json.RawMessage, path string) (operand, error) {
	kinds := strings.Join(slices.Sorted(maps.Keys(operandParsers)), ", ")
	if len(raw) == 0 {
		return nil, fmt.Errorf("%s: is required, an object with one of %s", path, kinds)
	}
	obj, err := object(raw, path)
	if err != nil {
		return nil, err
	}
	if len(obj) != 1 {
		return nil, fmt.Errorf("%s: must have exactly one of %s", path, kinds)
	}
	for kind, body := range obj {
		parse, ok := operandParsers[kind]
		if !ok {
			return nil, fmt.Errorf("%s: unknown operand %q, use one of %s", path, kind, kinds)
		}
		return parse(body, path, &p.c.needs)
	}
	return nil, nil // unreachable: obj has exactly one key
}

func object(raw json.RawMessage, path string) (map[string]json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return nil, fmt.Errorf("%s: must be a JSON object", path)
	}
	return obj, nil
}

func operatorNames() string {
	return strings.Join(slices.Sorted(maps.Keys(operators)), ", ")
}
