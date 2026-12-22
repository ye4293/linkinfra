package safehttp

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/url"
	"syscall"
)

// RedactNetworkError 把网络层错误换成不含地址的说明，返回 (说明, 是否是网络层错误)。
//
// 上游请求失败时，原始错误形如 `do request failed: Post "https://10.0.3.8:8443/v1/chat": dial tcp
// 10.0.3.8:8443: connect: connection refused`，原样返回给用户、写进用户能看到的日志，
// 就把渠道的 base_url、内网地址和端口暴露了（new-api 2802c7a9 修过同类问题）。
// 说明里保留错误类别（timeout、connection refused、no such host 等）：重试和自动禁用渠道的关键词
// 可能按这些词匹配。
func RedactNetworkError(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	var urlErr *url.Error
	var opErr *net.OpError
	var dnsErr *net.DNSError
	network := errors.As(err, &urlErr) || errors.As(err, &opErr) || errors.As(err, &dnsErr) || errors.Is(err, ErrBlockedAddress)
	if !network {
		return "", false
	}
	return "upstream request failed: " + networkErrorCategory(err), true
}

func networkErrorCategory(err error) string {
	var dnsErr *net.DNSError
	var netErr net.Error
	var certErr *tls.CertificateVerificationError
	var unknownAuth x509.UnknownAuthorityError
	var hostnameErr x509.HostnameError
	switch {
	case errors.Is(err, ErrBlockedAddress):
		return "destination address is not allowed"
	case errors.As(err, &dnsErr):
		if dnsErr.IsNotFound {
			return "no such host"
		}
		return "dns lookup failed"
	case errors.Is(err, context.Canceled):
		return "request canceled"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "timeout"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection refused"
	case errors.Is(err, syscall.ECONNRESET):
		return "connection reset by peer"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "unexpected EOF"
	case errors.As(err, &certErr), errors.As(err, &unknownAuth), errors.As(err, &hostnameErr):
		return "tls certificate verification failed"
	}
	return "network error"
}
