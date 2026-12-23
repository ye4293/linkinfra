package router

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
)

const personalTokensPath = "/api/user/personal-access-tokens"

type createdPersonalToken struct {
	model.PersonalAccessToken
	Token string `json:"token"`
}

func createTestPersonalToken(t *testing.T, client *consoleClient, name string) createdPersonalToken {
	t.Helper()
	return createPersonalTokenWithPassword(t, client, name, consolePassword)
}

func createPersonalTokenWithPassword(t *testing.T, client *consoleClient, name, password string) createdPersonalToken {
	t.Helper()
	response := client.call(http.MethodPost, personalTokensPath, map[string]string{"name": name, "password": password})
	require.True(t, response.Success, response.Raw)
	var created createdPersonalToken
	response.decode(t, &created)
	require.Positive(t, created.Id)
	require.Positive(t, created.CreatedAt)
	require.Regexp(t, "^pat_[0-9a-f]{64}$", created.Token)
	require.Equal(t, created.Token[len(created.Token)-4:], created.LastFour)
	return created
}

func TestPersonalAccessTokens(t *testing.T) {
	env := newConsoleEnv(t, &model.PersonalAccessToken{})
	alice := env.addUser("alice", common.RoleCommonUser)
	bob := env.addUser("bob", common.RoleCommonUser)
	browser := env.browser()
	require.True(t, browser.login(alice.Username).Success)

	empty := browser.get(personalTokensPath)
	require.True(t, empty.Success, empty.Raw)
	require.JSONEq(t, "[]", string(empty.Data))
	for _, name := range []string{" ", strings.Repeat("名", 81)} {
		invalid := browser.call(http.MethodPost, personalTokensPath, map[string]string{"name": name})
		require.Equal(t, http.StatusBadRequest, invalid.Status, invalid.Raw)
	}
	first := createTestPersonalToken(t, env.as(alice), "  本地脚本  ")
	second := createTestPersonalToken(t, browser, "CI")
	require.Equal(t, "本地脚本", first.Name)
	require.NotEqual(t, first.Token, second.Token)

	list := browser.get(personalTokensPath)
	require.True(t, list.Success, list.Raw)
	require.NotContains(t, list.Raw, first.Token)
	require.NotContains(t, list.Raw, second.Token)
	var tokens []model.PersonalAccessToken
	list.decode(t, &tokens)
	require.Equal(t, []model.PersonalAccessToken{second.PersonalAccessToken, first.PersonalAccessToken}, tokens)
	require.JSONEq(t, "[]", string(env.as(bob).get(personalTokensPath).Data))
	var stored model.PersonalAccessToken
	require.NoError(t, env.db.First(&stored, first.Id).Error)
	require.Len(t, stored.Digest, 64)
	require.NotContains(t, first.Token, stored.Digest)

	firstClient := env.withToken("Bearer " + first.Token)
	secondClient := env.withToken("Bearer " + second.Token)
	for _, client := range []*consoleClient{firstClient, secondClient} {
		self := client.get("/api/user/self")
		require.True(t, self.Success, self.Raw)
		require.NotContains(t, self.Raw, alice.AccessToken)
		var profile model.User
		self.decode(t, &profile)
		require.Equal(t, alice.Id, profile.Id)
	}
	revokePath := fmt.Sprintf("%s/%d", personalTokensPath, first.Id)
	require.Equal(t, http.StatusForbidden, firstClient.get(personalTokensPath).Status)
	require.Equal(t, http.StatusForbidden, firstClient.call(http.MethodPost, personalTokensPath, map[string]string{"name": "persistent"}).Status)
	require.Equal(t, http.StatusForbidden, firstClient.get("/api/user/token").Status)
	require.Equal(t, http.StatusForbidden, firstClient.get("/api/oauth/email/bind").Status)
	require.Equal(t, http.StatusForbidden, firstClient.call(http.MethodPut, "/api/user/self", map[string]string{"password": "new-password-42"}).Status)
	require.Equal(t, http.StatusForbidden, firstClient.call(http.MethodDelete, revokePath, nil).Status)
	env.as(bob).call(http.MethodDelete, revokePath, nil)
	require.True(t, firstClient.get("/api/user/self").Success)
	for range 2 {
		require.True(t, browser.call(http.MethodDelete, revokePath, nil).Success)
	}
	require.Equal(t, http.StatusUnauthorized, firstClient.get("/api/user/self").Status)
	require.True(t, secondClient.get("/api/user/self").Success)
	require.True(t, env.as(alice).get("/api/user/self").Success)
	require.True(t, browser.get("/api/user/self").Success)
}

func TestPersonalAccessTokenFollowsMemberAccessAndPassword(t *testing.T) {
	env := newConsoleEnv(t, &model.PersonalAccessToken{})
	owner := env.addOwner("owner", 2)
	member := env.reload(env.newMember(owner, "member").Id)
	token := createTestPersonalToken(t, env.as(member), "automation")
	client := env.withToken("Bearer " + token.Token)
	require.True(t, client.get("/api/user/self").Success)

	env.setUserColumns(owner.Id, map[string]interface{}{"status": common.UserStatusDisabled})
	require.False(t, client.get("/api/user/self").Success)
	env.setUserColumns(owner.Id, map[string]interface{}{"status": common.UserStatusEnabled})
	require.True(t, client.get("/api/user/self").Success)

	reset := env.as(owner).call(http.MethodPut, "/api/sub-user/", map[string]interface{}{
		"id": member.Id, "password": "changed-password-42",
	})
	require.True(t, reset.Success, reset.Raw)
	require.Equal(t, http.StatusUnauthorized, client.get("/api/user/self").Status)
	updated := env.as(env.reload(member.Id))
	require.JSONEq(t, "[]", string(updated.get(personalTokensPath).Data))
	replacement := createPersonalTokenWithPassword(t, updated, "new automation", "changed-password-42")
	require.True(t, env.withToken(replacement.Token).get("/api/user/self").Success)
}

func TestPersonalAccessTokenUsesCurrentRoleWithoutExposingLoginCredentials(t *testing.T) {
	env := newConsoleEnv(t, &model.PersonalAccessToken{})
	admin := env.addUser("admin", common.RoleAdminUser)
	user := env.addUser("user", common.RoleCommonUser)
	token := createTestPersonalToken(t, env.as(admin), "reports")
	client := env.withToken("Bearer " + token.Token)

	for _, path := range []string{"/api/user/?pagesize=10", "/api/user/search", fmt.Sprintf("/api/user/%d", user.Id)} {
		result := client.get(path)
		require.Equal(t, http.StatusForbidden, result.Status, result.Raw)
		require.NotContains(t, result.Raw, admin.AccessToken)
		require.NotContains(t, result.Raw, user.AccessToken)
	}
	update := client.call(http.MethodPut, "/api/user/", map[string]interface{}{
		"id": user.Id, "password": "changed-password-42",
	})
	require.Equal(t, http.StatusForbidden, update.Status, update.Raw)

	env.setUserColumns(admin.Id, map[string]interface{}{"role": common.RoleCommonUser})
	require.Equal(t, http.StatusUnauthorized, client.get("/api/user/?pagesize=10").Status)
	require.True(t, client.get("/api/user/self").Success)
}
