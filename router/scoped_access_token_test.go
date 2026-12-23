package router

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
)

func issueScoped(t *testing.T, owner *consoleClient, permissions any) (createdPersonalToken, *consoleClient) {
	t.Helper()
	body := map[string]any{"name": "integration", "password": consolePassword, "expires_in_days": 90}
	if _, ok := permissions.(string); ok {
		body["template"] = permissions
	} else {
		body["scopes"] = permissions
	}
	result := owner.call("POST", personalTokensPath, body)
	require.True(t, result.Success, result.Raw)
	var token createdPersonalToken
	result.decode(t, &token)
	require.NotEmpty(t, token.Scopes)
	require.WithinDuration(t, time.Now().Add(90*24*time.Hour), time.Unix(token.ExpiresAt, 0), 5*time.Second)
	return token, owner.env.withToken("Bearer " + token.Token)
}

func TestScopedMonitorAndAudit(t *testing.T) {
	e := newConsoleEnv(t, &model.PersonalAccessToken{}, &model.Channel{}, &model.Ability{}, &model.UserAuditLog{})
	owner := e.as(e.addUser("monitor", common.RoleRootUser))
	secret := "never-return-credential"
	channel := model.Channel{Name: "test-site", Type: 1, Models: "chat", Key: secret, HeaderOverride: &secret, Config: secret, Other: secret, BaseURL: &secret, OtherSettings: secret, AutoDisabledReason: &secret}
	require.NoError(t, e.db.Create(&channel).Error)
	require.NoError(t, e.db.Create(&model.Log{Type: model.LogTypeConsume, ModelName: "chat", Quota: 998, Content: secret, Other: secret, ChannelId: channel.Id}).Error)
	require.NoError(t, e.db.Create(&model.Log{Type: model.LogTypeManage, ModelName: "not-consumption", Content: secret}).Error)
	token, client := issueScoped(t, owner, "monitor")
	for _, path := range []string{"/api/user/self", "/api/channel/", "/api/channel/search?keyword=test-site", "/api/channel/1", "/api/log/", "/api/log/search?keyword=chat", "/api/log/stat"} {
		res := client.get(path)
		require.True(t, res.Success, "%s %s", path, res.Raw)
		require.NotContains(t, res.Raw, secret)
		require.NotContains(t, res.Raw, "not-consumption")
		if strings.HasPrefix(path, "/api/channel/") {
			require.Contains(t, res.Raw, "test-site")
			require.NotContains(t, res.Raw, `"key"`)
		}
		if strings.HasPrefix(path, "/api/log/") {
			require.Contains(t, res.Raw, "998")
		}
	}
	require.NotContains(t, client.get("/api/channel/search?keyword="+secret).Raw, "test-site")
	require.Contains(t, owner.get("/api/channel/1").Raw, secret)
	for _, path := range []string{"/api/channel/1/keys/details", "/api/channel/test", "/api/channel/update_balance", "/api/channel/clear_quota/1", "/api/channel/fetch_models/1", "/api/user/", "/api/token/", "/api/option/", personalTokensPath, "/api/user/token", "/api/user/mfa/status", "/api/log/self"} {
		result := client.get(path)
		require.Equal(t, 403, result.Status, path)
		require.NotContains(t, result.Raw, secret)
	}
	require.Equal(t, 403, client.call("PUT", "/api/channel/", map[string]any{"id": 1, "status": 2}).Status)
	require.Equal(t, 403, client.call("DELETE", "/api/channel/1", nil).Status)
	require.Equal(t, 403, client.call("DELETE", "/api/log/?target_timestamp=1", nil).Status)
	var listed []model.PersonalAccessToken
	list := owner.get(personalTokensPath)
	require.NotContains(t, list.Raw, token.Token)
	list.decode(t, &listed)
	require.Len(t, listed, 1)
	require.Positive(t, listed[0].LastUsedAt)
	require.NotEmpty(t, listed[0].LastUsedIP)
	var events []model.UserAuditLog
	require.NoError(t, e.db.Where("auth_method = ?", "personal_access_token").Find(&events).Error)
	require.NotEmpty(t, events)
	var allowed, denied bool
	for _, ev := range events {
		require.Contains(t, ev.Detail, `"personal_token_id":1`)
		require.NotContains(t, ev.Detail, token.Token)
		if ev.Path == "/api/channel/" && ev.Method == "GET" && ev.Success {
			allowed = true
		}
		if ev.StatusCode == 403 && !ev.Success {
			denied = true
		}
	}
	require.True(t, allowed && denied)
}

