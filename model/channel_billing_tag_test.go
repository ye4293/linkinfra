package model

import (
	"strings"
	"testing"

	"github.com/songquanpeng/one-api/common"
	"github.com/stretchr/testify/require"
)

func TestNormalizeBillingTag(t *testing.T) {
	for input, want := range map[string]string{
		" Vertex-Claude ":       "vertex-claude",
		"vertex.gemini_2":       "vertex.gemini_2",
		"":                      "",
		"   ":                   "",
		"vertex claude":         "",
		"tag:vertex":            "",
		"渠道":                    "",
		strings.Repeat("a", 64): strings.Repeat("a", 64),
		strings.Repeat("a", 65): "",
		// 非 ASCII 字符一律拒绝，不会被大小写折叠成另一个合法标签（U+212A 开尔文符号的小写是 k）。
		// 用码点构造，免得源码里出现和 ASCII 字母长得一样的字符。
		"vertex-" + string(rune(0x212A)) + "laude": "",
		string(rune(0x0130)) + "stanbul":           "",
	} {
		require.Equal(t, want, NormalizeBillingTag(input), "input %q", input)
	}
}

func TestChannelBillingTag(t *testing.T) {
	require.Equal(t, "vertex-claude", ChannelBillingTag(&Channel{Config: `{"provider":"azure","billing_tag":" Vertex-Claude "}`}))
	require.Equal(t, "", ChannelBillingTag(&Channel{Config: `{"provider":"azure"}`}))
	require.Equal(t, "", ChannelBillingTag(&Channel{Config: `{"billing_tag":"bad tag"}`}))
	require.Equal(t, "", ChannelBillingTag(&Channel{Config: `not json`}))
	require.Equal(t, "", ChannelBillingTag(&Channel{}))
	require.Equal(t, "", ChannelBillingTag(nil))
	// config 里别的字段类型不对时（Vertex 区域映射被存成了字符串）LoadConfig 报错，
	// 转发仍在用解析出的其余配置，标签也要照常读得出来。
	brokenRegion := &Channel{Config: `{"billing_tag":"vertex-claude","region":"global","vertex_model_region":"{bad json"}`}
	_, err := brokenRegion.LoadConfig()
	require.Error(t, err)
	require.Equal(t, "vertex-claude", ChannelBillingTag(brokenRegion))
	// 标签与 provider 互不影响：只打标签不会产生重试边界。
	require.Equal(t, "", ChannelProvider(&Channel{Config: `{"billing_tag":"vertex-claude"}`}))

	require.True(t, HasInvalidBillingTag(&Channel{Config: `{"billing_tag":"bad tag"}`}))
	require.True(t, HasInvalidBillingTag(&Channel{Config: `{"billing_tag":"` + strings.Repeat("a", 65) + `"}`}))
	require.False(t, HasInvalidBillingTag(&Channel{Config: `{"billing_tag":" Vertex-Claude "}`}))
	require.False(t, HasInvalidBillingTag(&Channel{Config: `{"billing_tag":"  "}`}))
	require.False(t, HasInvalidBillingTag(&Channel{}))
	require.False(t, HasInvalidBillingTag(nil))
	// 标签不是字符串时整个 config 解析报错（Provider 等配置也读不出来），保存时同样拒绝。
	require.True(t, HasInvalidBillingTag(&Channel{Config: `{"provider":"azure","billing_tag":123}`}))
	require.True(t, HasInvalidBillingTag(&Channel{Config: `{"billing_tag":["vertex-claude"]}`}))
	require.False(t, HasInvalidBillingTag(&Channel{Config: `{"provider":"azure","billing_tag":null}`}))
	// 同一个 key 重复出现、其中一次不是字符串：LoadConfig 同样会报错，拒绝。
	require.True(t, HasInvalidBillingTag(&Channel{Config: `{"billing_tag":123,"billing_tag":"ok"}`}))
	// 别的字段类型不对不会掩盖非法标签，也不会让合法标签被拒绝。
	require.True(t, HasInvalidBillingTag(&Channel{Config: `{"billing_tag":"bad tag","vertex_model_region":"oops"}`}))
	require.False(t, HasInvalidBillingTag(&Channel{Config: `{"billing_tag":"vertex-claude","vertex_model_region":"oops"}`}))
	// config 本身不是合法的 JSON 对象不属于标签校验的范围。
	require.False(t, HasInvalidBillingTag(&Channel{Config: `not json`}))
	require.False(t, HasInvalidBillingTag(&Channel{Config: `["billing_tag"]`}))
}

