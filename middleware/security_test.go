package middleware

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/stretchr/testify/require"
)

func TestTurnstileRequiresFreshVerification(t *testing.T) {
	enabled, secret := config.TurnstileCheckEnabled, config.TurnstileSecretKey
	t.Cleanup(func() { config.TurnstileCheckEnabled, config.TurnstileSecretKey = enabled, secret })
	config.TurnstileCheckEnabled, config.TurnstileSecretKey = true, "test-secret"
	var requests atomic.Int32
	verify := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if requests.Add(1) == 1 && request.PostFormValue("response") == "challenge" && request.PostFormValue("secret") == "test-secret" {
			_, _ = writer.Write([]byte(`{"success":true}`))
			return
		}
		_, _ = writer.Write([]byte(`{"success":false}`))
	}))
	defer verify.Close()
	engine := gin.New()
	engine.POST("/reset", checkTurnstile(verify.Client(), verify.URL), func(ctx *gin.Context) { ctx.Status(http.StatusNoContent) })
	for _, attempt := range []struct {
		token  string
		status int
	}{
		{"", 403}, {"challenge", 204}, {"challenge", 403}, {"", 403},
	} {
		request := httptest.NewRequest(http.MethodPost, "/reset", nil)
		request.Header.Set("X-Turnstile-Token", attempt.token)
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, request)
		require.Equal(t, attempt.status, response.Code)
		require.NotContains(t, response.Body.String(), "test-secret")
		require.Empty(t, response.Result().Cookies())
	}
	require.Equal(t, int32(2), requests.Load())
}

func TestSecurityAuditUsesBusinessResult(t *testing.T) {
	for _, example := range []struct {
		body    string
		success bool
	}{
		{`{"success":false,"data":{"success":true}}`, false},
		{`{"message":"failure"}`, false},
		{`{"object":"list","data":[]}`, true},
		{`{"code":0,"data":[],"msg":"success"}`, true},
		{`{"code":1,"data":[],"msg":"success"}`, false},
		{`{"object":"list","data":[],"success":false}`, false},
		{`{"object":"list","data":[],"error":"failed"}`, false},
		{`{"success":true,"data":{}}`, true},
	} {
		ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
		writer := &auditResponse{ResponseWriter: ctx.Writer}
		_, err := writer.Write([]byte(example.body))
		require.NoError(t, err)
		require.Equal(t, example.success, writer.success)
	}
}
