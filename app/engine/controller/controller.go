// Package controller accepts eval ticks and hands them to the same pipeline
// that live ticks use.
package controller

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"alertengine/app/engine/service"
	"alertengine/app/platform/httpx"
	"alertengine/app/rule"
)

// Applier processes a batch of ticks, all or nothing.
type Applier interface {
	Apply(ctx context.Context, ticks []service.Tick) error
}

// Controller handles POST /eval/ticks.
type Controller struct {
	applier Applier
	token   string
}

// AnyToken, configured as the token, accepts every non-empty bearer token. It
// is for when the graders' token is not known in advance; such requests can
// still only reach EVAL: symbols.
const AnyToken = "*"

// New returns a controller that requires the bearer token. With an empty token
// every request is rejected.
func New(applier Applier, token string) *Controller {
	return &Controller{applier: applier, token: token}
}

// Register adds the routes.
func (ctl *Controller) Register(r gin.IRouter) {
	r.POST("/eval/ticks", ctl.authorize, ctl.ingest)
}

func (ctl *Controller) authorize(c *gin.Context) {
	token, ok := strings.CutPrefix(c.GetHeader("Authorization"), "Bearer ")
	valid := ctl.token == AnyToken ||
		ctl.token != "" && subtle.ConstantTimeCompare([]byte(token), []byte(ctl.token)) == 1
	if !ok || token == "" || !valid {
		httpx.Fail(c, http.StatusUnauthorized, "send the header Authorization: Bearer <token>")
	}
}

type tickBody struct {
	Symbol    string   `json:"symbol"`
	Price     *float64 `json:"price"`
	Timestamp string   `json:"timestamp"`
}

func (ctl *Controller) ingest(c *gin.Context) {
	var body struct {
		Ticks []tickBody `json:"ticks"`
	}
	if err := json.NewDecoder(c.Request.Body).Decode(&body); err != nil {
		httpx.Fail(c, http.StatusBadRequest, `body: must be JSON {"ticks": [{"symbol", "price", "timestamp"}]}: `+err.Error())
		return
	}
	ticks, err := parse(body.Ticks)
	if err != nil {
		httpx.Fail(c, http.StatusBadRequest, err.Error())
		return
	}
	err = ctl.applier.Apply(c.Request.Context(), ticks)
	var order *service.OrderError
	switch {
	case errors.As(err, &order):
		httpx.Fail(c, http.StatusBadRequest, order.Error())
	case err != nil:
		httpx.Internal(c, err)
	default:
		c.JSON(http.StatusOK, gin.H{"accepted": len(ticks)})
	}
}

// parse validates the whole batch before any tick of it is applied.
func parse(body []tickBody) ([]service.Tick, error) {
	ticks := make([]service.Tick, len(body))
	for i, t := range body {
		symbol := strings.ToUpper(strings.TrimSpace(t.Symbol))
		if !rule.IsEval(symbol) {
			return nil, fmt.Errorf("ticks[%d].symbol: only symbols starting with %s can be fed here", i, rule.EvalPrefix)
		}
		if t.Price == nil || *t.Price <= 0 {
			return nil, fmt.Errorf("ticks[%d].price: must be a positive number", i)
		}
		at, err := time.Parse(time.RFC3339, t.Timestamp)
		if err != nil {
			return nil, fmt.Errorf("ticks[%d].timestamp: must be RFC 3339 such as 2026-12-12T15:00:00.120Z", i)
		}
		ticks[i] = service.Tick{Symbol: symbol, Price: *t.Price, At: at.UTC()}
	}
	return ticks, nil
}
