package model

import (
	"bytes"
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// 令牌的来源路由：用户在 API key 上决定请求可以使用哪些上游来源、先后顺序，
// 以及永不使用的来源。字符串选择原来源，结构化条目选择公开大类或子来源。
//
// 没有设置路由（空值）时，选渠和重试与引入这个功能之前完全一致。
const providerRoutingMaxEntries = 32

// ErrTokenProviderRoutingNoChannel 表示分组和模型下有可用渠道，但都被令牌的来源路由排除。
// 这种情况不换到路由之外的来源，调用方据此返回说明原因的错误。
var ErrTokenProviderRoutingNoChannel = errors.New("no channel is available within the API key's provider routing")

// TokenProviderRouting 存在 tokens.provider_routing 的 JSON 文本里：
//
//	{"order":["vertex","anthropic"],"only":true,"ignore":["aws"]}
type TokenProviderRouting struct {
	// Order 是选中的来源，顺序即使用的先后。
	Order []string `json:"order"`
	// Only 对应界面上的 "Only Selected Providers"：为 true 时只用 Order 里的来源，
	// 为 false 时其余来源排在最后作为后备。
	Only bool `json:"only"`
	// Ignore 是永不使用的来源，优先级最高：首选、失败重试、后备层、亲和命中
	// 和 count_tokens 都不会选中它们。
	Ignore []string `json:"ignore"`
}

// IsEmpty 表示没有设置路由。
func (r TokenProviderRouting) IsEmpty() bool {
	return len(r.Order) == 0 && !r.Only && len(r.Ignore) == 0
}

// HasPublicSelectors 区分分层路由与历史令牌对已绑定资源的例外。
func (r TokenProviderRouting) HasPublicSelectors() bool {
	return slices.ContainsFunc(r.Order, isPublicSelector) || slices.ContainsFunc(r.Ignore, isPublicSelector)
}

var ErrBoundSourceExcluded = errors.New("the original resource belongs to a source excluded by this API key")

func CheckBoundSource(ctx context.Context, channel *Channel) error {
	routing := TokenProviderRoutingFrom(ctx)
	if routing.HasPublicSelectors() && !routing.AllowsChannel(channel) {
		return ErrBoundSourceExcluded
	}
	return nil
}

// Equal 判断两份路由的内容是否相同（空列表和 nil 视为相同）。用于比较规范化后的路由。
func (r TokenProviderRouting) Equal(other TokenProviderRouting) bool {
	return r.Only == other.Only && slices.Equal(r.Order, other.Order) && slices.Equal(r.Ignore, other.Ignore)
}

// Allows 判断来源是否在允许范围内（ignore 优先，其次 only）。不涉及先后顺序。
func (r TokenProviderRouting) Allows(source string) bool {
	return r.layerOf(source) >= 0
}

// AllowsChannel 判断渠道的来源是否在允许范围内。没有设置路由时不读取渠道配置。
func (r TokenProviderRouting) AllowsChannel(channel *Channel) bool {
	if r.IsEmpty() {
		return true
	}
	return channel != nil && r.layerFor(channelRouteFor(channel)) >= 0
}

// layerCount 返回选渠时依次尝试的层数：Order 里每个来源一层；
// Only 为 false 时其余来源合并成最后一层。没有 Order 时只有一层。
func (r TokenProviderRouting) layerCount() int {
	if len(r.Order) == 0 || !r.Only {
		return len(r.Order) + 1
	}
	return len(r.Order)
}

// layerOf 返回来源所在的层，不允许使用时为 -1。前面的层没有可选渠道才轮到后面的层。
func (r TokenProviderRouting) layerOf(source string) int {
	return r.layerFor(channelRoute{legacy: source, group: source})
}

func (r TokenProviderRouting) layerFor(route channelRoute) int {
	for _, ignored := range r.Ignore {
		if route.matches(ignored) {
			return -1
		}
	}
	for i, selected := range r.Order {
		if route.matches(selected) {
			return i
		}
	}
	if r.Only {
		return -1
	}
	return len(r.Order)
}

// String 用于日志和报错信息。
func (r TokenProviderRouting) String() string {
	display := func(names []string) []string {
		result := make([]string, len(names))
		for i, name := range names {
			if isPublicSelector(name) {
				name = name[2:]
			}
			result[i] = name
		}
		return result
	}
	return fmt.Sprintf("order=%v only=%t ignore=%v", display(r.Order), r.Only, display(r.Ignore))
}

// tokenProviderRoutingJSON 是 TokenProviderRouting 的 JSON 形式，不带方法，编解码时用它避免递归。
type tokenProviderRoutingJSON struct {
	Order  routingSelectors `json:"order"`
	Only   bool             `json:"only"`
	Ignore routingSelectors `json:"ignore"`
}

// 旧字符串始终表示原兼容来源。结构化选择器在内存使用大写前缀，
// 与已规范为小写的旧名字区分；持久化为对象，旧节点无法误读为放宽的规则。
type routingSelectors []string

func isPublicSelector(name string) bool {
	return strings.HasPrefix(name, "G:") || strings.HasPrefix(name, "S:")
}

type publicSelector struct {
	Group  string `json:"provider_group"`
	Source string `json:"source,omitempty"`
}

func (names routingSelectors) MarshalJSON() ([]byte, error) {
	values := make([]any, 0, len(names))
	for _, name := range names {
		switch {
		case strings.HasPrefix(name, "G:"):
			values = append(values, publicSelector{Group: name[2:]})
		case strings.HasPrefix(name, "S:"):
			group, source, _ := strings.Cut(name[2:], "/")
			values = append(values, publicSelector{group, source})
		default:
			values = append(values, name)
		}
	}
	return json.Marshal(values)
}

func (names *routingSelectors) UnmarshalJSON(data []byte) error {
	var entries []json.RawMessage
	if err := json.Unmarshal(data, &entries); err != nil {
		return err
	}
	var result routingSelectors
	for _, entry := range entries {
		if entry[0] == '"' {
			var legacy string
			if err := json.Unmarshal(entry, &legacy); err != nil {
				return err
			}
			result = append(result, strings.ToLower(strings.TrimSpace(legacy)))
			continue
		}
		var sel struct {
			Group  string          `json:"provider_group"`
			Source json.RawMessage `json:"source"`
		}
		decoder := json.NewDecoder(bytes.NewReader(entry))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&sel); err != nil {
			return err
		}
		group := strings.ToLower(strings.TrimSpace(sel.Group))
		if group == "" || len(group) > providerNameMaxLength {
			return errors.New("invalid provider_group in routing")
		}
		if sel.Source == nil {
			result = append(result, "G:"+group)
			continue
		}
		var source string
		if err := json.Unmarshal(sel.Source, &source); err != nil {
			return err
		}
		source = strings.ToLower(strings.TrimSpace(source))
		if source == "" || !validSourcePart(group) || !validSourcePart(source) {
			return errors.New("invalid source in routing")
		}
		result = append(result, "S:"+group+"/"+source)
	}
	*names = result
	return nil
}

