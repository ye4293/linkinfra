package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"

	"github.com/songquanpeng/one-api/common/logger"
	dbmodel "github.com/songquanpeng/one-api/model"
	"github.com/songquanpeng/one-api/relay/cache"
	"github.com/songquanpeng/one-api/relay/channel/anthropic"
	"github.com/songquanpeng/one-api/relay/channel/openai"
	"github.com/songquanpeng/one-api/relay/helper"
	"github.com/songquanpeng/one-api/relay/model"
	"github.com/songquanpeng/one-api/relay/util"
)

// Claude 缓存倍率常量（相对于输入价格）
//   - 5 分钟缓存创建：输入价格 × 1.25
//   - 1 小时缓存创建：输入价格 × 2.0
//   - 缓存读取：输入价格 × 0.1
//
// 单一来源：计费计算、billingDetails 展示都应引用这些常量，避免倍率漂移。
const (
	claudeCache5mRatio   = 1.25
	claudeCache1hRatio   = 2.0
	claudeCacheReadRatio = 0.1
)

// RelayClaudeNative 处理 Claude 原生 API 请求
func RelayClaudeNative(c *gin.Context) *model.ErrorWithStatusCode {
	ctx := c.Request.Context()
	startTime := time.Now()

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
	adaptor := helper.GetAdaptor(meta.APIType)
	if adaptor == nil {
		return openai.ErrorWrapper(fmt.Errorf("invalid api type: %d", meta.APIType), "invalid_api_type", http.StatusBadRequest)
	}
	var claudeReq anthropic.Request
	if err := json.Unmarshal(originRequestBody, &claudeReq); err != nil {
		return openai.ErrorWrapper(fmt.Errorf("failed to parse claude request: %w", err), "failed_to_parse_request", http.StatusInternalServerError)
	}
	meta.IsStream = claudeReq.Stream
	// 计算预消费配额
	groupRatio := util.GetBillingGroupRatio(c, group, modelName)
	modelRatio := common.GetModelRatio(modelName)
	ratio := modelRatio * groupRatio

	// 简单估算：每次请求预扣费
	preConsumedQuota, prePromptTokens, err := CalculateClaudeQuotaFromRequest(originRequestBody, modelName, ratio)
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

	if meta.ActualModelName != meta.OriginModelName {
		originRequestBody, err = util.RewriteRequestModel(originRequestBody, meta.ActualModelName)
		if err != nil {
			return openai.ErrorWrapper(err, "rewrite_request_model_failed", http.StatusInternalServerError)
		}
	}

	// 确保 max_tokens 存在（Claude API 必填字段），透传时用户可能未传
	if claudeReq.MaxTokens == 0 {
		var rawBody map[string]json.RawMessage
		if jsonErr := json.Unmarshal(originRequestBody, &rawBody); jsonErr == nil {
			rawBody["max_tokens"] = json.RawMessage("4096")
			claudeReq.MaxTokens = 4096
			originRequestBody, _ = json.Marshal(rawBody)
		}
	}

	adaptor.Init(meta)
	claudeLogRequest(&claudeReq, originRequestBody).dispatch(c, startTime)
	resp, err := adaptor.DoRequest(c, meta, bytes.NewBuffer(originRequestBody))
	if err != nil {
		return openai.ErrorWrapper(err, "failed_to_send_request", http.StatusBadGateway)
	}

	var usageMetadata *anthropic.Usage
	var openaiErr *model.ErrorWithStatusCode

	// AWS adaptor 的 DoRequest 返回 nil, nil，因为 AWS SDK 直接处理请求
	// 这种情况下应该使用 DoResponse 来处理
	if resp == nil {
		usage, doRespErr := adaptor.DoResponse(c, resp, meta)
		if doRespErr != nil {
			return doRespErr
		}
		// 优先使用 AWS handler 写入的原始 anthropic.Usage（保留 cache 字段），
		// 否则从 model.Usage 回退构建（仅含 input/output）。
		if v, ok := c.Get("claude_usage_metadata"); ok {
			if au, ok := v.(*anthropic.Usage); ok && au != nil {
				usageMetadata = au
			}
		}
		if usageMetadata == nil && usage != nil {
			usageMetadata = &anthropic.Usage{
				InputTokens:  usage.PromptTokens,
				OutputTokens: usage.CompletionTokens,
			}
		}
	} else {
		logger.Info(c.Request.Context(), fmt.Sprintf("[Claude Cache Debug] 请求类型判断 - IsStream: %v, RequestID: %s", meta.IsStream, c.GetString("request_id")))
		if meta.IsStream {
			logger.Info(c.Request.Context(), "[Claude Cache Debug] 进入流式响应处理")
			usageMetadata, openaiErr = doNativeClaudeStreamResponse(c, resp, meta)
		} else {
			logger.Info(c.Request.Context(), "[Claude Cache Debug] 进入非流式响应处理")
			usageMetadata, openaiErr = doNativeClaudeResponse(c, resp, meta)
		}
	}

	if openaiErr != nil {
		return openaiErr
	}

	if usageMetadata == nil {
		usageMetadata = &anthropic.Usage{}
	}

	actualQuota, cost := CalculateClaudeQuotaFromUsageMetadata(usageMetadata, modelName, groupRatio)

	// 记录消费日志
	duration := time.Since(startTime).Seconds()
	tokenName := c.GetString("token_name")
	promptTokens := usageMetadata.InputTokens
	completionTokens := usageMetadata.OutputTokens
	totalTokens := usageMetadata.InputTokens + usageMetadata.OutputTokens
	//cachedTokens := usageMetadata.CacheCreationInputTokens + usageMetadata.CacheReadInputTokens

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

	ctx = dbmodel.WithRankingUsage(ctx, meta.BillingModelName(), meta.Config.Provider, claudeRankingTokens(usageMetadata))
	go recordClaudeConsumption(ctx, userId, channelId, tokenId, modelName, tokenName, promptTokens, completionTokens, totalTokens, 0, actualQuota, duration, meta.IsStream, c.Copy(), usageMetadata, firstWordLatency, groupRatio, cost)

	return nil
}