func TestScopedTokenLifecycle(t *testing.T) {
	e := newConsoleEnv(t, &model.PersonalAccessToken{}, &model.Channel{}, &model.UserAuditLog{})
	root := e.addUser("root", common.RoleRootUser)
	owner := e.as(root)
	plain := e.as(e.addUser("bob", common.RoleCommonUser))
	admin := e.as(e.addUser("admin", common.RoleAdminUser))
	for _, body := range []map[string]any{
		{"scopes": []string{"channels:read"}}, {"template": "monitor"}, {"scopes": []string{"*"}}, {"scopes": []string{"profile:read", "profile:read"}},
		{"scopes": []string{}}, {"scopes": nil}, {"template": "personal", "scopes": []string{"users:write"}}, {"expires_in_days": -1, "template": "personal"},
	} {
		body["name"], body["password"] = "forbidden", consolePassword
		require.False(t, plain.call("POST", personalTokensPath, body).Success)
	}
	require.NotContains(t, plain.get(personalTokensPath).Raw, "channels:read")
	require.NotContains(t, admin.get(personalTokensPath).Raw, "settings:read")
	require.Contains(t, owner.get(personalTokensPath).Raw, "settings:read")
	require.Equal(t, 403, admin.call("POST", personalTokensPath, map[string]any{"name": "invalid", "password": consolePassword, "scopes": []string{"settings:read"}}).Status)
	issued, client := issueScoped(t, owner, []string{"channels:read"})
	require.True(t, client.get("/api/channel/").Success)
	require.Equal(t, 403, client.get("/api/user/self").Status)
	browser := e.browser()
	require.True(t, browser.login(root.Username).Success)
	for _, scheme := range []string{"Bearer ", "bearer  ", ""} {
		browser.auth = scheme + issued.Token
		require.Equal(t, 403, browser.get("/api/option/").Status)
	}
	url := fmt.Sprintf("%s/%d", personalTokensPath, issued.Id)
	body := map[string]any{"name": "changed", "template": "personal"}
	require.False(t, owner.call("PUT", url, body).Success)
	body["password"] = consolePassword
	require.Equal(t, 404, plain.call("PUT", url, body).Status)
	require.Equal(t, 403, client.call("PUT", url, body).Status)
	changed := owner.call("PUT", url, body)
	require.True(t, changed.Success, changed.Raw)
	require.NotContains(t, changed.Raw, issued.Token)
	require.True(t, client.get("/api/user/self").Success)
	require.Equal(t, 403, client.get("/api/channel/").Status)
	body["template"] = "monitor"
	require.True(t, owner.call("PUT", url, body).Success)
	require.True(t, client.get("/api/channel/").Success)
	e.setUserColumns(root.Id, map[string]any{"role": common.RoleCommonUser})
	require.Equal(t, 401, client.get("/api/channel/").Status)
	require.True(t, client.get("/api/user/self").Success)
	require.NoError(t, e.db.Model(&model.PersonalAccessToken{}).Where("id = ?", issued.Id).Update("expires_at", time.Now().Unix()-1).Error)
	require.Equal(t, 401, client.get("/api/user/self").Status)
	require.Contains(t, client.get("/api/user/self").Raw, "token_expired")
	body["template"] = "personal"
	require.Equal(t, 404, owner.call("PUT", url, body).Status)
	require.True(t, owner.call("DELETE", url, nil).Success)
	require.Equal(t, 401, client.get("/api/user/self").Status)
}

