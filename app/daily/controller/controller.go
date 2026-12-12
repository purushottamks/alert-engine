// Package controller exposes backtests over HTTP.
package controller

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"alertengine/app/daily/service"
	"alertengine/app/platform/httpx"
	"alertengine/app/rule"
	"alertengine/app/rule/condition"
	rulecontroller "alertengine/app/rule/controller"
)

const (
	defaultDays = 30
	maxDays     = 365
)

// Rules finds a user's rule.
type Rules interface {
	Get(userID string, id int64) (*rule.Rule, error)
}

// Controller handles the backtest endpoint.
type Controller struct {
	rules   Rules
	service *service.Service
}

// New returns a controller.
func New(rules Rules, s *service.Service) *Controller { return &Controller{rules: rules, service: s} }

// Register adds the routes.
func (ctl *Controller) Register(r gin.IRouter) {
	r.GET("/users/:user_id/rules/:rule_id/backtest", ctl.backtest)
}

type firingBody struct {
	Symbol      string           `json:"symbol"`
	TriggeredAt string           `json:"triggered_at"`
	Values      condition.Values `json:"values"`
}

func (ctl *Controller) backtest(c *gin.Context) {
	days := defaultDays
	if raw := c.Query("days"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > maxDays {
			httpx.Fail(c, http.StatusBadRequest, "days: must be a whole number from 1 to 365")
			return
		}
		days = n
	}
	id, _ := rulecontroller.ParseID(c.Param("rule_id"))
	r, err := ctl.rules.Get(c.Param("user_id"), id)
	if err != nil {
		httpx.Fail(c, http.StatusNotFound, "rule_id: this user has no such rule")
		return
	}
	if r.Kind == rule.KindStream {
		httpx.Fail(c, http.StatusBadRequest, "backtest runs on daily candles: use interval 1day instead of intraday indicators")
		return
	}
	if r.Kind == rule.KindNews {
		httpx.Fail(c, http.StatusBadRequest, "news rules cannot be backtested: they alert on releases published after creation")
		return
	}
	firings, err := ctl.service.Backtest(c.Request.Context(), r, days)
	if err != nil {
		httpx.Fail(c, http.StatusBadGateway, "market data is unavailable, retry: "+err.Error())
		return
	}
	out := make([]firingBody, len(firings))
	for i, f := range firings {
		out[i] = firingBody{Symbol: f.Symbol, TriggeredAt: f.Date.Format(time.DateOnly), Values: f.Values}
	}
	c.JSON(http.StatusOK, gin.H{"alerts": out})
}
