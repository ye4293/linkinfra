package router

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/securecookie"
	"github.com/pquerna/otp/hotp"
	"github.com/pquerna/otp/totp"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/model"
	"github.com/stretchr/testify/require"
)

const mfaPath = "/api/user/mfa/"

type enrollment struct {
	Secret string
	QR     string
	Sealed string
	Ticket string
}

type stepUp struct {
	Grant          string
	Recovery       string   `json:"recovery_code"`
	Codes          []string `json:"recovery_codes"`
	Reauthenticate bool
}

func securityConsole(t *testing.T) *consoleEnv {
	t.Helper()
	setSecurityKeys(t)
	return buildConsoleEnv(t, false, &model.AccountSecurity{}, &model.PersonalAccessToken{})
}

func startFactor(t *testing.T, client *consoleClient, proof map[string]string) enrollment {
	t.Helper()
	response := client.call("POST", mfaPath+"setup", proof)
	require.True(t, response.Success)
	var device enrollment
	response.decode(t, &device)
	require.NotEmpty(t, device.Secret)
	require.True(t, strings.HasPrefix(device.QR, "data:image/png;base64,"))
	return device
}

func otpCode(t *testing.T, secret string, offset time.Duration) string {
	t.Helper()
	code, err := totp.GenerateCode(secret, time.Now().Add(offset))
	require.NoError(t, err)
	return code
}

func (device enrollment) confirmation(t *testing.T, offset time.Duration) map[string]string {
	return map[string]string{"code": otpCode(t, device.Secret, offset), "sealed": device.Sealed, "ticket": device.Ticket}
}

func enrollFactor(t *testing.T, client *consoleClient) (enrollment, stepUp) {
	t.Helper()
	device := startFactor(t, client, map[string]string{"password": consolePassword})
	result := client.call("POST", mfaPath+"verify", device.confirmation(t, 0))
	require.True(t, result.Success)
	var proof stepUp
	result.decode(t, &proof)
	require.NotEmpty(t, proof.Grant)
	require.Len(t, proof.Recovery, 32)
	client.grant = proof.Grant
	return device, proof
}

func TestMFAOptionalAdminDetailsAndConcurrentVerification(t *testing.T) {
	env := securityConsole(t)
	root := env.addUser("admin", common.RoleRootUser)
	client := env.as(root)
	var identity struct{ Role int }
	client.get("/test/whoami").decode(t, &identity)
	require.Equal(t, common.RoleCommonUser, identity.Role)
	device, _ := enrollFactor(t, client)
	client.get("/test/whoami").decode(t, &identity)
	require.Equal(t, common.RoleRootUser, identity.Role)
	pat := createTestPersonalToken(t, client, "read-only")
	automation := env.withToken("Bearer " + pat.Token)
	automation.grant = client.grant
	automation.get("/test/whoami").decode(t, &identity)
	require.Equal(t, common.RoleCommonUser, identity.Role)
	code := otpCode(t, device.Secret, 30*time.Second)
	start := make(chan struct{})
	results := make(chan error, 2)
	for worker := 0; worker < 2; worker++ {
		go func() {
			<-start
			_, err := model.VerifyMFA(&root, root.MFASubject("bearer:"), code, "", "")
			results <- err
		}()
	}
	close(start)
	first, second := <-results, <-results
	require.NotEqual(t, first == nil, second == nil)
	if first != nil {
		require.ErrorIs(t, first, model.ErrSecurityCheck)
	} else {
		require.ErrorIs(t, second, model.ErrSecurityCheck)
	}
}

