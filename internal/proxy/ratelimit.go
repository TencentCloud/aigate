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

// 本文件是数据面限流的接入库：把 internal/ratelimit 的固定窗口桶映射成
// 「密钥整体 / 密钥模型 / 上游模型」三组 scope，并维护请求 scoped 的租约状态。
// 状态经 context 挂载（logUsage 有约 30 处调用点，避免大范围签名重构）；
// 结算一律自造独立超时 ctx，客户端断开后仍能退回预留（错误仅告警，fail-open）。

package proxy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"aigate/internal/billing"
	"aigate/internal/httpx"
	"aigate/internal/model"
	"aigate/internal/quota"
	"aigate/internal/ratelimit"
)

const (
	// defaultOutputReserve 是请求体未给出有效输出上限时的输出预留量。
	defaultOutputReserve = 1024
	// msgUpstreamRateLimit 是上游桶超限的统一对外英文文案（不区分 rpm/tpm）。
	msgUpstreamRateLimit = "Upstream model rate limit exceeded"
	// msgMaxParallelRequests 是并发上限拒绝的统一对外英文文案。
	msgMaxParallelRequests = "Max parallel requests exceeded"

	// 各层 scope 的类别标识，由 Decision.Class 原样回传用于挑选 429 文案。
	rateLimitClassOrg      = "org"
	rateLimitClassUser     = "user"
	rateLimitClassKey      = "key"
	rateLimitClassKeyModel = "key-model"
	rateLimitClassUpstream = "upstream"

	// settleTimeout 是结算命令的超时；结算不复用请求 ctx。
	settleTimeout = 2 * time.Second
)

// rateLimitStateKey 是请求 scoped 状态的 context 键（空结构体避免跨包冲突）。
type rateLimitStateKey struct{}

// withRateLimitState 把本次请求的租约状态挂到 context 上。
func withRateLimitState(ctx context.Context, st *rateLimitState) context.Context {
	return context.WithValue(ctx, rateLimitStateKey{}, st)
}

// rateLimitStateFromContext 读取租约状态；未挂载返回 nil。
func rateLimitStateFromContext(ctx context.Context) *rateLimitState {
	st, _ := ctx.Value(rateLimitStateKey{}).(*rateLimitState)
	return st
}

// rateLimitLease 是一次成功占用：scopes 含本次 Reserve 的全部桶，reserved 是 TPM 预留量，
// providerModelID 只在上游租约上有值（用于结算时匹配本次尝试的 target）。
type rateLimitLease struct {
	scopes          []ratelimit.Scope
	reserved        int64
	providerModelID uint
}

// rateLimitState 是一次请求的限流状态；所有字段的读写都在 mu 内完成。
// limiter 在构造时一次性注入、之后只读；nil 表示限流未启用，各方法均为 no-op。
type rateLimitState struct {
	mu          sync.Mutex
	limiter     ratelimit.Limiter
	key         *rateLimitLease
	upstream    *rateLimitLease
	parallel    *parallelLease
	reserved    int64
	keySettled  bool
	transferred bool
}

// parallelLease 是一次请求持有的并发租约：scopes 为占用的桶，leaseID 为请求标识，
// stop 用于释放时停止续约心跳。
type parallelLease struct {
	scopes      []ratelimit.ParallelScope
	leaseID     string
	stop        chan struct{}
	stopOnce    sync.Once
	releaseOnce sync.Once
}

// newParallelLease 构造并发租约并初始化心跳停止通道（发布到状态前即就绪）。
func newParallelLease(scopes []ratelimit.ParallelScope, leaseID string) *parallelLease {
	return &parallelLease{scopes: scopes, leaseID: leaseID, stop: make(chan struct{})}
}

// startRefresh 启动并发租约的定期续约，间隔为 ParallelLeaseTTL/3，使用独立超时 ctx。
func (l *parallelLease) startRefresh(limiter ratelimit.Limiter) {
	if l == nil || limiter == nil {
		return
	}
	interval := ratelimit.ParallelLeaseTTL / 3
	if interval <= 0 {
		interval = time.Second
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-l.stop:
				return
			case <-ticker.C:
				ctx, cancel := context.WithTimeout(context.Background(), settleTimeout)
				if err := limiter.RefreshParallel(ctx, l.scopes, l.leaseID, time.Now()); err != nil {
					slog.Warn("parallel rate limit refresh failed", "error", err, "scopes", len(l.scopes))
				}
				cancel()
			}
		}
	}()
}

