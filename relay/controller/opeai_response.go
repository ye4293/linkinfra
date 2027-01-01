package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/common/logger"
	dbmodel "github.com/songquanpeng/one-api/model"
	"github.com/songquanpeng/one-api/relay/channel/openai"
	"github.com/songquanpeng/one-api/relay/helper"
	"github.com/songquanpeng/one-api/relay/model"
	"github.com/songquanpeng/one-api/relay/util"
	"github.com/songquanpeng/one-api/service"
)

// ensureGeminiContentsRole 确保 Gemini 请求体中的 contents 数组中每个元素都有 role 字段
// Vertex AI API 要求必须指定 role 字段（值为 "user" 或 "model"），而 Gemini 原生 API 可以省略
// 此函数用于在发送请求到 Vertex AI 之前自动补全缺失的 role 字段

// RelayOpenaiResponseNative 处理 openai 原生 API 请求
func RelayOpenaiResponseNative(c *gin.Context) *model.ErrorWithStatusCode {
	ctx := c.Request.Context()
	startTime := time.Now()
	c.Set("responses_diag_http_status", 0)
	c.Set("responses_diag_last_event", "")
	c.Set("responses_retry_after", "")
	c.Set("responses_retry_after_ms", "")

	// 获取基本信息
	tokenId := c.GetInt("token_id")
	userId := c.GetInt("id")
	group := c.GetString("group")
	channelId := c.GetInt("channel_id")
	modelName := c.GetString("original_model")

	//获取原生requestbody
	originRequestBody, err := common.GetRequestBody(c)

	if err != nil {
		return openai.ErrorWrapper(err, "failed_to_get_request_body", http.StatusInternalServerError)
	}
	meta := util.GetRelayMeta(c)
	meta.ActualModelName = meta.OriginModelName
	isModelMapped := false
	if len(meta.ModelMapping) > 0 {
		if mappedModel, ok := meta.ModelMapping[meta.OriginModelName]; ok && mappedModel != "" {
			meta.ActualModelName = mappedModel
			isModelMapped = true
		}
	}
	adaptor := helper.GetAdaptor(meta.APIType)
	if adaptor == nil {
		return openai.ErrorWrapper(fmt.Errorf("invalid api type: %d", meta.APIType), "invalid_api_type", http.StatusBadRequest)
	}
	//logger.SysLog(fmt.Sprintf("openai response request: %s", string(originRequestBody)))
	var openaiResponseRequest openai.OpeanaiResaponseRequest
	if err := json.Unmarshal(originRequestBody, &openaiResponseRequest); err != nil {
		return openai.ErrorWrapper(fmt.Errorf("failed to parse claude request: %w", err), "failed_to_parse_request", http.StatusInternalServerError)
	}

	// 如果模型发生了重定向，替换请求体中的 model 字段
	if isModelMapped {
		newBody, err := mapResponsesModel(originRequestBody, meta.ActualModelName)
		if err != nil {
			return openai.ErrorWrapper(err, "json_marshal_failed", http.StatusInternalServerError)
		}
		originRequestBody = newBody
		logger.Infof(ctx, "model mapping applied: %s -> %s", meta.OriginModelName, meta.ActualModelName)
	}

	meta.IsStream = openaiResponseRequest.Stream
	// 上游确认前不发送 ping，避免状态错误后已输出 HTTP 200。
	meta.DisablePing = true
	// 计算预消费配额
	groupRatio := util.GetBillingGroupRatio(c, group, modelName)
	modelRatio := common.GetModelRatio(modelName)
	ratio := modelRatio * groupRatio

	// 简单估算：每次请求预扣费
	preConsumedQuota, prePromptTokens, err := CalculateOpenaiResponseQuotaFromRequest(originRequestBody, modelName, ratio)
	if err != nil {
		return openai.ErrorWrapper(err, "failed_to_calculate_pre_consumed_quota", http.StatusInternalServerError)
	}

	userQuota, err := dbmodel.CacheGetUserQuota(ctx, userId)
	if err != nil {
		return openai.ErrorWrapper(err, "failed_to_get_user_quota", http.StatusInternalServerError)
	}

	if userQuota < preConsumedQuota {
		return openai.ErrorWrapper(fmt.Errorf("insufficient quota"), "insufficient_quota", http.StatusForbidden)
	}

	meta.PromptTokens = prePromptTokens
	//先写死透传

	adaptor.Init(meta)
	reasoning, _ := openaiResponseRequest.Reasoning.(map[string]any)
	effort, _ := reasoning["effort"].(string)
	logRequest{MaxOutput: openaiResponseRequest.MaxOutputTokens, Effort: effort}.dispatch(c, startTime)
	resp, err := adaptor.DoRequest(c, meta, bytes.NewBuffer(originRequestBody))
	if err != nil {
		if ctx.Err() != nil {
			return openai.ErrorWrapper(fmt.Errorf("Client cancelled the Responses request before completion"), "client_cancelled", 499)
		}
		return openai.ErrorWrapper(err, "failed_to_send_request", http.StatusBadGateway)
	}
	if resp != nil {
		c.Set("responses_retry_after", resp.Header.Get("Retry-After"))
		c.Set("responses_retry_after_ms", resp.Header.Get("retry-after-ms"))
		c.Set("responses_diag_http_status", resp.StatusCode)
		logger.Infof(ctx, "responses_retry_diag event=upstream_headers channel=%d status=%d stream=%t content_type=%q elapsed_ms=%d response_written=%t",
			channelId, resp.StatusCode, meta.IsStream, resp.Header.Get("Content-Type"), time.Since(startTime).Milliseconds(), c.Writer.Written())
	}
	meta.DisablePing = false

	var usageMetadata *openai.ResponseUsage
	var openaiErr *model.ErrorWithStatusCode

	// AWS adaptor 的 DoRequest 返回 nil, nil，因为 AWS SDK 直接处理请求
	// 这种情况下应该使用 DoResponse 来处理
	if meta.IsStream {
		usageMetadata, openaiErr = doNativeOpenaiResponseStream(c, resp, meta)
	} else {
		usageMetadata, openaiErr = doNativeOpenaiResponse(c, resp, meta)
	}

	if openaiErr != nil {
		return openaiErr
	}

	if usageMetadata == nil {
		usageMetadata = &openai.ResponseUsage{}
	}
	actualQuota, cost := calculateResponseQuotaWithCache(usageMetadata, modelName, groupRatio, openaiResponseRequest.PromptCacheOptions)

	// 记录消费日志
	duration := time.Since(startTime).Seconds()
	tokenName := c.GetString("token_name")
	promptTokens := usageMetadata.InputTokens
	completionTokens := usageMetadata.OutputTokens
	totalTokens := usageMetadata.TotalTokens

	// 计算首字延迟：优先使用总请求开始时间（包含重试），否则使用 meta 中的时间
	var firstWordLatency float64
	if totalStartTime, exists := c.Get("total_request_start_time"); exists {
		if startTime, ok := totalStartTime.(time.Time); ok && !meta.FirstResponseTime.IsZero() {
			// 使用总请求开始时间到首字响应时间的间隔
			firstWordLatency = meta.FirstResponseTime.Sub(startTime).Seconds()
		} else {
			firstWordLatency = meta.GetFirstWordLatency()
		}
	} else {
		firstWordLatency = meta.GetFirstWordLatency()
	}

	ctx = dbmodel.WithRankingUsage(ctx, meta.BillingModelName(), meta.Config.Provider, int64(promptTokens)+int64(completionTokens))
	go recordOpenaiResponseConsumption(ctx, userId, channelId, tokenId, modelName, tokenName, promptTokens, completionTokens, totalTokens, cost.CacheTokens, actualQuota, duration, meta.IsStream, c.Copy(), usageMetadata, firstWordLatency, groupRatio, cost.charge)

	return nil
}