func TestScopedChannelBoundaries(t *testing.T) {
	e := newConsoleEnv(t, &model.Channel{}, &model.Ability{}, &model.PersonalAccessToken{}, &model.UserAuditLog{})
	owner := e.as(e.addUser("admin", common.RoleAdminUser))
	ch := model.Channel{Name: "before", Type: 1, Models: "x", Key: "private-upstream", Config: `{"ak":"private-id"}`, Group: "default", Status: 1}
	require.NoError(t, ch.Insert())
	_, ops := issueScoped(t, owner, "operations")
	_, editor := issueScoped(t, owner, []string{"channels:write"})
	_, manager := issueScoped(t, owner, "management")
	for _, body := range []string{`{"id":1,"status":2,"name":"change"}`, `{"id":1,"status":2,"Key":"value"}`, `{"id":1,"config":"{}"}`, `{"id":1,"status":2,"base_url":"https://example.com"}`} {
		require.Equal(t, 403, ops.call("PUT", "/api/channel/", body).Status, body)
	}
	require.Equal(t, 403, editor.call("PUT", "/api/channel/", `{"id":1,"status":2}`).Status)
	require.Equal(t, 403, editor.call("PUT", "/api/channel/", `{"id":1,"header_override":"{}"}`).Status)
	for _, entry := range []struct {
		c    *consoleClient
		body string
	}{
		{ops, `{"id":1,"status":2}`}, {editor, `{"id":1,"name":"after","priority":15}`},
		{manager, `{"id":1,"key":"changed-private","status":1}`},
	} {
		result := entry.c.call("PUT", "/api/channel/", entry.body)
		require.True(t, result.Success, result.Raw)
		require.NotContains(t, result.Raw, "private")
	}
	stored, err := model.GetChannelById(1, true)
	require.NoError(t, err)
	require.Equal(t, "after", stored.Name)
	require.Equal(t, "changed-private", stored.Key)
	require.Equal(t, int64(15), stored.GetPriority())
	var ability model.Ability
	require.NoError(t, e.db.Where("channel_id = ?", ch.Id).First(&ability).Error)
	require.True(t, ability.Enabled)
	require.Equal(t, int64(15), *ability.Priority)
	for _, body := range []map[string]any{
		{"id": 1, "base_url": "https://example.com"}, {"id": 1, "type": 2},
		{"id": 1, "config": `{"region":"other"}`}, {"id": 1, "header_override": "{}"},
	} {
		require.Equal(t, 403, manager.call("PUT", "/api/channel/", body).Status)
	}
	patch := manager.call("PUT", "/api/channel/", map[string]any{"id": 1, "config": `{"billing_tag":"standard"}`})
	require.True(t, patch.Success, patch.Raw)
	require.NotContains(t, patch.Raw, "private-id")
	stored, err = model.GetChannelById(1, true)
	require.NoError(t, err)
	require.JSONEq(t, `{"ak":"private-id","billing_tag":"standard"}`, stored.Config)
	// 并行的计费不能被下一个启停请求覆盖。
	require.NoError(t, e.db.Model(&ch).Update("used_quota", 1234).Error)
	require.True(t, ops.call("PUT", "/api/channel/", `{"id":1,"status":2}`).Success)
	require.NoError(t, e.db.Where("channel_id = ?", ch.Id).First(&ability).Error)
	require.False(t, ability.Enabled)
	stored, err = model.GetChannelById(1, true)
	require.NoError(t, err)
	require.Equal(t, int64(1234), stored.UsedQuota)
	require.Equal(t, 403, ops.call("DELETE", "/api/channel/1", nil).Status)
	require.True(t, manager.call("DELETE", "/api/channel/1", nil).Success)
	require.True(t, manager.call("POST", "/api/channel/", `{"name":"new","models":"test","group":"start","type":1,"key":"new-secret"}`).Success)
}

// 模拟升级前的表，只允许在原有记录上增加新授权列。
type legacyPersonalToken struct {
	Id          int
	UserId      int    `gorm:"not null;index"`
	Name        string `gorm:"type:varchar(80);not null"`
	LastFour    string `gorm:"type:char(4);not null"`
	CreatedAt   int64
	Digest      string `gorm:"type:char(64);not null;uniqueIndex"`
	PasswordTag string `gorm:"type:char(64);not null"`
}

