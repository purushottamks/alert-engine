// Package rule holds the rule model shared by the rule, engine and backtest
// domains.
package rule

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"alertengine/app/market/indicator"
	"alertengine/app/rule/condition"
)

// EvalPrefix marks symbols that receive ticks only from POST /eval/ticks.
const EvalPrefix = "EVAL:"

const (
	maxSymbols   = 1000
	maxSymbolLen = 40
	maxNameLen   = 200
)

// Kind says which data drives a rule.
type Kind uint8

const (
	// KindPrice rules read only the price: live ticks drive them and they can
	// be backtested on daily candles.
	KindPrice Kind = iota
	// KindStream rules use intraday indicators.
	KindStream
	// KindDaily rules use daily indicators or fundamentals.
	KindDaily
	// KindNews rules alert on each new press release.
	KindNews
)

// Rule is a user's validated, compiled alert rule.
type Rule struct {
	ID        int64
	UserID    string
	Name      string
	Symbols   []string
	Condition json.RawMessage
	Compiled  *condition.Condition
	Kind      Kind
}

// PublicID is the identifier exposed by the API.
func (r *Rule) PublicID() string { return fmt.Sprintf("r%d", r.ID) }

// IsEval reports whether a symbol exists only for eval ticks.
func IsEval(symbol string) bool { return strings.HasPrefix(symbol, EvalPrefix) }

// OnTicks reports whether the rule is evaluated on every tick of the symbol.
// EVAL symbols have no other data source, so all their rules are.
func (r *Rule) OnTicks(symbol string) bool {
	return r.Kind != KindNews && (r.Kind != KindDaily || IsEval(symbol))
}

// New validates the parts of a rule and compiles its condition.
func New(userID, name string, symbols []string, raw json.RawMessage) (*Rule, error) {
	if len(name) > maxNameLen {
		return nil, fmt.Errorf("name: must be at most %d characters", maxNameLen)
	}
	clean := make([]string, 0, len(symbols))
	for i, s := range symbols {
		s = strings.ToUpper(strings.TrimSpace(s))
		if s == "" || len(s) > maxSymbolLen || strings.ContainsAny(s, ", \t\r\n") {
			return nil, fmt.Errorf(`symbols[%d]: must be one instrument such as "EUR/USD" or "AAPL"`, i)
		}
		if !slices.Contains(clean, s) {
			clean = append(clean, s)
		}
	}
	if len(clean) == 0 || len(clean) > maxSymbols {
		return nil, fmt.Errorf(`symbols: must list from 1 to %d instruments, for example ["EUR/USD"]`, maxSymbols)
	}
	compiled, err := condition.Parse(raw)
	if err != nil {
		return nil, err
	}
	kind, err := kindOf(compiled.Needs())
	if err != nil {
		return nil, err
	}
	return &Rule{UserID: userID, Name: name, Symbols: clean, Condition: raw, Compiled: compiled, Kind: kind}, nil
}

func kindOf(needs condition.Needs) (Kind, error) {
	daily, intraday := len(needs.Fields) > 0, false
	for _, s := range needs.Indicators {
		if s.Interval == indicator.Daily {
			daily = true
		} else {
			intraday = true
		}
	}
	switch {
	case needs.News != nil:
		return KindNews, nil
	case daily && intraday:
		return 0, errors.New("condition: cannot mix intraday intervals with 1day indicators or fields; use one kind of data per rule")
	case daily:
		return KindDaily, nil
	case intraday:
		return KindStream, nil
	}
	return KindPrice, nil
}
