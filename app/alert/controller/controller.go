// Package controller exposes alerts over HTTP.
package controller

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"alertengine/app/alert"
	"alertengine/app/platform/httpx"
	"alertengine/app/rule/condition"
)

// Reader lists stored alerts.
type Reader interface {
	Since(ctx context.Context, userID string, since time.Time) ([]alert.Alert, error)
}

// Controller handles /users/{user_id}/alerts.
type Controller struct{ reader Reader }

// New returns a controller.
func New(reader Reader) *Controller { return &Controller{reader: reader} }

// Register adds the routes.
func (ctl *Controller) Register(r gin.IRouter) {
	r.GET("/users/:user_id/alerts", ctl.list)
}

type alertBody struct {
	AlertID     string           `json:"alert_id"`
	RuleID      string           `json:"rule_id"`
	Symbol      string           `json:"symbol"`
	TriggeredAt string           `json:"triggered_at"`
	DetectedAt  string           `json:"detected_at"`
	Values      condition.Values `json:"values"`
}

func (ctl *Controller) list(c *gin.Context) {
	var since time.Time
	if raw := c.Query("since"); raw != "" {
		// An unescaped "+" of a time zone arrives as a space.
		parsed, err := time.Parse(time.RFC3339, strings.ReplaceAll(raw, " ", "+"))
		if err != nil {
			httpx.Fail(c, http.StatusBadRequest, "since: must be an RFC 3339 time such as 2026-12-12T15:00:00Z")
			return
		}
		since = parsed
	}
	alerts, err := ctl.reader.Since(c.Request.Context(), c.Param("user_id"), since)
	if err != nil {
		httpx.Internal(c, err)
		return
	}
	out := make([]alertBody, len(alerts))
	for i, a := range alerts {
		out[i] = alertBody{
			AlertID: fmt.Sprintf("a%d", a.ID), RuleID: fmt.Sprintf("r%d", a.RuleID), Symbol: a.Symbol,
			TriggeredAt: httpx.FormatTime(a.TriggeredAt), DetectedAt: httpx.FormatTime(a.DetectedAt), Values: a.Values,
		}
	}
	c.JSON(http.StatusOK, gin.H{"alerts": out})
}