func (legacyPersonalToken) TableName() string { return "personal_access_tokens" }

func TestScopedLegacyTokenAndMFA(t *testing.T) {
	e := newConsoleEnv(t, &legacyPersonalToken{}, &model.TopUp{}, &model.UserAuditLog{})
	user := e.addUser("root", common.RoleRootUser)
	owner := e.as(user)
	key := "pat_" + strings.Repeat("b", 64)
	legacy := legacyPersonalToken{UserId: user.Id, Name: "old", Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(key))), PasswordTag: user.PersonalAccessTokenPasswordTag()}
	require.NoError(t, e.db.Create(&legacy).Error)
	require.NoError(t, e.db.AutoMigrate(&model.PersonalAccessToken{}))
	old := e.withToken(key)
	other := e.addUser("other", common.RoleCommonUser)
	require.NoError(t, e.db.Create(&model.TopUp{UserId: user.Id, TradeNo: "owner-order"}).Error)
	require.NoError(t, e.db.Create(&model.TopUp{UserId: other.Id, TradeNo: "other-order"}).Error)
	mine := old.get("/api/user/topup/self")
	require.True(t, mine.Success, mine.Raw)
	require.Contains(t, mine.Raw, "owner-order")
	require.NotContains(t, mine.Raw, "other-order")
	var event model.UserAuditLog
	require.NoError(t, e.db.Where("path = ?", "/api/user/topup/self").Take(&event).Error)
	require.Equal(t, common.RoleRootUser, event.ActorRole)
	require.True(t, old.get("/api/user/self").Success)
	require.Equal(t, 403, old.get("/api/channel/types").Status)
	// 首次改权后同一个令牌只能用于新范围；旧节点按旧摘要查询时应找不到。
	legacyURL := fmt.Sprintf("%s/%d", personalTokensPath, legacy.Id)
	patch := map[string]any{"name": "limited", "scopes": []string{"channels:read"}, "password": consolePassword}
	for i := 0; i < 2; i++ {
		changed := owner.call("PUT", legacyURL, patch)
		require.True(t, changed.Success, changed.Raw)
		require.NotContains(t, changed.Raw, key)
		require.NotContains(t, changed.Raw, legacy.Digest)
		require.Equal(t, 403, old.get("/api/user/self").Status)
		types := old.get("/api/channel/types")
		require.Equal(t, 200, types.Status)
		require.Contains(t, types.Raw, `"object":"list"`)
		var count int64
		require.NoError(t, e.db.Model(&legacyPersonalToken{}).Where("digest = ?", legacy.Digest).Count(&count).Error)
		require.Zero(t, count)
	}
	_, grant := enrollFactor(t, owner)
	owner.grant = grant.Grant
	tok, client := issueScoped(t, owner, []string{"settings:read", "settings:write"})
	config.OptionMap["SystemName"] = "demo"
	config.OptionMap["ClaudeRequestHeaders"] = "private"
	res := client.get("/api/option/")
	require.Contains(t, res.Raw, "demo")
	require.NotContains(t, res.Raw, "private")
	require.Equal(t, 403, client.call("PUT", "/api/option/", map[string]string{"key": "PasswordLoginEnabled", "value": "false"}).Status)
	url := fmt.Sprintf("%s/%d", personalTokensPath, tok.Id)
	body := map[string]any{"name": "ops", "template": "operations", "password": consolePassword}
	owner.grant = ""
	require.Contains(t, owner.call("PUT", url, body).Raw, "mfa_required")
	owner.grant = grant.Grant
	require.True(t, owner.call("PUT", url, body).Success)
	require.Equal(t, 403, client.get("/api/option/").Status)
	require.Equal(t, 200, client.get("/api/channel/types").Status)
	var result map[string]any
	require.NoError(t, json.Unmarshal([]byte(owner.get(personalTokensPath).Raw), &result))
	require.Contains(t, result, "templates")
}

