// Package web serves the trader UI, the product overview and the API
// description.
package web

import (
	"embed"
	"io/fs"
	"net/http"

	"github.com/gin-gonic/gin"
)

var (
	//go:embed index.html
	page []byte
	//go:embed about.html
	about []byte
	//go:embed openapi.json
	spec []byte
	//go:embed assets
	assets embed.FS
)

// Register adds the static routes.
func Register(r gin.IRouter) {
	html := func(body []byte) gin.HandlerFunc {
		return func(c *gin.Context) { c.Data(http.StatusOK, "text/html; charset=utf-8", body) }
	}
	r.GET("/", html(page))
	r.GET("/about.html", html(about))
	r.GET("/openapi.json", func(c *gin.Context) { c.Data(http.StatusOK, "application/json", spec) })
	// fs.Sub only fails on an invalid path, and "assets" is a constant one.
	images, err := fs.Sub(assets, "assets")
	if err != nil {
		panic(err)
	}
	r.StaticFS("/assets", http.FS(images))
}
