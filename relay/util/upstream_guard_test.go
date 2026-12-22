package util

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// relay 的共享客户端按上游策略检查目标地址：渠道 base_url 指向内网时默认连不上，
// ALLOW_PRIVATE_UPSTREAM=true 时放行（测试里的上游在 127.0.0.1）。
func TestRelayClientsCheckUpstreamAddress(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()

	for name, client := range map[string]*http.Client{"HTTPClient": HTTPClient, "ImpatientHTTPClient": ImpatientHTTPClient} {
		t.Setenv("ALLOW_PRIVATE_UPSTREAM", "")
		if resp, err := client.Get(server.URL); err == nil {
			resp.Body.Close()
			t.Errorf("%s: private upstream reached without ALLOW_PRIVATE_UPSTREAM", name)
		}
		t.Setenv("ALLOW_PRIVATE_UPSTREAM", "true")
		resp, err := client.Get(server.URL)
		if err != nil {
			t.Errorf("%s: private upstream blocked with ALLOW_PRIVATE_UPSTREAM: %v", name, err)
			continue
		}
		resp.Body.Close()
	}
}