// recordClaudeConsumption 记录 Claude 消费日志
func recordClaudeConsumption(ctx context.Context, userId, channelId, tokenId int, modelName, tokenName string, promptTokens, completionTokens, totalTokens, cachedTokens int, quota int64, duration float64, isStream bool, c *gin.Context, usageMetadata *anthropic.Usage, firstWordLatency float64, groupRatio float64, cost ClaudeTokenCost) {
	err := dbmodel.PostConsumeTokenQuota(tokenId, quota)
	if err != nil {
		logger.Error(ctx, "error consuming token remain quota: "+err.Error())
	}

	err = dbmodel.CacheUpdateUserQuota(ctx, userId)
	if err != nil {
		logger.Error(ctx, "error update user quota cache: "+err.Error())
	}

	dbmodel.UpdateUserUsedQuotaAndRequestCount(userId, quota)
	dbmodel.UpdateChannelUsedQuota(channelId, quota)

	// 记录日志
	logContent := common.TokenPriceLog(cost.charge.input, cost.charge.output)
	referer := c.Request.Header.Get("HTTP-Referer")
	title := c.Request.Header.Get("X-Title")

	// 提取用量详情并格式化为统一格式
	usageDetails := extractClaudeNativeUsageDetails(usageMetadata)
	usageDetails.ClaudeCacheCreation5mTokens = cost.CacheCreation5mTokens
	usageDetails.ClaudeCacheCreation1hTokens = cost.CacheCreation1hTokens
	usageDetails.CacheCreationInputTokens = cost.charge.written
	// 提取渠道历史信息 (adminInfo)
	adminInfo := extractAdminInfoFromContext(c)
	// 构建 other 字段，包含 adminInfo 和 usageDetails
	other := buildClaudeOtherInfoWithUsageDetails(adminInfo, usageDetails)
	// 追加模型重定向信息
	originModel := c.GetString("original_model")
	modelMapping := c.GetStringMapString("model_mapping")
	if mappedModel, ok := modelMapping[originModel]; ok {
		other = appendModelMappingInfo(other, originModel, mappedModel)
	}
	// 追加计费详情
	p := cost.charge
	billingDetails := map[string]any{"billing_type": "token", "model_ratio": p.input, "completion_ratio": p.output, "group_ratio": groupRatio}
	if p.tier.After > 0 {
		billingDetails["context_tier"] = p.tier
	}
	if cost.CacheCreation5mTokens > 0 {
		billingDetails["claude_cache_5m_ratio"] = p.write
	}
	if cost.CacheCreation1hTokens > 0 {
		billingDetails["claude_cache_1h_ratio"] = p.longWrite
	}
	if cost.CacheReadTokens > 0 {
		billingDetails["claude_cache_read_ratio"] = p.read
	}
	billingDetails = enrichBillingDetailsFromContext(c, billingDetails)
	other = appendBillingDetails(c, other, billingDetails)
	other = util.AppendRetryHistoryOther(c, other, duration)

	dbmodel.RecordConsumeLogWithOtherAndRequestID(ctx, userId, channelId, promptTokens, completionTokens, modelName,
		tokenName, quota, logContent, duration, title, referer, isStream, firstWordLatency, other, c.GetHeader("X-Request-ID"), 0, c.GetString("x_response_id"))
}

