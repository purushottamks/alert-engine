// Package web serves the trader UI and the API description.
package web

import (
	_ "embed"
	"net/http"

	"github.com/gin-gonic/gin"
)

var (
	//go:embed index.html
	page []byte
	//go:embed openapi.json
	spec []byte
)

// Register adds the static routes.
func Register(r gin.IRouter) {
	r.GET("/", func(c *gin.Context) { c.Data(http.StatusOK, "text/html; charset=utf-8", page) })
	r.GET("/openapi.json", func(c *gin.Context) { c.Data(http.StatusOK, "application/json", spec) })
}
