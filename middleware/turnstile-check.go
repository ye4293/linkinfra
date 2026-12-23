package middleware

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/common/outbound"
)

func TurnstileCheck() gin.HandlerFunc {
	client := &http.Client{Timeout: 10 * time.Second, Transport: outbound.Default}
	return checkTurnstile(client, "https://challenges.cloudflare.com/turnstile/v0/siteverify")
}

func checkTurnstile(client *http.Client, endpoint string) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		if !config.TurnstileCheckEnabled {
			ctx.Next()
			return
		}
		ctx.Header("Cache-Control", "no-store")
		token := ctx.GetHeader("X-Turnstile-Token")
		if token == "" {
			token = ctx.Query("turnstile")
		}
		if token == "" || len(token) > 2048 || config.TurnstileSecretKey == "" {
			ctx.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "message": "Complete the verification challenge."})
			return
		}
		response, err := client.PostForm(endpoint, url.Values{
			"secret":   {config.TurnstileSecretKey},
			"response": {token},
		})
		if err != nil {
			ctx.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"success": false, "message": "Verification unavailable. Please retry."})
			return
		}
		defer response.Body.Close()
		var result struct {
			Success bool `json:"success"`
		}
		if response.StatusCode != http.StatusOK || json.NewDecoder(io.LimitReader(response.Body, 16384)).Decode(&result) != nil || !result.Success {
			ctx.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "message": "Verification failed. Please retry."})
			return
		}
		ctx.Next()
	}
}