// recordOpenaiResponseConsumption 记录 OpenAI Response API 消费日志
func recordOpenaiResponseConsumption(ctx context.Context, userId, channelId, tokenId int, modelName, tokenName string, promptTokens, completionTokens, totalTokens, cachedTokens int, quota int64, duration float64, isStream bool, c *gin.Context, usageMetadata *openai.ResponseUsage, firstWordLatency float64, groupRatio float64, charge textCharge) {
	err := dbmodel.PostConsumeTokenQuota(tokenId, quota)
	if err != nil {
		logger.Error(ctx,
			"error consuming token remain quota: "+err.Error())
	}

	err = dbmodel.CacheUpdateUserQuota(ctx, userId)
	if err != nil {
		logger.Error(ctx,
			"error update user quota cache: "+err.Error())
	}

	dbmodel.UpdateUserUsedQuotaAndRequestCount(userId, quota)
	dbmodel.UpdateChannelUsedQuota(channelId, quota)

	// 记录日志
	logContent := common.TokenPriceLog(charge.input, charge.output)
	referer := c.Request.Header.Get("HTTP-Referer")
	title := c.Request.Header.Get("X-Title")

	// 提取用量详情并格式化为统一格式
	usageDetails := extractOpenaiReseponseNativeUsageDetails(usageMetadata)
	if usageDetails != nil {
		usageDetails.CacheWriteTokens = charge.written
		usageDetails.CacheTokens = charge.cached
	}
	// 提取渠道历史信息 (adminInfo)
	adminInfo := extractAdminInfoFromContext(c)
	// 构建 other 字段，包含 adminInfo 和 usageDetails
	other := buildOpenaiResponseOtherInfoWithUsageDetails(adminInfo, usageDetails)
	// 追加模型重定向信息
	originModel := c.GetString("original_model")
	modelMapping := c.GetStringMapString("model_mapping")
	if mappedModel, ok := modelMapping[originModel]; ok && mappedModel != "" {
		other = appendModelMappingInfo(other, originModel, mappedModel)
	}
	// 追加计费详情
	billingDetails := map[string]interface{}{
		"billing_type": "token",
		"group_ratio":  groupRatio,
	}
	charge.logFields(billingDetails)
	billingDetails = enrichBillingDetailsFromContext(c, billingDetails)
	other = appendBillingDetails(c, other, billingDetails)
	other = util.AppendRetryHistoryOther(c, other, duration)

	dbmodel.RecordConsumeLogWithOtherAndRequestID(ctx, userId, channelId, promptTokens, completionTokens, modelName,
		tokenName, quota, logContent, duration, title, referer, isStream, firstWordLatency, other, c.GetHeader("X-Request-ID"), cachedTokens, c.GetString("x_response_id"))
}

