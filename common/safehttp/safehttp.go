// Package safehttp 限制服务端发出的 HTTP 请求能连到哪里（SSRF 防护）。
//
// 服务端会按别人给的地址发请求：用户在多模态消息、视频参考图、回调地址里填的 URL，管理员配置的
// 渠道 base_url、通知 webhook。不加限制时，这些地址可以指向内网服务和云元数据
// （169.254.169.254 能拿到实例的临时凭证）。one-api 在 2026-12-20 的入侵里就被这样探测过内网。
//
// 检查放在 net.Dialer.Control 里，针对的是 DNS 解析之后真正要连的 IP：域名解析到内网（包括
// DNS rebinding）、重定向到内网，都在建立连接前被拦下。
//
// 两种策略：
//   - 上游（Upstream）：渠道、通知等管理员配置的地址。云元数据等地址始终拦截；内网地址默认拦截，
//     设置 ALLOW_PRIVATE_UPSTREAM=true 后放行（自建在内网的上游，例如本机的 Ollama）。
//   - 严格（Strict）：用户提交的 URL。不论 ALLOW_PRIVATE_UPSTREAM 如何，内网一律拦截，也不走环境代理。
package safehttp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
)

// ErrBlockedAddress 目标地址不允许访问。
var ErrBlockedAddress = errors.New("destination address is not allowed")

func mustCIDRs(cidrs ...string) []*net.IPNet {
	nets := make([]*net.IPNet, 0, len(cidrs))
	for _, c := range cidrs {
		_, n, err := net.ParseCIDR(c)
		if err != nil {
			panic(err)
		}
		nets = append(nets, n)
	}
	return nets
}

// alwaysBlocked 任何情况下都不能连：云元数据、链路本地、未指定地址、组播、广播。
var alwaysBlocked = mustCIDRs(
	"0.0.0.0/8",
	"169.254.0.0/16",     // 链路本地，含 AWS / GCP / Azure 元数据 169.254.169.254
	"100.100.100.200/32", // 阿里云元数据
	"224.0.0.0/4",
	"255.255.255.255/32",
	"::/128",
	"fe80::/10",
	"fd00:ec2::254/128", // AWS IPv6 元数据
	"ff00::/8",
)

// privateRanges 内网、回环和保留地址：上游策略下可以用 ALLOW_PRIVATE_UPSTREAM 放行。
var privateRanges = mustCIDRs(
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"127.0.0.0/8",
	"100.64.0.0/10", // 运营商级 NAT
	"198.18.0.0/15", // 基准测试
	"240.0.0.0/4",   // 保留
	"::1/128",
	"fc00::/7",
)

// nat64 64:ff9b::/96 里嵌着一个 IPv4 地址，按嵌入的地址判断。
var nat64 = mustCIDRs("64:ff9b::/96")[0]

func contains(nets []*net.IPNet, ip net.IP) bool {
	for _, n := range nets {
		if n.Contains(ip) {
			return true
		}
	}
	return false
}

// CheckIP 判断 ip 能不能连。allowPrivate 为 true 时放行内网和回环，但云元数据等地址仍然拦截。
func CheckIP(ip net.IP, allowPrivate bool) error {
	if ip == nil {
		return ErrBlockedAddress
	}
	if v4 := ip.To4(); v4 != nil { // 也覆盖 ::ffff:a.b.c.d 这种映射地址
		ip = v4
	} else if nat64.Contains(ip) {
		ip = net.IPv4(ip[12], ip[13], ip[14], ip[15]).To4()
	}
	if contains(alwaysBlocked, ip) {
		return fmt.Errorf("%w: %s", ErrBlockedAddress, ip)
	}
	if !allowPrivate && contains(privateRanges, ip) {
		return fmt.Errorf("%w: %s", ErrBlockedAddress, ip)
	}
	return nil
}

// AllowPrivateUpstream 是否允许管理员配置的上游指向内网（环境变量 ALLOW_PRIVATE_UPSTREAM=true）。
func AllowPrivateUpstream() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("ALLOW_PRIVATE_UPSTREAM")), "true")
}

func control(allowPrivate func() bool) func(network, address string, _ syscall.RawConn) error {
	return func(network, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return fmt.Errorf("%w: %s", ErrBlockedAddress, address)
		}
		return CheckIP(net.ParseIP(host), allowPrivate())
	}
}

// UpstreamDialer 返回按上游策略检查目标地址的拨号器。
func UpstreamDialer(timeout, keepAlive time.Duration) *net.Dialer {
	return &net.Dialer{Timeout: timeout, KeepAlive: keepAlive, Control: control(AllowPrivateUpstream)}
}

