//
//
// Tencent is pleased to support the open source community by making Tencent Cloud AIGate available.
//
// Copyright (C) 2026 Tencent.
// All rights reserved.
//
// If you have downloaded a copy of the Tencent Cloud AIGate source code from Tencent,
// please note that Tencent Cloud AIGate source code is licensed under the Apache 2.0 License,
// A copy of the Apache 2.0 License is included in this file.
//
//

package quota

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"aigate/internal/billing"
	"aigate/internal/model"
)

// ReservationTTL 是一次配额预占的默认租约；请求结束时未结算的预占由退回或过期释放。
const ReservationTTL = 2 * time.Minute

// reservationTxAttempts 是准入/退回事务的最大尝试次数（初次 + 最多 2 次重试）；
// 只对死锁/锁等待/序列化冲突类瞬时错误重试，重试耗尽仍按 fail-closed 返回错误。
const reservationTxAttempts = 3

// CostEstimator 在准入前把估算 token 折算为平台结算币种纳元。
// 实现失败必须返回错误（fail-closed），不得按 0 放行。
type CostEstimator interface {
	EstimatePlatformNanos(ctx context.Context, modelID uint, at time.Time, tokens billing.Tokens) (int64, error)
}

// ReservationItem 是一条落在配额桶上的预占明细。
type ReservationItem struct {
	Bucket         model.QuotaBucketKey
	ReservedAmount int64
}

// Reservation 是一张已创建的 active 预占：ID 与库中 quota_reservations 对应，
// Items 列出该预占在各桶上的预留额度。
type Reservation struct {
	ID        uint
	ExpiresAt time.Time
	Items     []ReservationItem
}

// errReservationExceeded 是事务内命中超限时用于回滚的哨兵；由 executeReservation 转成 Status。
var errReservationExceeded = errors.New("quota reservation exceeded")

// EstimateTokensTotal 返回四档 token 之和（本次请求的 token 预占估值）。
func EstimateTokensTotal(tokens billing.Tokens) int64 {
	return tokens.Input + tokens.CacheRead + tokens.CacheWrite + tokens.Output
}

// scopedUsage 描述一个配额层级在给定窗口读取已入账用量的两个闭包。
type scopedUsage struct {
	tokens func(ctx context.Context, store *model.Store, from time.Time, to *time.Time) (int64, error)
	cost   func(ctx context.Context, store *model.Store, from time.Time, to *time.Time) (int64, error)
}

// 预占目标：通用预占与模型日配额预占分属两张 quota_reservations 记录。
type reservationTarget uint8

const (
	reservationGeneral reservationTarget = iota
	reservationModelDaily
)

// reservationCheck 是一条待判定的硬规则（或模型日配额）的预占计划。
// inactive=true 表示规则窗口当前不生效，按既有 fail-closed 语义直接拒绝。
type reservationCheck struct {
	kind      string
	ruleLimit int
	limit     int64 // token 数或 cost 纳元（已换算）
	unit      string
	bucket    model.QuotaBucketKey
	inactive  bool
	retry     time.Duration
	target    reservationTarget
	from      time.Time
	to        *time.Time
	sumTokens func(ctx context.Context, store *model.Store, from time.Time, to *time.Time) (int64, error)
	sumCost   func(ctx context.Context, store *model.Store, from time.Time, to *time.Time) (int64, error)
}

// sumUsed 按规则生效单位读取事务内的已入账用量。
func (c reservationCheck) sumUsed(ctx context.Context, tx *model.Store) (int64, error) {
	if c.unit == UnitCost {
		if c.sumCost == nil {
			return 0, errors.New("cost usage reader not available")
		}
		return c.sumCost(ctx, tx, c.from, c.to)
	}
	if c.sumTokens == nil {
		return 0, errors.New("token usage reader not available")
	}
	return c.sumTokens(ctx, tx, c.from, c.to)
}

// bucketScope 把超限维度映射为配额桶 scope。
func bucketScope(kind string) string {
	switch kind {
	case kindGlobal:
		return model.QuotaScopeGlobal
	case kindGroup:
		return model.QuotaScopeGroup
	case kindUser:
		return model.QuotaScopeUser
	case kindKey:
		return model.QuotaScopeKey
	case kindModel:
		return model.QuotaScopeModel
	default:
		return kind
	}
}