// buildClaudeOtherInfoWithUsageDetails 构建包含 adminInfo 和 Claude usageDetails 的 otherInfo 字符串
func buildClaudeOtherInfoWithUsageDetails(adminInfo string, usageDetails *ClaudeUsageDetails) string {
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

// ClaudeUsageDetails 用于存储从 Claude Usage 提取的详细使用信息
type ClaudeUsageDetails struct {
	InputTokens                    int `json:"input_tokens"`
	OutputTokens                   int `json:"output_tokens"`
	ClaudeCacheCreation5mTokens    int `json:"claude_cache_creation_5_m_tokens,omitempty"`
	ClaudeCacheCreation1hTokens    int `json:"claude_cache_creation_1_h_tokens,omitempty"`
	CacheCreationInputTokens       int `json:"cache_creation_input_tokens,omitempty"`
	CacheReadInputTokens           int `json:"cache_read_input_tokens,omitempty"`
	ServerToolUseWebSearchRequests int `json:"server_tool_use_web_search_requests,omitempty"`
}

// extractClaudeNativeUsageDetails 从 Claude Usage 提取详细的使用信息（用于 native 接口）
func extractClaudeNativeUsageDetails(usageMetadata *anthropic.Usage) *ClaudeUsageDetails {
	if usageMetadata == nil {
		return nil
	}

	details := &ClaudeUsageDetails{
		InputTokens:              usageMetadata.InputTokens,
		OutputTokens:             usageMetadata.OutputTokens,
		CacheCreationInputTokens: usageMetadata.CacheCreationInputTokens,
		CacheReadInputTokens:     usageMetadata.CacheReadInputTokens,
	}

	// 从 CacheCreation 对象中提取5分钟和1小时缓存的详细信息
	if usageMetadata.CacheCreation != nil {
		details.ClaudeCacheCreation5mTokens = usageMetadata.CacheCreation.Ephemeral5mInputTokens
		details.ClaudeCacheCreation1hTokens = usageMetadata.CacheCreation.Ephemeral1hInputTokens
	}

	if usageMetadata.ServerToolUse != nil {
		details.ServerToolUseWebSearchRequests = usageMetadata.ServerToolUse.WebSearchRequests
	}

	return details
}

func CalculateClaudeQuotaFromRequest(requestBody []byte, modelName string, ratio float64) (int64, int, error) {
	return 0, 0, nil
}

// ClaudeTokenCost Claude API 的费用明细（使用动态倍率计算）
type ClaudeTokenCost struct {
	charge textCharge
	// 输入部分 token 数量
	InputTextTokens int // 输入文字 token 数量
	// 输出部分 token 数量
	OutputTextTokens int // 输出文字 token 数量
	// 缓存相关 token 数量
	CacheCreation5mTokens int // 5分钟缓存创建 token 数量
	CacheCreation1hTokens int // 1小时缓存创建 token 数量
	CacheReadTokens       int // 缓存读取 token 数量
	TotalTokens           int // 总 token 数量
	ModelName             string
}

// CalculateClaudeQuotaByRatio 使用动态倍率计算 Claude API 的配额消耗
//
// ==================== 计费原理说明 ====================
//
// 【背景】
// 通过前端配置的倍率动态计算，支持灵活配置新模型价格。
//
// 【倍率定义规则】（在前端"价格设置"页面配置）
//
//   - ModelRatio（模型基础价格倍率）= 官方输入价格($/1M tokens) / 2
//     例如: Claude 3.5 Sonnet 输入 $3/1M → ModelRatio = 3 / 2 = 1.5
//
//   - CompletionRatio（输出token价格倍率）= 官方输出价格 / 官方输入价格
//     例如: Claude 3.5 Sonnet 输出 $15, 输入 $3 → CompletionRatio = 15 / 3 = 5
//
// 【缓存计费规则】
//   - 5分钟缓存创建：输入价格 × 1.25
//   - 1小时缓存创建：输入价格 × 2.0
//   - 缓存读取：输入价格 × 0.1
//
// 【配额计算公式】
//   - 输入配额 = inputTokens × ModelRatio
//   - 输出配额 = outputTokens × ModelRatio × CompletionRatio
//   - 5分钟缓存创建配额 = cache5mTokens × ModelRatio × 1.25
//   - 1小时缓存创建配额 = cache1hTokens × ModelRatio × 2.0
//   - 缓存读取配额 = cacheReadTokens × ModelRatio × 0.1
//
// 【最终配额】
//
//	总配额 = (各部分之和) / 1000000 × 2 × groupRatio × QuotaPerUnit
func CalculateClaudeQuotaByRatio(usageMetadata *anthropic.Usage, modelName string, groupRatio float64) (int64, ClaudeTokenCost) {
	cost := ClaudeTokenCost{
		ModelName: modelName,
	}

	if usageMetadata == nil {
		return 0, cost
	}

	// Anthropic 的 input_tokens 不含缓存。明细和汇总重叠，未标明时长的部分按 5 分钟处理。
	u := usageMetadata
	cost.InputTextTokens = max(0, u.InputTokens)
	cost.OutputTextTokens = max(0, u.OutputTokens)
	cost.CacheReadTokens = max(0, u.CacheReadInputTokens)
	short, long := max(0, u.ClaudeCacheCreation5mTokens), max(0, u.ClaudeCacheCreation1hTokens)
	if d := u.CacheCreation; d != nil {
		if d.Ephemeral5mInputTokens > 0 {
			short = d.Ephemeral5mInputTokens
		}
		if d.Ephemeral1hInputTokens > 0 {
			long = d.Ephemeral1hInputTokens
		}
	}
	written := max(u.CacheCreationInputTokens, addClaudeTokens(short, long))
	cost.CacheCreation5mTokens = written - long
	cost.CacheCreation1hTokens = long
	input := addClaudeTokens(addClaudeTokens(cost.InputTextTokens, cost.CacheReadTokens), written)
	cost.TotalTokens = addClaudeTokens(input, cost.OutputTextTokens)
	p := priceText(modelName, common.GetModelRatio(modelName), input, cost.CacheReadTokens, written, nil)
	p.long = long
	if !p.kimi {
		p.longWrite = p.write * (claudeCache1hRatio / claudeCache5mRatio)
	}
	cost.charge = p
	return p.quota(input, cost.OutputTextTokens, groupRatio, false), cost
}

func addClaudeTokens(a, b int) int { return a + min(math.MaxInt-a, b) }

// CalculateClaudeQuotaFromUsageMetadata 根据 UsageMetadata 计算配额
// 使用动态倍率计算各类型 token 的费用
func CalculateClaudeQuotaFromUsageMetadata(usageMetadata *anthropic.Usage, modelName string, groupRatio float64) (int64, ClaudeTokenCost) {
	return CalculateClaudeQuotaByRatio(usageMetadata, modelName, groupRatio)
}

// doNativeGeminiResponse 处理 Gemini 非流式响应
// parseUpstreamErrorMessage 解析上游错误响应，提取具体的错误消息
// 支持多种格式：{"error":{"message":"..."}} 或 {"message":"..."} 或纯文本
func parseUpstreamErrorMessage(responseBody []byte, requestID string) (message string, errType string) {
	// 尝试解析为 JSON
	var errorResp struct {
		Error *struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    string `json:"code"`
		} `json:"error"`
		Message string `json:"message"`
		Type    string `json:"type"`
	}

	if err := json.Unmarshal(responseBody, &errorResp); err == nil {
		// 成功解析 JSON
		if errorResp.Error != nil && errorResp.Error.Message != "" {
			message = errorResp.Error.Message
			errType = errorResp.Error.Type
		} else if errorResp.Message != "" {
			message = errorResp.Message
			errType = errorResp.Type
		}
	}

	// 如果没有解析到消息，使用原始响应
	if message == "" {
		message = string(responseBody)
	}

	// 添加系统内部的 requestID
	if requestID != "" {
		message = fmt.Sprintf("%s [System RequestID: %s]", message, requestID)
	}

	if errType == "" {
		errType = "upstream_error"
	}

	return message, errType
}

