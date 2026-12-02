package model

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode"

	"github.com/songquanpeng/one-api/common"
)

// 公开分类只用于选渠和展示，重试兼容性仍取 config.provider。
type channelClassification struct {
	Group  string `json:"provider_group"`
	Source string `json:"source"`
}

func readClassification(config string) (channelClassification, error) {
	var result channelClassification
	if strings.TrimSpace(config) != "" {
		if err := json.Unmarshal([]byte(config), &result); err != nil {
			return result, err
		}
	}
	result.Group = strings.ToLower(strings.TrimSpace(result.Group))
	result.Source = strings.ToLower(strings.TrimSpace(result.Source))
	return result, nil
}

func validSourcePart(s string) bool {
	return len(s) <= 64 && !strings.Contains(s, "/") && strings.IndexFunc(s, unicode.IsControl) < 0
}

func ValidateChannelClassification(config string) error {
	class, err := readClassification(config)
	if err != nil {
		return errors.New("channel config must be a JSON object with string provider_group and source fields")
	}
	if !validSourcePart(class.Group) || !validSourcePart(class.Source) {
		return errors.New("provider_group and source must each fit in 64 bytes and contain no slash or control characters")
	}
	if class.Source != "" && class.Group == "" {
		return errors.New("source requires a provider_group")
	}
	return nil
}

type channelRoute struct {
	legacy string
	group  string
	source string
}

func channelRouteFor(channel *Channel) channelRoute {
	legacy := ChannelSource(channel)
	class, _ := readClassification(channel.Config)
	if class.Group == "" {
		return channelRoute{legacy: legacy, group: legacy}
	}
	return channelRoute{legacy: legacy, group: class.Group, source: class.Source}
}

func (route channelRoute) matches(selector string) bool {
	switch {
	case strings.HasPrefix(selector, "G:"):
		return selector[2:] == route.group
	case strings.HasPrefix(selector, "S:"):
		return route.source != "" && selector[2:] == route.group+"/"+route.source
	default:
		return selector == route.legacy
	}
}

func PublicChannelSource(channel *Channel) string {
	route := channelRouteFor(channel)
	group := common.GetCatalogProvider(channel.Type, route.group)
	if route.source != "" {
		return group + " / " + route.source
	}
	return group
}

type logSourceKey struct{}
type selectedLogSource struct {
	channelID int
	source    string
}

func WithSelectedLogSource(ctx context.Context, channelID int, source string) context.Context {
	return context.WithValue(ctx, logSourceKey{}, selectedLogSource{channelID, MetricsSourceKey(source)})
}

func selectedSourceForLog(ctx context.Context, channelID int) string {
	if selected, ok := ctx.Value(logSourceKey{}).(selectedLogSource); ok && selected.channelID == channelID {
		return selected.source
	}
	// 异步结算或旧调用方可能没有分发上下文。结算时保存来源，避免后来改名影响账单。
	var channel Channel
	if channelID > 0 && DB != nil && DB.Select("type", "config").First(&channel, channelID).Error == nil {
		return MetricsSourceKey(PublicChannelSource(&channel))
	}
	return ""
}
