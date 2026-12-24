package routes

import (
	"io/fs"
	"mime"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"

	webassets "event_hub/web"
)

// registerWebDashboard exposes the independent static dashboard at /ui/.
//
// The route is deliberately separate from /v1: static files need no caller
// identity, while every data request the page makes still passes through the
// authenticated API group. Embedding the files keeps the binary free of runtime
// filesystem dependencies and gives containers and local runs identical assets.
func registerWebDashboard(router *gin.Engine) {
	assets, err := fs.Sub(webassets.Assets, ".")
	if err != nil {
		panic("embedded web dashboard is unavailable: " + err.Error())
	}

	router.GET("/ui", func(c *gin.Context) {
		c.Redirect(http.StatusPermanentRedirect, "/ui/")
	})
	router.GET("/ui/*filepath", func(c *gin.Context) {
		path := strings.TrimPrefix(c.Param("filepath"), "/")
		if path == "" {
			path = "index.html"
		}
		content, err := fs.ReadFile(assets, path)
		if err != nil {
			c.Status(http.StatusNotFound)
			return
		}
		c.Data(http.StatusOK, mime.TypeByExtension(filepath.Ext(path)), content)
	})
}
