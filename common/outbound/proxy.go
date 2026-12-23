package outbound

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// 不在错误中拼接原始地址，代理 URL 可能包含密码。
var ErrInvalidProxy = errors.New("invalid channel proxy URL")

// ParseProxy 只接受代理节点地址。空值表示使用原客户端，绝不隐式启用环境代理。
func ParseProxy(raw string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || strings.ContainsAny(raw, "?#") ||
		strings.Contains(u.Hostname(), "%") || strings.HasSuffix(u.Host, ":") ||
		(u.EscapedPath() != "" && u.EscapedPath() != "/") {
		return nil, ErrInvalidProxy
	}
	var port string
	switch u.Scheme {
	case "http":
		port = "80"
	case "https":
		port = "443"
	case "socks5", "socks5h":
		port = "1080"
	default:
		return nil, ErrInvalidProxy
	}
	if u.Port() != "" {
		n, err := strconv.Atoi(u.Port())
		if err != nil || n < 1 || n > 65535 {
			return nil, ErrInvalidProxy
		}
		port = strconv.Itoa(n)
	}
	if u.User != nil {
		name := u.User.Username()
		pass, _ := u.User.Password()
		if name == "" || strings.ContainsAny(name+pass, "\r\n\x00") ||
			(strings.HasPrefix(u.Scheme, "socks") && (len(name) > 255 || len(pass) > 255)) {
			return nil, ErrInvalidProxy
		}
	}
	u.Host = net.JoinHostPort(strings.ToLower(u.Hostname()), port)
	u.Path, u.RawPath = "", ""
	return u, nil
}

func ValidateProxy(ctx context.Context, raw string) error {
	u, err := ParseProxy(raw)
	if err != nil || u == nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err = resolve(ctx, u.Hostname(), net.DefaultResolver.LookupNetIP)
	return err
}

// 同一代理可复用连接，但必须隔离不同的鉴权信息和基础传输配置。
type proxyKey struct {
	base    *http.Transport
	address string
}

const maxProxyTransports = 128

var proxyTransports = struct {
	sync.Mutex
	entries map[proxyKey]*http.Transport
	order   []proxyKey
}{entries: make(map[proxyKey]*http.Transport)}

func ResetProxyTransports() {
	proxyTransports.Lock()
	defer proxyTransports.Unlock()
	for _, transport := range proxyTransports.entries {
		transport.CloseIdleConnections()
	}
	clear(proxyTransports.entries)
	proxyTransports.order = nil
}

// CheckedProxy 同时约束 HTTP 和 WebSocket 的上游目标。
func CheckedProxy(proxy *url.URL) func(*http.Request) (*url.URL, error) {
	return func(req *http.Request) (*url.URL, error) {
		if _, err := directOnly(req); err != nil {
			return nil, err
		}
		if req.Host != "" && !strings.EqualFold(req.Host, req.URL.Host) {
			return nil, ErrBlocked
		}
		if err := ValidateURL(req.Context(), req.URL.String()); err != nil {
			return nil, err
		}
		return proxy, nil
	}
}

func transportForProxy(base *http.Transport, proxy *url.URL) *http.Transport {
	key := proxyKey{base, proxy.String()}
	proxyTransports.Lock()
	defer proxyTransports.Unlock()
	if cached := proxyTransports.entries[key]; cached != nil {
		return cached
	}
	t := base.Clone()
	// 代理连接仍由受限拨号器解析并直拨已校验 IP。上游由可信代理解析，
	// 因此每次请求（包括复用连接及重定向）都要单独检查目标。
	t.DialContext = Dialer(30 * time.Second)
	t.DialTLS, t.DialTLSContext = nil, nil
	t.Proxy = CheckedProxy(proxy)
	t.OnProxyConnectResponse = func(_ context.Context, _ *url.URL, _ *http.Request, resp *http.Response) error {
		if resp.StatusCode != http.StatusOK {
			return errors.New("channel proxy refused connection")
		}
		return nil
	}
	if len(proxyTransports.order) == maxProxyTransports {
		old := proxyTransports.order[0]
		proxyTransports.order = proxyTransports.order[1:]
		proxyTransports.entries[old].CloseIdleConnections()
		delete(proxyTransports.entries, old)
	}
	proxyTransports.entries[key] = t
	proxyTransports.order = append(proxyTransports.order, key)
	return t
}

// WithProxy 保留原客户端的超时和重定向策略，不修改共享客户端。
func WithProxy(base *http.Client, raw string) (*http.Client, error) {
	proxy, err := ParseProxy(raw)
	if err != nil {
		return nil, err
	}
	if proxy == nil {
		return base, nil
	}
	transport := Default
	if base.Transport != nil {
		var ok bool
		transport, ok = base.Transport.(*http.Transport)
		if !ok {
			return nil, errors.New("unsupported channel HTTP transport")
		}
	}
	client := *base
	client.Transport = transportForProxy(transport, proxy)
	return &client, nil
}

func Do(base *http.Client, req *http.Request, raw string) (*http.Response, error) {
	client, err := WithProxy(base, raw)
	if err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	return client.Do(req)
}
