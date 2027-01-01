package model

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"math"
	"math/rand"
	"slices"
	"strings"

	"github.com/songquanpeng/one-api/common"
	"github.com/songquanpeng/one-api/common/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	errNoPriorities = errors.New("no priorities available")
	errNoCandidates = errors.New("no channels available with the required priority and weight")
)

// IsNoAvailableChannel 只表示本次选择范围内没有匹配项。重试时的范围可能已因排除和降档而缩小。
func IsNoAvailableChannel(err error) bool {
	return errors.Is(err, errNoPriorities) || errors.Is(err, errNoCandidates) || errors.Is(err, ErrTokenProviderRoutingNoChannel)
}

func channelQueryFailureReason(err error) string {
	var state interface{ SQLState() string }
	var timeout interface{ Timeout() bool }
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &timeout) && timeout.Timeout():
		return "timeout"
	case errors.Is(err, driver.ErrBadConn):
		return "bad_connection"
	case errors.As(err, &state):
		return "sqlstate_" + state.SQLState()
	case strings.HasPrefix(err.Error(), "sql: Scan error on column"):
		// database/sql 没有为行扫描失败提供单独的错误类型。仅用于日志归类，不影响响应。
		for _, column := range []string{"priority", "multi_key_info"} {
			if strings.Contains(err.Error(), "name \""+column+"\"") {
				return "scan_" + column
			}
		}
		return "scan_error"
	}
	return fmt.Sprintf("%T", err)
}

// LogChannelQueryFailure 的日志自动带请求 ID。仅记录阶段、错误类别和连接池状态，避免输出 SQL 和凭据。
func LogChannelQueryFailure(ctx context.Context, stage string, err error) {
	var stats sql.DBStats
	if pool, poolErr := DB.DB(); poolErr == nil {
		stats = pool.Stats()
	}
	logger.Errorf(ctx, "channel_lookup_failed stage=%s reason=%s db_in_use=%d db_max_open=%d db_wait_count=%d",
		stage, channelQueryFailureReason(err), stats.InUse, stats.MaxOpenConnections, stats.WaitCount)
}

// 三处查询共享同一组启用条件，避免初选、重试与失败后的核实口径不一致。
func matchEnabledChannels(query *gorm.DB, group, model string) *gorm.DB {
	return query.Where(clause.Eq{Column: clause.Column{Table: "abilities", Name: "group"}, Value: group}).
		Where("abilities.model = ? AND abilities.enabled = ? AND channels.status = ?", model, true, common.ChannelStatusEnabled)
}

func enabledChannels(ctx context.Context, group, model string) *gorm.DB {
	return matchEnabledChannels(DB.WithContext(ctx).Table("channels").
		Joins("JOIN abilities ON channels.id = abilities.channel_id"), group, model)
}

// CheckChannelAvailability 不选取渠道或轮转 Key。保留来源边界，忽略失败历史和优先级。
// 分批读取路由所需的最少字段，找到第一条匹配记录即停止。
func CheckChannelAvailability(ctx context.Context, group, model string) error {
	routing := TokenProviderRoutingFrom(ctx)
	const batchSize = 64
	afterID := 0
	miss := errNoCandidates
	for {
		query := enabledChannels(ctx, group, model)
		if !HasRetryBoundary(ctx) && routing.IsEmpty() {
			query = query.Select("channels.id").Limit(1)
		} else {
			query = query.Select("channels.id, channels.type, channels.config").
				Where("channels.id > ?", afterID).Order("channels.id").Limit(batchSize)
		}
		var channels []Channel
		if err := query.Find(&channels).Error; err != nil {
			return err
		}
		for i := range channels {
			if !RetryProviderAllows(ctx, &channels[i]) {
				continue
			}
			if routing.AllowsChannel(&channels[i]) {
				return nil
			}
			miss = ErrTokenProviderRoutingNoChannel
		}
		if len(channels) < batchSize {
			return miss
		}
		afterID = channels[len(channels)-1].Id
	}
}