func TestScopedCustomResources(t *testing.T) {
	e := newConsoleEnv(t, &model.PersonalAccessToken{}, &model.Redemption{}, &model.UserAuditLog{})
	root := e.addUser("adminroot", common.RoleRootUser)
	owner := e.as(root)
	member := e.addUser("member", common.RoleCommonUser)
	_, reader := issueScoped(t, owner, []string{"users:read", "redemptions:read"})
	_, editor := issueScoped(t, owner, []string{"users:write", "profile:write", "redemptions:write"})
	for _, path := range []string{"/api/user/?page=1&pagesize=10", "/api/user/search?keyword=member", fmt.Sprintf("/api/user/%d", member.Id)} {
		result := reader.get(path)
		require.True(t, result.Success, result.Raw)
		require.Contains(t, result.Raw, member.Username)
		require.NotContains(t, result.Raw, member.AccessToken)
		require.NotContains(t, result.Raw, member.Password)
		require.NotContains(t, result.Raw, root.AccessToken)
		require.Equal(t, 403, editor.get(path).Status)
	}
	for _, field := range []string{"password", "role", "email", "access_token", "parent_id", "status"} {
		require.Equal(t, 403, editor.call("PUT", "/api/user/", map[string]any{"id": member.Id, field: nil}).Status, field)
	}
	require.Equal(t, 403, editor.call("PUT", "/api/user/", map[string]any{"id": root.Id, "display_name": "change"}).Status)
	require.Equal(t, 403, editor.call("PUT", "/api/user/self", map[string]any{"username": "other"}).Status)
	require.Equal(t, 403, editor.call("PUT", "/api/user/self", map[string]any{"password": "newpassword123"}).Status)
	require.True(t, editor.call("PUT", "/api/user/self", map[string]any{"display_name": "root demo"}).Success)
	update := map[string]any{"id": member.Id, "display_name": "new member"}
	require.Equal(t, 403, reader.call("PUT", "/api/user/", update).Status)
	resp := editor.call("PUT", "/api/user/", update)
	require.True(t, resp.Success, resp.Raw)
	require.Contains(t, reader.get(fmt.Sprintf("/api/user/%d", member.Id)).Raw, "new member")
	require.Equal(t, 403, editor.call("DELETE", fmt.Sprintf("/api/user/%d", member.Id), nil).Status)
	issue := map[string]any{"name": "one-time", "count": 1, "quota": 100}
	require.Equal(t, 403, reader.call("POST", "/api/redemption/", issue).Status)
	issued := editor.call("POST", "/api/redemption/", issue)
	require.True(t, issued.Success, issued.Raw)
	var codes []string
	issued.decode(t, &codes)
	require.Len(t, codes, 1)
	for _, path := range []string{"/api/redemption/?page=1&pagesize=10", "/api/redemption/1"} {
		result := reader.get(path)
		require.True(t, result.Success, result.Raw)
		require.Contains(t, result.Raw, "one-time")
		require.NotContains(t, result.Raw, codes[0])
	}
	require.Equal(t, 403, reader.get("/api/redemption/search").Status)
	require.Equal(t, 403, editor.call("DELETE", "/api/redemption/1", nil).Status)
}

func TestScopedExpirationChoices(t *testing.T) {
	e := securityConsole(t)
	owner := e.as(e.addUser("demo", common.RoleCommonUser))
	for _, tt := range []struct {
		days     int
		expected int
	}{{-1, 30}, {0, 0}, {30, 30}, {90, 90}, {180, 180}} {
		body := map[string]any{"name": "personal", "password": consolePassword, "template": "personal"}
		if tt.days >= 0 {
			body["expires_in_days"] = tt.days
		}
		resp := owner.call("POST", personalTokensPath, body)
		require.True(t, resp.Success, resp.Raw)
		var result createdPersonalToken
		resp.decode(t, &result)
		if tt.expected == 0 {
			require.Zero(t, result.ExpiresAt)
		} else {
			require.WithinDuration(t, time.Now().Add(time.Duration(tt.expected)*24*time.Hour), time.Unix(result.ExpiresAt, 0), 5*time.Second)
		}
		body["expires_in_days"] = 0
		require.Equal(t, 400, owner.call("PUT", fmt.Sprintf("%s/%d", personalTokensPath, result.Id), body).Status)
		// 新令牌在不理解范围和有效期的旧节点上查不到，缺失授权也不能回退到个人只读。
		var stored model.PersonalAccessToken
		require.NoError(t, e.db.First(&stored, result.Id).Error)
		require.NotEqual(t, fmt.Sprintf("%x", sha256.Sum256([]byte(result.Token))), stored.Digest)
		require.NoError(t, e.db.Model(&stored).Update("scopes", nil).Error)
		require.Equal(t, 401, e.withToken(result.Token).get("/api/user/self").Status)
	}
}