// stopRefresh 关闭心跳通道（幂等）。
func (l *parallelLease) stopRefresh() {
	if l == nil {
		return
	}
	l.stopOnce.Do(func() { close(l.stop) })
}

// release 停止心跳并释放并发租约（幂等）；limiter 为 nil 时仅停止心跳。
func (l *parallelLease) release(limiter ratelimit.Limiter) {
	if l == nil {
		return
	}
	l.releaseOnce.Do(func() {
		l.stopRefresh()
		if limiter == nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), settleTimeout)
		defer cancel()
		if err := limiter.ReleaseParallel(ctx, l.scopes, l.leaseID); err != nil {
			slog.Warn("parallel rate limit release failed", "error", err, "scopes", len(l.scopes))
		}
	})
}

// setParallel 登记已占用的并发租约并启动续约心跳。
func (s *rateLimitState) setParallel(l *parallelLease) {
	s.mu.Lock()
	s.parallel = l
	limiter := s.limiter
	s.mu.Unlock()
	l.startRefresh(limiter)
}

// reserve 返回本次请求只算一次的 TPM 预留量（密钥准入与所有上游尝试复用）。
func (s *rateLimitState) reserve() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reserved
}

// setReserved 记录本次预留量（准入阶段、状态挂到 context 之前调用）。
func (s *rateLimitState) setReserved(n int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reserved = n
}

// setKey 记录密钥准入的租约（准入阶段、状态挂到 context 之前调用）。
func (s *rateLimitState) setKey(l *rateLimitLease) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.key = l
}

// setUpstream 记下本次上游尝试的占用；换候选前由调用方 refundUpstream 先退回旧租约。
func (s *rateLimitState) setUpstream(l *rateLimitLease) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.upstream = l
}

// refundUpstream 全额退回当前上游租约（本次尝试失败、要换候选时调用）。
func (s *rateLimitState) refundUpstream() {
	s.mu.Lock()
	l := s.upstream
	s.upstream = nil
	s.mu.Unlock()
	s.settleLease(l, 0)
}

// settle 按 logUsage 的记账点结算：密钥租约恰好结算一次，上游租约只在
// providerModelID 与本次记账目标相同才结算；两者用同一个实际总 token 数。
func (s *rateLimitState) settle(providerModelID uint, actual int64) {
	s.mu.Lock()
	var key, upstream *rateLimitLease
	if !s.keySettled {
		s.keySettled = true
		key, s.key = s.key, nil
	}
	if s.upstream != nil && s.upstream.providerModelID == providerModelID {
		upstream, s.upstream = s.upstream, nil
	}
	parallel := s.parallel
	s.parallel = nil
	s.mu.Unlock()
	s.settleLease(key, actual)
	s.settleLease(upstream, actual)
	parallel.release(s.limiter)
}

// refundUnsettled 是处理函数 / goroutine 的 defer 兜底：未结算租约按实际用量 0 全额退回。
// transfer 之后所有权已交给后台任务，入口的兜底不得再动这些租约。
func (s *rateLimitState) refundUnsettled() {
	s.refundUnsettledLocked(false)
}

// refundUnsettledForce 是后台任务的 defer 兜底：transfer 已把入口兜底关掉，
// 后台任务提前终止（行没了 / 已取消 / 读行失败）时必须无视 transferred 完成结算。
func (s *rateLimitState) refundUnsettledForce() {
	s.refundUnsettledLocked(true)
}

// refundUnsettledLocked 是两种兜底共用的退款逻辑，内部自行加解锁；
// force=true 表示所有权已转交给本调用方，transferred 不再构成提前返回条件。
func (s *rateLimitState) refundUnsettledLocked(force bool) {
	s.mu.Lock()
	if s.transferred && !force {
		s.mu.Unlock()
		return
	}
	key, upstream := s.key, s.upstream
	s.key, s.upstream = nil, nil
	parallel := s.parallel
	s.parallel = nil
	s.mu.Unlock()
	s.settleLease(key, 0)
	s.settleLease(upstream, 0)
	parallel.release(s.limiter)
}

// transfer 把结算所有权交给后台任务（background 分支建行成功后调用）。
func (s *rateLimitState) transfer() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.transferred = true
}