// buildClaudeOtherInfoWithUsageDetails 构建包含 adminInfo 和 Claude usageDetails 的 otherInfo 字符串
func buildOpenaiResponseOtherInfoWithUsageDetails(adminInfo string, usageDetails *OpenaiReseponseUsageDetails) string {
	var parts []string

	if adminInfo != "" {
		parts = append(parts, adminInfo)
	}

	if usageDetails != nil {
		if detailsBytes, err := json.Marshal(usageDetails); err == nil {
			parts = append(parts, fmt.Sprintf("usageDetails:%s", string(detailsBytes)))
		}
	}

	return strings.Join(parts, ";")
}

// OpenaiReseponseUsageDetails 用于存储从 Openai Response Usage 提取的详细使用信息
type OpenaiReseponseUsageDetails struct {
	InputTokens      int `json:"input_tokens"`
	OutputTokens     int `json:"output_tokens"`
	TotalTokens      int `json:"total_tokens"`
	CacheTokens      int `json:"cache_tokens"`
	CacheWriteTokens int `json:"cache_write_tokens"`
	ReasoningTokens  int `json:"reasoning_tokens"`
}

// extractOpenaiResponseNativeUsageDetails 从 Openai Response Usage 提取详细的使用信息（用于 native 接口）
func extractOpenaiReseponseNativeUsageDetails(usageMetadata *openai.ResponseUsage) *OpenaiReseponseUsageDetails {
	if usageMetadata == nil {
		return nil
	}

	details := &OpenaiReseponseUsageDetails{
		InputTokens:  usageMetadata.InputTokens,
		OutputTokens: usageMetadata.OutputTokens,
		TotalTokens:  usageMetadata.TotalTokens,
	}
	// 创建缓存和推理缓存
	if usageMetadata.InputTokensDetails != nil {
		details.CacheTokens = usageMetadata.InputTokensDetails.CachedTokens
		details.CacheWriteTokens = usageMetadata.InputTokensDetails.CacheWriteTokens
	}
	if usageMetadata.OutputTokensDetails != nil {
		details.ReasoningTokens = usageMetadata.OutputTokensDetails.ReasoningTokens
	}
	return details
}

