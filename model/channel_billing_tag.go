package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// 计费标签是渠道上的可选分组，只用于用户折扣和消耗统计。
// 它不参与选渠、失败重试和 Responses 状态绑定（这些由 provider 决定），
// 所以打了标签的渠道仍然可以和其他渠道互相重试。

// billingTagStoragePrefix 是 users.channel_ratios 中计费标签折扣的 key 前缀，
// 例如 {"48":0.9,"tag:vertex-claude":0.85}；纯数字 key 仍表示渠道类型。
const billingTagStoragePrefix = "tag:"

const billingTagMaxLength = 64

// NormalizeBillingTag 忽略大小写和首尾空格；空值、超长或含非法字符时返回空串（视为未配置）。
// 只允许 ASCII 字母、数字和 . _ -，保证标签可以直接拼进 channel_ratios 的 key。
// 逐字节检查后再转小写，不用 strings.ToLower：它会把个别非 ASCII 字符（如开尔文符号 U+212A）
// 折叠成 ASCII 字母，让本该被拒绝的标签变成另一个合法标签。
func NormalizeBillingTag(tag string) string {
	tag = strings.TrimSpace(tag)
	if tag == "" || len(tag) > billingTagMaxLength {
		return ""
	}
	normalized := make([]byte, len(tag))
	for i := 0; i < len(tag); i++ {
		c := tag[i]
		switch {
		case c >= 'A' && c <= 'Z':
			c += 'a' - 'A'
		case (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-':
		default:
			return ""
		}
		normalized[i] = c
	}
	return string(normalized)
}

// rawBillingTag 只取出 config 里的 billing_tag，不经过 LoadConfig。
// config 里别的字段类型不对时（例如 Vertex 的区域映射被存成了字符串）LoadConfig 整体报错，
// 而转发仍在用解析出的其余配置；标签的读取和校验都只看 billing_tag，不受其他字段影响。
func rawBillingTag(config string) (string, error) {
	if strings.TrimSpace(config) == "" {
		return "", nil
	}
	var probe struct {
		BillingTag string `json:"billing_tag"`
	}
	err := json.Unmarshal([]byte(config), &probe)
	return probe.BillingTag, err
}

// ChannelBillingTag 返回渠道 config.billing_tag 规范化后的值，未配置或非法时为空串。
func ChannelBillingTag(channel *Channel) string {
	if channel == nil {
		return ""
	}
	tag, err := rawBillingTag(channel.Config)
	if err != nil {
		return ""
	}
	return NormalizeBillingTag(tag)
}

// HasInvalidBillingTag 供保存渠道时校验：填了标签但规范化后为空（超长或含非法字符），
// 或者 billing_tag 不是字符串（这会让 LoadConfig 整体报错，连带 Provider 等配置也读不出来）。
func HasInvalidBillingTag(channel *Channel) bool {
	if channel == nil {
		return false
	}
	tag, err := rawBillingTag(channel.Config)
	if err != nil {
		// 探测用的结构体只有 billing_tag 一个字段：config 是 JSON 对象时，类型错误只可能来自它
		// （包括同一个 key 重复出现、其中一次不是字符串）。config 本身不是合法的 JSON 对象
		// 不属于标签校验的范围。
		var typeErr *json.UnmarshalTypeError
		return errors.As(err, &typeErr) && strings.HasPrefix(strings.TrimSpace(channel.Config), "{")
	}
	return strings.TrimSpace(tag) != "" && NormalizeBillingTag(tag) == ""
}

// BillingTagDiscounts 按标签名存放用户额外折扣。
type BillingTagDiscounts map[string]float64

func (discounts BillingTagDiscounts) Resolve(billingTag string) (ratio float64, matchedTag string) {
	if v := discounts[billingTag]; v > 0 {
		return v, billingTag
	}
	return 1.0, ""
}

func ResolveBillingTagDiscount(userId int, billingTag string) (ratio float64, matchedTag string) {
	if billingTag == "" {
		return 1.0, ""
	}
	discounts, err := CacheGetBillingTagDiscounts(userId)
	if err != nil {
		return 1.0, ""
	}
	return discounts.Resolve(billingTag)
}

// BillingTagDiscounts 返回可编辑的标签配置；历史渠道类型项只留在旧存储格式中。
func (user *User) BillingTagDiscounts() BillingTagDiscounts {
	discounts, _ := decodeStoredBillingTagDiscounts(user.BillingTagDiscountConfig)
	return discounts
}

// EncodeBillingTagDiscounts 验证管理接口提交的标签，写成旧版本也能读取的存储格式。
func EncodeBillingTagDiscounts(discounts map[string]float64) (string, error) {
	raw := make(map[string]float64, len(discounts))
	for tag, discount := range discounts {
		if NormalizeBillingTag(tag) != tag || tag == "" || discount <= 0 {
			return "", fmt.Errorf("invalid billing tag discount for %q: use a normalized tag and a positive number", tag)
		}
		raw[billingTagStoragePrefix+tag] = discount
	}
	encoded, err := json.Marshal(raw)
	return string(encoded), err
}

func decodeStoredBillingTagDiscounts(stored string) (BillingTagDiscounts, error) {
	discounts := BillingTagDiscounts{}
	if stored == "" {
		return discounts, nil
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stored), &entries); err != nil {
		return discounts, err
	}
	// 规范写法优先；其余历史写法按 key 排序确定取值。
	keys := make([]string, 0, len(entries))
	for key := range entries {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		stripped := strings.TrimSpace(key)
		prefixLen := len(billingTagStoragePrefix)
		if len(stripped) < prefixLen || !strings.EqualFold(stripped[:prefixLen], billingTagStoragePrefix) {
			continue
		}
		tag := NormalizeBillingTag(stripped[prefixLen:])
		var discount float64
		if tag == "" || json.Unmarshal(entries[key], &discount) != nil || discount <= 0 {
			continue
		}
		if discounts[tag] == 0 || key == billingTagStoragePrefix+tag {
			discounts[tag] = discount
		}
	}
	return discounts, nil
}

// BillingTagUsage 是一个计费标签及配置了它的渠道数（含已禁用的渠道）。
type BillingTagUsage struct {
	Tag          string `json:"tag"`
	ChannelCount int    `json:"channel_count"`
}

// ListChannelBillingTags 汇总所有渠道上配置的计费标签，按标签名排序。
func ListChannelBillingTags() ([]BillingTagUsage, error) {
	var channels []*Channel
	if err := DB.Select("id, config").Where("config <> ?", "").Find(&channels).Error; err != nil {
		return nil, err
	}
	counts := map[string]int{}
	for _, channel := range channels {
		if tag := ChannelBillingTag(channel); tag != "" {
			counts[tag]++
		}
	}
	tags := make([]BillingTagUsage, 0, len(counts))
	for tag, count := range counts {
		tags = append(tags, BillingTagUsage{Tag: tag, ChannelCount: count})
	}
	sort.Slice(tags, func(i, j int) bool { return tags[i].Tag < tags[j].Tag })
	return tags, nil
}
