package middleware

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/common/logger"
	"github.com/tidwall/gjson"
)

type accessLogEntry struct {
	Ts        string `json:"ts"`
	Level     string `json:"level"`
	RequestId string `json:"request_id"`
	Msg       string `json:"msg"`
	Status    int    `json:"status"`
	LatencyMs int64  `json:"latency_ms"`
	ClientIP  string `json:"client_ip"`
	Method    string `json:"method"`
	Path      string `json:"path"`
	Service   string `json:"service"`
	Instance  string `json:"instance"`
}

func SetUpLogger(server *gin.Engine) {
	server.Use(gin.LoggerWithFormatter(func(param gin.LogFormatterParams) string {
		// 200 请求：只记录超过慢请求阈值的，其余跳过
		if param.StatusCode < 400 {
			threshold := int64(config.SlowRequestThresholdMs)
			if threshold <= 0 || param.Latency.Milliseconds() < threshold {
				return ""
			}
		}

		var requestID string
		if param.Keys != nil {
			if v, ok := param.Keys[logger.RequestIdKey]; ok {
				requestID, _ = v.(string)
			}
		}

		level := "info"
		if param.StatusCode >= 500 {
			level = "error"
		} else if param.StatusCode >= 400 {
			level = "warn"
		}

		entry := accessLogEntry{
			Ts:        param.TimeStamp.Format(time.RFC3339Nano),
			Level:     level,
			RequestId: requestID,
			Msg:       "http request",
			Status:    param.StatusCode,
			LatencyMs: param.Latency.Milliseconds(),
			ClientIP:  param.ClientIP,
			Method:    param.Method,
			Path:      strings.SplitN(param.Path, "?", 2)[0],
			Service:   config.ServiceName,
			Instance:  config.InstanceId,
		}

		b, err := json.Marshal(entry)
		if err != nil {
			return `{"level":"error","msg":"access log marshal error"}` + "\n"
		}

		logLine := string(b) + "\n"

		// access log 写入独立文件 oneapi-access-*.log，不再污染 general 流。
		// Promtail 用 stream=access 采集，Grafana 查询时 {stream="access"} | json 即可。
		logger.WriteAccessLog([]byte(logLine))

		// 返回空字符串避免 gin 重复写入
		return ""
	}))
}

type auditResponse struct {
	gin.ResponseWriter
	success bool
}

func (writer *auditResponse) Write(body []byte) (int, error) {
	outcome := gjson.GetBytes(body, "success")
	writer.success = outcome.Type == gjson.True
	// 渠道类型、模型列表和详情沿用两种列表响应格式，不带 success。
	if !outcome.Exists() && !gjson.GetBytes(body, "error").Exists() && gjson.GetBytes(body, "data").IsArray() {
		code := gjson.GetBytes(body, "code")
		writer.success = gjson.GetBytes(body, "object").Str == "list" ||
			(code.Type == gjson.Number && code.Num == 0 && gjson.GetBytes(body, "msg").Str == "success")
	}
	return writer.ResponseWriter.Write(body)
}

func SecurityAudit() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		path := ctx.FullPath()
		if ctx.Request.Method == "GET" && !hasPersonalTokenHeader(ctx) &&
			!auditedGETs[path] && path != "/api/pay/get_qrcode" &&
			!strings.HasPrefix(path, "/api/sub-user/") && !strings.HasPrefix(path, "/api/user/personal-access-tokens") &&
			!strings.HasPrefix(path, "/api/token/") &&
			!strings.HasPrefix(path, "/api/channel/") && path != "/api/option/" && path != "/api/user/logout" {
			ctx.Next()
			return
		}
		writer := &auditResponse{ResponseWriter: ctx.Writer}
		ctx.Writer = writer
		ctx.Next()
		status := writer.Status()
		event, _ := json.Marshal(map[string]any{
			"event": "security_audit", "user_id": ctx.GetInt("id"), "role": ctx.GetInt("role"),
			"method": ctx.Request.Method, "route": path, "status": status,
			"request_id": ctx.GetString(logger.RequestIdKey), "ip": ctx.ClientIP(),
			"success": status >= 200 && status < 300 && writer.success,
		})
		logger.SysLog(string(event))
	}
}