// settleLease 结算一份租约：delta = 实际用量 - 预留量，只有 TPM scope 参与。
// 自造超时 ctx 而非复用请求 ctx：客户端断开后预留仍必须退回；Settle 错误只告警（fail-open）。
func (s *rateLimitState) settleLease(l *rateLimitLease, actual int64) {
	if l == nil || s.limiter == nil {
		return
	}
	scopes := ratelimit.TpmScopes(l.scopes)
	delta := actual - l.reserved
	if len(scopes) == 0 || delta == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), settleTimeout)
	defer cancel()
	if err := s.limiter.Settle(ctx, scopes, delta); err != nil {
		slog.Warn("rate limit settle failed", "error", err, "scopes", len(scopes))
	}
}

// fallbackSelection 汇总一次降级循环里「是否尝试过」、「是否因上游限流跳过」与
// 「是否因模型日配额跳过」，供链尽时区分配额响应、限流 429 与既有 502 语义。
type fallbackSelection struct {
	rateLimited  bool
	attempted    bool
	retryAfter   time.Duration
	quotaSkipped bool
	quotaStatus  quota.Status
}

// recordRateLimited 记下一次上游限流跳过，并保留最早可恢复的时间。
func (s *fallbackSelection) recordRateLimited(d ratelimit.Decision) {
	s.rateLimited = true
	if d.RetryAfter > 0 && (s.retryAfter == 0 || d.RetryAfter < s.retryAfter) {
		s.retryAfter = d.RetryAfter
	}
}

// effectiveRetryAfter 返回 Retry-After；无值时不小于 1 秒。
func (s *fallbackSelection) effectiveRetryAfter() time.Duration {
	if s.retryAfter <= 0 {
		return time.Second
	}
	return s.retryAfter
}

// recordQuotaSkip 记下一次模型日配额跳过，并保留首个命中的状态用于链尾响应。
func (s *fallbackSelection) recordQuotaSkip(st quota.Status) {
	if s.quotaSkipped {
		return
	}
	s.quotaSkipped = true
	s.quotaStatus = st
}

// attemptQuotaTarget 是降级候选切换时模型日配额预占所需的请求级输入：
// primary 用于判断是否真的切换了目标模型，estimate 是准入时估出的 token 预占结构。
type attemptQuotaTarget struct {
	primary  *model.Resolved
	estimate billing.Tokens
}

// keyScopes 构造密钥准入的 scope：固定顺序为密钥整体 rpm→tpm、密钥模型 rpm→tpm，
// 只含 Limit>0 的桶；Key 不带 KeyPrefix（由限流引擎补齐）。
// rpmLimit / tpmLimit 是并入组链兜底值后的密钥级有效限额。
func keyScopes(key *model.APIKey, rpmLimit, tpmLimit int, row *model.APIKeyModelRateLimit, serviceModelID uint) []ratelimit.Scope {
	var scopes []ratelimit.Scope
	add := func(kind ratelimit.Kind, bucket, class string, limit int) {
		if limit > 0 {
			scopes = append(scopes, ratelimit.Scope{Kind: kind, Key: bucket, Limit: limit, Class: class})
		}
	}
	base := "key:" + strconv.FormatUint(uint64(key.ID), 10)
	add(ratelimit.RPM, base+":rpm", rateLimitClassKey, rpmLimit)
	add(ratelimit.TPM, base+":tpm", rateLimitClassKey, tpmLimit)
	if row != nil {
		modelBase := base + ":model:" + strconv.FormatUint(uint64(serviceModelID), 10)
		add(ratelimit.RPM, modelBase+":rpm", rateLimitClassKeyModel, row.RPMLimit)
		add(ratelimit.TPM, modelBase+":tpm", rateLimitClassKeyModel, row.TPMLimit)
	}
	return scopes
}

// rateLimitHierarchy 是一次请求从站点 / 分组链 / 用户读取到的限流上限。
// groupRPM 等是分组链的有效上限（沿活跃祖先链取非零最小值），用户层可用时并入
// userRPM 等成为用户桶上限；用户层不可用时兜底并入 Key 桶。
// 某层读取失败或无记录时保持零值，该层视为不限（跳过，不阻断请求）。
type rateLimitHierarchy struct {
	orgRPM, orgTPM, orgParallel       int
	groupRPM, groupTPM, groupParallel int
	userRPM, userTPM, userParallel    int
	userOK                            bool
}

// minNonZeroLimit 返回 a、b 中较小的非零值；两者都为 0 时返回 0（不限）。
func minNonZeroLimit(a, b int) int {
	if a <= 0 {
		if b <= 0 {
			return 0
		}
		return b
	}
	if b <= 0 || a < b {
		return a
	}
	return b
}