// windowEndUnix 把窗口上界换算为桶键的 WindowEnd（0 表示无上界）。
func windowEndUnix(to *time.Time) int64 {
	if to == nil {
		return 0
	}
	return to.Unix()
}

// appendRuleChecks 按规则原始顺序为一层规则生成预占计划：
// limit<0 跳过；窗口不生效记为拒绝计划（不建桶）；其余按 rule.Window(now) 生成桶键与限额。
// 同层多条规则共享同一桶键时由检查逐条判定，最终明细去重并由最小限额约束。
func appendRuleChecks(
	dst []reservationCheck,
	kind string,
	scopeID uint,
	rules []Rule,
	now time.Time,
	target reservationTarget,
	usage scopedUsage,
) []reservationCheck {
	scope := bucketScope(kind)
	for _, rule := range rules {
		if rule.Limit < 0 {
			continue
		}
		unit := rule.EffectiveUnit()
		from, to, active := rule.Window(now)
		c := reservationCheck{
			kind:      kind,
			ruleLimit: rule.Limit,
			limit:     int64(rule.Limit),
			unit:      unit,
			retry:     retryAfter(to, now),
			target:    target,
			from:      from,
			to:        to,
		}
		if unit == UnitCost {
			c.limit = mulNanosSaturating(int64(rule.Limit))
		}
		if !active {
			// fail-closed：窗口不生效即拒绝，只带计量单位与限额，不编造用量。
			c.inactive = true
			c.retry = 0
			dst = append(dst, c)
			continue
		}
		c.bucket = model.QuotaBucketKey{
			Scope:       scope,
			ScopeID:     scopeID,
			Unit:        unit,
			WindowStart: from.Unix(),
			WindowEnd:   windowEndUnix(to),
		}
		c.sumTokens = usage.tokens
		c.sumCost = usage.cost
		dst = append(dst, c)
	}
	return dst
}

// newModelDailyCheck 构造模型日配额检查：业务时区当日窗口、模型维度 token 桶。
func newModelDailyCheck(providerModelID uint, quotaDay int, now time.Time) reservationCheck {
	from, to, _ := Rule{Mode: ModeDay}.Window(now)
	id := providerModelID
	return reservationCheck{
		kind:      kindModel,
		ruleLimit: quotaDay,
		limit:     int64(quotaDay),
		unit:      UnitToken,
		bucket: model.QuotaBucketKey{
			Scope:       model.QuotaScopeModel,
			ScopeID:     providerModelID,
			Unit:        model.QuotaUnitToken,
			WindowStart: from.Unix(),
			WindowEnd:   windowEndUnix(to),
		},
		retry:  retryUntilNextLocalMidnight(now),
		target: reservationModelDaily,
		from:   from,
		to:     to,
		sumTokens: func(ctx context.Context, s *model.Store, from time.Time, to *time.Time) (int64, error) {
			return s.SumProviderModelTokensInWindow(ctx, id, from, to)
		},
	}
}