// routing 转成内存里的形式：空列表统一为 nil，同样的设置只有一种表示。
func (in tokenProviderRoutingJSON) routing() TokenProviderRouting {
	routing := TokenProviderRouting{Only: in.Only}
	if len(in.Order) > 0 {
		routing.Order = in.Order
	}
	if len(in.Ignore) > 0 {
		routing.Ignore = in.Ignore
	}
	return routing
}

// MarshalJSON 固定输出三个字段，列表为空时输出 []，接口的调用方不需要区分 null。
func (r TokenProviderRouting) MarshalJSON() ([]byte, error) {
	out := tokenProviderRoutingJSON{Order: r.Order, Only: r.Only, Ignore: r.Ignore}
	if out.Order == nil {
		out.Order = []string{}
	}
	if out.Ignore == nil {
		out.Ignore = []string{}
	}
	return json.Marshal(out)
}

// UnmarshalJSON 用于读取库里和令牌缓存里的内容：不拒绝未知字段，回滚到旧版本后仍能读出新版本写入的内容。
// 请求里提交的内容走 ParseTokenProviderRouting，那里会拒绝未知字段并校验。
func (r *TokenProviderRouting) UnmarshalJSON(data []byte) error {
	var in tokenProviderRoutingJSON
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	*r = in.routing()
	return nil
}

// Value 实现 driver.Valuer：没有设置路由时写 NULL。
func (r TokenProviderRouting) Value() (driver.Value, error) {
	if r.IsEmpty() {
		return nil, nil
	}
	bs, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	return string(bs), nil
}

