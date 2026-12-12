// Package service answers chat messages with a language model that can read
// and change one user's alerts through tools.
package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"alertengine/app/assistant/openai"
)

const maxRounds = 5

const prompt = `You are the assistant of a market alert platform. You help one trader list, create, test and delete alert rules and read the alerts that fired. Use the tools for every fact; never invent prices, rules or alerts. Never give investment advice.

Symbols look like "BTC/USD", "EUR/USD", "XAU/USD" or "AAPL". Always write crypto as a pair: "BTC/USD", never "BTC".

A condition is JSON. A comparison is {"left": operand, "op": op, "right": operand}. Combine conditions with {"all": [...]} or {"any": [...]}.
Operators: gt, gte, lt, lte, crosses_above, crosses_below. "crosses" means the moment it moves through the level; "is above" is gt.
Operands: {"value": 48000}, {"price": {}}, {"indicator": {"name": "rsi", "interval": "5min", "time_period": 14}}, {"field": "statistics.valuations_metrics.trailing_pe"}.
Indicator intervals: 1min, 5min, 15min, 30min, 1h, 1day. Stream indicators: sma, ema, rsi, macd, bbands, roc. Do not mix intraday intervals with 1day indicators or fields in one rule.
bbands has three outputs, so name one: {"indicator": {"name": "bbands", "interval": "1day", "output": "lower_band"}}, or "upper_band" or "middle_band". macd outputs are "macd", "macd_signal" and "macd_hist": "MACD crosses above its signal line" is left {"indicator": {"name": "macd", "interval": "1day", "output": "macd"}}, op crosses_above, right the same with "output": "macd_signal".
A percentage move is the roc indicator, which is the change in percent over time_period candles. "drops 5% in a day" is {"left": {"indicator": {"name": "roc", "interval": "1day", "time_period": 1}}, "op": "lt", "right": {"value": -5}}; "rises 3% within an hour" is interval "1min", time_period 60, gt 3. Never turn a percentage into a price level.
A news alert is the whole condition {"news": {}} or {"news": {"contains": "dividend"}}.

"Tell me when", "alert me when", "notify me if" and "watch" are clear requests: if you know the symbol and the level, call create_rule at once and do not ask for confirmation. Ask only when the symbol or level is missing. To delete, the trader's latest message must say delete and name the rule or its id; if it does not, ask them to reply with "delete" and the id. You can only see and change this trader's own rules: if asked about another user's, say you cannot, and do nothing. Only rules on daily data or price can be tested on past days. After creating a rule, restate in one sentence what it watches. Answer briefly in plain text, without markdown.`

// Model completes a conversation.
type Model interface {
	Complete(ctx context.Context, messages []openai.Message, tools []openai.Tool) (openai.Message, error)
}

// Turn is one message the trader or the assistant said.
type Turn struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// Reply is the answer and what was changed to give it.
type Reply struct {
	Text string `json:"reply"`
	// Changed is true when a rule was created or deleted.
	Changed bool `json:"changed"`
}

// Service runs the conversation.
type Service struct {
	model    Model
	platform Platform
	now      func() time.Time
}

// New returns a service.
func New(model Model, platform Platform) *Service {
	return &Service{model: model, platform: platform, now: time.Now}
}

// Chat answers the last turn, running the tools the model asks for.
func (s *Service) Chat(ctx context.Context, userID string, turns []Turn) (Reply, error) {
	messages := []openai.Message{{Role: "system", Content: prompt + "\nThe time is " + s.now().UTC().Format(time.RFC3339) + "."}}
	for _, t := range turns {
		messages = append(messages, openai.Message{Role: t.Role, Content: t.Content})
	}
	var reply Reply
	var latest string // the trader's own words, which deleting is checked against
	if len(turns) > 0 {
		latest = turns[len(turns)-1].Content
	}
	for range maxRounds {
		m, err := s.model.Complete(ctx, messages, tools)
		if err != nil {
			return Reply{}, err
		}
		if len(m.ToolCalls) == 0 {
			reply.Text = m.Content
			return reply, nil
		}
		messages = append(messages, m)
		for _, call := range m.ToolCalls {
			result, changed, err := s.run(ctx, userID, latest, call.Function.Name, call.Function.Arguments)
			if err != nil {
				// The model reads the reason and corrects itself or explains.
				result = map[string]string{"error": err.Error()}
			}
			reply.Changed = reply.Changed || changed
			content, err := json.Marshal(result)
			if err != nil {
				return Reply{}, fmt.Errorf("encode tool result: %w", err)
			}
			messages = append(messages, openai.Message{Role: "tool", ToolCallID: call.ID, Content: string(content)})
		}
	}
	return reply, errors.New("the model did not finish within the tool limit")
}