func TestMFAEnforcedForSensitiveActions(t *testing.T) {
	env := securityConsole(t)
	root := env.addUser("root", common.RoleRootUser)
	client := env.as(root)
	require.True(t, client.get("/api/user/self").Success)
	require.NotContains(t, client.get("/api/user/self").Raw, root.AccessToken)
	for _, request := range []struct{ method, path string }{
		{"GET", "/api/option/"}, {"PUT", "/api/option/"}, {"GET", "/api/channel/test"},
		{"POST", "/api/channel/fetch_models"}, {"PUT", "/api/channel/"}, {"POST", "/api/user/manage"},
		{"POST", "/api/token/"}, {"GET", "/api/token/search"}, {"DELETE", "/api/token/1"},
		{"GET", "/api/user/token"}, {"PUT", "/api/user/self"}, {"POST", personalTokensPath},
		{"GET", "/api/oauth/email/bind"}, {"POST", "/api/sub-user/quota"},
		{"POST", "/api/user/topup"}, {"POST", "/api/charge/create_order"}, {"POST", mfaPath + "logout-all"},
	} {
		result := client.call(request.method, request.path, nil)
		require.Equal(t, http.StatusForbidden, result.Status, request.path)
		require.Contains(t, result.Raw, "mfa_required")
	}
	require.Equal(t, root.AccessToken, env.reload(root.Id).AccessToken)
	require.False(t, client.call("POST", mfaPath+"setup", map[string]string{"password": "not-correct"}).Success)
	client.sessionID = "first"
	device, proof := enrollFactor(t, client)
	require.True(t, client.get("/api/option/").Success)
	state, err := model.SecurityState(root.Id)
	require.NoError(t, err)
	require.NotContains(t, state.EncryptedSeed, device.Secret)
	require.NotEqual(t, proof.Recovery, state.RecoveryDigest)
	require.NotContains(t, client.get(mfaPath+"status").Raw, device.Secret)
	require.False(t, client.call("POST", mfaPath+"setup", map[string]string{"password": consolePassword}).Success)
	other := env.as(env.addUser("other", common.RoleRootUser))
	other.grant, other.sessionID = proof.Grant, "first"
	require.Equal(t, 403, other.get("/api/option/").Status)
	client.sessionID = "second"
	require.Equal(t, 403, client.get("/api/option/").Status)
	client.sessionID = "first"
	client.grant, err = securecookie.New([]byte(config.SessionSecret), nil).Encode("step-up:"+state.GrantSubject(root.MFASubject("bearer:first")), time.Now().Unix()-1)
	require.NoError(t, err)
	require.Equal(t, 403, client.get("/api/option/").Status)
	client.grant = proof.Grant
	pat := createTestPersonalToken(t, client, "test")
	automation := env.withToken("Bearer " + pat.Token)
	automation.grant, automation.sessionID = proof.Grant, "first"
	for _, path := range []string{mfaPath + "status", "/api/option/", "/api/token/"} {
		require.Equal(t, 403, automation.get(path).Status)
	}
	for _, changed := range []string{"different-device", ""} {
		require.NoError(t, env.db.Model(&model.AccountSecurity{}).Where("user_id = ?", root.Id).Update("encrypted_seed", changed).Error)
		require.Equal(t, 403, client.get("/api/option/").Status)
	}
}

func TestMFARejectsReplayAndRevokesLogins(t *testing.T) {
	env := securityConsole(t)
	root := env.addUser("owner", common.RoleRootUser)
	first, second := env.browser(), env.browser()
	require.True(t, first.login(root.Username).Success)
	require.True(t, second.login(root.Username).Success)
	device, proof := enrollFactor(t, first)
	second.grant = proof.Grant
	require.Equal(t, 403, second.get("/api/option/").Status)
	require.True(t, first.get("/api/option/").Success)
	state, err := model.SecurityState(root.Id)
	require.NoError(t, err)
	oldCode, err := hotp.GenerateCode(device.Secret, uint64(state.LastCounter))
	require.NoError(t, err)
	require.False(t, first.call("POST", mfaPath+"verify", map[string]string{"code": oldCode}).Success)
	next := map[string]string{"code": otpCode(t, device.Secret, 30*time.Second)}
	require.True(t, second.call("POST", mfaPath+"verify", next).Success)
	require.False(t, first.call("POST", mfaPath+"verify", next).Success)
	pat := createTestPersonalToken(t, first, "test")
	require.True(t, first.call("PUT", "/api/user/self", map[string]string{"password": "$I_LOVE_U", "original_password": consolePassword}).Success)
	require.True(t, common.ValidatePasswordAndHash("$I_LOVE_U", env.reload(root.Id).Password))
	for _, client := range []*consoleClient{first, second, env.as(root), env.withToken("Bearer " + pat.Token)} {
		require.Equal(t, 401, client.get("/api/user/self").Status)
	}
	require.NotEqual(t, root.AccessToken, env.reload(root.Id).AccessToken)
}