func doNativeClaudeResponse(c *gin.Context, resp *http.Response, meta *util.RelayMeta) (usageMetadata *anthropic.Usage, err *model.ErrorWithStatusCode) {
	logger.Info(c.Request.Context(), fmt.Sprintf("[Claude Cache Debug] 开始处理非流式响应 - StatusCode: %d", resp.StatusCode))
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

	// 解析 claude 原生响应
	var claudeResponse anthropic.Response
	if unmarshalErr := json.Unmarshal(responseBody, &claudeResponse); unmarshalErr != nil {
		return nil, openai.ErrorWrapper(unmarshalErr, "unmarshal_response_failed", http.StatusInternalServerError)
	}
	if claudeResponse.Usage != nil && claudeResponse.Usage.ServerToolUse != nil && claudeResponse.Usage.ServerToolUse.WebSearchRequests > 0 {
		c.Set("claude_web_search_requests", claudeResponse.Usage.ServerToolUse.WebSearchRequests)
	}

	if claudeResponse.Id != "" {
		c.Set("x_response_id", claudeResponse.Id)
	}

	// 判断是否创建或读取了缓存，并记录到 redis 中
	logger.Info(c.Request.Context(), fmt.Sprintf("[Claude Cache Debug] 非流式响应处理 - ResponseID: %s, Usage是否为空: %v", claudeResponse.Id, claudeResponse.Usage == nil))

	if claudeResponse.Usage != nil {
		logger.Info(c.Request.Context(), fmt.Sprintf("[Claude Cache Debug] 准备调用handleClaudeCache - ResponseID: %s, InputTokens: %d, OutputTokens: %d", claudeResponse.Id, claudeResponse.Usage.InputTokens, claudeResponse.Usage.OutputTokens))
		cache.HandleClaudeCache(c, claudeResponse.Id, claudeResponse.Usage)
	} else {
		logger.Info(c.Request.Context(), fmt.Sprintf("[Claude Cache Debug] Usage为空，跳过缓存处理 - ResponseID: %s", claudeResponse.Id))
	}

	util.IOCopyBytesGracefully(c, resp, responseBody)
	return claudeResponse.Usage, nil
}

