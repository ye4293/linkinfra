package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func paginationQuery(t *testing.T, route, target string) (pagesize, page string, hasPagesize bool) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	server := gin.New()
	server.Use(NormalizePagination())
	server.GET(route, func(c *gin.Context) {
		pagesize, hasPagesize = c.GetQuery("pagesize")
		page = c.Query("page")
	})
	server.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, target, nil))
	return
}

func TestNormalizePagination(t *testing.T) {
	cases := []struct {
		route, target string
		wantSize      string
		wantHasSize   bool
		wantPage      string
	}{
		{"/api/token/", "/api/token/?pagesize=10000000&page=2", "500", true, "2"},
		{"/api/token/", "/api/token/?pagesize=-1", "", false, ""}, // Limit(-1) 会取消限制
		{"/api/token/", "/api/token/?pagesize=abc", "", false, ""},
		{"/api/token/", "/api/token/?pagesize=20&page=-3", "20", true, ""},   // 负页码去掉
		{"/api/log/self", "/api/log/self?pagesize=10000", "10000", true, ""}, // 导出
		{"/api/log/self", "/api/log/self?pagesize=99999", "10000", true, ""},
	}
	for _, c := range cases {
		size, page, has := paginationQuery(t, c.route, c.target)
		if size != c.wantSize || has != c.wantHasSize || page != c.wantPage {
			t.Errorf("%s: pagesize=%q(has=%v) page=%q, want %q(has=%v) %q", c.target, size, has, page, c.wantSize, c.wantHasSize, c.wantPage)
		}
	}
}