// channelSelector 是一次选渠的状态：在分组和模型下启用的渠道里，按令牌的来源路由分层，
// 层内沿用管理员的优先级和权重。没有设置路由时只有一层，过程与引入来源路由之前相同。
type channelSelector struct {
	ctx        context.Context
	group      string
	model      string
	excludeIds []int
	routing    TokenProviderRouting

	// accept 判断渠道是否满足来源路由之外的条件（重试范围、能力），为 nil 时不限制。
	accept func(channel *Channel) bool
	// descend 为 true 时应用 provider 重试的降档规则：原档补重试一次，之后只往更低的优先级。
	descend bool
	// descendPerSource 为 true 时降档规则按来源分别计算：一个来源失败之后只限制它自己的渠道，
	// 其他来源同一优先级的渠道照常可用。互通规则扩大了重试范围（候选里有多个来源）时使用；
	// 否则所有失败渠道一起计算，与引入来源路由之前相同。
	descendPerSource bool
	// 只在转发重试时允许在最低档轮换，普通选渠必须严格排除指定渠道。
	retryAtLowest bool
	// quiet 为 true 时不逐档记录选不到渠道的日志。
	quiet bool

	tiers map[int]*channelTier // 已读取的优先级档，同一次选渠的各层共用
	// routingBlocked 记录是否有渠道满足其他条件、只因为令牌的来源路由被排除。
	routingBlocked bool
}

// channelTier 是一个优先级档里的候选渠道。
type channelTier struct {
	// all 是这一档启用且未被排除的全部渠道，只用于诊断日志。
	all []Channel
	// candidates 是其中满足 accept 且来源路由允许的渠道，
	// layers 和 sources 是它们各自所在的层和来源名（不需要时为零值）。
	candidates []Channel
	layers     []int
	sources    []string
}

// failedSource 是一个来源在本次请求里已失败渠道的个数和其中最低的优先级。
type failedSource struct {
	count  int
	lowest int64
}

// allows 判断这个来源在某个优先级的渠道还能不能用于重试：
// 只失败过一次时可以在原档补重试一次，之后只往更低的优先级。
func (f failedSource) allows(priority int) bool {
	return int64(priority) < f.lowest || (f.count == 1 && int64(priority) == f.lowest)
}

// pick 依次在每一层里选渠，前面的层没有可选渠道才进入后面的层。
func (s *channelSelector) pick(priorities []int, skipPriorityLevels int) (*Channel, error) {
	// 所有路由层共用本次请求的失败记录。已自动禁用的渠道也计入降档进度。
	descending := s.descend && skipPriorityLevels == 0 && len(s.excludeIds) > 0
	var failed map[string]failedSource
	var lowest int64
	if descending {
		var err error
		if s.descendPerSource {
			failed, err = s.failedBySource()
			lowest = math.MaxInt64
			for _, entry := range failed {
				lowest = min(lowest, entry.lowest)
			}
		} else {
			lowest, err = s.lowestFailedPriority()
			// 优先级已按降序排列，跳过不再参与正常降档的前缀。
			history := failedSource{count: len(s.excludeIds), lowest: lowest}
			for len(priorities) > 0 && !history.allows(priorities[0]) {
				priorities = priorities[1:]
			}
		}
		if err != nil {
			return nil, err
		}
	}

	var miss error
	for layer := 0; layer < s.routing.layerCount(); layer++ {
		channel, layerMiss, err := s.pickInLayer(layer, priorities, skipPriorityLevels, failed)
		if err != nil {
			return nil, err
		}
		if channel != nil {
			return channel, nil
		}
		miss = layerMiss
	}
	// 先给允许互通的其他来源正常降档的机会。所有来源都走完，才在最低档续试。
	if descending && s.retryAtLowest {
		channel, err := s.pickAtLowest(int(lowest))
		if err != nil || channel != nil {
			return channel, err
		}
	}
	if s.routingBlocked {
		return nil, fmt.Errorf("%w (%s): %v", ErrTokenProviderRoutingNoChannel, s.routing, miss)
	}
	return nil, miss
}

// pickAtLowest 只放宽失败历史的排除条件。按实时状态、分组、模型、Provider 和令牌路由
// 重新取这一档，优先按路由顺序和权重选未试过的渠道。全试过后，从最早失败的渠道开始轮换。
func (s *channelSelector) pickAtLowest(priority int) (*Channel, error) {
	tier, err := s.loadTier(priority, nil)
	if err != nil {
		return nil, err
	}
	var oldest *Channel
	oldestIndex := len(s.excludeIds)
	for layer := 0; layer < s.routing.layerCount(); layer++ {
		candidates := tier.eligible(layer, s.routing.layerCount(), priority, nil)
		var fresh []Channel
		for i := range candidates {
			index := slices.Index(s.excludeIds, candidates[i].Id)
			if index < 0 {
				fresh = append(fresh, candidates[i])
			} else if index < oldestIndex {
				oldest, oldestIndex = &candidates[i], index
			}
		}
		if len(fresh) > 0 {
			logResponsesRetryCandidates(s.ctx, priority, tier.all, fresh)
			return pickChannelByWeight(fresh)
		}
	}
	if oldest != nil {
		logResponsesRetryCandidates(s.ctx, priority, tier.all, []Channel{*oldest})
	}
	return oldest, nil
}

