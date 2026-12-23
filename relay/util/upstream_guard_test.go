package util

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// relay 的共享客户端按上游策略检查目标地址：渠道 base_url 指向内网时默认连不上，
// UPSTREAM_ALLOWED_IPS 明确列出该地址 时放行（测试里的上游在 127.0.0.1）。
func TestRelayClientsCheckUpstreamAddress(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()

	for name, client := range map[string]*http.Client{"HTTPClient": HTTPClient, "ImpatientHTTPClient": ImpatientHTTPClient} {
		t.Setenv("UPSTREAM_ALLOWED_IPS", "")
		if resp, err := client.Get(server.URL); err == nil {
			resp.Body.Close()
			t.Errorf("%s: private upstream reached without UPSTREAM_ALLOWED_IPS", name)
		}
		t.Setenv("UPSTREAM_ALLOWED_IPS", "127.0.0.1")
		resp, err := client.Get(server.URL)
		if err != nil {
			t.Errorf("%s: private upstream blocked with UPSTREAM_ALLOWED_IPS: %v", name, err)
			continue
		}
		resp.Body.Close()
	}
}
