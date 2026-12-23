package controller

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common/config"
)

func TestGetOptionsFiltersAccessKey(t *testing.T) {
	gin.SetMode(gin.TestMode)
	config.OptionMapRWMutex.Lock()
	config.OptionMap = map[string]string{
		"CfFileAccessKey":  "plain-key-should-hide",
		"CfFileSecretKey":  "plain-secret-should-hide",
		"CfFileEndpoint":   "https://example.com",
		"TurnstileSiteKey": "public-site-key",
	}
	config.OptionMapRWMutex.Unlock()
	t.Cleanup(func() {
		config.OptionMapRWMutex.Lock()
		config.OptionMap = nil
		config.OptionMapRWMutex.Unlock()
	})

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	GetOptions(c)
	body := w.Body.String()
	if strings.Contains(body, "CfFileAccessKey") || strings.Contains(body, "plain-key-should-hide") {
		t.Fatalf("access key leaked in GetOptions: %s", body)
	}
	if !strings.Contains(body, "TurnstileSiteKey") {
		t.Fatalf("public site key should still be returned: %s", body)
	}
}
