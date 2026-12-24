package unit

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/routes"
)

// TestWebDashboardServesEmbeddedAssets proves the independent Web workspace is
// available from the service without a runtime filesystem dependency.
func TestWebDashboardServesEmbeddedAssets(t *testing.T) {
	router := routes.NewRouter(&routes.Dependencies{})

	for _, testCase := range []struct {
		path        string
		contentType string
		contains    string
	}{
		{path: "/ui/", contentType: "text/html", contains: "Operations dashboard"},
		{path: "/ui/assets/app.css", contentType: "text/css", contains: "--accent"},
		{path: "/ui/assets/app.js", contentType: "javascript", contains: "REFRESH_MS = 5000"},
	} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodGet, testCase.path, nil)
		router.ServeHTTP(recorder, request)

		require.Equal(t, http.StatusOK, recorder.Code, testCase.path)
		assert.Contains(t, recorder.Header().Get("Content-Type"), testCase.contentType)
		assert.Contains(t, recorder.Body.String(), testCase.contains)
	}
}

// TestWebDashboardHasNoDatabaseAccess proves the browser code stays on the HTTP
// API boundary and never embeds a SQLite client or database path.
func TestWebDashboardHasNoDatabaseAccess(t *testing.T) {
	router := routes.NewRouter(&routes.Dependencies{})
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/ui/assets/app.js", nil)
	router.ServeHTTP(recorder, request)
	require.Equal(t, http.StatusOK, recorder.Code)

	script := strings.ToLower(recorder.Body.String())
	assert.NotContains(t, script, "sqlite")
	assert.NotContains(t, script, "database")
	for _, path := range []string{"/v1/signal-rules", "/v1/label-rules", "/v1/action-rules", "/v1/events", "/v1/deliveries"} {
		assert.Contains(t, script, path)
	}
}

// TestWebDashboardRedirectsCanonicalPath keeps relative asset resolution stable.
func TestWebDashboardRedirectsCanonicalPath(t *testing.T) {
	router := routes.NewRouter(&routes.Dependencies{})
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/ui", nil)
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusPermanentRedirect, recorder.Code)
	assert.Equal(t, "/ui/", recorder.Header().Get("Location"))
}