func TestMFARecoveryRequiresPrimaryCredential(t *testing.T) {
	env := securityConsole(t)
	owner := env.addUser("member", common.RoleCommonUser)
	client := env.as(owner)
	_, proof := enrollFactor(t, client)
	require.False(t, client.call("POST", mfaPath+"setup", map[string]string{"recovery_code": proof.Recovery}).Success)
	replacement := startFactor(t, client, map[string]string{"password": consolePassword, "recovery_code": proof.Recovery})
	result := client.call("POST", mfaPath+"verify", replacement.confirmation(t, 30*time.Second))
	require.True(t, result.Success)
	var rotated stepUp
	result.decode(t, &rotated)
	require.True(t, rotated.Reauthenticate)
	require.Empty(t, rotated.Grant)
	require.NotEmpty(t, rotated.Recovery)
	require.NotEqual(t, rotated.Recovery, proof.Recovery)
	require.Equal(t, 401, client.get("/api/user/self").Status)
	fresh := env.as(env.reload(owner.Id))
	require.False(t, fresh.call("POST", mfaPath+"setup", map[string]string{"password": consolePassword, "recovery_code": proof.Recovery}).Success)
}

func TestMFASelfServiceSettings(t *testing.T) {
	env := securityConsole(t)
	owner := env.addUser("account", common.RoleCommonUser)
	member := env.as(owner)
	identity := map[string]any{"password": consolePassword}
	first := startFactor(t, member, map[string]string{"password": consolePassword})
	second := startFactor(t, member, map[string]string{"password": consolePassword})
	require.False(t, member.call("POST", mfaPath+"verify", first.confirmation(t, 0)).Success)
	require.Equal(t, 403, member.get("/api/token/").Status)
	result := member.call("POST", mfaPath+"verify", second.confirmation(t, 0))
	require.True(t, result.Success)
	var proof stepUp
	result.decode(t, &proof)
	require.Len(t, proof.Codes, 4)
	require.Equal(t, proof.Codes[0], proof.Recovery)
	otherBrowser := env.as(owner)
	require.Equal(t, 403, otherBrowser.call("POST", mfaPath+"recovery-codes", identity).Status)
	require.False(t, otherBrowser.call("POST", mfaPath+"setup", map[string]any{"password": consolePassword, "replace": true}).Success)
	member.grant = proof.Grant
	require.False(t, member.call("POST", mfaPath+"recovery-codes", map[string]string{"password": "incorrect"}).Success)
	recovery := startFactor(t, member, map[string]string{"password": consolePassword, "recovery_code": proof.Codes[2]})
	rotated := member.call("POST", mfaPath+"recovery-codes", identity)
	require.True(t, rotated.Success)
	var codes stepUp
	rotated.decode(t, &codes)
	require.Len(t, codes.Codes, 4)
	require.False(t, member.call("POST", mfaPath+"verify", recovery.confirmation(t, 0)).Success)
	require.False(t, member.call("POST", mfaPath+"setup", map[string]string{"password": consolePassword, "recovery_code": proof.Codes[2]}).Success)
	status := member.get(mfaPath + "status")
	require.Contains(t, status.Raw, `"recovery_count":4`)
	state, err := model.SecurityState(owner.Id)
	require.NoError(t, err)
	for _, code := range codes.Codes {
		require.Len(t, code, 32)
		require.NotContains(t, state.RecoveryDigest, code)
		require.NotContains(t, status.Raw, code)
	}
	setup := member.call("POST", mfaPath+"setup", map[string]any{"password": consolePassword, "replace": true})
	require.True(t, setup.Success)
	var replacement enrollment
	setup.decode(t, &replacement)
	require.NotEqual(t, second.Secret, replacement.Secret)
	pending, err := model.SecurityState(owner.Id)
	require.NoError(t, err)
	require.Equal(t, state.EncryptedSeed, pending.EncryptedSeed)
	require.True(t, member.get("/api/token/").Success)
	confirmed := member.call("POST", mfaPath+"verify", replacement.confirmation(t, 0))
	require.True(t, confirmed.Success)
	require.Contains(t, confirmed.Raw, `"reauthenticate":true`)
	require.Equal(t, 401, member.get("/api/user/self").Status)
	require.Equal(t, 401, otherBrowser.get("/api/user/self").Status)
	current := env.as(env.reload(owner.Id))
	require.Equal(t, 403, current.get("/api/token/").Status)
	require.False(t, current.call("POST", mfaPath+"setup", map[string]string{"password": consolePassword, "recovery_code": codes.Codes[1]}).Success)
}