// keyLimits 返回密钥桶的有效限额：用户层可用时组链上限已并入用户桶，密钥保持自身限额；
// 用户层不可用（无用户 Key 或用户记录缺失/读取失败）时，组链有效值与密钥自身限额取非零最小值。
func (h rateLimitHierarchy) keyLimits(key *model.APIKey) (rpm, tpm, parallel int) {
	if h.userOK {
		return key.RPMLimit, key.TPMLimit, key.MaxParallelRequests
	}
	return minNonZeroLimit(key.RPMLimit, h.groupRPM),
		minNonZeroLimit(key.TPMLimit, h.groupTPM),
		minNonZeroLimit(key.MaxParallelRequests, h.groupParallel)
}

// loadRateLimitHierarchy 读取 Org（settings）、分组链与用户三层的限流配置；
// 分组链上限由 LoadGroupTree 解析（与配额共享请求级缓存），读取失败或无记录仅告警并跳过该层级。
func (h *Handler) loadRateLimitHierarchy(ctx context.Context, key *model.APIKey) rateLimitHierarchy {
	var hierarchy rateLimitHierarchy
	settings, err := h.store.GetSettings(ctx)
	if err != nil {
		slog.Warn("load org rate limits failed", "error", err)
	} else {
		hierarchy.orgRPM = settings.GlobalRPMLimit
		hierarchy.orgTPM = settings.GlobalTPMLimit
		hierarchy.orgParallel = settings.GlobalMaxParallelRequests
	}
	if key.GroupID > 0 {
		tree, err := h.store.LoadGroupTree(ctx)
		if err != nil {
			slog.Warn("load group tree for rate limits failed", "error", err, "group_id", key.GroupID)
		} else {
			limits := tree.EffectiveLimits(key.GroupID)
			hierarchy.groupRPM = limits.RPM
			hierarchy.groupTPM = limits.TPM
			hierarchy.groupParallel = limits.MaxParallel
		}
	}
	if key.UserID > 0 {
		user, err := h.store.GetUserByID(ctx, key.UserID)
		if err != nil {
			slog.Warn("load user rate limits failed", "error", err, "user_id", key.UserID)
		} else {
			hierarchy.userOK = true
			hierarchy.userRPM = minNonZeroLimit(user.RPMLimit, hierarchy.groupRPM)
			hierarchy.userTPM = minNonZeroLimit(user.TPMLimit, hierarchy.groupTPM)
			hierarchy.userParallel = minNonZeroLimit(user.MaxParallelRequests, hierarchy.groupParallel)
		}
	}
	return hierarchy
}

// hierarchyScopes 构造 Org 与有效用户桶的 RPM/TPM scope；Limit<=0 的桶不生成。
// 分组链上限已继承到用户桶（或兜底并入 Key 桶），不再作为独立 scope。
func hierarchyScopes(key *model.APIKey, h rateLimitHierarchy) []ratelimit.Scope {
	var scopes []ratelimit.Scope
	add := func(kind ratelimit.Kind, bucket, class string, limit int) {
		if limit > 0 {
			scopes = append(scopes, ratelimit.Scope{Kind: kind, Key: bucket, Limit: limit, Class: class})
		}
	}
	add(ratelimit.RPM, "org:rpm", rateLimitClassOrg, h.orgRPM)
	add(ratelimit.TPM, "org:tpm", rateLimitClassOrg, h.orgTPM)
	if h.userOK && key.UserID > 0 {
		base := "user:" + strconv.FormatUint(uint64(key.UserID), 10)
		add(ratelimit.RPM, base+":rpm", rateLimitClassUser, h.userRPM)
		add(ratelimit.TPM, base+":tpm", rateLimitClassUser, h.userTPM)
	}
	return scopes
}

// hierarchyParallelScopes 构造 Org → 有效用户 → 密钥三层的并发 scope，仅含 Limit>0。
// 分组链并发上限已继承到用户桶（或兜底并入密钥桶），不再作为独立 scope。
func hierarchyParallelScopes(key *model.APIKey, h rateLimitHierarchy) []ratelimit.ParallelScope {
	var scopes []ratelimit.ParallelScope
	add := func(bucket, class string, limit int) {
		if limit > 0 {
			scopes = append(scopes, ratelimit.ParallelScope{Key: bucket, Limit: limit, Class: class})
		}
	}
	add("org:parallel", rateLimitClassOrg, h.orgParallel)
	if h.userOK && key.UserID > 0 {
		add("user:"+strconv.FormatUint(uint64(key.UserID), 10)+":parallel", rateLimitClassUser, h.userParallel)
	}
	_, _, parallel := h.keyLimits(key)
	add("key:"+strconv.FormatUint(uint64(key.ID), 10)+":parallel", rateLimitClassKey, parallel)
	return scopes
}

