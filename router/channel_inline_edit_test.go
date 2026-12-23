package router

import (
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
)

func TestChannelInlineEditPreservesMultiKeySettings(t *testing.T) {
	env := newConsoleEnv(t, &model.Channel{}, &model.Ability{}, &model.UserAuditLog{})
	client := env.as(env.addUser("channel-root", common.RoleRootUser))
	created := client.call("POST", "/api/channel/", map[string]any{
		"name": "channel-inline", "type": 1, "models": "test", "group": "Start",
		"key": "first\nsecond", "key_selection_mode": 1, "batch_import_mode": 1,
	})
	require.True(t, created.Success, created.Raw)
	var ch model.Channel
	require.NoError(t, env.db.First(&ch).Error)
	require.True(t, ch.MultiKeyInfo.IsMultiKey)
	require.Equal(t, model.KeySelectionRandom, ch.MultiKeyInfo.KeySelectionMode)
	require.Equal(t, model.BatchImportAppend, ch.MultiKeyInfo.BatchImportMode)

	edit := func(fields map[string]any) *model.Channel {
		t.Helper()
		fields["id"] = ch.Id
		result := client.call("PUT", "/api/channel/", fields)
		require.True(t, result.Success, result.Raw)
		saved, err := model.GetChannelById(ch.Id, true)
		require.NoError(t, err)
		return saved
	}

	for _, patch := range []map[string]any{
		{"status": common.ChannelStatusManuallyDisabled},
		{"priority": 5, "weight": 42},
		{"config": "{}"},
		{"key": "  "},
	} {
		saved := edit(patch)
		require.Equal(t, ch.Key, saved.Key)
		require.Equal(t, ch.MultiKeyInfo, saved.MultiKeyInfo)
	}
	appended := edit(map[string]any{"key": "third"})
	require.Equal(t, []string{"first", "second", "third"}, appended.ParseKeys())

	// 零值表示用户明确选择轮询和覆盖。
	changed := edit(map[string]any{"key_selection_mode": 0, "batch_import_mode": 0})
	require.Equal(t, model.KeySelectionPolling, changed.MultiKeyInfo.KeySelectionMode)
	require.Equal(t, model.BatchImportOverride, changed.MultiKeyInfo.BatchImportMode)
	replaced := edit(map[string]any{"key": "replacement"})
	require.Equal(t, "replacement", replaced.Key)
}