// doNativeClaudeStreamResponse 处理 claude 流式响应
// claude 流式响应格式为 SSE，每行以 "data: " 开头，后跟 JSON 对象
func doNativeClaudeStreamResponse(c *gin.Context, resp *http.Response, meta *util.RelayMeta) (usageMetadata *anthropic.Usage, err *model.ErrorWithStatusCode) {
	logger.Info(c.Request.Context(), fmt.Sprintf("[Claude Cache Debug] 开始处理流式响应 - StatusCode: %d", resp.StatusCode))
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

	// 用于保存最后的 UsageMetadata
	var lastUsageMetadata = &anthropic.Usage{}
	var openaiErr *model.ErrorWithStatusCode

	markOutput := firstOutputMarker(c)
	helper.StreamScannerHandler(c, resp, meta, func(data string) bool {
		var claudeResponse anthropic.StreamResponse
		err := json.Unmarshal([]byte(data), &claudeResponse)
		if err != nil {
			openaiErr = openai.ErrorWrapper(err, "unmarshal_response_failed", http.StatusInternalServerError)
			return false
		}
		if claudeResponse.Type == "error" && claudeResponse.Error != nil {
			openaiErr = openai.ErrorWrapper(fmt.Errorf("claude error: %s", claudeResponse.Error.Message), "claude_api_error", http.StatusInternalServerError)
			return false
		}

		if d := claudeResponse.Delta; d != nil && (d.Text != "" || d.Thinking != "" || d.PartialJson != "") {
			markOutput()
		}
		if b := claudeResponse.ContentBlock; b != nil && (b.Text != "" || b.Thinking != "" || b.Name != "") {
			markOutput()
		}
		helper.ClaudeChunkData(c, claudeResponse, data)

		// 更新使用量统计
		if claudeResponse.Type == "message_start" {
			lastUsageMetadata = claudeResponse.Message.Usage
			if claudeResponse.Message.Id != "" {
				c.Set("x_response_id", claudeResponse.Message.Id)
			}
			logger.Info(c.Request.Context(), fmt.Sprintf("[Claude Cache Debug] 流式响应message_start - ResponseID: %s, Usage是否为空: %v", claudeResponse.Message.Id, lastUsageMetadata == nil))

			// 判断是否创建或读取了缓存，并记录到 redis 中
			if lastUsageMetadata != nil {
				logger.Info(c.Request.Context(), fmt.Sprintf("[Claude Cache Debug] 准备调用handleClaudeCache(流式) - ResponseID: %s, InputTokens: %d, OutputTokens: %d", claudeResponse.Message.Id, lastUsageMetadata.InputTokens, lastUsageMetadata.OutputTokens))
				cache.HandleClaudeCache(c, claudeResponse.Message.Id, lastUsageMetadata)
			} else {
				logger.Info(c.Request.Context(), fmt.Sprintf("[Claude Cache Debug] Usage为空，跳过缓存处理(流式) - ResponseID: %s", claudeResponse.Message.Id))
			}

		} else if claudeResponse.Type == "message_delta" {
			// 打印原始 message_delta，包含 stop_reason、usage、output_tokens_details 等完整信息
			logger.Info(c.Request.Context(), fmt.Sprintf("[Claude Stream] message_delta raw: %s", data))
			// 最终的usage获取
			if claudeResponse.Usage != nil {
				if lastUsageMetadata == nil {
					lastUsageMetadata = &anthropic.Usage{}
				}
				if v := claudeResponse.Usage.ClaudeCacheCreation5mTokens; v > 0 {
					lastUsageMetadata.ClaudeCacheCreation5mTokens = v
				}
				if v := claudeResponse.Usage.ClaudeCacheCreation1hTokens; v > 0 {
					lastUsageMetadata.ClaudeCacheCreation1hTokens = v
				}
				if claudeResponse.Usage.InputTokens > 0 {
					// 不叠加，只取最新的
					lastUsageMetadata.InputTokens = claudeResponse.Usage.InputTokens
				}
				if claudeResponse.Usage.OutputTokens > 0 {
					// 不叠加，只取最新的
					lastUsageMetadata.OutputTokens = claudeResponse.Usage.OutputTokens
				}
				if claudeResponse.Usage.CacheCreationInputTokens > 0 {
					// 不叠加，只取最新的
					lastUsageMetadata.CacheCreationInputTokens = claudeResponse.Usage.CacheCreationInputTokens
				}
				if claudeResponse.Usage.CacheReadInputTokens > 0 {
					// 不叠加，只取最新的
					lastUsageMetadata.CacheReadInputTokens = claudeResponse.Usage.CacheReadInputTokens
				}
				// 提取缓存创建详情（5分钟和1小时缓存）
				if claudeResponse.Usage.CacheCreation != nil {
					if lastUsageMetadata.CacheCreation == nil {
						lastUsageMetadata.CacheCreation = &anthropic.CacheCreation{}
					}
					if claudeResponse.Usage.CacheCreation.Ephemeral5mInputTokens > 0 {
						lastUsageMetadata.CacheCreation.Ephemeral5mInputTokens = claudeResponse.Usage.CacheCreation.Ephemeral5mInputTokens
					}
					if claudeResponse.Usage.CacheCreation.Ephemeral1hInputTokens > 0 {
						lastUsageMetadata.CacheCreation.Ephemeral1hInputTokens = claudeResponse.Usage.CacheCreation.Ephemeral1hInputTokens
					}
				}
				if claudeResponse.Usage.ServerToolUse != nil && claudeResponse.Usage.ServerToolUse.WebSearchRequests > 0 {
					if lastUsageMetadata.ServerToolUse == nil {
						lastUsageMetadata.ServerToolUse = &anthropic.ServerToolUsage{}
					}
					lastUsageMetadata.ServerToolUse.WebSearchRequests = claudeResponse.Usage.ServerToolUse.WebSearchRequests
				}
			}
		}
		return true
	})

	if openaiErr != nil {
		return nil, openaiErr
	}

	return lastUsageMetadata, nil
}
