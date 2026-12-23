package outbound

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestChannelProxyValidation(t *testing.T) {
	for raw, want := range map[string]string{
		" http://Proxy.Example/ ":           "http://proxy.example:80",
		"https://user:p%40ss@proxy.example": "https://user:p%40ss@proxy.example:443",
		"socks5://[2606:4700:4700::1111]":   "socks5://[2606:4700:4700::1111]:1080",
		"SOCKS5H://proxy.example:3128/":     "socks5h://proxy.example:3128",
	} {
		u, err := ParseProxy(raw)
		require.NoError(t, err)
		require.Equal(t, want, u.String())
	}
	for _, raw := range []string{
		"example.com:8080", "ftp://example.com", "http://", "http://:80", "http://example.com:",
		"http://example.com:65536", "https://example.com:0", "http://example.com/path",
		"http://example.com?", "http://example.com#", "http://example.com/%2f",
		"http://user:secret@proxy.example:bad", "http://user:%0a@example.com",
	} {
		_, err := ParseProxy(raw)
		require.ErrorIs(t, err, ErrInvalidProxy, raw)
		require.NotContains(t, err.Error(), "secret")
	}
	t.Setenv("UPSTREAM_ALLOWED_IPS", "")
	for _, raw := range []string{"socks5://127.0.0.1", "https://10.0.0.2", "http://169.254.169.254"} {
		require.ErrorIs(t, ValidateProxy(context.Background(), raw), ErrBlocked)
	}
	t.Setenv("UPSTREAM_ALLOWED_IPS", "127.0.0.1,169.254.169.254")
	require.NoError(t, ValidateProxy(context.Background(), "socks5h://127.0.0.1"))
	require.ErrorIs(t, ValidateProxy(context.Background(), "http://169.254.169.254"), ErrBlocked)
}

func TestChannelProxyIsolationAndPolicy(t *testing.T) {
	t.Setenv("UPSTREAM_ALLOWED_IPS", "127.0.0.1")
	t.Cleanup(ResetProxyTransports)
	var hits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "https://1.1.1.1/", http.StatusFound)
			return
		}
		fmt.Fprint(w, r.Header.Get("Proxy-Authorization"))
	}))
	defer proxy.Close()
	base := &http.Client{Transport: Default, Timeout: 3 * time.Second}
	direct, err := WithProxy(base, " ")
	require.NoError(t, err)
	require.Same(t, base, direct)
	var previous *http.Client
	for _, password := range []string{"first", "second"} {
		raw := strings.Replace(proxy.URL, "://", "://user:"+password+"@", 1)
		client, err := WithProxy(base, raw)
		require.NoError(t, err)
		require.Equal(t, base.Timeout, client.Timeout)
		require.NotSame(t, base.Transport, client.Transport)
		alias, err := WithProxy(base, raw+"/")
		require.NoError(t, err)
		require.Same(t, client.Transport, alias.Transport)
		if previous != nil {
			require.NotSame(t, previous.Transport, client.Transport)
		}
		previous = client
		resp, err := client.Get("http://8.8.8.8/models")
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		require.NoError(t, err)
		require.Equal(t, "Basic "+base64.StdEncoding.EncodeToString([]byte("user:"+password)), string(body))
	}
	for _, target := range []string{"http://10.0.0.1", "http://169.254.169.254", "http://8.8.8.8/redirect"} {
		_, err := previous.Get(target)
		require.ErrorIs(t, err, ErrBlocked)
	}
	require.EqualValues(t, 3, hits.Load())
	// 代理不可用时不能直连，即使上游可达。
	proxy.Close()
	upstream := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("意外直连上游") }))
	defer upstream.Close()
	_, err = previous.Get(upstream.URL)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "second")
}

func TestChannelProxyHTTPSConnect(t *testing.T) {
	t.Setenv("UPSTREAM_ALLOWED_IPS", "127.0.0.1")
	t.Cleanup(ResetProxyTransports)
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" || r.Header.Get("Authorization") != "Bearer key" {
			t.Error("上游凭据错误")
		}
		fmt.Fprint(w, "ok")
	}))
	defer upstream.Close()
	for _, secure := range []bool{false, true} {
		t.Run(fmt.Sprintf("tls=%v", secure), func(t *testing.T) {
			var connects atomic.Int32
			handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "CONNECT" || r.Host != upstream.Listener.Addr().String() ||
					r.Header.Get("Proxy-Authorization") != "Basic dXNlcjpwYXNz" || r.Header.Get("Authorization") != "" {
					http.Error(w, "invalid tunnel", 403)
					return
				}
				connects.Add(1)
				to, err := net.DialTimeout("tcp", upstream.Listener.Addr().String(), time.Second)
				if err != nil {
					t.Error(err)
					return
				}
				defer to.Close()
				from, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				defer from.Close()
				fmt.Fprint(from, "HTTP/1.1 200 Connection Established\r\n\r\n")
				go io.Copy(to, from)
				io.Copy(from, to)
			})
			proxy := httptest.NewUnstartedServer(handler)
			if secure {
				proxy.StartTLS()
			} else {
				proxy.Start()
			}
			defer proxy.Close()
			raw := strings.Replace(proxy.URL, "://", "://user:pass@", 1)
			req, err := http.NewRequest("GET", upstream.URL, nil)
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer key")
			resp, err := Do(upstream.Client(), req, raw)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, "ok", string(body))
			require.EqualValues(t, 1, connects.Load())
		})
	}
}

func TestChannelSOCKSProxy(t *testing.T) {
	t.Setenv("UPSTREAM_ALLOWED_IPS", "127.0.0.1")
	t.Cleanup(ResetProxyTransports)
	for _, scheme := range []string{"socks5", "socks5h"} {
		t.Run(scheme, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			require.NoError(t, err)
			defer listener.Close()
			done := make(chan struct{})
			go func() {
				defer close(done)
				conn, err := listener.Accept()
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.Close()
				conn.SetDeadline(time.Now().Add(3 * time.Second))
				// 协商用户名密码认证，验证 CONNECT 目标。
				for _, step := range []struct{ want, reply []byte }{
					{[]byte{5, 2, 0, 2}, []byte{5, 2}},
					{[]byte("\x01\x04user\x04pass"), []byte{1, 0}},
					{[]byte{5, 1, 0, 1, 8, 8, 8, 8, 0, 80}, []byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 80}},
				} {
					got := make([]byte, len(step.want))
					if _, err := io.ReadFull(conn, got); err != nil || string(got) != string(step.want) {
						t.Error("SOCKS5 握手失败", err)
						return
					}
					conn.Write(step.reply)
				}
				req, err := http.ReadRequest(bufio.NewReader(conn))
				if err != nil || req.URL.Path != "/models" || req.Header.Get("Proxy-Authorization") != "" {
					t.Error("隧道内请求错误", err)
					return
				}
				fmt.Fprint(conn, "HTTP/1.1 204 No Content\r\nConnection: close\r\n\r\n")
			}()
			base := &http.Client{Transport: Default, Timeout: 4 * time.Second}
			client, err := WithProxy(base, scheme+"://user:pass@"+listener.Addr().String())
			require.NoError(t, err)
			resp, err := client.Get("http://8.8.8.8/models")
			require.NoError(t, err)
			resp.Body.Close()
			<-done
			require.Equal(t, 204, resp.StatusCode)
		})
	}
}