// ReserveRequest 在一次事务内为请求准入全部硬预算层做预占：
// 规则顺序为 Org → 模型日配额 → Group 祖先链 → User → Key；逐条检查
// 「used+reserved >= limit 或 used+reserved+estimate > limit」即超限并回滚。
//
// cost 规则的估算在事务外经 estimator 完成（estimator 为 nil 或估价失败一律返回 error，
// 由上层 fail-open 开关决定是否放行）；规则解析/求和/事务失败同样返回 error。
// 全部通过后在同一事务分别创建通用预占与模型日配额预占（无对应桶时返回 nil），
// 并在提交后复用既有软预算告警逻辑。
func ReserveRequest(
	ctx context.Context,
	store *model.Store,
	estimator CostEstimator,
	key *model.APIKey,
	resolved *model.Resolved,
	estimate billing.Tokens,
	now time.Time,
) (general *Reservation, modelDaily *Reservation, status Status, alerts []SoftAlert, err error) {
	if key == nil {
		return nil, nil, Status{}, nil, errors.New("reserve quota: api key is nil")
	}
	orgRules, err := ResolveOrgRules(ctx, store)
	if err != nil {
		return nil, nil, Status{}, nil, fmt.Errorf("resolve org quota rules: %w", err)
	}
	checks := appendRuleChecks(nil, kindGlobal, 0, orgRules, now, reservationGeneral, scopedUsage{
		tokens: func(ctx context.Context, s *model.Store, from time.Time, to *time.Time) (int64, error) {
			return s.SumGlobalTokensInWindow(ctx, from, to)
		},
		cost: func(ctx context.Context, s *model.Store, from time.Time, to *time.Time) (int64, error) {
			return s.SumUsageCostNanosInWindow(ctx, model.UsageFilter{}, from, to)
		},
	})
	if resolved != nil && resolved.QuotaDay >= 0 {
		checks = append(checks, newModelDailyCheck(resolved.ProviderModelID, resolved.QuotaDay, now))
	}
	groupLayers, err := ResolveGroupRuleLayers(ctx, store, key.GroupID)
	if err != nil {
		return nil, nil, Status{}, nil, fmt.Errorf("resolve group quota rules: %w", err)
	}
	for _, layer := range groupLayers {
		subtree := layer.SubtreeIDs
		checks = appendRuleChecks(checks, kindGroup, layer.GroupID, layer.Rules, now, reservationGeneral, scopedUsage{
			tokens: func(ctx context.Context, s *model.Store, from time.Time, to *time.Time) (int64, error) {
				return s.SumGroupIDsTokensInWindow(ctx, subtree, from, to)
			},
			cost: func(ctx context.Context, s *model.Store, from time.Time, to *time.Time) (int64, error) {
				return s.SumGroupIDsCostNanosInWindow(ctx, subtree, from, to)
			},
		})
	}
	userRules, err := ResolveUserRules(ctx, store, key.UserID, key.GroupID, now)
	if err != nil {
		return nil, nil, Status{}, nil, fmt.Errorf("resolve user quota rules: %w", err)
	}
	userID := key.UserID
	checks = appendRuleChecks(checks, kindUser, userID, userRules, now, reservationGeneral, scopedUsage{
		tokens: func(ctx context.Context, s *model.Store, from time.Time, to *time.Time) (int64, error) {
			return s.SumUserTokensInWindow(ctx, userID, 0, from, to)
		},
		cost: func(ctx context.Context, s *model.Store, from time.Time, to *time.Time) (int64, error) {
			return s.SumUsageCostNanosInWindow(ctx, model.UsageFilter{UserID: userID}, from, to)
		},
	})
	keyRules, _ := ParseRules(key.TokenQuotaRules)
	keyID := key.ID
	checks = appendRuleChecks(checks, kindKey, keyID, keyRules, now, reservationGeneral, scopedUsage{
		tokens: func(ctx context.Context, s *model.Store, from time.Time, to *time.Time) (int64, error) {
			return s.SumKeyTokensInWindow(ctx, keyID, from, to)
		},
		cost: func(ctx context.Context, s *model.Store, from time.Time, to *time.Time) (int64, error) {
			return s.SumUsageCostNanosInWindow(ctx, model.UsageFilter{APIKeyID: keyID}, from, to)
		},
	})

	tokenEstimate := EstimateTokensTotal(estimate)
	needsCost := false
	for _, c := range checks {
		if !c.inactive && c.unit == UnitCost {
			needsCost = true
			break
		}
	}
	var costEstimate int64
	if needsCost {
		if estimator == nil {
			return nil, nil, Status{}, nil, errors.New("reserve quota cost: cost estimator is nil")
		}
		if resolved == nil {
			return nil, nil, Status{}, nil, errors.New("reserve quota cost: resolved model is nil")
		}
		costEstimate, err = estimator.EstimatePlatformNanos(ctx, resolved.ProviderModelID, now, estimate)
		if err != nil {
			return nil, nil, Status{}, nil, fmt.Errorf("estimate platform nanos for model %d: %w", resolved.ProviderModelID, err)
		}
	}
	if len(checks) == 0 {
		alerts = collectRequestSoftAlerts(ctx, store, key, orgRules, groupLayers, userRules, keyRules, now)
		return nil, nil, allowed(), alerts, nil
	}
	general, modelDaily, reject, exceeded, err := executeReservation(ctx, store, checks, tokenEstimate, costEstimate, now)
	if err != nil {
		return nil, nil, Status{}, nil, err
	}
	if exceeded {
		return nil, nil, fillCurrency(ctx, store, reject), nil, nil
	}
	alerts = collectRequestSoftAlerts(ctx, store, key, orgRules, groupLayers, userRules, keyRules, now)
	return general, modelDaily, allowed(), alerts, nil
}

