package safehttp

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestRedactNetworkError(t *testing.T) {
	// 一个已关闭的端口：connection refused。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := ln.Addr().String()
	ln.Close()
	_, refused := http.Get("http://" + closedAddr + "/v1/chat/completions")

	// 超时：服务端不回响应。
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(200 * time.Millisecond) }))
	defer slow.Close()
	_, timeout := (&http.Client{Timeout: 20 * time.Millisecond}).Get(slow.URL)

	// 不存在的域名（.invalid 保证解析不到；离线时可能是别的 DNS 错误）。
	// 域名解析失败。直接构造：真实解析的结果依赖本机网络（透明代理的 fake-ip 会让它变成连接错误）。
	dns := &url.Error{Op: "Post", URL: "http://upstream.example.invalid/v1", Err: &net.OpError{
		Op: "dial", Net: "tcp", Err: &net.DNSError{Err: "no such host", Name: "upstream.example.invalid", IsNotFound: true},
	}}

	cases := []struct {
		name       string
		err        error
		categories []string
		leaks      []string
	}{
		{"refused", fmt.Errorf("do request failed: %w", refused), []string{"connection refused"}, []string{closedAddr, "127.0.0.1"}},
		{"timeout", timeout, []string{"timeout"}, []string{strings.TrimPrefix(slow.URL, "http://")}},
		{"dns", dns, []string{"no such host", "dns lookup failed"}, []string{"upstream.example.invalid"}},
		{"blocked", fmt.Errorf("dial: %w: 10.0.0.8", ErrBlockedAddress), []string{"destination address is not allowed"}, []string{"10.0.0.8"}},
	}
	for _, c := range cases {
		if c.err == nil {
			t.Fatalf("%s: expected an error", c.name)
		}
		msg, ok := RedactNetworkError(c.err)
		if !ok {
			t.Errorf("%s: not recognized as a network error: %v", c.name, c.err)
			continue
		}
		matched := false
		for _, cat := range c.categories {
			matched = matched || strings.HasSuffix(msg, cat)
		}
		if !matched {
			t.Errorf("%s: message %q, want one of %v", c.name, msg, c.categories)
		}
		for _, leak := range c.leaks {
			if strings.Contains(msg, leak) {
				t.Errorf("%s: message %q leaks %q", c.name, msg, leak)
			}
		}
	}

	if _, ok := RedactNetworkError(errors.New("invalid model name")); ok {
		t.Error("business error treated as network error")
	}
}
