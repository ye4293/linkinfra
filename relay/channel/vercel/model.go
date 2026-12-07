package vercel

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/songquanpeng/one-api/relay/channel/anthropic"
)

const anthropicPrefix = "anthropic/"

// ModelList 提供可直接用于选渠的模型名，实时目录通过 /v1/models 获取。
var ModelList = []string{
	"claude-opus-4-5-20251101", "claude-opus-4-6", "claude-opus-4-7", "claude-opus-4-8", "claude-opus-5", "claude-opus-5-5",
	"claude-sonnet-4-5-20250929", "claude-sonnet-4-6", "claude-sonnet-5", "claude-sonnet-5-5",
	"claude-haiku-4-5-20251001", "claude-haiku-5-5",
	"claude-fable-5", "claude-fable-5-1", "claude-fable-5-2",
}

var datedAliases = map[string]string{
	"claude-opus-4-5-20251101":   "claude-opus-4.5",
	"claude-sonnet-4-5-20250929": "claude-sonnet-4.5",
	"claude-haiku-4-5-20251001":  "claude-haiku-4.5",
}

var dashedVersion = regexp.MustCompile(`^(claude-(?:opus|sonnet|haiku|fable)-[0-9]+)-([0-9]{1,2})(-(?:fast|batch))?$`)

// UpstreamModel 只转换发送给 Vercel 的模型名。
func UpstreamModel(name string) string {
	shortName := strings.TrimPrefix(name, anthropicPrefix)
	if !strings.HasPrefix(shortName, "claude-") {
		return name
	}
	shortName = anthropic.GetBaseModelName(shortName)
	if upstream, ok := datedAliases[shortName]; ok {
		return anthropicPrefix + upstream
	}
	return anthropicPrefix + dashedVersion.ReplaceAllString(shortName, "${1}.${2}${3}")
}

// IsMessagesModel 筛选适用于实时 Messages 转发的 Claude 模型。
func IsMessagesModel(name string) bool {
	return strings.HasPrefix(name, anthropicPrefix+"claude-") && !strings.HasSuffix(name, "-batch")
}

func modelCapabilities(name string) (adaptive, noSampling bool) {
	claude, ok := strings.CutPrefix(name, anthropicPrefix+"claude-")
	if !ok {
		return false, false
	}
	family, version, ok := strings.Cut(claude, "-")
	if !ok {
		return false, false
	}
	version, _, _ = strings.Cut(version, "-")
	majorText, minorText, _ := strings.Cut(version, ".")
	major, _ := strconv.Atoi(majorText)
	minor, _ := strconv.Atoi(minorText)
	return major >= 5 || major == 4 && minor >= 6,
		family == "opus" && (major >= 5 || major == 4 && minor >= 7)
}
