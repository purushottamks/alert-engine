// Package httpx holds what every HTTP controller shares: the router with its
// middleware chain and the response formats.
package httpx

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

const maxBody = 4 << 20

// TimeLayout is RFC 3339 with milliseconds, as used by every response.
const TimeLayout = "2006-01-02T15:04:05.000Z07:00"

// FormatTime renders t in UTC.
func FormatTime(t time.Time) string { return t.UTC().Format(TimeLayout) }

// Fail ends the request with the error body shared by all endpoints.
func Fail(c *gin.Context, status int, message string) {
	c.AbortWithStatusJSON(status, gin.H{"error": message})
}

// Internal logs err and answers 500 without exposing it.
func Internal(c *gin.Context, err error) {
	slog.Error("request failed", "method", c.Request.Method, "path", c.FullPath(), "error", err)
	Fail(c, http.StatusInternalServerError, "internal error, retry the request")
}

// NewRouter returns a router with recovery, request logging and a body limit.
func NewRouter() *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(recovery(), logging(), limitBody())
	r.NoRoute(func(c *gin.Context) { Fail(c, http.StatusNotFound, "no such endpoint, see GET /openapi.json") })
	return r
}

func recovery() gin.HandlerFunc {
	return gin.CustomRecovery(func(c *gin.Context, recovered any) {
		slog.Error("panic", "path", c.FullPath(), "panic", recovered)
		Fail(c, http.StatusInternalServerError, "internal error")
	})
}

func logging() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		slog.Debug("request", "method", c.Request.Method, "path", c.Request.URL.Path,
			"status", c.Writer.Status(), "duration", time.Since(start))
	}
}

func limitBody() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBody)
		c.Next()
	}
}
