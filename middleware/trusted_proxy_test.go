package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

func clientIPFor(t *testing.T, env map[string]string, remoteAddr string, headers map[string]string) string {
	t.Helper()
	for k, v := range env {
		t.Setenv(k, v)
	}
	gin.SetMode(gin.TestMode)
	server := gin.New()
	if err := ConfigureClientIP(server); err != nil {
		t.Fatalf("configure: %v", err)
	}
	var got string
	server.GET("/ip", func(c *gin.Context) { got = c.ClientIP() })
	req := httptest.NewRequest(http.MethodGet, "/ip", nil)
	req.RemoteAddr = remoteAddr
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	server.ServeHTTP(httptest.NewRecorder(), req)
	return got
}

// 经过 ALB（私有地址）的请求：取 ALB 追加在末尾的真实地址，客户端伪造在左边的内容不算数。
func TestClientIPBehindALB(t *testing.T) {
	got := clientIPFor(t, nil, "10.0.3.17:41234", map[string]string{
		"X-Forwarded-For": "6.6.6.6, 203.0.113.9",
		"X-Real-IP":       "7.7.7.7",
	})
	if got != "203.0.113.9" {
		t.Fatalf("client ip = %s, want 203.0.113.9", got)
	}
}

// 不经过代理直连的请求：X-Forwarded-For / X-Real-IP 一概不看。
func TestClientIPIgnoresHeadersFromUntrustedPeer(t *testing.T) {
	got := clientIPFor(t, nil, "198.51.100.4:5555", map[string]string{
		"X-Forwarded-For": "6.6.6.6",
		"X-Real-IP":       "7.7.7.7",
	})
	if got != "198.51.100.4" {
		t.Fatalf("client ip = %s, want 198.51.100.4", got)
	}
}

// X-Real-IP 不会被 ALB 清理，即使来自受信任的代理也不采用。
func TestClientIPIgnoresXRealIP(t *testing.T) {
	got := clientIPFor(t, nil, "10.0.3.17:41234", map[string]string{"X-Real-IP": "7.7.7.7"})
	if got != "10.0.3.17" {
		t.Fatalf("client ip = %s, want 10.0.3.17", got)
	}
}

func TestClientIPCustomProxiesAndNone(t *testing.T) {
	got := clientIPFor(t, map[string]string{"TRUSTED_PROXIES": "none"}, "10.0.3.17:1", map[string]string{"X-Forwarded-For": "203.0.113.9"})
	if got != "10.0.3.17" {
		t.Fatalf("none: client ip = %s", got)
	}
	got = clientIPFor(t, map[string]string{"TRUSTED_PROXIES": "198.51.100.0/24"}, "198.51.100.4:1", map[string]string{"X-Forwarded-For": "203.0.113.9"})
	if got != "203.0.113.9" {
		t.Fatalf("custom: client ip = %s", got)
	}
}

func TestClientIPRejectsBadConfig(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, env := range []map[string]string{
		{"TRUSTED_PROXIES": "not-an-ip"},
		{"TRUSTED_PLATFORM": "somecdn"},
	} {
		for k, v := range env {
			t.Setenv(k, v)
		}
		if err := ConfigureClientIP(gin.New()); err == nil {
			t.Errorf("%v: expected error", env)
		}
		for k := range env {
			t.Setenv(k, "")
		}
	}
}
