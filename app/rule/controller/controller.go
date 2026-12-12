// Package controller exposes rules over HTTP.
package controller

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"alertengine/app/platform/httpx"
	"alertengine/app/rule"
	"alertengine/app/rule/service"
)

// Controller handles /users/{user_id}/rules.
type Controller struct{ service *service.Service }

// New returns a controller.
func New(s *service.Service) *Controller { return &Controller{service: s} }

// Register adds the routes.
func (ctl *Controller) Register(r gin.IRouter) {
	r.POST("/users/:user_id/rules", ctl.create)
	r.GET("/users/:user_id/rules", ctl.list)
	r.DELETE("/users/:user_id/rules/:rule_id", ctl.delete)
}

// ParseID turns a public rule ID such as "r12" into its number.
func ParseID(public string) (int64, bool) {
	digits, ok := strings.CutPrefix(public, "r")
	id, err := strconv.ParseInt(digits, 10, 64)
	return id, ok && err == nil
}

type ruleBody struct {
	RuleID    string          `json:"rule_id,omitempty"`
	Name      string          `json:"name"`
	Symbols   []string        `json:"symbols"`
	Condition json.RawMessage `json:"condition"`
}

func (ctl *Controller) create(c *gin.Context) {
	var body ruleBody
	if err := json.NewDecoder(c.Request.Body).Decode(&body); err != nil {
		httpx.Fail(c, http.StatusBadRequest,
			`body: must be JSON {"name": string, "symbols": [string], "condition": object}: `+err.Error())
		return
	}
	r, err := ctl.service.Create(c.Request.Context(), c.Param("user_id"), body.Name, body.Symbols, body.Condition)
	var invalid service.InvalidError
	switch {
	case errors.As(err, &invalid):
		httpx.Fail(c, http.StatusBadRequest, invalid.Error())
	case err != nil:
		httpx.Internal(c, err)
	default:
		c.JSON(http.StatusCreated, gin.H{"rule_id": r.PublicID()})
	}
}

func (ctl *Controller) list(c *gin.Context) {
	rules := ctl.service.List(c.Param("user_id"))
	out := make([]ruleBody, len(rules))
	for i, r := range rules {
		out[i] = present(r)
	}
	c.JSON(http.StatusOK, gin.H{"rules": out})
}

func present(r *rule.Rule) ruleBody {
	return ruleBody{RuleID: r.PublicID(), Name: r.Name, Symbols: r.Symbols, Condition: r.Condition}
}

func (ctl *Controller) delete(c *gin.Context) {
	err := service.ErrNotFound
	if id, ok := ParseID(c.Param("rule_id")); ok {
		err = ctl.service.Delete(c.Request.Context(), c.Param("user_id"), id)
	}
	switch {
	case errors.Is(err, service.ErrNotFound):
		httpx.Fail(c, http.StatusNotFound, "rule_id: this user has no such rule")
	case err != nil:
		httpx.Internal(c, err)
	default:
		c.Status(http.StatusNoContent)
	}
}
