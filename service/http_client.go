package service

import (
	"errors"
	"net/http"

	"github.com/songquanpeng/one-api/common/outbound"
)

func GetHttpClientWithProxy(proxyURL string) (*http.Client, error) {
	return NewProxyHttpClient(proxyURL)
}

func ResetProxyClientCache() {
	outbound.Client.CloseIdleConnections()
}

func NewProxyHttpClient(proxyURL string) (*http.Client, error) {
	if proxyURL != "" {
		return nil, errors.New("outbound proxies require a separately enforced egress policy")
	}
	return outbound.Client, nil
}