// Scan 实现 sql.Scanner，兼容 NULL 和不同驱动返回的 []byte / string。
// 内容不是合法的 JSON 时报错，不把写坏的路由当成没有设置。
func (r *TokenProviderRouting) Scan(value interface{}) error {
	var raw []byte
	switch v := value.(type) {
	case nil:
		*r = TokenProviderRouting{}
		return nil
	case []byte:
		raw = v
	case string:
		raw = []byte(v)
	default:
		return fmt.Errorf("cannot scan %T into TokenProviderRouting", value)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		*r = TokenProviderRouting{}
		return nil
	}
	var routing TokenProviderRouting
	if err := json.Unmarshal(raw, &routing); err != nil {
		return fmt.Errorf("invalid provider_routing: %w", err)
	}
	*r = routing
	return nil
}

// normalizeProviderSourceList 规范化一个来源列表：去掉首尾空格并转小写，与 ChannelSource 的结果可以直接比较。
func normalizeProviderSourceList(field string, names []string) ([]string, error) {
	if len(names) > providerRoutingMaxEntries {
		return nil, fmt.Errorf("provider routing %q has more than %d providers", field, providerRoutingMaxEntries)
	}
	normalized := make([]string, 0, len(names))
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		source := strings.ToLower(strings.TrimSpace(name))
		if isPublicSelector(name) {
			source = name // 对象已在反序列化时校验，各段长度分别计算。
		} else if len(source) > providerNameMaxLength {
			return nil, fmt.Errorf("provider routing %q contains a provider name longer than %d characters", field, providerNameMaxLength)
		}
		if source == "" {
			return nil, fmt.Errorf("provider routing %q contains an empty provider name", field)
		}
		if seen[source] {
			return nil, fmt.Errorf("provider routing %q lists the provider %q more than once", field, source)
		}
		seen[source] = true
		normalized = append(normalized, source)
	}
	return normalized, nil
}

// Normalize 返回写库用的规范形式，并校验保存时能发现的错误：
// 来源名不能为空或超长、每个列表最多 32 个且不重复、order 和 ignore 不能出现同一个来源、
// only 为 true 时 order 不能为空。不校验来源当前是否存在：来源会随渠道启停变化。
func (r TokenProviderRouting) Normalize() (TokenProviderRouting, error) {
	order, err := normalizeProviderSourceList("order", r.Order)
	if err != nil {
		return TokenProviderRouting{}, err
	}
	ignore, err := normalizeProviderSourceList("ignore", r.Ignore)
	if err != nil {
		return TokenProviderRouting{}, err
	}
	if r.Only && len(order) == 0 {
		return TokenProviderRouting{}, errors.New(`provider routing "only" requires at least one provider in "order"`)
	}
	selected := make(map[string]bool, len(order))
	for _, source := range order {
		selected[source] = true
	}
	for _, source := range ignore {
		if selected[source] {
			return TokenProviderRouting{}, fmt.Errorf(`provider routing lists the provider %q in both "order" and "ignore"`, source)
		}
	}
	// ignore 的顺序没有含义，排序后写库，同样的设置只有一种写法。
	sort.Strings(ignore)
	normalized := TokenProviderRouting{Only: r.Only}
	if len(order) > 0 {
		normalized.Order = order
	}
	if len(ignore) > 0 {
		normalized.Ignore = ignore
	}
	return normalized, nil
}

// ParseTokenProviderRouting 解析并校验请求里提交的 provider_routing。
// 必须是只含 order / only / ignore 的 JSON 对象：未知字段会被拒绝，拼错的设置不会被静默忽略。
// 空对象表示清空路由。调用方负责处理「没有提交」（字段缺失或为 null）的情况。
func ParseTokenProviderRouting(raw []byte) (TokenProviderRouting, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return TokenProviderRouting{}, errors.New("provider routing must be a JSON object")
	}
	var in tokenProviderRoutingJSON
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&in); err != nil {
		return TokenProviderRouting{}, fmt.Errorf("provider routing is invalid: %v", err)
	}
	if decoder.More() {
		return TokenProviderRouting{}, errors.New("provider routing must be a single JSON object")
	}
	return in.routing().Normalize()
}

type tokenProviderRoutingContextKey struct{}

// WithTokenProviderRouting 把令牌的来源路由带进请求上下文，选渠函数从这里读取。
func WithTokenProviderRouting(ctx context.Context, routing TokenProviderRouting) context.Context {
	return context.WithValue(ctx, tokenProviderRoutingContextKey{}, routing)
}

// TokenProviderRoutingFrom 返回本次请求适用的令牌路由；没有时为零值。
func TokenProviderRoutingFrom(ctx context.Context) TokenProviderRouting {
	routing, _ := ctx.Value(tokenProviderRoutingContextKey{}).(TokenProviderRouting)
	return routing
}
