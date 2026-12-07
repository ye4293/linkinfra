package vercel

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/config"
	"github.com/songquanpeng/one-api/relay/channel"
	"github.com/songquanpeng/one-api/relay/channel/anthropic"
	"github.com/songquanpeng/one-api/relay/constant"
	"github.com/songquanpeng/one-api/relay/model"
	"github.com/songquanpeng/one-api/relay/util"
)

type Adaptor struct {
	anthropic.Adaptor
}

// BaseURL 去掉可选的版本前缀，供生成、计数和模型发现共用。
func BaseURL(base string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return common.ChannelBaseURLs[common.ChannelTypeVercel]
	}
	return strings.TrimSuffix(base, "/v1")
}

func (a *Adaptor) GetRequestURL(meta *util.RelayMeta) (string, error) {
	path := "/v1/messages"
	if meta.Mode == constant.RelayModeClaude && meta.RequestURLPath != "" {
		path = meta.RequestURLPath
	}
	return BaseURL(meta.BaseURL) + path, nil
}

// RewriteModel 保留原生 JSON 中的工具、扩展字段和数值精度。
func RewriteModel(body []byte) ([]byte, error) {
	var request struct {
		Model string `json:"model"`
	}
	if err := json.Unmarshal(body, &request); err != nil {
		return nil, err
	}
	name := UpstreamModel(request.Model)
	if name == request.Model {
		return body, nil
	}
	return util.RewriteRequestModel(body, name)
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Request, meta *util.RelayMeta) error {
	channel.SetupCommonRequestHeader(c, req, meta)
	SetMessagesHeaders(c, req, meta)
	return nil
}

// SetMessagesHeaders 在生成和计数请求中应用同样的鉴权和协议设置。
func SetMessagesHeaders(c *gin.Context, req *http.Request, meta *util.RelayMeta) {
	adaptive, _ := modelCapabilities(UpstreamModel(meta.ActualModelName))
	interleaved := meta.Mode == constant.RelayModeChatCompletions && config.ClaudeThinkingEnabled &&
		anthropic.IsThinkingModel(meta.ActualModelName) && !adaptive
	anthropic.SetProtocolHeaders(c, req, meta, interleaved)
	key := meta.ActualAPIKey
	if key == "" {
		key = meta.APIKey
	}
	req.Header.Del("Authorization")
	req.Header.Set("x-api-key", key)
}

func (a *Adaptor) ConvertRequest(_ *gin.Context, relayMode int, request *model.GeneralOpenAIRequest) (any, error) {
	if relayMode != constant.RelayModeChatCompletions || request == nil {
		return nil, fmt.Errorf("Vercel Claude supports /v1/messages and /v1/chat/completions")
	}
	upstream := UpstreamModel(request.Model)
	adaptive, noSampling := modelCapabilities(upstream)
	converted := anthropic.ConvertRequestWithCapabilities(*request, adaptive, noSampling)
	converted.Model = upstream
	return converted, nil
}

func (a *Adaptor) ConvertImageRequest(*model.ImageRequest) (any, error) {
	return nil, fmt.Errorf("Vercel Claude does not support image generation")
}

func (a *Adaptor) DoRequest(c *gin.Context, meta *util.RelayMeta, requestBody io.Reader) (*http.Response, error) {
	switch meta.Mode {
	case constant.RelayModeClaude:
		body, err := io.ReadAll(requestBody)
		if err != nil {
			return nil, err
		}
		body, err = RewriteModel(body)
		if err != nil {
			return nil, err
		}
		requestBody = bytes.NewReader(body)
	case constant.RelayModeChatCompletions:
	default:
		return nil, fmt.Errorf("Vercel Claude supports /v1/messages and /v1/chat/completions")
	}
	return channel.DoRequestHelper(a, c, meta, requestBody)
}

func (a *Adaptor) GetChannelName() string { return "vercel" }
func (a *Adaptor) GetModelList() []string { return ModelList }
func (a *Adaptor) GetModelDetails() []model.APIModel {
	return nil
}