// ReserveModelDaily 为指定上游模型的业务时区当日配额创建 token 预占（降级候选切换用）。
// quotaDay<0 表示不限制，直接返回 nil, allowed, nil。
func ReserveModelDaily(
	ctx context.Context,
	store *model.Store,
	providerModelID uint,
	quotaDay int,
	estimate billing.Tokens,
	now time.Time,
) (*Reservation, Status, error) {
	if quotaDay < 0 {
		return nil, allowed(), nil
	}
	check := newModelDailyCheck(providerModelID, quotaDay, now)
	_, modelDaily, reject, exceeded, err := executeReservation(
		ctx, store, []reservationCheck{check}, EstimateTokensTotal(estimate), 0, now,
	)
	if err != nil {
		return nil, Status{}, err
	}
	if exceeded {
		return nil, reject, nil
	}
	return modelDaily, allowed(), nil
}

// executeReservation 在单个事务内锁定全部桶、按顺序检查并创建预占。
// 命中超限时回滚（不留下任何预占），返回 reject Status 与 exceeded=true。
func executeReservation(
	ctx context.Context,
	store *model.Store,
	checks []reservationCheck,
	tokenEstimate, costEstimate int64,
	now time.Time,
) (general *Reservation, modelDaily *Reservation, reject Status, exceeded bool, err error) {
	if len(checks) == 0 {
		return nil, nil, Status{}, false, nil
	}
	keys := make([]model.QuotaBucketKey, 0, len(checks))
	for _, c := range checks {
		if !c.inactive {
			keys = append(keys, c.bucket)
		}
	}
	txErr := store.WithTxRetry(ctx, reservationTxAttempts, func(tx *model.Store) error {
		// 每次重试都重新读取 used/reserved；清空上一次尝试可能写入的捕获结果。
		reject = Status{}
		general = nil
		modelDaily = nil
		if err := tx.EnsureQuotaBuckets(ctx, keys); err != nil {
			return err
		}
		for _, c := range checks {
			if c.inactive {
				reject = Status{Exceeded: true, Kind: c.kind, Limit: c.ruleLimit, Unit: unitStatus(c.unit)}
				return errReservationExceeded
			}
			used, err := c.sumUsed(ctx, tx)
			if err != nil {
				return fmt.Errorf("sum %s quota usage: %w", c.kind, err)
			}
			reserved, err := tx.SumActiveQuotaReserved(ctx, c.bucket, now)
			if err != nil {
				return err
			}
			amount := tokenEstimate
			if c.unit == UnitCost {
				amount = costEstimate
			}
			occupied := addSaturating(used, reserved)
			if occupied >= c.limit || addSaturating(occupied, amount) > c.limit {
				reject = Status{
					Exceeded:   true,
					Kind:       c.kind,
					Used:       used,
					Limit:      c.ruleLimit,
					Unit:       unitStatus(c.unit),
					RetryAfter: c.retry,
				}
				return errReservationExceeded
			}
		}
		seen := make(map[model.QuotaBucketKey]struct{}, len(checks))
		var generalItems, modelItems []ReservationItem
		for _, c := range checks {
			if _, ok := seen[c.bucket]; ok {
				continue
			}
			seen[c.bucket] = struct{}{}
			amount := tokenEstimate
			if c.unit == UnitCost {
				amount = costEstimate
			}
			item := ReservationItem{Bucket: c.bucket, ReservedAmount: amount}
			if c.target == reservationModelDaily {
				modelItems = append(modelItems, item)
			} else {
				generalItems = append(generalItems, item)
			}
		}
		if len(generalItems) > 0 {
			res, err := createReservation(ctx, tx, generalItems, now)
			if err != nil {
				return fmt.Errorf("create general quota reservation: %w", err)
			}
			general = res
		}
		if len(modelItems) > 0 {
			res, err := createReservation(ctx, tx, modelItems, now)
			if err != nil {
				return fmt.Errorf("create model quota reservation: %w", err)
			}
			modelDaily = res
		}
		return nil
	})
	if txErr != nil {
		if errors.Is(txErr, errReservationExceeded) {
			return nil, nil, reject, true, nil
		}
		return nil, nil, Status{}, false, fmt.Errorf("reserve quota: %w", txErr)
	}
	return general, modelDaily, Status{}, false, nil
}

