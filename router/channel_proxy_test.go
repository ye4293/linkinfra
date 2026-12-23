package router

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/common/outbound"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
)

func TestChannelProxyManagement(t *testing.T) {
	t.Setenv("UPSTREAM_ALLOWED_IPS", "127.0.0.1")
	t.Cleanup(outbound.ResetProxyTransports)
	env := newConsoleEnv(t, &model.Channel{}, &model.Ability{})
	client := env.as(env.addUser("proxy-root", common.RoleRootUser))

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Proxy-Authorization") != "" {
			t.Error("直连带有代理凭据")
		}
		fmt.Fprint(w, `{"data":[{"id":"direct"}]}`)
	}))
	defer upstream.Close()
	var responseRequests atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host != upstream.Listener.Addr().String() || !r.URL.IsAbs() ||
			r.Header.Get("Proxy-Authorization") != "Basic dXNlcjpwYXNz" ||
			r.Header.Get("Authorization") != "Bearer channel-key" {
			t.Error("代理请求地址或鉴权不符")
		}
		if r.URL.Path == "/v1/responses" {
			responseRequests.Add(1)
			fmt.Fprint(w, `{"id":"test","object":"response"}`)
			return
		}
		if r.URL.Path != "/v1/models" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"data":[{"id":"proxied"}]}`)
	}))
	defer proxy.Close()
	address := strings.Replace(proxy.URL, "://", "://user:pass@", 1)
	payload := map[string]any{
		"name": "proxy-test", "type": common.ChannelTypeOpenAI, "group": "Start",
		"base_url": upstream.URL, "key": "channel-key", "models": "gpt-5-codex",
	}
	for _, invalid := range []string{
		`{"proxy":true}`, `{"proxy":null}`, `{"Proxy":"http://8.8.8.8"}`,
		`{"proxy":"ftp://name:secret@8.8.8.8"}`, `{"proxy":"http://10.0.0.1:3128"}`,
		`{"proxy":"socks5://169.254.169.254"}`,
	} {
		payload["config"] = invalid
		result := client.call("POST", "/api/channel/", payload)
		require.False(t, result.Success)
		require.Contains(t, result.Message, "Invalid channel proxy")
		require.NotContains(t, result.Raw, "secret")
	}
	payload["config"] = fmt.Sprintf(`{"proxy":%q,"billing_tag":"kept"}`, address)
	created := client.call("POST", "/api/channel/", payload)
	require.True(t, created.Success, created.Raw)
	var ch model.Channel
	require.NoError(t, env.db.First(&ch).Error)
	require.Equal(t, address, ch.GetProxy())
	detail := fmt.Sprintf("/api/channel/%d", ch.Id)
	fetchPath := fmt.Sprintf("/api/channel/fetch_models/%d", ch.Id)
	for _, path := range []string{"/api/channel/?page=1&pagesize=10", "/api/channel/search?keyword=proxy-test"} {
		list := client.call("GET", path, nil)
		require.True(t, list.Success, list.Raw)
		require.Contains(t, list.Raw, "kept")
		require.NotContains(t, list.Raw, "user:pass")
	}
	invalid := client.call("PUT", "/api/channel/", map[string]any{"id": ch.Id, "config": `{"proxy":"http://8.8.8.8/path"}`})
	require.False(t, invalid.Success)
	require.True(t, client.call("PUT", "/api/channel/", map[string]any{"id": ch.Id, "name": "renamed"}).Success)
	client.call("GET", detail, nil).decode(t, &ch)
	require.Equal(t, address, ch.GetProxy())

	for _, tc := range []struct {
		method, path string
		body         any
		want         string
	}{
		{"POST", "/api/channel/fetch_models", map[string]any{"base_url": upstream.URL, "type": 1, "key": "channel-key", "proxy": address}, "proxied"},
		{"GET", fetchPath, nil, "proxied"},
		{"POST", fetchPath, map[string]string{"proxy": ""}, "direct"},
		{"GET", fetchPath, nil, "proxied"},
	} {
		got := client.call(tc.method, tc.path, tc.body)
		require.True(t, got.Success, got.Raw)
		require.JSONEq(t, fmt.Sprintf(`[%q]`, tc.want), string(got.Data))
	}
	result := client.call("POST", fmt.Sprintf("/api/channel/test/%d", ch.Id), map[string]string{"model": "gpt-5-codex"})
	require.True(t, result.Success, result.Raw)
	require.EqualValues(t, 1, responseRequests.Load())
	require.Eventually(t, func() bool {
		var stored model.Channel
		return env.db.First(&stored, ch.Id).Error == nil && stored.TestTime > 0
	}, time.Second, 10*time.Millisecond)
	config.MemoryCacheEnabled = true
	model.InitChannelCache()
	cached, err := model.CacheGetChannel(ch.Id)
	require.NoError(t, err)
	require.Equal(t, address, cached.GetProxy())
	require.True(t, client.call("PUT", "/api/channel/", map[string]any{"id": ch.Id, "config": "{}"}).Success)
	cached, err = model.CacheGetChannel(ch.Id)
	require.NoError(t, err)
	require.Empty(t, cached.GetProxy())
	require.JSONEq(t, `["direct"]`, string(client.call("GET", fetchPath, nil).Data))
	require.JSONEq(t, `["proxied"]`, string(client.call("POST", fetchPath, map[string]string{"proxy": address}).Data))
	require.JSONEq(t, `["direct"]`, string(client.call("GET", fetchPath, nil).Data))
}

func TestChannelProxyRelayRetry(t *testing.T) {
	t.Setenv("UPSTREAM_ALLOWED_IPS", "127.0.0.1")
	t.Cleanup(outbound.ResetProxyTransports)
	env := newConsoleEnv(t, &model.Channel{}, &model.Ability{})
	oldRetry, oldDisable, oldBatch, oldMetrics := config.RetryTimes, config.AutomaticDisableChannelEnabled, config.BatchUpdateEnabled, config.ModelMetricsV2Enabled
	t.Cleanup(func() {
		config.RetryTimes, config.AutomaticDisableChannelEnabled, config.BatchUpdateEnabled, config.ModelMetricsV2Enabled = oldRetry, oldDisable, oldBatch, oldMetrics
	})
	config.RetryTimes, config.AutomaticDisableChannelEnabled, config.BatchUpdateEnabled, config.ModelMetricsV2Enabled = 1, false, false, false
	common.GroupRatio = map[string]float64{"Start": 1}
	user := env.addUser("proxy-user", common.RoleCommonUser, func(u *model.User) { u.Quota = 100000 })
	token := model.Token{UserId: user.Id, Key: "proxyrelay", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: 100000}
	require.NoError(t, env.db.Create(&token).Error)
	var proxied, direct atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		direct.Add(1)
		if r.Header.Get("Authorization") != "Bearer fallback" || r.Header.Get("Proxy-Authorization") != "" {
			t.Error("重试未切换到直连渠道")
		}
		fmt.Fprint(w, `{"model":"jev-1.13.0","answers":{"check":{"type":"noul","noul":0.99}},"usage":{"input_tokens":1000,"output_tokens":200}}`)
	}))
	defer upstream.Close()
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxied.Add(1)
		if r.Header.Get("Authorization") != "Bearer primary" || !r.URL.IsAbs() || r.Host != upstream.Listener.Addr().String() {
			t.Error("首选渠道没有使用正确代理")
		}
		w.WriteHeader(529)
		fmt.Fprint(w, `{"detail":"overloaded"}`)
	}))
	defer proxy.Close()
	for i, key := range []string{"primary", "fallback"} {
		priority := int64(2 - i)
		ch := model.Channel{Name: key, Key: key, Type: common.ChannelTypeTypesafe, Status: common.ChannelStatusEnabled, BaseURL: &upstream.URL, Models: "jev-latest", Group: "Start", Priority: &priority}
		if i == 0 {
			ch.Config = fmt.Sprintf(`{"proxy":%q}`, proxy.URL)
		}
		require.NoError(t, ch.Insert())
	}
	r := gin.New()
	SetRelayRouter(r)
	req := httptest.NewRequest("POST", "/v1/systemone", strings.NewReader(`{"model":"jev-latest","state":"hello","questions":{"check":{"type":"noul","instructions":"Greeting?"}}}`))
	req.Header.Set("Authorization", "Bearer sk-"+token.Key)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var response map[string]any
	require.NoError(t, json.NewDecoder(rec.Body).Decode(&response))
	require.Contains(t, response, "answers")
	require.EqualValues(t, 1, proxied.Load())
	require.EqualValues(t, 1, direct.Load())
}