var parallelLeaseSeq atomic.Uint64

// newParallelLeaseID 生成一次请求的并发租约标识；随机源不可用时退化为时间戳+序号。
func newParallelLeaseID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "lease-" + hex.EncodeToString(b[:])
	}
	return "lease-" + strconv.FormatInt(time.Now().UnixNano(), 10) + "-" +
		strconv.FormatUint(parallelLeaseSeq.Add(1), 10)
}

// upstreamRPMKey 返回上游模型 RPM 桶的 key（与 enforcement / 用量查询一致）。
func upstreamRPMKey(providerModelID uint) string {
	return "up:" + strconv.FormatUint(uint64(providerModelID), 10) + ":rpm"
}

// upstreamTPMKey 返回上游模型 TPM 桶的 key（与 enforcement / 用量查询一致）。
func upstreamTPMKey(providerModelID uint) string {
	return "up:" + strconv.FormatUint(uint64(providerModelID), 10) + ":tpm"
}

// upstreamScopes 构造单个上游模型的 rpm/tpm scope：始终返回两个桶（Limit 可为 0，表示只计数不拦截）。
func upstreamScopes(target *model.Resolved) []ratelimit.Scope {
	return []ratelimit.Scope{
		{Kind: ratelimit.RPM, Key: upstreamRPMKey(target.ProviderModelID), Limit: target.RPMLimit, Class: rateLimitClassUpstream},
		{Kind: ratelimit.TPM, Key: upstreamTPMKey(target.ProviderModelID), Limit: target.TPMLimit, Class: rateLimitClassUpstream},
	}
}

// upstreamUsageScopes 为候选构造只读用量查询用的 scope（与 enforcement 相同的 key/顺序）。
func upstreamUsageScopes(providerModelIDs []uint) []ratelimit.Scope {
	scopes := make([]ratelimit.Scope, 0, 2*len(providerModelIDs))
	for _, id := range providerModelIDs {
		scopes = append(scopes,
			ratelimit.Scope{Kind: ratelimit.RPM, Key: upstreamRPMKey(id), Class: rateLimitClassUpstream},
			ratelimit.Scope{Kind: ratelimit.TPM, Key: upstreamTPMKey(id), Class: rateLimitClassUpstream},
		)
	}
	return scopes
}

// outputReserve 从已收敛的请求体里取首个正数值输出上限，否则用默认值。
func outputReserve(reqBody map[string]any) int {
	for _, field := range maxTokensCappedFields {
		f, ok := reqBody[field].(float64)
		if !ok || f <= 0 {
			continue
		}
		n := int(f)
		if n > 0 {
			return n
		}
	}
	return defaultOutputReserve
}

// estimateEmbeddingInputTokens 估算嵌入请求的输入 token：input 为字符串或 []string 时
// 按 UTF-8 字符数 / 4 向上取整；其它形态按至少 1 处理。
func estimateEmbeddingInputTokens(reqBody map[string]any) int {
	chars := 0
	switch v := reqBody["input"].(type) {
	case string:
		chars = len([]rune(v))
	case []any:
		for _, raw := range v {
			if s, ok := raw.(string); ok {
				chars += len([]rune(s))
			}
		}
	}
	n := (chars + 3) / 4
	if n < 1 {
		n = 1
	}
	return n
}

// estimateImageInputTokens 估算生图请求的输入 token：顶层 prompt 字符串按 UTF-8 字符数 / 4
// 向上取整，至少 1；与 provider 侧 estimateImagePromptTokens 同口径。
func estimateImageInputTokens(reqBody map[string]any) int {
	chars := 0
	if s, ok := reqBody["prompt"].(string); ok {
		chars = len([]rune(s))
	}
	n := (chars + 3) / 4
	if n < 1 {
		n = 1
	}
	return n
}