// strictAllowPrivate 只在测试里打开（见 AllowPrivateForTest）。
var strictAllowPrivate atomic.Bool

// AllowPrivateForTest 让严格客户端临时允许内网地址，返回恢复函数。只给测试用：
// httptest 的服务器监听在 127.0.0.1，不打开就连不上。
func AllowPrivateForTest() (restore func()) {
	old := strictAllowPrivate.Swap(true)
	return func() { strictAllowPrivate.Store(old) }
}

func strictDialer(timeout time.Duration) *net.Dialer {
	return &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second, Control: control(strictAllowPrivate.Load)}
}

// GuardDefaultTransport 给 http.DefaultTransport 装上按上游策略检查的拨号器：
// 项目里大量的 http.Get、http.DefaultClient 和没有指定 Transport 的 http.Client 都走它。
//
// 环境变量里配置了代理（HTTP(S)_PROXY）时不装：那时拨号连的是代理本身，代理常常就在本机或内网，
// 装上会让所有出站请求失败，而目标地址由代理去连，这里也检查不到。返回 false 表示没有装。
func GuardDefaultTransport() bool {
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !ok {
		return false
	}
	probe, _ := http.NewRequest(http.MethodGet, "https://example.com", nil)
	if proxyURL, _ := http.ProxyFromEnvironment(probe); proxyURL != nil {
		return false
	}
	transport.DialContext = UpstreamDialer(30*time.Second, 30*time.Second).DialContext
	return true
}

// ValidateURL 检查 URL 的格式：只允许 http / https，必须有主机名。
// 目标 IP 是否允许在建立连接时检查（见 CheckIP），这里不解析域名。
func ValidateURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("unsupported URL scheme %q", u.Scheme)
	}
	if u.Hostname() == "" {
		return errors.New("URL has no host")
	}
	return nil
}

// ValidateUpstreamURL 检查管理员配置的上游地址：格式合法，并且字面 IP 符合上游策略。
// 域名在保存时不解析（解析结果会变），连接时由拨号器检查。
func ValidateUpstreamURL(raw string) error {
	if err := ValidateURL(raw); err != nil {
		return err
	}
	u, _ := url.Parse(strings.TrimSpace(raw))
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		return CheckIP(ip, AllowPrivateUpstream())
	}
	lower := strings.ToLower(host)
	if !AllowPrivateUpstream() && (lower == "localhost" || strings.HasSuffix(lower, ".localhost") ||
		strings.HasSuffix(lower, ".internal") || strings.HasSuffix(lower, ".local")) {
		return fmt.Errorf("%w: %s", ErrBlockedAddress, host)
	}
	return nil
}

const maxRedirects = 5

// NewUserURLClient 返回请求用户提交的 URL 用的客户端：按严格策略检查每一次连接（包括重定向之后的），
// 不走环境代理，最多跟随 5 次重定向。
func NewUserURLClient(timeout time.Duration) *http.Client {
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           strictDialer(10 * time.Second).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          20,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: timeout,
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= maxRedirects {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
				return fmt.Errorf("unsupported redirect scheme %q", req.URL.Scheme)
			}
			return nil
		},
	}
}

// UserURLClient 默认的用户 URL 客户端，总超时 60 秒。
var UserURLClient = NewUserURLClient(60 * time.Second)

// ErrTooLarge 响应体超过上限。
var ErrTooLarge = errors.New("response body is too large")

// ReadAllLimited 最多读 max 字节，超过时返回 ErrTooLarge，不会把整个响应读进内存。
func ReadAllLimited(r io.Reader, max int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > max {
		return nil, ErrTooLarge
	}
	return data, nil
}

// GetUserURL 用 UserURLClient 下载用户提交的 URL，响应体最多 max 字节。
// 返回的错误不含目标地址的网络细节（连接被拒绝、内网 IP 等），可以直接给用户看。
func GetUserURL(ctx context.Context, raw string, max int64) (body []byte, contentType string, err error) {
	if err := ValidateURL(raw); err != nil {
		return nil, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, "", err
	}
	resp, err := UserURLClient.Do(req)
	if err != nil {
		if errors.Is(err, ErrBlockedAddress) {
			return nil, "", errors.New("the URL points to a private or reserved address")
		}
		return nil, "", errors.New("failed to fetch the URL")
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("failed to fetch the URL: HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > max {
		return nil, "", ErrTooLarge
	}
	body, err = ReadAllLimited(resp.Body, max)
	if err != nil {
		if errors.Is(err, ErrTooLarge) {
			return nil, "", err
		}
		return nil, "", errors.New("failed to read the URL")
	}
	return body, resp.Header.Get("Content-Type"), nil
}