// createReservation 写入 active 预占主记录及其去重桶明细，并返回对外预占句柄。
func createReservation(ctx context.Context, tx *model.Store, items []ReservationItem, now time.Time) (*Reservation, error) {
	res := &model.QuotaReservation{
		Status:     model.QuotaReservationActive,
		AdmittedAt: now,
		ExpiresAt:  now.Add(ReservationTTL),
	}
	dbItems := make([]model.QuotaReservationItem, 0, len(items))
	for _, item := range items {
		b := item.Bucket
		dbItems = append(dbItems, model.QuotaReservationItem{
			Scope:          b.Scope,
			ScopeID:        b.ScopeID,
			Unit:           b.Unit,
			WindowStart:    b.WindowStart,
			WindowEnd:      b.WindowEnd,
			ReservedAmount: item.ReservedAmount,
		})
	}
	if err := tx.CreateQuotaReservation(ctx, res, dbItems); err != nil {
		return nil, err
	}
	return &Reservation{ID: res.ID, ExpiresAt: res.ExpiresAt, Items: items}, nil
}

// addSaturating 返回 a+b 的饱和结果，避免极端用量把超限判定溢出为负。
func addSaturating(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	if b < 0 && a < math.MinInt64-b {
		return math.MinInt64
	}
	return a + b
}

// reservationBucketKeys 收集全部预占明细的桶键（含重复，由 Store 归一排序去重）。
func reservationBucketKeys(reservations []*Reservation) []model.QuotaBucketKey {
	var keys []model.QuotaBucketKey
	for _, r := range reservations {
		if r == nil {
			continue
		}
		for _, item := range r.Items {
			keys = append(keys, item.Bucket)
		}
	}
	return keys
}

// SettleReservations 在调用方事务内把预占结算为 settled：先按统一键序锁住全部桶，
// 再按明细 unit 传入实际用量（token→tokens，cost→cost）与 usage_id；已结算/已退回的预占幂等忽略。
func SettleReservations(
	ctx context.Context,
	tx *model.Store,
	reservations []*Reservation,
	usageID string,
	tokens, cost int64,
	now time.Time,
) error {
	if err := tx.LockQuotaBuckets(ctx, reservationBucketKeys(reservations)); err != nil {
		return err
	}
	for _, r := range reservations {
		if r == nil {
			continue
		}
		actual := make(map[model.QuotaBucketKey]int64, len(r.Items))
		for _, item := range r.Items {
			if item.Bucket.Unit == model.QuotaUnitCost {
				actual[item.Bucket] = cost
			} else {
				actual[item.Bucket] = tokens
			}
		}
		if _, err := tx.SettleQuotaReservation(ctx, r.ID, usageID, actual, now); err != nil {
			return fmt.Errorf("settle quota reservation %d: %w", r.ID, err)
		}
	}
	return nil
}

// ReleaseReservations 在单独事务内锁桶并退回仍为 active 的预占（置 released）；
// 非 active 预占不报错也不改变状态。
func ReleaseReservations(ctx context.Context, store *model.Store, reservations []*Reservation, now time.Time) error {
	if len(reservations) == 0 {
		return nil
	}
	keys := reservationBucketKeys(reservations)
	if err := store.WithTxRetry(ctx, reservationTxAttempts, func(tx *model.Store) error {
		if err := tx.LockQuotaBuckets(ctx, keys); err != nil {
			return err
		}
		for _, r := range reservations {
			if r == nil {
				continue
			}
			if _, err := tx.ReleaseQuotaReservation(ctx, r.ID, now); err != nil {
				return fmt.Errorf("release quota reservation %d: %w", r.ID, err)
			}
		}
		return nil
	}); err != nil {
		return fmt.Errorf("release quota reservations: %w", err)
	}
	return nil
}

// RenewReservations 延长仍为 active 的预占租约至 expiresAt，并同步句柄的 ExpiresAt；
// 非 active 预占静默忽略（续租失败由调用方按告警处理）。
func RenewReservations(ctx context.Context, store *model.Store, reservations []*Reservation, expiresAt time.Time) error {
	for _, r := range reservations {
		if r == nil {
			continue
		}
		ok, err := store.RenewQuotaReservation(ctx, r.ID, expiresAt)
		if err != nil {
			return fmt.Errorf("renew quota reservation %d: %w", r.ID, err)
		}
		if ok {
			r.ExpiresAt = expiresAt.UTC()
		}
	}
	return nil
}
