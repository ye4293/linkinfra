package service

import (
	"net/http"

	"github.com/songquanpeng/one-api/common/outbound"
)

func GetHttpClientWithProxy(proxyURL string) (*http.Client, error) {
	return NewProxyHttpClient(proxyURL)
}

func ResetProxyClientCache() {
	outbound.ResetProxyTransports()
	outbound.Client.CloseIdleConnections()
}

func NewProxyHttpClient(proxyURL string) (*http.Client, error) {
	return outbound.WithProxy(outbound.Client, proxyURL)
}