func TestScopedOperationAuditActions(t *testing.T) {
	e := newConsoleEnv(t, &model.Channel{}, &model.Ability{}, &model.PersonalAccessToken{}, &model.UserAuditLog{})
	owner := e.as(e.addUser("ops", common.RoleAdminUser))
	ch := model.Channel{Name: "test", Type: 1, Models: "x", Key: "upstream-credential", Group: "default"}
	require.NoError(t, ch.Insert())
	token, client := issueScoped(t, owner, "management")
	for _, op := range []struct {
		method, path, action string
		success              bool
	}{
		// 对不存在的渠道发起测试，避免连接上游，同时验证失败事件。
		{"POST", "/api/channel/test/999", "channel.test", false},
		{"POST", "/api/channel/disabled", "channel.disable_batch", true},
		{"DELETE", "/api/channel/disabled", "channel.enable_batch", true},
		{"POST", "/api/channel/copy/1", "channel.copy", true},
		{"POST", "/api/channel/batchdelete", "channel.delete_batch", true},
		{"POST", "/api/redemption/batchdelete", "redemption.delete_batch", false},
	} {
		res := client.call(op.method, op.path, map[string]any{"ids": []int{ch.Id}})
		require.Equal(t, op.success, res.Success, "%s %s", op.path, res.Raw)
		events := auditRows(t, e, op.action)
		require.Len(t, events, 1, op.action)
		require.Equal(t, op.success, events[0].Success)
		require.Contains(t, events[0].Detail, fmt.Sprintf(`"personal_token_id":%d`, token.Id))
		require.NotContains(t, events[0].Detail, "upstream-credential")
	}
	require.Empty(t, auditRows(t, e, "channel.create"))
	require.Empty(t, auditRows(t, e, "channel.delete"))
}

func TestScopedChannelKeysPreserveConcurrentChanges(t *testing.T) {
	e := newConsoleEnv(t, &model.Channel{}, &model.Ability{}, &model.PersonalAccessToken{}, &model.UserAuditLog{})
	owner := e.as(e.addUser("admin", common.RoleAdminUser))
	_, client := issueScoped(t, owner, "management")
	created := client.call("POST", "/api/channel/", map[string]any{
		"name": "multi", "type": 1, "models": "x", "key": "value-1\nvalue-2", "batch_import_mode": 1,
	})
	require.True(t, created.Success, created.Raw)
	appended := client.call("PUT", "/api/channel/", map[string]any{"id": 1, "key": "value-3"})
	require.True(t, appended.Success, appended.Raw)
	require.NotContains(t, appended.Raw, "value-")
	before, err := model.GetChannelById(1, true)
	require.NoError(t, err)
	require.Len(t, before.ParseKeys(), 3)
	require.Len(t, before.MultiKeyInfo.KeyStatusList, 3)
	next := *before
	next.MultiKeyInfo.KeySelectionMode = model.KeySelectionRandom
	concurrent, err := model.GetChannelById(1, true)
	require.NoError(t, err)
	concurrent.MultiKeyInfo.KeyStatusList[1] = common.ChannelStatusManuallyDisabled
	require.NoError(t, e.db.Model(concurrent).Select("multi_key_info").Updates(concurrent).Error)
	require.Error(t, model.UpdateScopedChannel(before, &next, map[string]any{"id": 1, "key_selection_mode": 1}))
	saved, err := model.GetChannelById(1, true)
	require.NoError(t, err)
	require.Equal(t, concurrent.MultiKeyInfo, saved.MultiKeyInfo)
}