func TestDecodeStoredBillingTagDiscounts(t *testing.T) {
	for _, tc := range []struct {
		stored string
		want   BillingTagDiscounts
	}{
		{`{"48":0.9,"tag:vertex-gemini":0.7,"TAG: Vertex-Claude ":0.85,"tag:bad tag":0.5,"tag:zero":0}`,
			BillingTagDiscounts{"vertex-gemini": 0.7, "vertex-claude": 0.85}},
		{`{"tag:Vertex":0.5,"tag:vertex":0.8,"TAG: vertex ":0.6}`, BillingTagDiscounts{"vertex": 0.8}},
		{`{"tag:Vertex":0.5,"TAG: vertex ":0.6}`, BillingTagDiscounts{"vertex": 0.6}},
		{`{"tag:vertex":0,"tag:Vertex":0.5}`, BillingTagDiscounts{"vertex": 0.5}},
		{`{"48":"0.9","tag:vertex":0.5}`, BillingTagDiscounts{"vertex": 0.5}},
		{`{"48":0.9}`, BillingTagDiscounts{}},
	} {
		got, err := decodeStoredBillingTagDiscounts(tc.stored)
		require.NoError(t, err)
		require.Equal(t, tc.want, got)
		encoded, err := EncodeBillingTagDiscounts(got)
		require.NoError(t, err)
		decoded, err := decodeStoredBillingTagDiscounts(encoded)
		require.NoError(t, err)
		require.Equal(t, tc.want, decoded)
	}
}

func TestCacheGetBillingTagDiscountsFromDB(t *testing.T) {
	db := setupTestDB(t, &User{})
	previous := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = previous })

	require.NoError(t, db.Create(&User{Id: 1, Username: "tagged", BillingTagDiscountConfig: `{"48":0.9,"tag:vertex-claude":0.85}`}).Error)
	require.NoError(t, db.Create(&User{Id: 2, Username: "legacy", AffCode: "legacy", AccessToken: "legacy", BillingTagDiscountConfig: `{"48":0.9}`}).Error)
	require.NoError(t, db.Create(&User{Id: 3, Username: "broken", AffCode: "broken", AccessToken: "broken", BillingTagDiscountConfig: `not json`}).Error)

	ratios, err := CacheGetBillingTagDiscounts(1)
	require.NoError(t, err)
	ratio, matched := ratios.Resolve("vertex-claude")
	require.Equal(t, 0.85, ratio)
	require.Equal(t, "vertex-claude", matched)

	// 只有旧类型折扣时按 1.0 计费。
	ratios, err = CacheGetBillingTagDiscounts(2)
	require.NoError(t, err)
	ratio, matched = ratios.Resolve("vertex-claude")
	require.Equal(t, 1.0, ratio)
	require.Empty(t, matched)

	for _, id := range []int{3, 404, 0} {
		ratios, err = CacheGetBillingTagDiscounts(id)
		require.NoError(t, err)
		ratio, _ = ratios.Resolve("vertex-claude")
		require.Equal(t, 1.0, ratio)
	}

	// 同步选渠和异步结算共用的取值入口：读配置加取值一步完成，未登录或读不到配置时为 1.0。
	ratio, matched = ResolveBillingTagDiscount(1, "vertex-claude")
	require.Equal(t, 0.85, ratio)
	require.Equal(t, "vertex-claude", matched)
	ratio, matched = ResolveBillingTagDiscount(2, "vertex-claude")
	require.Equal(t, 1.0, ratio)
	require.Empty(t, matched)
	for _, id := range []int{3, 404, 0, -1} {
		ratio, matched = ResolveBillingTagDiscount(id, "vertex-claude")
		require.Equal(t, 1.0, ratio)
		require.Empty(t, matched)
	}
}

func TestListChannelBillingTags(t *testing.T) {
	db := setupTestDB(t, &Channel{})
	tags, err := ListChannelBillingTags()
	require.NoError(t, err)
	require.NotNil(t, tags, "empty result must serialize as [] instead of null")
	require.Empty(t, tags)

	for i, cfg := range []string{
		`{"billing_tag":"vertex-claude"}`,
		`{"billing_tag":" Vertex-Claude ","provider":"azure"}`,
		`{"billing_tag":"vertex-gemini"}`,
		`{"billing_tag":"bad tag"}`,
		`{"provider":"openai"}`,
		``,
		// 区域映射写坏的渠道照常计入它的标签
		`{"billing_tag":"vertex-gemini","vertex_model_region":"{bad json"}`,
	} {
		status := common.ChannelStatusEnabled
		if i == 1 {
			// 已禁用的渠道也计入：标签折扣配置不应因渠道临时禁用而从列表消失。
			status = common.ChannelStatusManuallyDisabled
		}
		require.NoError(t, db.Create(&Channel{Id: i + 1, Type: common.ChannelTypeVertexAI, Status: status, Config: cfg}).Error)
	}
	tags, err = ListChannelBillingTags()
	require.NoError(t, err)
	require.Equal(t, []BillingTagUsage{{Tag: "vertex-claude", ChannelCount: 2}, {Tag: "vertex-gemini", ChannelCount: 2}}, tags)
}
