package utils

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// Response is the unified API envelope returned by every endpoint.
type Response struct {
	Code      int    `json:"code"`
	Message   string `json:"message"`
	Data      any    `json:"data"`
	RequestID string `json:"request_id"`
	Timestamp int64  `json:"timestamp"`
}

// Business status codes. Zero means success.
const (
	CodeOK             = 0
	CodeInvalidRequest = 1001
	CodeUnauthorized   = 1002
	CodeNotFound       = 1003
	CodeConflict       = 1004
	CodeInternalError  = 1005
	CodeUnavailable    = 1006
	CodeRuleInvalid    = 1007
	CodeStorageFailed  = 1008
)

// RequestIDKey is the gin context key holding the request identifier.
const RequestIDKey = "request_id"

// RequestIDHeader is the response header carrying the request identifier.
const RequestIDHeader = "X-Request-Id"

// RequestIDMiddleware assigns a request identifier and echoes it in the header.
func RequestIDMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(RequestIDHeader)
		if id == "" {
			id = newRequestID()
		}
		c.Set(RequestIDKey, id)
		c.Header(RequestIDHeader, id)
		c.Next()
	}
}

// newRequestID returns a random identifier for request correlation.
func newRequestID() string {
	buf := make([]byte, 12)
	if _, err := rand.Read(buf); err != nil {
		return "req_unknown"
	}
	return "req_" + hex.EncodeToString(buf)
}

// RequestID reads the identifier assigned by RequestIDMiddleware.
func RequestID(c *gin.Context) string {
	if v, ok := c.Get(RequestIDKey); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

// NowMillis returns the current UTC time in milliseconds. Responses and stored
// records share this single source, so the two never disagree about "now".
func NowMillis() int64 {
	return time.Now().UTC().UnixMilli()
}

// Success writes a successful envelope.
func Success(c *gin.Context, data any) {
	c.JSON(http.StatusOK, Response{
		Code:      CodeOK,
		Message:   "success",
		Data:      data,
		RequestID: RequestID(c),
		Timestamp: NowMillis(),
	})
}

// Fail writes an error envelope with the given HTTP status and business code.
func Fail(c *gin.Context, httpStatus, code int, message string) {
	c.JSON(httpStatus, Response{
		Code:      code,
		Message:   message,
		Data:      nil,
		RequestID: RequestID(c),
		Timestamp: NowMillis(),
	})
}