func CalculateOpenaiResponseQuotaFromRequest(requestBody []byte, modelName string, ratio float64) (int64, int, error) {
	pricing := common.GetContextPricing(modelName)
	if len(pricing.Tiers) == 0 {
		return 0, 0, nil
	}
	var request struct {
		Input        json.RawMessage `json:"input"`
		Instructions string          `json:"instructions"`
		Tools        json.RawMessage `json:"tools"`
	}
	if err := json.Unmarshal(requestBody, &request); err != nil {
		return 0, 0, err
	}
	// 流式和非流式都只做余额预检，结算使用上游实际用量。
	tokens := openai.CountTokenText(string(request.Input)+request.Instructions+string(request.Tools), "gpt-4o")
	return boundedQuota(float64(tokens) * ratio * pricing.Tier(tokens).Input * (config.QuotaPerUnit / 500000)), tokens, nil
}

type OpenaiResponseTokenCost struct {
	InputTextTokens, OutputTextTokens, CacheTokens, CacheWriteTokens, CacheWrite12hTokens, ReasoningTokens, TotalTokens int
	ModelName                                                                                                           string
	charge                                                                                                              textCharge
}

func CalculateOpenaiResponseQuotaByRatio(u *openai.ResponseUsage, name string, groupRatio float64) (int64, OpenaiResponseTokenCost) {
	return calculateResponseQuotaWithCache(u, name, groupRatio, nil)
}

func calculateResponseQuotaWithCache(u *openai.ResponseUsage, name string, groupRatio float64, options map[string]any) (int64, OpenaiResponseTokenCost) {
	cost := OpenaiResponseTokenCost{ModelName: name}
	if u == nil {
		return 0, cost
	}
	d := u.InputTokensDetails
	if d == nil {
		d = &openai.InputTokensDetails{}
	}
	cost.InputTextTokens, cost.OutputTextTokens, cost.TotalTokens = u.InputTokens, u.OutputTokens, u.TotalTokens
	if u.OutputTokensDetails != nil {
		cost.ReasoningTokens = u.OutputTokensDetails.ReasoningTokens
	}
	cost.charge = priceText(name, common.GetModelRatio(name), u.InputTokens, d.CachedTokens, max(d.CacheWriteTokens, d.CacheCreationInputTokens), d.CacheWriteTokensDetails)
	cost.charge.applyKimiTTL(options)
	cost.CacheTokens, cost.CacheWriteTokens = cost.charge.cached, cost.charge.written
	if !cost.charge.kimi {
		cost.CacheWrite12hTokens = cost.charge.long
	}
	return cost.charge.quota(u.InputTokens, u.OutputTokens, groupRatio, false), cost
}

// CalculateResponseQuotaFromUsageMetadata 根据 UsageMetadata 计算配额
// 使用动态倍率计算各类型 token 的费用
func CalculateResponseQuotaFromUsageMetadata(usageMetadata *openai.ResponseUsage, modelName string, groupRatio float64) (int64, OpenaiResponseTokenCost) {
	return CalculateOpenaiResponseQuotaByRatio(usageMetadata, modelName, groupRatio)
}