// estimateRerankInputTokens 估算重排请求的输入 token：query 与 documents 中文本的
// UTF-8 字符数 / 4 向上取整，至少 1；字符串文档取自身，对象文档只取 text 字段，
// 忽略 image 等非文本内容。与 provider 侧 estimateRerankPromptTokens 同口径。
func estimateRerankInputTokens(reqBody map[string]any) int {
	chars := 0
	if s, ok := reqBody["query"].(string); ok {
		chars += len([]rune(s))
	}
	if docs, ok := reqBody["documents"].([]any); ok {
		for _, raw := range docs {
			switch doc := raw.(type) {
			case string:
				chars += len([]rune(doc))
			case map[string]any:
				if s, ok := doc["text"].(string); ok {
					chars += len([]rune(s))
				}
			}
		}
	}
	n := (chars + 3) / 4
	if n < 1 {
		n = 1
	}
	return n
}

// reserveTokens 计算本次请求的 TPM 预留：输入估算 + 输出预留，
// 以 tpmLimits 中最小正值封顶（避免单请求预留超过整个窗口），至少 1。
func reserveTokens(reqBody map[string]any, tpmLimits ...int) int64 {
	return reserveTokensFor(KindChat, reqBody, tpmLimits...)
}

// reserveTokensFor 按入口 kind 计算 TPM 预留：先取与配额共享的 reserveTokenEstimateFor 结构，
// 再求四档之和；嵌入、生图与重排没有输出 token；其余入口沿用「输入估算 + 输出预留」。
func reserveTokensFor(kind IngressKind, reqBody map[string]any, tpmLimits ...int) int64 {
	reserved := quota.EstimateTokensTotal(reserveTokenEstimateFor(kind, reqBody))
	minLimit := 0
	for _, limit := range tpmLimits {
		if limit > 0 && (minLimit == 0 || limit < minLimit) {
			minLimit = limit
		}
	}
	if minLimit > 0 && reserved > int64(minLimit) {
		reserved = int64(minLimit)
	}
	if reserved < 1 {
		reserved = 1
	}
	return reserved
}

// lookupKeyModelRateLimit 读取密钥 × 下游模型的限流行；读取失败按「该模型未配置限流」处理，
// 只告警不阻断请求。准入阶段与路由策略 TPM 预留计算共用同一口径。
func (h *Handler) lookupKeyModelRateLimit(ctx context.Context, keyID, serviceModelID uint) *model.APIKeyModelRateLimit {
	row, err := h.store.GetAPIKeyModelRateLimit(ctx, keyID, serviceModelID)
	if err != nil {
		slog.Warn("lookup key model rate limit failed",
			"error", err, "key_id", keyID, "service_model_id", serviceModelID)
		return nil
	}
	return row
}

// reserveTokenLimits 汇集 TPM 预留量参考的上限：密钥整体、密钥模型限流、选中上游与全部候选上游。
// selectedTPM 由调用方显式传入；路由预过滤阶段尚无选中项时传 0（选中候选的上限已包含在
// candidates 中），保证与准入阶段使用同一组上限。
func reserveTokenLimits(
	keyTPM, selectedTPM int, hierarchy rateLimitHierarchy,
	row *model.APIKeyModelRateLimit, candidates []model.Candidate,
) []int {
	limits := make([]int, 0, 7+len(candidates))
	limits = append(limits, keyTPM, selectedTPM,
		hierarchy.orgTPM, hierarchy.groupTPM, hierarchy.userTPM)
	if row != nil {
		limits = append(limits, row.TPMLimit)
	}
	for _, c := range candidates {
		limits = append(limits, c.TPMLimit)
	}
	return limits
}

// routingTPMReserve 计算路由策略 TPM 预过滤使用的预留量，口径与准入阶段完全一致：
// 输入估算 + 输出预留，以密钥整体 TPM、密钥模型限流 TPM 与全部候选上游 TPM 的最小正上限封顶。
func (h *Handler) routingTPMReserve(
	ctx context.Context,
	key *model.APIKey,
	serviceModelID uint,
	candidates []model.Candidate,
	reqBody map[string]any,
	kind IngressKind,
) int64 {
	row := h.lookupKeyModelRateLimit(ctx, key.ID, serviceModelID)
	hierarchy := h.loadRateLimitHierarchy(ctx, key)
	_, keyTPM, _ := hierarchy.keyLimits(key)
	return reserveTokensFor(kind, reqBody, reserveTokenLimits(keyTPM, 0, hierarchy, row, candidates)...)
}

