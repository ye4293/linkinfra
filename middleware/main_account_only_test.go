package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// MainAccountOnly 只放行主用户；没有经过登录鉴权时拒绝，而不是当成主用户放行。
func TestMainAccountOnly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name string
		// identify 模拟前面的鉴权中间件往上下文里写了什么；nil 表示没有经过鉴权。
		identify func(c *gin.Context)
		status   int
		reached  bool
	}{
		{"主用户", func(c *gin.Context) { c.Set(ctxKeyParentId, 0) }, http.StatusOK, true},
		{"子用户", func(c *gin.Context) { c.Set(ctxKeyParentId, 42) }, http.StatusForbidden, false},
		{"没有经过鉴权", nil, http.StatusUnauthorized, false},
		{"上下文里的值类型不对", func(c *gin.Context) { c.Set(ctxKeyParentId, "0") }, http.StatusUnauthorized, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reached := false
			r := gin.New()
			if tc.identify != nil {
				r.Use(tc.identify)
			}
			r.GET("/guarded", MainAccountOnly(), func(c *gin.Context) {
				reached = true
				c.Status(http.StatusOK)
			})
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/guarded", nil))
			require.Equal(t, tc.status, w.Code)
			require.Equal(t, tc.reached, reached)
			if !tc.reached {
				require.Contains(t, w.Body.String(), `"success":false`)
			}
		})
	}
}