// doNativeGeminiResponse 处理 Gemini 非流式响应
// parseUpstreamErrorMessage 解析上游错误响应，提取具体的错误消息
// 支持多种格式：{"error":{"message":"..."}} 或 {"message":"..."} 或纯文本

func doNativeOpenaiResponse(c *gin.Context, resp *http.Response, meta *util.RelayMeta) (usageMetadata *openai.ResponseUsage, err *model.ErrorWithStatusCode) {
	defer util.CloseResponseBodyGracefully(resp)

	// 读取响应体
	responseBody, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, openai.ErrorWrapper(readErr, "read_response_body_failed", http.StatusInternalServerError)
	}

	// 检查响应状态码
	if resp.StatusCode != http.StatusOK {
		// 获取系统内部的 requestID
		requestID := c.GetHeader("X-Request-ID")
		message, errType := parseUpstreamErrorMessage(responseBody, requestID)
		return nil, &model.ErrorWithStatusCode{
			Error: model.Error{
				Message: message,
				Type:    errType,
				Code:    fmt.Sprintf("status_%d", resp.StatusCode),
			},
			StatusCode: resp.StatusCode,
		}
	}

	// 解析 openai response 原生响应
	var openaiResponse openai.OpenaiResaponseResponse
	if unmarshalErr := json.Unmarshal(responseBody, &openaiResponse); unmarshalErr != nil {
		return nil, openai.ErrorWrapper(unmarshalErr, "unmarshal_response_failed", http.StatusInternalServerError)
	}
	if payloadErr := responsesPayloadError(responseBody); payloadErr != nil {
		return nil, payloadErr
	}
	if stateErr := service.RememberResponsesState(c, responseBody, false); stateErr != nil {
		c.Set("responses_state_record_failed", true)
		return nil, openai.ErrorWrapper(stateErr, "responses_state_cache_unavailable", http.StatusServiceUnavailable)
	}
	util.IOCopyBytesGracefully(c, resp, responseBody)
	// 缓存 response_id 到 Redis
	dbmodel.CacheResponseIdToChannel(openaiResponse.ID, c.GetInt("channel_id"), c.GetInt("key_index"), "OpenAI Response Cache")
	c.Set("x_response_id", openaiResponse.ID)

	return openaiResponse.Usage, nil
}

// writeResponsesFailureEvent 在流已经开始输出后写入规范的 response.failed 终止事件。
// 必须带 event 行和嵌套的 response.error，否则 Codex 等官方客户端会忽略事件，
// 只报 "stream closed before response.completed" 并不断重试。
func writeResponsesFailureEvent(c *gin.Context, responseID string, failure *model.ErrorWithStatusCode) {
	payload := responsesFailureEvent(responseID, failure)
	c.Writer.Write([]byte(fmt.Sprintf("event: response.failed\ndata: %s\n\n", payload)))
	_ = helper.FlushWriter(c)
}

