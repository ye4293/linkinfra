package middleware

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/logger"
	"github.com/songquanpeng/one-api/model"
	"github.com/songquanpeng/one-api/relay/channel/keling"
	relayconstant "github.com/songquanpeng/one-api/relay/constant"
	"github.com/songquanpeng/one-api/service"
)

type ModelRequest struct {
	Model              string `json:"model,omitempty" form:"model"`
	ModelName          string `json:"model_name,omitempty" form:"model_name"`
	PreviousResponseID string `json:"previous_response_id,omitempty"`
}

// extractModelNameFromGeminiPath 从 Gemini API 路径中提取模型名称
// 路径格式: /v1beta/models/{model_name}:{action}
// 例如:
//   - 完整路径: /v1beta/models/gemini-2.0-flash:generateContent -> gemini-2.0-flash
//   - 通配符参数: /gemini-2.0-flash:generateContent -> gemini-2.0-flash
func extractModelNameFromGeminiPath(path string) string {
	// 处理通配符路径参数（以 / 开头）
	if strings.HasPrefix(path, "/") {
		path = path[1:] // 移除开头的 /
	}

	// 查找 /models/ 的位置
	modelsIndex := strings.Index(path, "/models/")
	if modelsIndex != -1 {
		// 获取 /models/ 之后的部分
		path = path[modelsIndex+8:] // 8 = len("/models/")
	}

	// 查找 : 的位置（action 分隔符）
	colonIndex := strings.Index(path, ":")
	if colonIndex == -1 {
		// 如果没有 :，返回整个字符串
		return path
	}

	// 返回 : 之前的模型名称
	modelName := path[:colonIndex]
	return modelName
}

// tokenProviderRoutingKey 是 TokenAuth 存放令牌来源路由的 gin 上下文 key。
const tokenProviderRoutingKey = "token_provider_routing"

// applyTokenProviderRouting 把令牌的来源路由放进请求上下文，首次选渠和失败重试都从那里读取。
// 以下请求不适用，返回零值：
//   - 管理员在 key 后面指定了渠道（sk-xxx-<渠道 ID>）；
//   - Kling 和阿里视频的 GET 查询：它们经过分发后会改绑到任务所在的渠道。
func applyTokenProviderRouting(c *gin.Context) model.TokenProviderRouting {
	value, _ := c.Get(tokenProviderRoutingKey)
	routing, _ := value.(model.TokenProviderRouting)
	if routing.IsEmpty() {
		return model.TokenProviderRouting{}
	}
	if _, ok := c.Get("specific_channel_id"); ok && !routing.HasPublicSelectors() {
		return model.TokenProviderRouting{}
	}
	path := c.Request.URL.Path
	if c.Request.Method == http.MethodGet && (strings.HasPrefix(path, "/kling/v1/") || strings.HasPrefix(path, "/ali/api/v1/")) {
		return model.TokenProviderRouting{}
	}
	c.Request = c.Request.WithContext(model.WithTokenProviderRouting(c.Request.Context(), routing))
	return routing
}

// responsesHistoryRoutingConflict 检查 Responses 历史（或 X-Linkinfra-Provider 请求头）要求的 provider 或渠道
// 是否被令牌的来源路由排除。被排除时返回说明原因的报错；不丢弃历史继续请求，也不换到路由之外的来源。
func responsesHistoryRoutingConflict(c *gin.Context, routing model.TokenProviderRouting) string {
	if routing.IsEmpty() {
		return ""
	}
	ctx := c.Request.Context()
	const advice = "Use an API key whose provider routing allows this provider, or start a new conversation."
	if id := model.ResponseStateChannel(ctx); id > 0 {
		// 原渠道读不到时不在这里报错，后面的选渠会给出原有的报错。
		channel, err := model.GetChannelById(id, true)
		if err == nil && channel != nil && !routing.AllowsChannel(channel) {
			return fmt.Sprintf("The Responses history is bound to its original channel, whose provider %q is excluded by the provider routing of this API key. %s",
				model.ChannelSource(channel), advice)
		}
		return ""
	}

	// 旧来源名和兼容组同名，可以立即判冲突；公开分类需检查实际候选渠道。
	if provider := model.RetryProvider(ctx); provider != "" && !routing.HasPublicSelectors() && !routing.Allows(provider) {
		return fmt.Sprintf("This request requires the provider %q (from the Responses history or the X-Linkinfra-Provider header), which is excluded by the provider routing of this API key. %s", provider, advice)
	}

	return ""
}

