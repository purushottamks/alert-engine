package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"alertengine/app/assistant/openai"
	"alertengine/app/rule"
)

type fakeModel struct {
	replies []openai.Message
	seen    [][]openai.Message
}

func (f *fakeModel) Complete(_ context.Context, m []openai.Message, _ []openai.Tool) (openai.Message, error) {
	f.seen = append(f.seen, m)
	reply := f.replies[0]
	f.replies = f.replies[1:]
	return reply, nil
}

type fakeRules struct{ owner string }

func (f *fakeRules) Create(_ context.Context, userID, name string, symbols []string, c json.RawMessage) (*rule.Rule, error) {
	f.owner = userID
	r, err := rule.New(userID, name, symbols, c)
	if err == nil {
		r.ID = 7
	}
	return r, err
}
func (*fakeRules) List(string) []*rule.Rule                    { return nil }
func (*fakeRules) Delete(context.Context, string, int64) error { return nil }

func call(name, args string) openai.Message {
	c := openai.ToolCall{ID: "1", Type: "function"}
	c.Function.Name, c.Function.Arguments = name, args
	return openai.Message{Role: "assistant", ToolCalls: []openai.ToolCall{c}}
}

func TestChatCreatesRuleForTheUser(t *testing.T) {
	model := &fakeModel{replies: []openai.Message{
		call("create_rule", `{"name":"x","symbols":["BTC/USD"],"condition":{"left":{"price":{}},"op":"gt","right":{"value":1}}}`),
		{Role: "assistant", Content: "done"},
	}}
	rules := &fakeRules{}
	s := New(model, Platform{Rules: rules})
	s.now = func() time.Time { return time.Unix(0, 0) }

	reply, err := s.Chat(context.Background(), "alice", []Turn{{Role: "user", Content: "alert me"}})

	if err != nil || reply.Text != "done" || !reply.Changed || rules.owner != "alice" {
		t.Fatalf("reply %+v, owner %q, err %v", reply, rules.owner, err)
	}
	last := model.seen[1][len(model.seen[1])-1]
	if last.Role != "tool" || !strings.Contains(last.Content, "r7") {
		t.Fatalf("tool result not sent back: %+v", last)
	}
}

func TestInvalidRuleIsReportedToTheModel(t *testing.T) {
	model := &fakeModel{replies: []openai.Message{
		call("create_rule", `{"name":"x","symbols":[],"condition":{}}`),
		{Role: "assistant", Content: "which symbol?"},
	}}
	reply, err := New(model, Platform{Rules: &fakeRules{}}).Chat(context.Background(), "alice", []Turn{{Role: "user", Content: "alert me"}})

	last := model.seen[1][len(model.seen[1])-1]
	if err != nil || reply.Changed || !strings.Contains(last.Content, "error") {
		t.Fatalf("reply %+v, tool %q, err %v", reply, last.Content, err)
	}
}

func TestAsksToDelete(t *testing.T) {
	r, err := rule.New("alice", "BTC breakout", []string{"BTC/USD"}, json.RawMessage(`{"left":{"price":{}},"op":"gt","right":{"value":1}}`))
	if err != nil {
		t.Fatal(err)
	}
	r.ID = 7
	for message, want := range map[string]bool{
		"delete r7":                    true,
		"Please remove BTC breakout":   true,
		"delete all my rules":          true,
		"delete r70":                   false,
		"ok":                           false,
		"what does BTC breakout watch": false,
	} {
		if got := asksToDelete(message, []*rule.Rule{r}, 7); got != want {
			t.Errorf("%q: got %v, want %v", message, got, want)
		}
	}
}