// rateLimitMessage 按命中的 scope 类别与维度生成对外英文文案。
func rateLimitMessage(class string, kind ratelimit.Kind) string {
	switch class {
	case rateLimitClassOrg:
		return "Org rate limit exceeded (" + string(kind) + ")"
	case rateLimitClassUser:
		return "User rate limit exceeded (" + string(kind) + ")"
	case rateLimitClassKey:
		return "Key rate limit exceeded (" + string(kind) + ")"
	case rateLimitClassKeyModel:
		return "Key model rate limit exceeded (" + string(kind) + ")"
	default:
		return msgUpstreamRateLimit
	}
}

// writeRateLimitExceeded 写恒为 429 的限流响应（不复用 quotaExceededStatus）；
// /v1/messages 用 Anthropic 错误信封，Responses 路由用 Responses 错误信封，其余用统一错误体，
// 三者都带 Retry-After。
func (h *Handler) writeRateLimitExceeded(
	w http.ResponseWriter,
	r *http.Request,
	message string,
	retryAfter time.Duration,
) {
	secs := int(retryAfter.Seconds())
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
	if isAnthropicIngressRoute(r) {
		writeAnthropicError(w, http.StatusTooManyRequests, kindRateLimitError, message)
		return
	}
	if isResponsesIngressRoute(r) {
		writeResponsesError(w, http.StatusTooManyRequests, message)
		return
	}
	httpx.WriteErrorDetail(w, http.StatusTooManyRequests, httpx.ErrorDetail{Message: message})
}

// admitKeyRateLimit 完成密钥准入：一次 Reserve 原子检查并占用密钥整体与密钥模型桶。
// 限流未启用、查配置出错、占用出错均按放行处理（fail-open）；超限已写出 429。
// 即便限流器为 nil 也返回非 nil 状态，让后台任务与转发循环拿到统一的租约句柄。
func (h *Handler) admitKeyRateLimit(
	w http.ResponseWriter,
	r *http.Request,
	key *model.APIKey,
	resolved *model.Resolved,
	reqBody map[string]any,
	kind IngressKind,
) (*rateLimitState, bool) {
	st := &rateLimitState{limiter: h.rateLimiter}
	if h.rateLimiter == nil {
		return st, true
	}
	hierarchy := h.loadRateLimitHierarchy(r.Context(), key)
	parallelScopes := hierarchyParallelScopes(key, hierarchy)
	var parallel *parallelLease
	if len(parallelScopes) > 0 {
		leaseID := newParallelLeaseID()
		d, err := h.rateLimiter.AcquireParallel(r.Context(), parallelScopes, leaseID, time.Now())
		switch {
		case err != nil:
			slog.Warn("parallel rate limit acquire failed", "error", err, "key_id", key.ID)
		case !d.Allowed:
			h.writeRateLimitExceeded(w, r, msgMaxParallelRequests, time.Second)
			return nil, false
		default:
			parallel = newParallelLease(parallelScopes, leaseID)
		}
	}
	// 按模型配置读取失败视为「该模型未配置限流」，不阻断请求。
	row := h.lookupKeyModelRateLimit(r.Context(), key.ID, resolved.ServiceModelID)
	// 预留量取本次请求可触达的全部 TPM 上限最小值（层级、密钥、密钥模型、选中与候选上游）。
	keyRPM, keyTPM, _ := hierarchy.keyLimits(key)
	st.setReserved(reserveTokensFor(kind, reqBody,
		reserveTokenLimits(keyTPM, resolved.TPMLimit, hierarchy, row, resolved.Candidates)...))
	scopes := append(hierarchyScopes(key, hierarchy), keyScopes(key, keyRPM, keyTPM, row, resolved.ServiceModelID)...)
	if len(scopes) == 0 {
		st.setParallel(parallel)
		return st, true
	}
	d, err := h.rateLimiter.Reserve(r.Context(), scopes, int(st.reserve()), time.Now())
	if err != nil {
		slog.Warn("key rate limit reserve failed", "error", err, "key_id", key.ID)
		parallel.release(h.rateLimiter)
		return st, true
	}
	if !d.Allowed {
		parallel.release(h.rateLimiter)
		h.writeRateLimitExceeded(w, r, rateLimitMessage(d.Class, d.Kind), d.RetryAfter)
		return nil, false
	}
	st.setKey(&rateLimitLease{scopes: scopes, reserved: st.reserve()})
	st.setParallel(parallel)
	return st, true
}