// NoAvailableChannelMessage 只用于已确认无匹配的请求，保留令牌来源路由的说明。
func NoAvailableChannelMessage(group, modelName string, routing model.TokenProviderRouting, err error) string {
	if errors.Is(err, model.ErrTokenProviderRoutingNoChannel) {
		return fmt.Sprintf("There are no channels available for model %s within the provider routing of this API key (%s). Providers outside the routing are not used; change the provider routing of the API key to allow them.",
			modelName, routing)
	}
	return fmt.Sprintf("There are no channels available for model %s under the current group %s", modelName, group)
}

func Distribute() func(c *gin.Context) {
	return func(c *gin.Context) {
		userId := c.GetInt("id")
		userGroup, groupErr := model.CacheGetUserGroup(userId)
		// 查到分组后写回 Redis 失败时仍可继续。分组本身读取失败不能用空组去选渠。
		if groupErr != nil && userGroup == "" {
			model.LogChannelQueryFailure(c.Request.Context(), "group", groupErr)
			abortWithMessage(c, http.StatusInternalServerError, "Failed to look up the user group. Please try again later.")
			return
		}
		c.Set("group", userGroup)
		if err := service.BindResponsesState(c); err != nil {
			abortWithMessage(c, http.StatusConflict, err.Error())
			return
		}
		// 重试范围已经由历史状态或 X-Linkinfra-Provider 决定时，互通规则不再扩大它。
		boundByHistory := model.HasRetryBoundary(c.Request.Context())
		routing := applyTokenProviderRouting(c)
		if message := responsesHistoryRoutingConflict(c, routing); message != "" {
			abortWithMessage(c, http.StatusConflict, message)
			return
		}

		var channel *model.Channel
		var err error

		// 先统一解析模型名和设置 relay_mode（参考 new-api 的设计）
		// 这样不管是否指定特定渠道，都会正确解析请求
		modelRequest, shouldSelectChannel := getModelRequest(c)

		// 检查是否指定了特定渠道
		channelId, ok := c.Get("specific_channel_id")
		if ok {
			// 指定特定渠道：直接通过 ID 获取渠道
			id, err := strconv.Atoi(channelId.(string))
			if err != nil {
				abortWithMessage(c, http.StatusBadRequest, "Invalid channel Id")
				return
			}
			channel, err = model.GetChannelById(id, true)
			if err != nil {
				abortWithMessage(c, http.StatusBadRequest, "Invalid channel Id")
				return
			}
			if !routing.AllowsChannel(channel) {
				abortWithMessage(c, http.StatusForbidden, "Designated channel is excluded by the provider routing of this API key")
				return
			}
			if channel.Status != common.ChannelStatusEnabled {
				abortWithMessage(c, http.StatusForbidden, "The channel has been disabled")
				return
			}
		} else {
			// 正常流程：根据模型选择渠道
			if shouldSelectChannel {
				if modelRequest.Model == "" {
					abortWithMessage(c, http.StatusBadRequest, "Model name is required")
					return
				}
				// 路径 A：X-Response-ID 存在 → 内部走 GetClaudeCacheIdFromRedis（原有逻辑）
				responseID := c.GetHeader("X-Response-ID")
				// /v1/responses 路径支持通过 body 中的 previous_response_id 路由到正确渠道
				if responseID == "" && strings.HasSuffix(c.FullPath(), "/responses") {
					responseID = modelRequest.PreviousResponseID
				}

				// 路径 B：X-Response-ID 不存在 → 规则亲和预查
				if responseID == "" {
					if preferredID, found := service.GetPreferredChannelByAffinity(c, modelRequest.Model, userGroup); found {
						// 亲和缓存不能作为渠道启用状态的依据。
						preferred, getErr := model.GetChannelById(preferredID, true)
						if getErr == nil && preferred != nil && preferred.Status == common.ChannelStatusEnabled {
							groupOK := false
							for _, g := range strings.Split(preferred.Group, ",") {
								if strings.TrimSpace(g) == userGroup {
									groupOK = true
									break
								}
							}
							modelOK := false
							for _, m := range strings.Split(preferred.Models, ",") {
								if strings.TrimSpace(m) == modelRequest.Model {
									modelOK = true
									break
								}
							}
							// 令牌的来源路由不允许这个渠道时也按失效处理：设置了路由的令牌，
							// 亲和缓存按令牌分别记录（见 service.affinityTokenScope），清除不影响其他令牌。
							routingOK := routing.AllowsChannel(preferred)
							if groupOK && modelOK && routingOK && model.RetryProviderAllows(c.Request.Context(), preferred) {
								channel = preferred
								logger.Infof(c.Request.Context(), "[Affinity] 使用亲和渠道 渠道=%d 模型=%s 分组=%s",
									preferredID, modelRequest.Model, userGroup)
							} else {
								reason := "group_or_model_mismatch"
								if groupOK && modelOK && !routingOK {
									reason = "token_provider_routing"
								}
								logger.Infof(c.Request.Context(), "[Affinity] 缓存渠道已失效（分组匹配=%v 模型匹配=%v 来源路由允许=%v），正在清除 渠道=%d",
									groupOK, modelOK, routingOK, preferredID)
								service.InvalidateChannelAffinity(c, reason)
							}
						} else {
							// 渠道不存在或已禁用，删除亲和缓存避免持续命中失效渠道
							reason := "channel_disabled"
							if getErr != nil {
								reason = "channel_not_found"
							}
							logger.Infof(c.Request.Context(), "[Affinity] 缓存渠道不可用（%s），正在清除 渠道=%d", reason, preferredID)
							service.InvalidateChannelAffinity(c, reason)
						}
					}
				}

				// 路径 A/C：亲和未命中或 X-Response-ID 存在，走正常随机选渠
				if channel == nil {
					var cachedKeyIndex int
					channel, cachedKeyIndex, err = model.CacheGetRandomSatisfiedChannel(c.Request.Context(), userGroup, modelRequest.Model, 0, responseID)
					if cachedKeyIndex >= 0 {
						c.Set("cached_key_index", cachedKeyIndex)
					}
					if err != nil {
						if !model.IsNoAvailableChannel(err) || channel != nil {
							abortWithMessage(c, http.StatusInternalServerError, "Failed to look up channels. Please try again later.")
							return
						}
						if errors.Is(err, model.ErrTokenProviderRoutingNoChannel) {
							if provider := model.RetryProvider(c.Request.Context()); boundByHistory && provider != "" {
								abortWithMessage(c, http.StatusConflict, fmt.Sprintf("This request requires the provider %q, which has no channel allowed by the provider routing of this API key.", provider))
								return
							}
						}
						abortWithMessage(c, http.StatusServiceUnavailable, NoAvailableChannelMessage(userGroup, modelRequest.Model, routing, err))
						return
					}
				}
			}
		}

		// 统一设置上下文（不管是哪个分支都执行）
		requestModel := modelRequest.Model
		if requestModel == "" {
			requestModel = modelRequest.ModelName
		}
		c.Set("model", requestModel)

		if channel != nil {
			if !model.RetryProviderAllows(c.Request.Context(), channel) {
				abortWithMessage(c, http.StatusConflict, "Selected channel conflicts with the Responses history provider")
				return
			}
			if err := service.RestoreResponsesStateKey(c, channel); err != nil {
				abortWithMessage(c, http.StatusConflict, err.Error())
				return
			}
			SetupContextForSelectedChannel(c, channel, requestModel)
			if err := service.VerifyResponsesStateKey(c); err != nil {
				abortWithMessage(c, http.StatusConflict, err.Error())
				return
			}
			// 初选确定后固定 provider；后续重试不能覆盖历史状态要求的来源。
			provider := model.ChannelProvider(channel)
			ctx := model.WithRetryProvider(c.Request.Context(), provider)
			// 互通规则：模型和首选渠道的 provider 命中规则时，重试范围扩大为规则里的一组 provider。
			// 没有填 provider 的渠道不参与；带历史状态的请求仍只用原 provider。
			if !boundByHistory {
				if scope := common.InteropProviders(requestModel, provider); len(scope) > 1 {
					ctx = model.WithRetryProviderScope(ctx, scope)
				}
			}
			c.Request = c.Request.WithContext(ctx)
		}
		c.Next()
		// relay 层标记成功后写回规则亲和缓存（避免 SSE 流式响应下 HTTP 200 但实际失败时写入错误渠道）
		if service.IsAffinityRelaySuccess(c) {
			service.RecordChannelAffinity(c, c.GetInt("channel_id"))
		}
	}
}

