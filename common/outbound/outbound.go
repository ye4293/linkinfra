package outbound

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"
)

var ErrBlocked = errors.New("outbound destination is not permitted")

var excluded = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("168.63.129.16/32"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("3fff::/20"),
}

var publicIPv6 = netip.MustParsePrefix("2000::/3")

func allowed(host string, addr netip.Addr) bool {
	if !addr.IsValid() || addr.Zone() != "" {
		return false
	}
	addr = addr.Unmap()
	if addr.IsPrivate() || addr.IsLoopback() {
		if addr.String() != host || host == "fd00:ec2::254" {
			return false
		}
		for _, approved := range strings.Split(os.Getenv("UPSTREAM_ALLOWED_IPS"), ",") {
			if strings.TrimSpace(approved) == host {
				return true
			}
		}
		return false
	}
	if !addr.IsGlobalUnicast() || (addr.Is6() && !publicIPv6.Contains(addr)) {
		return false
	}
	for _, prefix := range excluded {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

type lookupFunc func(context.Context, string, string) ([]netip.Addr, error)

func resolve(ctx context.Context, host string, lookup lookupFunc) ([]netip.Addr, error) {
	if host == "" || strings.Contains(host, "%") {
		return nil, ErrBlocked
	}
	addrs, err := lookup(ctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		return nil, ErrBlocked
	}
	for _, addr := range addrs {
		if !allowed(host, addr) {
			return nil, ErrBlocked
		}
	}
	return addrs, nil
}

func Dialer(timeout time.Duration) func(context.Context, string, string) (net.Conn, error) {
	dialer := &net.Dialer{Timeout: timeout, KeepAlive: 30 * time.Second}
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, ErrBlocked
		}
		addrs, err := resolve(ctx, host, net.DefaultResolver.LookupNetIP)
		if err != nil {
			return nil, err
		}
		for _, addr := range addrs {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(addr.Unmap().String(), port))
			if err == nil {
				return conn, nil
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("upstream connection failed")
	}
}

func validURL(target *url.URL) bool {
	return target != nil && (target.Scheme == "http" || target.Scheme == "https") &&
		target.Hostname() != "" && target.User == nil && target.Fragment == ""
}

func ValidateURL(ctx context.Context, raw string) error {
	target, err := url.Parse(raw)
	if err != nil || !validURL(target) || strings.Contains(raw, "#") {
		return ErrBlocked
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_, err = resolve(ctx, target.Hostname(), net.DefaultResolver.LookupNetIP)
	return err
}

func directOnly(req *http.Request) (*url.URL, error) {
	if !validURL(req.URL) {
		return nil, ErrBlocked
	}
	if req.Response != nil && req.Response.Request != nil {
		previous := req.Response.Request.URL
		if previous.Scheme != req.URL.Scheme || !strings.EqualFold(previous.Host, req.URL.Host) {
			return nil, ErrBlocked
		}
	}
	return nil, nil
}

func Secure(transport *http.Transport, timeout time.Duration) *http.Transport {
	transport.Proxy = directOnly
	transport.DialContext = Dialer(timeout)
	return transport
}

var Default = Secure(http.DefaultTransport.(*http.Transport).Clone(), 30*time.Second)
var Client = &http.Client{Transport: Default}
