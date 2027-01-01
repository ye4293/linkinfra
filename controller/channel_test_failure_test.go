package controller

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
)

func TestChannelTestNonHTTPAdaptor(t *testing.T) {
	// 无效凭据让讯飞适配器在发起 WebSocket 连接前返回错误。
	ch := &model.Channel{Type: common.ChannelTypeXunfei, Key: "invalid-credentials", Models: "spark"}
	err, _, _, _ := testChannel(ch, "spark", false)
	require.Error(t, err)
	got := channelTestErrorDetails(ch, err)
	require.Zero(t, got.status)
	require.Equal(t, "invalid_auth", got.code)
	require.Contains(t, got.reason, "invalid auth")
}

func TestChannelTestNetworkErrors(t *testing.T) {
	for _, tc := range []struct {
		cause  error
		reason string
	}{
		{context.DeadlineExceeded, "timed out"},
		{&net.DNSError{Name: "internal.example", IsNotFound: true}, "no such host"},
		{errors.New("channel proxy refused connection"), "channel proxy refused connection"},
		{errors.New("dial tcp 10.0.0.1:8443"), "network error"},
	} {
		err := &url.Error{Op: "Post", URL: "https://internal.example?key=hidden", Err: tc.cause}
		got := channelTestErrorDetails(&model.Channel{}, fmt.Errorf("do request failed: %w", err))
		require.Equal(t, 0, got.status)
		require.Equal(t, "do_request_failed", got.code)
		require.Contains(t, got.reason, tc.reason)
		require.NotContains(t, got.reason, "internal")
		require.NotContains(t, got.reason, "hidden")
		require.NotContains(t, got.reason, "10.0.")
	}
}

func TestChannelTestRedactsBeforeTruncation(t *testing.T) {
	headers := `{"X-Auth":"hidden-header"}`
	ch := &model.Channel{Key: "hidden-key\nhidden-second", HeaderOverride: &headers,
		Config: `{"proxy":"socks5://admin:hidden-password@127.0.0.1:8080"}`}
	reason := "鉴权失败\n" + "hidden-key hidden-second hidden-header hidden-password " +
		"Basic hidden-credential api-key=hidden-extra 10.1.1.1:8443 " + strings.Repeat("长", 600)
	got := channelTestErrorDetails(ch, &channelTestFailure{401, "hidden-key", reason})
	require.Equal(t, "upstream_error", got.code)
	require.True(t, utf8.ValidString(got.reason))
	require.Contains(t, got.reason, "鉴权失败")
	require.Less(t, utf8.RuneCountInString(got.reason), 530)
	for _, secret := range []string{"hidden", "10.1.1.1", "8443", "\n"} {
		require.NotContains(t, got.reason, secret)
	}
}

func TestChannelTestPreservesLargeResponse(t *testing.T) {
	body := []byte(`{"error":null,"output":"` + strings.Repeat("a", 128<<10) + `"}`)
	resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body))}
	require.Nil(t, inspectChannelTestResponse(resp))
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.Equal(t, body, got)
}