// pickInLayer 在一层来源里选渠。这一层没有可选渠道时返回 (nil, 原因, nil)，查询失败返回 (nil, nil, err)。
func (s *channelSelector) pickInLayer(layer int, priorities []int, skipPriorityLevels int, failed map[string]failedSource) (*Channel, error, error) {
	if len(priorities) == 0 {
		s.logMiss(layer, fmt.Sprintf("No priorities found for group=%s, model=%s, excludeIds=%v", s.group, s.model, s.excludeIds))
		return nil, errNoPriorities, nil
	}

	// skipPriorityLevels 基于完整优先级序列，而不是排除失败渠道后的剩余优先级。
	start := skipPriorityLevels
	if start >= len(priorities) {
		start = len(priorities) - 1
	}
	for idx := start; idx < len(priorities); idx++ {
		priority := priorities[idx]
		if idx > start && !s.quiet {
			// 回退机制：当前优先级没有可用渠道时，尝试下一个优先级
			logger.Info(s.ctx, fmt.Sprintf("Fallback: trying priority %d (index %d)", priority, idx))
		}
		tier, err := s.tier(priority)
		if err != nil {
			if idx > start {
				return nil, nil, fmt.Errorf("failed to fetch channels in fallback: %w", err)
			}
			return nil, nil, fmt.Errorf("failed to fetch channels: %w", err)
		}
		eligible := tier.eligible(layer, s.routing.layerCount(), priority, failed)
		logResponsesRetryCandidates(s.ctx, priority, tier.all, eligible)
		if len(eligible) == 0 {
			if idx == start {
				s.logMiss(layer, fmt.Sprintf("No channels found for group=%s, model=%s, priority=%d, skipPriorityLevels=%d, excludeIds=%v",
					s.group, s.model, priority, skipPriorityLevels, s.excludeIds))
			}
			continue
		}
		if idx > start && !s.quiet {
			logger.Info(s.ctx, fmt.Sprintf("Fallback successful: found %d channels with priority %d", len(eligible), priority))
		}
		channel, err := pickChannelByWeight(eligible)
		if err != nil {
			return nil, nil, err
		}
		return channel, nil, nil
	}
	return nil, errNoCandidates, nil
}

// logMiss 记录一层里选不到渠道。只有一个来源、没有设置路由时这是异常情况；
// 可能涉及多个来源时，排在前面的来源或优先级没有可选渠道是正常的，降为普通日志。
func (s *channelSelector) logMiss(layer int, message string) {
	if s.quiet {
		return
	}
	if s.routing.IsEmpty() {
		if s.descendPerSource || (s.retryAtLowest && s.descend) {
			logger.Info(s.ctx, message)
		} else {
			logger.Error(s.ctx, message)
		}
		return
	}
	logger.Info(s.ctx, fmt.Sprintf("%s, provider routing layer %d/%d (%s)", message, layer+1, s.routing.layerCount(), s.routing))
}

// lowestFailedPriority 返回已失败渠道里最低的优先级，所有失败渠道一起计算。
func (s *channelSelector) lowestFailedPriority() (int64, error) {
	var failedPriority sql.NullInt64
	err := DB.WithContext(s.ctx).Model(&Channel{}).
		Select("MIN(COALESCE(priority, 0))").Where("id IN ?", s.excludeIds).Scan(&failedPriority).Error
	if err != nil {
		return 0, fmt.Errorf("failed to fetch retry priority: %w", err)
	}
	if !failedPriority.Valid {
		return 0, errors.New("no failed channel priority available")
	}
	return failedPriority.Int64, nil
}

