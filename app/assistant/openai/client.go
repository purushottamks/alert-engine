// Package openai calls a chat model deployed on Azure OpenAI.
package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	apiVersion  = "2024-10-21"
	maxTokens   = 700
	maxResponse = 1 << 20
)

// Message is one turn of a conversation, including tool traffic.
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
}

// ToolCall is the model asking to run a function.
type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// Tool describes a function the model may call.
type Tool struct {
	Type     string   `json:"type"`
	Function Function `json:"function"`
}

// Function is the name, purpose and JSON schema of a tool.
type Function struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

// Client talks to one deployment.
type Client struct {
	url  string
	key  string
	http *http.Client
}

// New returns a client for a deployment of the resource at endpoint.
func New(endpoint, deployment, key string) *Client {
	return &Client{
		url: strings.TrimRight(endpoint, "/") + "/openai/deployments/" + url.PathEscape(deployment) +
			"/chat/completions?api-version=" + apiVersion,
		key:  key,
		http: &http.Client{Timeout: 45 * time.Second},
	}
}

// Complete returns the model's next message.
func (c *Client) Complete(ctx context.Context, messages []Message, tools []Tool) (reply Message, err error) {
	body, err := json.Marshal(map[string]any{
		"messages": messages, "tools": tools, "temperature": 0.2, "max_tokens": maxTokens,
	})
	if err != nil {
		return Message{}, fmt.Errorf("encode request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return Message{}, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("api-key", c.key)
	res, err := c.http.Do(req)
	if err != nil {
		return Message{}, fmt.Errorf("call model: %w", err)
	}
	defer func() { err = errors.Join(err, res.Body.Close()) }()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponse))
	if err != nil {
		return Message{}, fmt.Errorf("read response: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		return Message{}, fmt.Errorf("model answered %d: %.300s", res.StatusCode, raw)
	}
	var out struct {
		Choices []struct {
			Message Message `json:"message"`
		} `json:"choices"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return Message{}, fmt.Errorf("decode response: %w", err)
	}
	if len(out.Choices) == 0 {
		return Message{}, errors.New("model returned no choices")
	}
	return out.Choices[0].Message, nil
}
