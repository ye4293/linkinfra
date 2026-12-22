package router

import (
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
)

// 渠道的 base_url 不能指向云元数据；默认也不能指向内网（one-api 12-20 入侵里攻击者就这样探测内网）。
func TestChannelBaseURLCannotTargetInternalAddresses(t *testing.T) {
	env := newConsoleEnv(t, &model.Channel{}, &model.Ability{})
	root := env.addUser("ssrf-root", common.RoleRootUser)
	client := env.as(root)
	create := func(baseURL string) apiResult {
		return client.call("POST", "/api/channel/", map[string]interface{}{
			"name": "probe", "type": 1, "key": "sk-test", "base_url": baseURL, "models": "gpt-4o", "group": "default",
		})
	}

	t.Setenv("ALLOW_PRIVATE_UPSTREAM", "")
	for _, target := range []string{"http://169.254.169.254/latest/api/token#", "http://127.0.0.1:30370", "http://172.31.8.28:30370", "http://localhost:11434", "file:///etc/passwd"} {
		result := create(target)
		require.False(t, result.Success, "%s: %s", target, result.Raw)
		require.Contains(t, result.Message, "Invalid base URL", target)
	}
	var count int64
	require.NoError(t, model.DB.Model(&model.Channel{}).Count(&count).Error)
	require.Zero(t, count)

	// 自建在内网的上游：显式打开 ALLOW_PRIVATE_UPSTREAM 后可以保存；云元数据仍然不行。
	t.Setenv("ALLOW_PRIVATE_UPSTREAM", "true")
	require.False(t, create("http://169.254.169.254/").Success)
	result := create("http://10.0.0.8:11434")
	require.NotContains(t, result.Message, "Invalid base URL", result.Raw)
}