// reserveBackgroundUpstream 在 background:true 分支建行前为选中的 primary 占一次上游桶；
// 满则写出 429 并返回 false（不建行、不启后台任务）；Limit<=0 时只计数不拦截。
func (h *Handler) reserveBackgroundUpstream(
	w http.ResponseWriter,
	r *http.Request,
	resolved *model.Resolved,
) bool {
	st := rateLimitStateFromContext(r.Context())
	if st == nil || st.limiter == nil {
		return true
	}
	scopes := upstreamScopes(resolved)
	if len(scopes) == 0 {
		return true
	}
	reserved := st.reserve()
	d, err := st.limiter.Reserve(r.Context(), scopes, int(reserved), time.Now())
	if err != nil {
		slog.Warn("background upstream rate limit reserve failed",
			"error", err, "provider_model_id", resolved.ProviderModelID)
		return true
	}
	if !d.Allowed {
		h.writeRateLimitExceeded(w, r, msgUpstreamRateLimit, d.RetryAfter)
		return false
	}
	st.setUpstream(&rateLimitLease{
		scopes: scopes, reserved: reserved, providerModelID: resolved.ProviderModelID,
	})
	return true
}

// nextAttemptTarget 返回链上下一个可尝试的目标，并在放行前完成降级目标的模型日配额预占
// 与上游桶占用。跳过理由（熔断打开 / 模型日配额不足 / 限流满）在此处统一告警，
// 被跳过的候选会被标记为已试；无限流器时跳过候选后等价于 nextFallbackTarget；
// Limit<=0 的上游桶仍会占一次计数；限流命令出错按放行处理（fail-open）。
//
// 降级目标（非 primary）切换时调用 reserveTargetModel 替换模型日预占：
//   - 配额不足（Status.Exceeded）永远跳过该候选，并记录到 sel 供链尾配额响应；
//   - 基础设施失败由 quotaFailOpen 决定：false 返回包装后的错误由调用方 503 中止，
//     true 只告警并允许该候选继续（不保留模型日预占）。
func (h *Handler) nextAttemptTarget(
	ctx context.Context,
	chain fallbackChain,
	tried map[uint]bool,
	sel *fallbackSelection,
	reserved int64,
	quotaTarget attemptQuotaTarget,
) (*model.Resolved, error) {
	st := rateLimitStateFromContext(ctx)
	qs := quotaStateFromContext(ctx)
	for _, target := range chain.targets {
		if tried[target.ProviderModelID] {
			continue
		}
		if !h.modelBreakers.Allow(target.ProviderModelID) {
			tried[target.ProviderModelID] = true
			slog.Warn("skipping fallback target with open breaker",
				"provider_model_id", target.ProviderModelID, "model", target.ModelID)
			continue
		}
		tried[target.ProviderModelID] = true
		if qs != nil && isFallbackTarget(quotaTarget.primary, target) {
			status, err := qs.reserveTargetModel(ctx, h.store, target, quotaTarget.estimate, time.Now())
			switch {
			case err != nil:
				if !h.quotaFailOpen {
					return nil, wrapQuotaUnavailable(err)
				}
				slog.Warn("reserve fallback model daily quota failed; allowing candidate without reservation",
					"error", err, "provider_model_id", target.ProviderModelID, "model", target.ModelID)
			case status.Exceeded:
				if sel != nil {
					sel.recordQuotaSkip(status)
				}
				slog.Info("skipping fallback target over model daily quota",
					"provider_model_id", target.ProviderModelID, "model", target.ModelID)
				continue
			}
		}
		if st == nil || st.limiter == nil {
			return target, nil
		}
		scopes := upstreamScopes(target)
		if len(scopes) == 0 {
			return target, nil
		}
		d, err := st.limiter.Reserve(ctx, scopes, int(reserved), time.Now())
		if err != nil {
			slog.Warn("upstream rate limit reserve failed",
				"error", err, "provider_model_id", target.ProviderModelID)
			return target, nil
		}
		if !d.Allowed {
			if sel != nil {
				sel.recordRateLimited(d)
			}
			slog.Info("skipping rate-limited upstream",
				"provider_model_id", target.ProviderModelID, "model", target.ModelID,
				"scope", d.Scope, "retry_after", d.RetryAfter)
			continue
		}
		st.setUpstream(&rateLimitLease{
			scopes: scopes, reserved: reserved, providerModelID: target.ProviderModelID,
		})
		return target, nil
	}
	return nil, nil
}