// getModelRequest 从请求中解析模型名称并设置 relay_mode
// 返回 modelRequest 和是否需要选择渠道
func getModelRequest(c *gin.Context) (*ModelRequest, bool) {
	var modelRequest ModelRequest
	shouldSelectChannel := true
	path := c.Request.URL.Path

	if strings.HasPrefix(path, "/v1beta/models/") || strings.HasPrefix(path, "/v1/models/") || strings.HasPrefix(path, "/v1alpha/models/") {
		// Gemini API 路径处理
		relayMode := relayconstant.Path2RelayModeGemini(path)
		if relayMode != relayconstant.RelayModeUnknown {
			modelName := extractModelNameFromGeminiPath(path)
			if modelName != "" {
				modelRequest.Model = modelName
			}
			c.Set("relay_mode", relayMode)
		}

	} else if strings.HasPrefix(path, "/kling/v1/") {
		// Kling API 路径处理
		// 判断是查询接口还是生成接口
		// 查询接口格式: /kling/v1/videos/{task_id} (GET)
		// 生成接口格式: /kling/v1/videos/text2video 等 (POST)
		modelRequest.Model = "kling-v1"
		if c.Request.Method == "POST" {
			// POST 请求是视频生成接口，解析请求体中的 model 字段
			_ = common.UnmarshalBodyReusable(c, &modelRequest)
			if modelRequest.ModelName != "" {
				modelRequest.Model = modelRequest.ModelName
			}
		}

	} else if strings.HasPrefix(path, "/ali/api/v1/") {
		if c.Request.Method == "GET" {
			modelRequest.Model = "wan2.6-i2v"
		} else {
			_ = common.UnmarshalBodyReusable(c, &modelRequest)
			if modelRequest.Model == "" {
				modelRequest.Model = "wan2.6-i2v"
			}
		}
	} else if strings.HasPrefix(path, "/flux/v1/") {
		// Flux API：以 URL 路径中的 model 为准（POST /flux/v1/{model}），允许 body 不传 model
		// c.Param("model") 由 *model 通配符捕获，包含前导 "/"
		modelName := strings.TrimPrefix(c.Param("model"), "/")
		if modelName != "" {
			modelRequest.Model = modelName
		} else {
			// 兜底：URL 缺 model（理论上 *model 会拦住）时退回 body
			_ = common.UnmarshalBodyReusable(c, &modelRequest)
		}
	} else {
		// OpenAI 格式请求
		_ = common.UnmarshalBodyReusable(c, &modelRequest)
	}

	// 默认模型处理
	if strings.HasPrefix(path, "/v1/moderations") && modelRequest.Model == "" {
		modelRequest.Model = "text-moderation-stable"
	}
	if strings.HasSuffix(path, "embeddings") && modelRequest.Model == "" {
		modelRequest.Model = c.Param("model")
	}
	if strings.HasPrefix(path, "/v1/images/generations") && modelRequest.Model == "" {
		modelRequest.Model = "dall-e-2"
	}
	if (strings.HasPrefix(path, "/v1/audio/transcriptions") || strings.HasPrefix(path, "/v1/audio/translations")) && modelRequest.Model == "" {
		modelRequest.Model = "whisper-1"
	}
	if strings.HasPrefix(path, "/v1/videos/characters") && modelRequest.Model == "" {
		modelRequest.Model = "sora-2"
		shouldSelectChannel = false
	}

	return &modelRequest, shouldSelectChannel
}