func TestMFAOAuthBootstrapAndRateLimit(t *testing.T) {
	env := securityConsole(t)
	user := env.addUser("oauth", common.RoleCommonUser, func(user *model.User) { user.Password = "" })
	client := env.as(user)
	require.False(t, client.call("POST", mfaPath+"setup", map[string]string{}).Success)
	loginProof, err := model.SignSecurityProof("oauth-login", user.CredentialTag())
	require.NoError(t, err)
	device := startFactor(t, client, map[string]string{"login_proof": loginProof})
	invalid := device.confirmation(t, 0)
	invalid["ticket"] += "invalid"
	require.False(t, client.call("POST", mfaPath+"verify", invalid).Success)
	require.True(t, client.call("POST", mfaPath+"verify", device.confirmation(t, 0)).Success)
	for attempt := 0; attempt < 6; attempt++ {
		require.Equal(t, 403, client.call("POST", mfaPath+"verify", map[string]string{"code": "invalid"}).Status)
	}
	require.Equal(t, 429, env.as(user).call("POST", mfaPath+"verify", map[string]string{"code": "invalid"}).Status)
}

func TestPasswordResetProofAndMFA(t *testing.T) {
	env := securityConsole(t)
	email := "owner@example.com"
	user := env.addUser("owner", common.RoleRootUser, func(user *model.User) { user.Email = email })
	client := env.as(user)
	_, err := model.IssuePasswordReset(email)
	require.Error(t, err)
	device, _ := enrollFactor(t, client)
	token, err := model.IssuePasswordReset(email)
	require.NoError(t, err)
	_, err = model.IssuePasswordReset(email)
	require.Error(t, err)
	require.Equal(t, user.Password, env.reload(user.Id).Password)
	body := map[string]string{"email": email, "token": token, "password": "new-password-1"}
	require.False(t, client.call("POST", "/api/user/reset", body).Success)
	require.Equal(t, user.Password, env.reload(user.Id).Password)
	body["code"] = otpCode(t, device.Secret, 30*time.Second)
	result := client.call("POST", "/api/user/reset", body)
	require.True(t, result.Success)
	require.NotContains(t, result.Raw, body["password"])
	require.False(t, client.call("POST", "/api/user/reset", body).Success)
	require.Equal(t, 401, client.get("/api/user/self").Status)
	require.True(t, common.ValidatePasswordAndHash(body["password"], env.reload(user.Id).Password))
}

func TestPasswordResetExpiresAndCannotSurviveRotation(t *testing.T) {
	env := securityConsole(t)
	user := env.addUser("member", common.RoleCommonUser, func(user *model.User) { user.Email = "member@example.com" })
	_, err := model.IssuePasswordReset(user.Email)
	require.ErrorIs(t, err, model.ErrSecurityCheck)
	client := env.as(user)
	device, _ := enrollFactor(t, client)
	code := otpCode(t, device.Secret, 30*time.Second)
	token, err := model.IssuePasswordReset(user.Email)
	require.NoError(t, err)
	require.NoError(t, env.db.Model(&model.AccountSecurity{}).Where("user_id = ?", user.Id).Update("reset_sent_at", time.Now().Unix()-700).Error)
	_, err = model.CompletePasswordReset(user.Email, token, "new-password", code)
	require.Error(t, err)
	token, err = model.IssuePasswordReset(user.Email)
	require.NoError(t, err)
	require.True(t, client.call("POST", mfaPath+"logout-all", map[string]string{}).Success)
	require.Equal(t, 401, client.get("/api/user/self").Status)
	_, err = model.CompletePasswordReset(user.Email, token, "new-password", code)
	require.Error(t, err)
	require.Equal(t, user.Password, env.reload(user.Id).Password)
}
