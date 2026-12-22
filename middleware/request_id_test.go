package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// 客户端给的 X-Request-ID 会写进日志和审计记录：超长或带换行等字符的不用。
func TestRequestIdRejectsUnsafeClientValues(t *testing.T) {
	gin.SetMode(gin.TestMode)
	server := gin.New()
	server.Use(RequestId())
	server.GET("/id", func(c *gin.Context) {})
	for header, keep := range map[string]bool{
		"req-123_abc.4:5":         true,
		strings.Repeat("a", 65):   false,
		"evil\nINJECTED log line": false,
		"<script>":                false,
	} {
		req := httptest.NewRequest(http.MethodGet, "/id", nil)
		req.Header.Set("X-Request-ID", header)
		w := httptest.NewRecorder()
		server.ServeHTTP(w, req)
		id := w.Header().Get("X-Request-ID")
		if (id == header) != keep {
			t.Errorf("header %q: got id %q, keep=%v", header, id, keep)
		}
	}
}
