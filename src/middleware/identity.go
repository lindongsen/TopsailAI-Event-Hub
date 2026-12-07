package middleware

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"event_hub/src/utils"
)

// ExternalUserIDHeader carries the caller identity.
const ExternalUserIDHeader = "x-external-user-id"

// IdentityKey is the gin context key holding the validated identity.
const IdentityKey = "external_user_id"

// RequireIdentity rejects a request that carries no usable caller identity.
//
// The identity is validated and then discarded: it is never stored, never used to
// classify data, and never influences labelling, routing, or delivery. Its only
// purpose is to gate access in a future permission system. A present but empty or
// whitespace-only header is treated as missing rather than normalized into a
// valid identity, because accepting it would let an anonymous caller pass as an
// identified one.
func RequireIdentity() gin.HandlerFunc {
	return func(c *gin.Context) {
		identity := strings.TrimSpace(c.GetHeader(ExternalUserIDHeader))
		if identity == "" {
			utils.Warn("request rejected: missing caller identity", map[string]any{
				"path":   c.Request.URL.Path,
				"method": c.Request.Method,
			})
			utils.Fail(c, http.StatusUnauthorized, utils.CodeUnauthorized,
				"x-external-user-id header is required")
			c.Abort()
			return
		}

		c.Set(IdentityKey, identity)
		c.Next()
	}
}

// Identity returns the validated caller identity, or an empty string when the
// middleware did not run. Callers must not persist the value.
func Identity(c *gin.Context) string {
	if v, ok := c.Get(IdentityKey); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}
