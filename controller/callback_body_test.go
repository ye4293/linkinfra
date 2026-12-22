package controller

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestReadCallbackBodyLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for size, ok := range map[int]bool{10: true, 1024: true, 1025: false} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/cb", bytes.NewReader(make([]byte, size)))
		body, err := readCallbackBody(c, 1024)
		if (err == nil) != ok || (ok && len(body) != size) {
			t.Errorf("size %d: len=%d err=%v", size, len(body), err)
		}
	}
}
