// Package controller exposes the assistant over HTTP.
package controller

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"

	"alertengine/app/assistant/service"
	"alertengine/app/platform/httpx"
)

const (
	maxTurns = 20
	maxChars = 2000
	// Every message costs money and the API has no login, so the whole server
	// shares these limits.
	perMinute = 20
	perDay    = 600
)

// Assistant answers a conversation.
type Assistant interface {
	Chat(ctx context.Context, userID string, turns []service.Turn) (service.Reply, error)
}

// Controller handles POST /users/{user_id}/chat.
type Controller struct {
	assistant Assistant
	minute    window
	day       window
}

// New returns a controller.
func New(a Assistant) *Controller {
	return &Controller{assistant: a,
		minute: window{length: time.Minute, limit: perMinute},
		day:    window{length: 24 * time.Hour, limit: perDay}}
}

// Register adds the routes.
func (ctl *Controller) Register(r gin.IRouter) {
	r.POST("/users/:user_id/chat", ctl.chat)
}

func (ctl *Controller) chat(c *gin.Context) {
	var body struct {
		Messages []service.Turn `json:"messages"`
	}
	if err := json.NewDecoder(c.Request.Body).Decode(&body); err != nil || !valid(body.Messages) {
		httpx.Fail(c, http.StatusBadRequest,
			`body: must be {"messages": [{"role": "user" or "assistant", "content": string}]}, 1 to 20 messages of at most 2000 characters, ending with the user's`)
		return
	}
	now := time.Now()
	if !ctl.minute.allow(now) || !ctl.day.allow(now) {
		httpx.Fail(c, http.StatusTooManyRequests, "the assistant is busy, try again shortly")
		return
	}
	reply, err := ctl.assistant.Chat(c.Request.Context(), c.Param("user_id"), body.Messages)
	if err != nil {
		slog.Error("assistant", "error", err)
		httpx.Fail(c, http.StatusBadGateway, "the assistant is unavailable, try again")
		return
	}
	c.JSON(http.StatusOK, reply)
}

func valid(turns []service.Turn) bool {
	if len(turns) == 0 || len(turns) > maxTurns || turns[len(turns)-1].Role != "user" {
		return false
	}
	for _, t := range turns {
		if t.Role != "user" && t.Role != "assistant" || t.Content == "" || len(t.Content) > maxChars {
			return false
		}
	}
	return true
}

// window counts requests in fixed periods.
type window struct {
	length time.Duration
	limit  int

	mu    sync.Mutex
	start time.Time
	used  int
}

func (w *window) allow(now time.Time) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if now.Sub(w.start) >= w.length {
		w.start, w.used = now, 0
	}
	w.used++
	return w.used <= w.limit
}
