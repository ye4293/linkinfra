package safehttp

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestCheckIP(t *testing.T) {
	cases := []struct {
		ip           string
		strict       bool // 严格策略下是否放行
		allowPrivate bool // ALLOW_PRIVATE_UPSTREAM 时是否放行
	}{
		{"8.8.8.8", true, true},
		{"2606:4700:4700::1111", true, true},
		{"10.1.2.3", false, true},
		{"172.20.0.1", false, true},
		{"192.168.1.1", false, true},
		{"127.0.0.1", false, true},
		{"100.64.0.1", false, true},
		{"::1", false, true},
		{"fd12::1", false, true},
		{"::ffff:10.0.0.1", false, true}, // IPv4 映射地址按 IPv4 判断
		{"64:ff9b::a00:1", false, true},  // NAT64 里嵌的 10.0.0.1
		// 云元数据、链路本地、未指定地址：任何时候都不放行。
		{"169.254.169.254", false, false},
		{"::ffff:169.254.169.254", false, false},
		{"100.100.100.200", false, false},
		{"fd00:ec2::254", false, false},
		{"0.0.0.0", false, false},
		{"::", false, false},
		{"fe80::1", false, false},
		{"224.0.0.1", false, false},
	}
	for _, c := range cases {
		ip := net.ParseIP(c.ip)
		if got := CheckIP(ip, false) == nil; got != c.strict {
			t.Errorf("CheckIP(%s, strict) allowed=%v, want %v", c.ip, got, c.strict)
		}
		if got := CheckIP(ip, true) == nil; got != c.allowPrivate {
			t.Errorf("CheckIP(%s, allowPrivate) allowed=%v, want %v", c.ip, got, c.allowPrivate)
		}
	}
}

// 严格客户端连不上回环地址，不论 ALLOW_PRIVATE_UPSTREAM；用域名（解析到回环）也一样。
func TestUserURLClientBlocksLoopback(t *testing.T) {
	t.Setenv("ALLOW_PRIVATE_UPSTREAM", "true")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("secret")) }))
	defer server.Close()

	for _, raw := range []string{server.URL, strings.Replace(server.URL, "127.0.0.1", "localhost", 1)} {
		_, _, err := GetUserURL(context.Background(), raw, 1024)
		if err == nil || !strings.Contains(err.Error(), "private or reserved") {
			t.Errorf("%s: err = %v, want blocked", raw, err)
		}
		// 错误里不带目标的网络细节。
		if err != nil && strings.Contains(err.Error(), "127.0.0.1") {
			t.Errorf("%s: error leaks address: %v", raw, err)
		}
	}
}

// 重定向到内网同样被拦：检查发生在每一次连接上。
func TestUserURLClientBlocksRedirectToPrivate(t *testing.T) {
	restore := AllowPrivateForTest()
	internal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("secret")) }))
	defer internal.Close()
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 测试里两个服务器都在 127.0.0.1；先放行第一跳，第二跳之前关闭放行。
		restore()
		http.Redirect(w, r, internal.URL, http.StatusFound)
	}))
	defer front.Close()

	if _, _, err := GetUserURL(context.Background(), front.URL, 1024); err == nil {
		t.Fatal("redirect to a private address was followed")
	}
}

func TestGetUserURLLimitsSize(t *testing.T) {
	t.Cleanup(AllowPrivateForTest())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", 2048)))
	}))
	defer server.Close()

	if _, _, err := GetUserURL(context.Background(), server.URL, 1024); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
	body, _, err := GetUserURL(context.Background(), server.URL, 4096)
	if err != nil || len(body) != 2048 {
		t.Fatalf("body=%d err=%v", len(body), err)
	}
}

func TestGetUserURLRejectsOtherSchemes(t *testing.T) {
	for _, raw := range []string{"file:///etc/passwd", "gopher://127.0.0.1:6379/_", "ftp://example.com/x", "http://"} {
		if _, _, err := GetUserURL(context.Background(), raw, 1024); err == nil {
			t.Errorf("%s accepted", raw)
		}
	}
}

// 上游策略：内网默认拦截，ALLOW_PRIVATE_UPSTREAM=true 时放行；元数据始终拦截。
func TestUpstreamDialer(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()
	addr := strings.TrimPrefix(server.URL, "http://")
	dialer := UpstreamDialer(time.Second, time.Second)

	t.Setenv("ALLOW_PRIVATE_UPSTREAM", "")
	if conn, err := dialer.DialContext(context.Background(), "tcp", addr); err == nil {
		conn.Close()
		t.Fatal("private upstream dialed without ALLOW_PRIVATE_UPSTREAM")
	}
	t.Setenv("ALLOW_PRIVATE_UPSTREAM", "true")
	conn, err := dialer.DialContext(context.Background(), "tcp", addr)
	if err != nil {
		t.Fatalf("private upstream blocked with ALLOW_PRIVATE_UPSTREAM: %v", err)
	}
	conn.Close()
}

func TestValidateUpstreamURL(t *testing.T) {
	t.Setenv("ALLOW_PRIVATE_UPSTREAM", "")
	for _, raw := range []string{"http://169.254.169.254/latest/api/token#", "http://127.0.0.1:30370", "http://172.31.8.28:30370", "http://localhost:11434", "http://metadata.google.internal", "file:///etc/passwd"} {
		if err := ValidateUpstreamURL(raw); err == nil {
			t.Errorf("%s accepted", raw)
		}
	}
	if err := ValidateUpstreamURL("https://api.openai.com"); err != nil {
		t.Errorf("public upstream rejected: %v", err)
	}
	t.Setenv("ALLOW_PRIVATE_UPSTREAM", "true")
	if err := ValidateUpstreamURL("http://localhost:11434"); err != nil {
		t.Errorf("private upstream rejected with ALLOW_PRIVATE_UPSTREAM: %v", err)
	}
	if err := ValidateUpstreamURL("http://169.254.169.254/"); err == nil {
		t.Error("metadata accepted with ALLOW_PRIVATE_UPSTREAM")
	}
}
