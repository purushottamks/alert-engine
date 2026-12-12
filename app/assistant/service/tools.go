package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"alertengine/app/alert"
	"alertengine/app/assistant/openai"
	dailyservice "alertengine/app/daily/service"
	marketservice "alertengine/app/market/service"
	"alertengine/app/rule"
)

const (
	maxListed       = 30
	maxBacktestDays = 365
)

// Rules manages a user's rules.
type Rules interface {
	Create(ctx context.Context, userID, name string, symbols []string, cond json.RawMessage) (*rule.Rule, error)
	List(userID string) []*rule.Rule
	Delete(ctx context.Context, userID string, id int64) error
}

// Alerts reads fired alerts.
type Alerts interface {
	Since(ctx context.Context, userID string, since time.Time) ([]alert.Alert, error)
}

// Backtester replays a rule on past days.
type Backtester interface {
	Backtest(ctx context.Context, r *rule.Rule, days int) ([]dailyservice.Firing, error)
}

// Prices reads daily closes.
type Prices interface {
	DailyCloses(ctx context.Context, symbol string) ([]marketservice.Bar, error)
}

// Platform is what the assistant can act on.
type Platform struct {
	Rules      Rules
	Alerts     Alerts
	Backtester Backtester
	Prices     Prices
}

func tool(name, description string, properties map[string]any, required ...string) openai.Tool {
	if required == nil {
		required = []string{}
	}
	return openai.Tool{Type: "function", Function: openai.Function{Name: name, Description: description,
		Parameters: map[string]any{"type": "object", "properties": properties, "required": required}}}
}

var (
	text      = map[string]any{"type": "string"}
	symbols   = map[string]any{"type": "array", "items": text}
	condition = map[string]any{"type": "object", "description": "condition JSON as described"}
)

var tools = []openai.Tool{
	tool("list_rules", "List the trader's alert rules.", map[string]any{}),
	tool("list_alerts", "List the most recent alerts that fired.", map[string]any{}),
	tool("create_rule", "Create an alert rule and start watching it.",
		map[string]any{"name": text, "symbols": symbols, "condition": condition}, "name", "symbols", "condition"),
	tool("delete_rule", "Delete one of the trader's rules.", map[string]any{"rule_id": text}, "rule_id"),
	tool("test_rule", "Show when a condition would have fired over past days, without creating it.",
		map[string]any{"symbols": symbols, "condition": condition, "days": map[string]any{"type": "integer"}}, "symbols", "condition"),
	tool("latest_close", "The latest closed daily candle of a symbol.", map[string]any{"symbol": text}, "symbol"),
}

type arguments struct {
	Name      string          `json:"name"`
	Symbols   []string        `json:"symbols"`
	Symbol    string          `json:"symbol"`
	Condition json.RawMessage `json:"condition"`
	RuleID    string          `json:"rule_id"`
	Days      int             `json:"days"`
}

// run executes one tool for userID; changed reports that rules were modified.
func (s *Service) run(ctx context.Context, userID, latest, name, raw string) (result any, changed bool, err error) {
	var a arguments
	if err := json.Unmarshal([]byte(raw), &a); err != nil {
		return nil, false, fmt.Errorf("arguments are not valid JSON: %w", err)
	}
	p := s.platform
	switch name {
	case "list_rules":
		out := []map[string]any{}
		for _, r := range p.Rules.List(userID) {
			out = append(out, map[string]any{"rule_id": r.PublicID(), "name": r.Name, "symbols": r.Symbols, "condition": r.Condition})
		}
		return out, false, nil
	case "list_alerts":
		alerts, err := p.Alerts.Since(ctx, userID, time.Time{})
		if err != nil {
			return nil, false, errors.New("alerts cannot be read right now")
		}
		out := []map[string]any{}
		for _, a := range alerts[max(0, len(alerts)-maxListed):] {
			out = append(out, map[string]any{"rule_id": fmt.Sprintf("r%d", a.RuleID), "symbol": a.Symbol,
				"triggered_at": a.TriggeredAt.UTC().Format(time.RFC3339), "values": a.Values})
		}
		return map[string]any{"total": len(alerts), "latest": out}, false, nil
	case "create_rule":
		r, err := p.Rules.Create(ctx, userID, a.Name, a.Symbols, a.Condition)
		if err != nil {
			return nil, false, err
		}
		return map[string]string{"rule_id": r.PublicID()}, true, nil
	case "delete_rule":
		id, err := strconv.ParseInt(strings.TrimPrefix(a.RuleID, "r"), 10, 64)
		if err != nil {
			return nil, false, errors.New(`rule_id looks like "r12"`)
		}
		if !asksToDelete(latest, p.Rules.List(userID), id) {
			return nil, false, fmt.Errorf(`not deleted: ask the trader to reply "delete r%d"`, id)
		}
		if err := p.Rules.Delete(ctx, userID, id); err != nil {
			return nil, false, err
		}
		return map[string]string{"deleted": a.RuleID}, true, nil
	case "test_rule":
		r, err := rule.New(userID, "", a.Symbols, a.Condition)
		if err != nil {
			return nil, false, err
		}
		if r.Kind == rule.KindStream || r.Kind == rule.KindNews {
			return nil, false, errors.New("only price and 1day rules can be tested on past days")
		}
		days := a.Days
		if days < 1 || days > maxBacktestDays {
			days = 30
		}
		firings, err := p.Backtester.Backtest(ctx, r, days)
		if err != nil {
			return nil, false, err
		}
		out := []map[string]any{}
		for _, f := range firings[max(0, len(firings)-maxListed):] {
			out = append(out, map[string]any{"symbol": f.Symbol, "date": f.Date.Format(time.DateOnly), "values": f.Values})
		}
		return map[string]any{"days": days, "total": len(firings), "latest": out}, false, nil
	case "latest_close":
		bars, err := p.Prices.DailyCloses(ctx, strings.ToUpper(a.Symbol))
		if err != nil {
			return nil, false, err
		}
		if len(bars) == 0 {
			return nil, false, errors.New("no data for this symbol")
		}
		last := bars[len(bars)-1]
		return map[string]any{"date": last.Time.Format(time.DateOnly), "close": last.Close}, false, nil
	}
	return nil, false, fmt.Errorf("unknown tool %q", name)
}

var (
	deleteWords = regexp.MustCompile(`(?i)\b(delete|remove|cancel|stop|drop)\b`)
	allWords    = regexp.MustCompile(`(?i)\b(all|every|everything)\b`)
)

// asksToDelete reports whether the trader's own message asks to delete rule id:
// by its ID, by its name, or as one of all rules. The model alone, or anything
// written earlier in the conversation, cannot delete a rule.
func asksToDelete(message string, rules []*rule.Rule, id int64) bool {
	if !deleteWords.MatchString(message) {
		return false
	}
	if allWords.MatchString(message) {
		return true
	}
	lower := strings.ToLower(message)
	for _, r := range rules {
		if r.ID != id {
			continue
		}
		byID := regexp.MustCompile(`\b` + r.PublicID() + `\b`)
		return byID.MatchString(lower) || r.Name != "" && strings.Contains(lower, strings.ToLower(r.Name))
	}
	return false
}
