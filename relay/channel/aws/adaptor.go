package aws

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime"
	"github.com/aws/smithy-go/auth/bearer"
	"github.com/gin-gonic/gin"
	channelmodel "github.com/songquanpeng/one-api/model"
	"github.com/songquanpeng/one-api/relay/channel"
	"github.com/songquanpeng/one-api/relay/channel/aws/utils"
	"github.com/songquanpeng/one-api/relay/model"
	"github.com/songquanpeng/one-api/relay/util"
)

var _ channel.Adaptor = new(Adaptor)

type Adaptor struct {
	awsAdapter utils.AwsAdapter
	Meta       *util.RelayMeta
	AwsClient  *bedrockruntime.Client
	Region     string // AWS 区域，用于跨区域推理
}

func (a *Adaptor) Init(meta *util.RelayMeta) {
	a.Meta = meta

	key := meta.ActualAPIKey
	parts := strings.Split(key, "|")

	// 优先按渠道配置的 AwsKeyType 字段路由，字段为空时按分段数自动识别（向后兼容）
	keyType := meta.Config.AwsKeyType
	if keyType == "" {
		if len(parts) == 2 {
			keyType = channelmodel.AwsKeyTypeAPIKey
		} else {
			keyType = channelmodel.AwsKeyTypeAKSK
		}
	}

	switch keyType {
	case channelmodel.AwsKeyTypeAPIKey:
		// Bedrock API Key (Bearer Token) 模式: <bedrockApiKey>|<region>
		if len(parts) != 2 {
			return
		}
		token, region := parts[0], parts[1]
		if token == "" || region == "" {
			return
		}
		a.Region = region
		a.AwsClient = bedrockruntime.New(bedrockruntime.Options{
			Region: region,
			BearerAuthTokenProvider: bearer.TokenProviderFunc(func(ctx context.Context) (bearer.Token, error) {
				return bearer.Token{Value: token}, nil
			}),
			AuthSchemePreference: []string{"httpBearerAuth"},
		}, utils.WithChannelProxy(meta.Config.Proxy))
	default:
		// SigV4 模式: <accessKey>|<secretKey>|<region>，或回退到 legacy config
		var accessKey, secretKey, region string
		if len(parts) == 3 {
			accessKey, secretKey, region = parts[0], parts[1], parts[2]
		} else {
			accessKey, secretKey, region = meta.Config.AK, meta.Config.SK, meta.Config.Region
		}
		if accessKey == "" || secretKey == "" || region == "" {
			return
		}
		a.Region = region
		a.AwsClient = bedrockruntime.New(bedrockruntime.Options{
			Region:      region,
			Credentials: aws.NewCredentialsCache(credentials.NewStaticCredentialsProvider(accessKey, secretKey, "")),
		}, utils.WithChannelProxy(meta.Config.Proxy))
	}
}

func (a *Adaptor) ConvertRequest(c *gin.Context, relayMode int, request *model.GeneralOpenAIRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}

	// Check if initialization was successful
	if a.AwsClient == nil {
		return nil, errors.New("AWS credentials not provided or invalid")
	}

	adaptor := GetAdaptor(request.Model)
	if adaptor == nil {
		return nil, errors.New("adaptor not found")
	}

	a.awsAdapter = adaptor
	return adaptor.ConvertRequest(c, relayMode, request)
}

func (a *Adaptor) DoResponse(c *gin.Context, resp *http.Response, meta *util.RelayMeta) (usage *model.Usage, err *model.ErrorWithStatusCode) {
	// 检查 AWS client 是否初始化成功
	if a.AwsClient == nil {
		return nil, utils.WrapErr(errors.New("AWS credentials not provided or invalid"))
	}

	// 如果 awsAdapter 未设置（例如 RelayClaudeNative 没有调用 ConvertRequest），则根据模型获取
	if a.awsAdapter == nil {
		modelName := meta.OriginModelName
		if meta.ActualModelName != "" {
			modelName = meta.ActualModelName
		}
		a.awsAdapter = GetAdaptor(modelName)
		if a.awsAdapter == nil {
			return nil, utils.WrapErr(errors.New("adaptor not found for model: " + modelName))
		}
	}
	// 将 region 传递到 context 中，供跨区域推理使用
	c.Set("aws_region", a.Region)
	return a.awsAdapter.DoResponse(c, a.AwsClient, meta)
}

func (a *Adaptor) GetChannelName() string {
	return "aws"
}

func (a *Adaptor) GetRequestURL(meta *util.RelayMeta) (string, error) {
	return "", nil
}

func (a *Adaptor) SetupRequestHeader(c *gin.Context, req *http.Request, meta *util.RelayMeta) error {
	return nil
}

func (a *Adaptor) ConvertImageRequest(request *model.ImageRequest) (any, error) {
	if request == nil {
		return nil, errors.New("request is nil")
	}
	return request, nil
}

func (a *Adaptor) DoRequest(c *gin.Context, meta *util.RelayMeta, requestBody io.Reader) (*http.Response, error) {
	return nil, nil
}

func (a *Adaptor) GetModelList() (models []string) {
	for model := range adaptors {
		models = append(models, model)
	}
	return
}

func (a *Adaptor) GetModelDetails() []model.APIModel {
	return []model.APIModel{}
}
