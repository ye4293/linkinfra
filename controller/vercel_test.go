package controller

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/relay/channel/vercel"
	"github.com/stretchr/testify/require"
)

func TestVercelRegistrationAndModelDiscovery(t *testing.T) {
	t.Setenv("UPSTREAM_ALLOWED_IPS", "127.0.0.1")
	require.Equal(t, 51, common.ChannelTypeVercel)
	require.Equal(t, "Vercel", channelTypeDisplayName(common.ChannelTypeVercel))
	require.Equal(t, "Vercel", common.GetCatalogProvider(common.ChannelTypeVercel, ""))
	require.Equal(t, vercel.ModelList, channelId2Models[common.ChannelTypeVercel])
	require.Equal(t, "aws", openAIModelsMap["claude-sonnet-4-6"].OwnedBy)
	require.Equal(t, "https://ai-gateway.vercel.sh/v1/models", buildModelsURL(common.ChannelTypeVercel, ""))

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/proxy/v1/models" || r.Header.Get("Authorization") != "Bearer gateway-key" {
			t.Error("unexpected models URL or authentication")
		}
		_, _ = io.WriteString(w, `{"data":[{"id":"anthropic/claude-sonnet-4.6"},{"id":"anthropic/claude-opus-5.5-fast"},{"id":"anthropic/claude-opus-5.5-batch"},{"id":"openai/gpt-5.5"}]}`)
	}))
	defer upstream.Close()
	models, err := fetchUpstreamModelList(common.ChannelTypeVercel, upstream.URL+"/proxy/v1/", "gateway-key", "")
	require.NoError(t, err)
	require.Equal(t, []string{"anthropic/claude-sonnet-4.6", "anthropic/claude-opus-5.5-fast"}, models)
}

func TestVercelUpstreamSyncFollowsActualModel(t *testing.T) {
	add, remove := upstreamCollectPendingChangesFromModels(
		[]string{"claude-opus-4-6", "claude-sonnet-4-6-thinking", "claude-sonnet-4-5-20250929", "anthropic/claude-haiku-5.5", "claude-opus-4-7"},
		[]string{"anthropic/claude-opus-4.6", "anthropic/claude-sonnet-4.6", "anthropic/claude-haiku-4.5", "anthropic/claude-haiku-5.5", "anthropic/claude-fable-5.2"},
		nil,
		map[string]string{"claude-opus-4-6": "claude-haiku-4-5-20251001"},
		common.ChannelTypeVercel,
	)
	require.ElementsMatch(t, []string{"anthropic/claude-fable-5.2", "anthropic/claude-opus-4.6"}, add)
	require.ElementsMatch(t, []string{"claude-opus-4-7", "claude-sonnet-4-5-20250929"}, remove)
}