// doNativeOpenaiResponseStream 处理 openai response 流式响应
// claude 流式响应格式为 SSE，每行以 "data: " 开头，后跟 JSON 对象
func doNativeOpenaiResponseStream(c *gin.Context, resp *http.Response, meta *util.RelayMeta) (usageMetadata *openai.ResponseUsage, err *model.ErrorWithStatusCode) {
	defer util.CloseResponseBodyGracefully(resp)

	// 检查响应状态码 - 如果不是200，读取错误信息并返回
	if resp.StatusCode != http.StatusOK {
		responseBody, readErr := io.ReadAll(resp.Body)
		if readErr != nil {
			return nil, openai.ErrorWrapper(readErr, "read_error_response_failed", http.StatusInternalServerError)
		}
		// 获取系统内部的 requestID
		requestID := c.GetHeader("X-Request-ID")
		message, errType := parseUpstreamErrorMessage(responseBody, requestID)
		return nil, &model.ErrorWithStatusCode{
			Error: model.Error{
				Message: message,
				Type:    errType,
				Code:    fmt.Sprintf("status_%d", resp.StatusCode),
			},
			StatusCode: resp.StatusCode,
		}
	}

	// 用于保存最后的 UsageMetadata 和文本内容
	var lastUsageMetadata = &openai.ResponseUsage{}
	var openaiErr *model.ErrorWithStatusCode
	terminal := false
	errorForwarded := false
	streamResponseID := ""
	var fullText strings.Builder // 累积完整文本
	webSearchToolCallCount := 0
	// 只缓冲尚未产生输出的前置事件，避免 created 后的流内 429 被 HTTP 200 锁死。
	// 保存原始 JSON，不能经 DTO 重编码而丢失扩展字段或大整数。
	const maxPreludeEvents, maxPreludeBytes = 32, 1 << 20
	type pendingEvent struct {
		eventType string
		data      string
	}
	var pending []pendingEvent
	pendingBytes := 0
	meta.DeferPingUntilResponse = true
	markOutput := firstOutputMarker(c)
	helper.StreamScannerHandler(c, resp, meta, func(data string) bool {
		var streamResponse openai.OpenaiResponseStreamResponse
		err := json.Unmarshal([]byte(data), &streamResponse)
		if err != nil {
			openaiErr = openai.ErrorWrapper(err, "unmarshal_response_failed", http.StatusInternalServerError)
			return false
		}
		if streamResponse.Delta != "" {
			markOutput()
		}
		if streamResponse.Response != nil && streamResponse.Response.ID != "" {
			streamResponseID = streamResponse.Response.ID
		}
		c.Set("responses_diag_last_event", streamResponse.Type[:min(len(streamResponse.Type), 128)])
		if payloadErr := responsesPayloadError([]byte(data)); payloadErr != nil {
			openaiErr = payloadErr
			logger.Infof(c.Request.Context(), "responses_retry_diag event=upstream_sse_error channel=%d upstream_http_status=%d error_status=%d event_type=%q response_written=%t first_write=%q non_prelude_events=%d text_deltas=%d",
				c.GetInt("channel_id"), resp.StatusCode, payloadErr.StatusCode, c.GetString("responses_diag_last_event"), c.Writer.Written(),
				c.GetString("responses_diag_first_write"), c.GetInt("responses_diag_non_prelude_events"), c.GetInt("responses_diag_text_deltas"))
			logger.Warnf(c.Request.Context(), "Responses stream failed: channel=%d keyIndex=%d event=%s code=%v status=%d upstream_request_id=%s",
				c.GetInt("channel_id"), c.GetInt("key_index"), streamResponse.Type, payloadErr.Error.Code, payloadErr.StatusCode, resp.Header.Get("X-Request-ID"))
			if c.Writer.Written() {
				// 已有 failed 事件先规范化再发送，避免客户端在畸形终止事件处停止。
				if streamResponse.Type == "response.failed" && !responsesTerminalFailure([]byte(data)) {
					data = normalizeResponsesFailureEvent([]byte(data), streamResponseID, payloadErr)
				}
				helper.OpenaiResponseChunkData(c, streamResponse, data)
				if streamResponse.Type != "response.failed" {
					writeResponsesFailureEvent(c, streamResponseID, payloadErr)
				}
				errorForwarded = true
			}
			return false
		}
		prelude := streamResponse.Type == "response.created" || streamResponse.Type == "response.in_progress" || streamResponse.Type == "response.queued"
		if !c.Writer.Written() && prelude {
			if len(pending) >= maxPreludeEvents || len(data) > maxPreludeBytes-pendingBytes {
				openaiErr = openai.ErrorWrapper(fmt.Errorf("Upstream Responses prelude exceeded the buffer limit"), "responses_prelude_limit_exceeded", http.StatusBadGateway)
				return false
			}
			pending = append(pending, pendingEvent{eventType: streamResponse.Type, data: data})
			pendingBytes += len(data)
			return true
		}
		pending = append(pending, pendingEvent{eventType: streamResponse.Type, data: data})
		// 所有待发送状态先记录成功，再暴露 response id；失败尝试的前置事件不入缓存。
		for _, event := range pending {
			if stateErr := service.RememberResponsesState(c, []byte(event.data), true); stateErr != nil {
				c.Set("responses_state_record_failed", true)
				openaiErr = openai.ErrorWrapper(stateErr, "responses_state_cache_unavailable", http.StatusServiceUnavailable)
				// 流已经开始时发送明确错误，不能重放请求或伪造 completed。
				if c.Writer.Written() {
					// 状态未记录成功时不能把 response id 透给客户端，否则它会拿去当
					// previous_response_id，而我们没有对应的 provider 绑定。
					writeResponsesFailureEvent(c, "", openaiErr)
					errorForwarded = true
				}
				return false
			}
		}
		for _, event := range pending {
			helper.OpenaiResponseChunkData(c, openai.OpenaiResponseStreamResponse{Type: event.eventType}, event.data)
		}
		pending = nil
		pendingBytes = 0
		switch streamResponse.Type {
		case "response.completed", "response.incomplete":
			terminal = streamResponse.Response != nil
			if streamResponse.Response != nil {
				if streamResponse.Response.Usage != nil {
					lastUsageMetadata = streamResponse.Response.Usage
				}

				// 缓存 response_id 到 Redis
				dbmodel.CacheResponseIdToChannel(streamResponse.Response.ID, c.GetInt("channel_id"), c.GetInt("key_index"), "OpenAI Response Cache Stream")
				c.Set("x_response_id", streamResponse.Response.ID)

				if len(streamResponse.Response.Output) > 0 {
					for _, output := range streamResponse.Response.Output {
						if output.Type == "image_generation_call" {
							c.Set("image_generation_call", true)
							c.Set("image_generation_call_quality", output.Quality)
							c.Set("image_generation_call_size", output.Size)
						}
					}
				}
			}
			return false
		case "response.output_text.delta":
			// 处理输出文本
			fullText.WriteString(streamResponse.Delta)
		case "response.output_item.done":
			// 函数调用处理
			if streamResponse.Item != nil {
				switch streamResponse.Item.Type {
				case "web_search_call":
					webSearchToolCallCount++
					c.Set("web_search_tool_call_count", webSearchToolCallCount)
				}
			}
		}
		return true
	})
	if openaiErr == nil && !terminal {
		if c.Request.Context().Err() != nil {
			openaiErr = openai.ErrorWrapper(fmt.Errorf("Client cancelled the Responses request before completion"), "client_cancelled", 499)
		} else {
			openaiErr = openai.ErrorWrapper(fmt.Errorf("Upstream Responses stream ended without a completed or incomplete response event"), "responses_stream_incomplete", http.StatusBadGateway)
		}
	}
	if openaiErr == nil && lastUsageMetadata.OutputTokens == 0 {
		// 计算输出文本的 token 数量
		tempStr := fullText.String()
		if len(tempStr) > 0 {
			// 非正常结束，使用输出文本的 token 数量
			completionTokens := openai.CountTokenText(tempStr, meta.ActualModelName)
			lastUsageMetadata.OutputTokens = completionTokens
			lastUsageMetadata.TotalTokens = lastUsageMetadata.InputTokens + lastUsageMetadata.OutputTokens
		}
	}
	//特殊情况预估输入token 用于补全输入token

	if lastUsageMetadata.InputTokens == 0 && lastUsageMetadata.OutputTokens != 0 {
	}

	if openaiErr != nil {
		if c.Request.Context().Err() == nil && c.Writer.Written() && !errorForwarded {
			writeResponsesFailureEvent(c, streamResponseID, openaiErr)
		}
		if !c.Writer.Written() {
			// 首个事件前失败时仍由外层返回 JSON，不能残留 SSE 响应头。
			for _, header := range []string{"Content-Type", "Cache-Control", "Connection", "Transfer-Encoding", "X-Accel-Buffering"} {
				c.Writer.Header().Del(header)
			}
		}
		return lastUsageMetadata, openaiErr
	}

	return lastUsageMetadata, nil
}