func SetupContextForSelectedChannel(c *gin.Context, channel *model.Channel, modelName string) {
	source := model.PublicChannelSource(channel)
	c.Set("metrics_source", source)
	c.Request = c.Request.WithContext(model.WithSelectedLogSource(c.Request.Context(), channel.Id, source))
	// 当前渠道的 provider。每次选渠都替换（包括空值），重试后不会沿用上一渠道的值；
	// Responses 状态在互通规则扩大了重试范围时按它记录来源。
	c.Set(service.ChannelProviderContextKey, model.ChannelProvider(channel))
	c.Set("channel", channel.Type)
	c.Set("channel_id", channel.Id)
	c.Set("channel_name", channel.Name)
	c.Set("channel_create_time", channel.CreatedTime)
	c.Set("model_mapping", channel.GetModelMapping())
	c.Set("original_model", modelName) // for retry
	// 渠道折扣倍率：0/nil 视为不打折
	channelDiscount := 1.0
	if channel.Discount != nil && *channel.Discount > 0 {
		channelDiscount = *channel.Discount
	}
	c.Set("channel_discount", channelDiscount)
	// 从本次选中的渠道标签查找用户额外折扣。
	billingTagDiscount, matchedBillingTag := model.ResolveBillingTagDiscount(c.GetInt("id"), model.ChannelBillingTag(channel))
	c.Set("billing_tag_discount", billingTagDiscount)
	// 折扣来自计费标签时记录该标签；每次选渠都替换（包括空值），避免重试后沿用上一渠道的标签。
	c.Set("billing_tag", matchedBillingTag)
	// 每次选渠都替换，包括空配置，避免重试继承上一渠道的鉴权头。
	c.Set("headers_override", channel.GetHeaderOverride())

	// 获取实际使用的Key（支持多Key聚合）
	var actualKey string
	var keyIndex int

	// 优先使用缓存的Key索引（response-id 缓存命中时设置）
	if idx, ok := c.Get("cached_key_index"); ok {
		if cachedIdx, valid := idx.(int); valid && cachedIdx >= 0 {
			if key, keyErr := channel.GetKeyByIndex(cachedIdx); keyErr == nil {
				actualKey = key
				keyIndex = cachedIdx
				logger.Info(c.Request.Context(), fmt.Sprintf("channel:%d;using cached key index:%d for response-id cache hit", channel.Id, cachedIdx))
			} else {
				logger.Info(c.Request.Context(), fmt.Sprintf("channel:%d;cached key index %d invalid (%v), falling back to normal selection", channel.Id, cachedIdx, keyErr))
			}
		}
		// 清除 cached_key_index，避免重试时误用
		c.Set("cached_key_index", -1)
	}

	if actualKey == "" {
		// 检查是否有排除的Key索引（用于重试时跳过失败的Key）
		excludeIndices := getExcludedKeyIndices(c)

		var err error
		if channel.MultiKeyInfo.IsMultiKey && len(excludeIndices) > 0 {
			// 多Key模式且有排除列表，使用带重试的方法
			actualKey, keyIndex, err = channel.GetNextAvailableKeyWithRetry(excludeIndices)
		} else {
			// 正常获取Key
			actualKey, keyIndex, err = channel.GetNextAvailableKey()
		}
		if err != nil {
			logger.Error(c.Request.Context(), fmt.Sprintf("Failed to get available key for channel %d: %s", channel.Id, err.Error()))
			actualKey = channel.Key // 回退到原始Key
			keyIndex = 0
		}
	}

	// 存储Key信息供后续使用
	c.Set("actual_key", actualKey)
	c.Set("key_index", keyIndex)
	c.Set("is_multi_key", channel.MultiKeyInfo.IsMultiKey)

	// 记录使用的Key（脱敏）
	maskedKey := actualKey
	if len(actualKey) > 8 {
		maskedKey = actualKey[:4] + "***" + actualKey[len(actualKey)-4:]
	}
	logger.Info(c.Request.Context(), fmt.Sprintf("channel:%d;requestModel:%s;keyIndex:%d;maskedKey:%s", channel.Id, modelName, keyIndex, maskedKey))

	c.Request.Header.Set("Authorization", fmt.Sprintf("Bearer %s", actualKey))
	c.Set("base_url", channel.GetBaseURL())
	cfg, _ := channel.LoadConfig()
	// this is for backward compatibility
	switch channel.Type {
	case common.ChannelTypeAzure:
		if cfg.APIVersion == "" {
			cfg.APIVersion = channel.Other
		}
	case common.ChannelTypeXunfei:
		c.Set(common.ConfigKeyAPIVersion, channel.Other)
	case common.ChannelTypeGemini:
		c.Set(common.ConfigKeyAPIVersion, channel.Other)
	case common.ChannelTypeAIProxyLibrary:
		c.Set(common.ConfigKeyLibraryID, channel.Other)
	case common.ChannelTypeAli:
		c.Set(common.ConfigKeyPlugin, channel.Other)
	case common.ChannelTypeKeling:
		// 使用统一方法处理 Kling 凭证和 Token 生成
		token, err := keling.GetCredentialsAndGenerateToken(channel, keyIndex)
		if err != nil {
			logger.Error(c.Request.Context(), fmt.Sprintf("Failed to generate Kling token for channel %d: %s", channel.Id, err.Error()))
			// 使用原始 key 作为降级方案
			c.Request.Header.Set("Authorization", fmt.Sprintf("Bearer %s", actualKey))
			c.Set("Config", cfg)
			return
		}

		// 设置 Authorization header
		c.Request.Header.Set("Authorization", fmt.Sprintf("Bearer %s", token))
		logger.Info(c.Request.Context(), fmt.Sprintf("Kling JWT token generated for channel %d", channel.Id))
	}
	c.Set("Config", cfg)
}

// getExcludedKeyIndices 获取需要排除的Key索引列表（用于重试时跳过失败的Key）
func getExcludedKeyIndices(c *gin.Context) []int {
	if excludedKeysInterface, exists := c.Get("excluded_key_indices"); exists {
		if excludedKeys, ok := excludedKeysInterface.([]int); ok {
			return excludedKeys
		}
	}
	return []int{}
}

// addExcludedKeyIndex 添加一个需要排除的Key索引
func addExcludedKeyIndex(c *gin.Context, keyIndex int) {
	excludedKeys := getExcludedKeyIndices(c)

	// 检查是否已经存在
	for _, existingIndex := range excludedKeys {
		if existingIndex == keyIndex {
			return
		}
	}

	// 添加新的索引
	excludedKeys = append(excludedKeys, keyIndex)
	c.Set("excluded_key_indices", excludedKeys)
}
