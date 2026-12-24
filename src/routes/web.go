package routes

import (
	"encoding/json"
	"io/fs"
	"mime"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"

	webassets "event_hub/web"
)

// identitiesPath is the dashboard path that lists the configured caller
// identities. It is served by the wildcard handler rather than registered as a
// route of its own, because gin refuses a static path that overlaps the
// /ui/*filepath wildcard.
const identitiesPath = "identities.json"

// registerWebDashboard exposes the independent static dashboard at /ui/.
//
// The route is deliberately separate from /v1: static files need no caller
// identity, while every data request the page makes still passes through the
// authenticated API group. Embedding the files keeps the binary free of runtime
// filesystem dependencies and gives containers and local runs identical assets.
//
// identities is the deployment's configured caller identity list. The service
// stores no identity, so this list is the only source the page can offer as a
// dropdown; an empty list leaves the page's free-text identity field in place.
func registerWebDashboard(router *gin.Engine, identities []string) {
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
		if path == identitiesPath {
			serveDashboardIdentities(c, identities)
			return
		}
		content, err := fs.ReadFile(assets, path)
		if err != nil {
			c.Status(http.StatusNotFound)
			return
		}
		c.Data(http.StatusOK, mime.TypeByExtension(filepath.Ext(path)), content)
	})
}

// serveDashboardIdentities writes the configured caller identities as a JSON
// object the dashboard can read. The list is deployment configuration, not
// stored data, so it carries no identity the deployment never declared.
func serveDashboardIdentities(c *gin.Context, identities []string) {
	if identities == nil {
		identities = []string{}
	}
	body, err := json.Marshal(map[string]any{"identities": identities})
	if err != nil {
		c.Status(http.StatusInternalServerError)
		return
	}
	c.Data(http.StatusOK, "application/json", body)
}