// failedBySource 按来源汇总已失败的渠道：每个来源失败了几个、其中最低的优先级。
// 同一次选渠里只读取一次。
func (s *channelSelector) failedBySource() (map[string]failedSource, error) {
	var channels []Channel
	err := DB.WithContext(s.ctx).Model(&Channel{}).
		Select("id, type, priority, config").Where("id IN ?", s.excludeIds).Find(&channels).Error
	if err != nil {
		return nil, fmt.Errorf("failed to fetch retry priority: %w", err)
	}
	if len(channels) == 0 {
		return nil, errors.New("no failed channel priority available")
	}
	failed := make(map[string]failedSource)
	for i := range channels {
		source := ChannelSource(&channels[i])
		priority := channels[i].GetPriority()
		entry, seen := failed[source]
		if !seen || priority < entry.lowest {
			entry.lowest = priority
		}
		entry.count++
		failed[source] = entry
	}
	return failed, nil
}

// tier 读取一个优先级档里启用且未被排除的渠道，并算出每个候选渠道所在的层和来源。
// 同一次选渠里每一档只读取一次，渠道的配置也只解析一次。
func (s *channelSelector) tier(priority int) (*channelTier, error) {
	if tier, ok := s.tiers[priority]; ok {
		return tier, nil
	}
	tier, err := s.loadTier(priority, s.excludeIds)
	if err != nil {
		return nil, err
	}
	if s.tiers == nil {
		s.tiers = make(map[int]*channelTier)
	}
	s.tiers[priority] = tier
	return tier, nil
}

func (s *channelSelector) loadTier(priority int, excludeIDs []int) (*channelTier, error) {
	tier := &channelTier{}
	query := enabledChannels(s.ctx, s.group, s.model).Where("abilities.priority = ?", priority)
	if len(excludeIDs) > 0 {
		query = query.Where("channels.id NOT IN ?", excludeIDs)
	}
	if err := query.Find(&tier.all).Error; err != nil {
		LogChannelQueryFailure(s.ctx, fmt.Sprintf("candidates priority=%d", priority), err)
		return nil, err
	}
	needSources := !s.routing.IsEmpty() || s.descendPerSource
	if s.accept == nil && !needSources {
		tier.candidates = tier.all
	} else {
		for i := range tier.all {
			channel := &tier.all[i]
			if s.accept != nil && !s.accept(channel) {
				continue
			}
			layer, source := 0, ""
			if !s.routing.IsEmpty() {
				route := channelRouteFor(channel)
				source = route.legacy
				if layer = s.routing.layerFor(route); layer < 0 {
					s.routingBlocked = true
					continue
				}
			} else if s.descendPerSource {
				source = ChannelSource(channel)
			}
			tier.candidates = append(tier.candidates, *channel)
			tier.layers = append(tier.layers, layer)
			tier.sources = append(tier.sources, source)
		}
	}
	return tier, nil
}

// eligible 返回这一档里可选的候选渠道：属于指定的层，并且它的来源按降档规则还能用这个优先级。
// failed 为 nil 时不按来源应用降档规则；只有一层时不区分层。
func (t *channelTier) eligible(layer, layerCount, priority int, failed map[string]failedSource) []Channel {
	if layerCount <= 1 && failed == nil {
		return t.candidates
	}
	var channels []Channel
	for i := range t.candidates {
		if layerCount > 1 && t.layers[i] != layer {
			continue
		}
		if failed != nil {
			if source, ok := failed[t.sources[i]]; ok && !source.allows(priority) {
				continue
			}
		}
		channels = append(channels, t.candidates[i])
	}
	return channels
}

// pickChannelByWeight 按权重随机选择一个渠道，权重不大于 0 时按 1 计算。
func pickChannelByWeight(channels []Channel) (*Channel, error) {
	totalWeight := 0
	weights := make([]int, len(channels))
	for i := range channels {
		weight := 1
		if channels[i].Weight != nil && *channels[i].Weight > 0 {
			weight = int(*channels[i].Weight)
		}
		weights[i] = weight
		totalWeight += weight
	}
	if totalWeight == 0 {
		return nil, errors.New("total weight of channels is zero")
	}

	// 直接用全局 rand：它在 Go 1.20+ 已自动随机播种、并发安全、走无锁快路径。
	threshold := rand.Intn(totalWeight) + 1
	current := 0
	for i := range channels {
		current += weights[i]
		if current >= threshold {
			return &channels[i], nil
		}
	}
	return nil, errors.New("unable to select a channel based on weight")
}
