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

// Command aigate 是 LLM 网关的单二进制入口。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"

	"aigate/internal/accounting"
	"aigate/internal/admin"
	"aigate/internal/agentcontext"
	"aigate/internal/agentgw"
	"aigate/internal/agentua"
	"aigate/internal/auth"
	"aigate/internal/billing"
	"aigate/internal/callback"
	"aigate/internal/config"
	"aigate/internal/crypto"
	"aigate/internal/event"
	"aigate/internal/finops"
	"aigate/internal/guardrail"
	_ "aigate/internal/guardrail/decision"  // 空导入：init() 注册 decision_model kind
	_ "aigate/internal/guardrail/httpguard" // 空导入：init() 注册 http kind
	_ "aigate/internal/guardrail/keyword"   // 空导入：init() 注册 keyword kind，Start 加载快照前必须完成
	_ "aigate/internal/guardrail/llmjudge"  // 空导入：init() 注册 llm_judge kind
	"aigate/internal/httpx"
	"aigate/internal/mcp"
	"aigate/internal/metrics"
	"aigate/internal/model"
	"aigate/internal/notify"
	"aigate/internal/provider"
	"aigate/internal/proxy"
	"aigate/internal/ratelimit"
	"aigate/internal/requestlog"
	"aigate/internal/routecache"
	"aigate/internal/routemetrics"
	"aigate/internal/tokenvault"
	"aigate/internal/userapi"
	"aigate/internal/version"
	"aigate/internal/webui"
)

func main() {
	if err := run(); err != nil {
		slog.Error("gateway exited with error", "error", err)
		os.Exit(1)
	}
}

// hasVersionFlag 判断是否请求打印版本（在其它初始化之前解析，不依赖配置/数据库）。
func hasVersionFlag(args []string) bool {
	for _, a := range args {
		if a == "-version" || a == "--version" {
			return true
		}
	}
	return false
}

// gatewayFeatures 是 GET /version 暴露的可选能力开关，供前端隐藏未启用的入口。
type gatewayFeatures struct {
	RequestLogs bool `json:"request_logs"`
}

// gatewayVersionInfo 在既有构建信息之外附带能力开关；内嵌 version.Info 让既有字段保持平铺。
type gatewayVersionInfo struct {
	version.Info
	Features gatewayFeatures `json:"features"`
}

// versionHandler 构造 GET /version 处理器；logs 与请求日志读接口的注册条件同为非 nil，
// 因而 features.request_logs 精确反映 /admin/request-logs 是否可用。
func versionHandler(logs requestlog.Reader) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, gatewayVersionInfo{
			Info:     version.Get(),
			Features: gatewayFeatures{RequestLogs: logs != nil},
		})
	}
}

func run() error {
	version.Start()

	if hasVersionFlag(os.Args[1:]) {
		printVersion()
		return nil
	}

	cfg, err := config.Load(os.Args[1:])
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil // 用法已打印到 stdout，正常退出
		}
		return err
	}

	loc, err := cfg.Location()
	if err != nil {
		return err
	}
	model.SetLocation(loc)

	// 主密钥：非法配置直接拒绝启动；未配置时密钥类字段明文存储并输出安全告警。
	if err := crypto.Configure(cfg.MasterKey, cfg.PreviousMasterKey); err != nil {
		return err
	}
	if !crypto.Enabled() {
		slog.Warn(
			"AIGATE_MASTER_KEY is not configured: credential secrets and upstream api keys will be " +
				"stored in plaintext; set -master-key or AIGATE_MASTER_KEY to enable AES-256-GCM encryption",
		)
	}
	if cfg.MigrateEncrypt && !crypto.Enabled() {
		return errors.New("-migrate-encrypt requires a master key (-master-key or AIGATE_MASTER_KEY)")
	}

	// SSRF 策略：生产默认拒绝私网/回环上游（配置默认 false）；-dev 下默认 true，
	// 显式 -allow-private-upstreams=true 才放行本地与内网自建模型服务。
	provider.SetAllowPrivateUpstreams(cfg.AllowPrivateUpstreams)

	store, err := model.Open(cfg.DBType, cfg.DBDSN)
	if err != nil {
		return err
	}
	defer func() { _ = store.Close() }()

	if cfg.DBType == model.DBTypeSQLite {
		// SQLite 仅本地开发：自动建表；MySQL 生产使用 sql/init.sql。
		if err := store.AutoMigrate(); err != nil {
			return fmt.Errorf("auto migrate: %w", err)
		}
	}
	if err := store.Ping(context.Background()); err != nil {
		return fmt.Errorf("database not reachable: %w", err)
	}

	// 一次性重加密迁移：不改动其它数据，完成后直接退出（不起服务）。
	if cfg.MigrateEncrypt {
		migrated, skipped, failed, err := model.ReencryptSecrets(context.Background(), store)
		if err != nil {
			return fmt.Errorf("migrate encrypt: %w", err)
		}
		slog.Info("encryption migration finished", "migrated", migrated, "skipped", skipped, "failed", failed)
		fmt.Printf("encryption migration finished: migrated=%d skipped=%d failed=%d\n", migrated, skipped, failed)
		return nil
	}

	// 解析全局预算计量单位：必须早于任何可能写入默认设置行或触发自动回填的逻辑，
	// 避免存量 settings.quota_unit 的未解析空值被默认值覆盖；规则单位冲突时拒绝启动。
	unit, err := store.ResolveQuotaUnit(context.Background())
	if err != nil {
		return fmt.Errorf("resolve quota unit: %w", err)
	}
	slog.Info("quota unit ready", "quota_unit", unit)

	// 存量上游模型组一次性回填自动路由实例；失败仅告警，下次启动重试。
	if created, err := store.BackfillAutoServiceModels(context.Background()); err != nil {
		slog.Warn("auto service model backfill failed; will retry next start", "error", err)
	} else if created > 0 {
		slog.Info("auto service model backfill created service models", "count", created)
	}

	boot, err := bootstrapAdmin(context.Background(), store, cfg.InitAdminToken)
	if err != nil {
		return err
	}
	// 启动安全自检：在初始管理员就绪后、开始监听前输出；计数失败仅告警，不阻断启动。
	counts, countsErr := model.CountSecretRows(context.Background(), store)
	logSecurityFindings(buildSecurityFindings(cfg, boot, counts, countsErr))

	// 配置了旧主密钥时启动后台在线轮换：在监听前开始，把旧密文逐步重加密为当前密钥。
	// defer 注册晚于 store.Close，LIFO 保证先停止轮换（cancel + 等待退出）再关库。
	defer startSecretRotation(store, secretRotationRetryInterval)()

	// 护栏引擎：全进程唯一实例。Start 首次加载快照失败必须拒绝启动——
	// 否则引擎会带着空快照静默运行（既没有 TTL 刷新，也没有运行记录写入器）。
	eng := guardrail.NewEngine(store)
	if err := eng.Start(context.Background()); err != nil {
		return fmt.Errorf("start guardrail engine: %w", err)
	}
	// Agent 上下文策略引擎：全进程唯一实例。首次加载失败必须拒绝启动，
	// 否则策略快照长期为空且后台 TTL 刷新不会运行。
	agentContextEng := agentcontext.NewEngine(store)
	if err := agentContextEng.Start(context.Background()); err != nil {
		return fmt.Errorf("start agent context engine: %w", err)
	}
	defer agentContextEng.Stop()
	// User-Agent 规范化规则引擎：全进程唯一实例。首次加载失败必须拒绝启动，
	// 否则规则快照长期为空且后台 TTL 刷新不会运行。
	agentUAEng := agentua.NewEngine(store)
	if err := agentUAEng.Start(context.Background()); err != nil {
		return fmt.Errorf("start agent ua engine: %w", err)
	}
	defer agentUAEng.Stop()
	// 运行记录保留期（0 = 不清理）；保留期 > 0 时启动即清一次，此后每小时一次。
	// stop 由 defer 调用，保证任何返回路径都不留下操作已关闭 store 的 goroutine。
	stopGuardrailRunRetention := startGuardrailRunRetention(
		store,
		time.Duration(cfg.GuardrailRunRetentionDays)*24*time.Hour,
	)
	defer stopGuardrailRunRetention()

	// 计价数据源：数据面与计费写操作共用同一个实例，管理面写入后经它失效进程内缓存。
	billingSource := billing.NewStoreSource(store)
	// 同一个计价引擎同时用于同步记账与配额 cost 估算，避免两条路径的计价口径分叉。
	biller := billing.NewEngine(billingSource, loc)
	// 同步记账入口：计价、账本、outbox 与预占结算在同一事务内完成；派生投影由后台 worker 负责。
	usage := accounting.NewRecorder(store, biller)

	// 事件出口：装配进程内默认投递器（埋点方只调 event.Emit，未装配时为 no-op）。
	dispatcher := event.NewDispatcher(store, cfg.WebhookBuffer)
	// 投递记录保留期（0 天 = 不清理）；须在 Start 之前配置才会启用清理循环。
	dispatcher.SetDeliveryRetention(time.Duration(cfg.WebhookDeliveryRetentionDays) * 24 * time.Hour)
	dispatcher.Start()
	event.SetDefault(dispatcher)

	// 通知服务：站内通知落库与邮件异步投递（保留期 <= 0 表示不清理历史通知）。
	// 须在告警评估器启动前装配为默认实例，否则启动首轮告警不会产生通知。
	notifySvc := notify.NewService(store, time.Duration(cfg.NotificationRetentionDays)*24*time.Hour)
	notifySvc.Start()
	notify.SetDefault(notifySvc)
	// 启动日志只报告邮件是否可用；读取失败按未配置处理，绝不打印 SMTP 密码。
	smtpCfg, err := store.GetSMTPSettings(context.Background())
	if err != nil {
		slog.Warn("notification smtp settings unavailable; treating email as unconfigured", "error", err)
		smtpCfg = nil
	}
	slog.Info("notification email state", "smtp_configured", notify.SMTPConfigured(smtpCfg))

	// 请求日志插件：装载原始配置（可能含 ES 凭据，绝不打印）、按名选择实现、启动异步写入器。
	// none 与其它实现走同一条 Open 路径；未知实现名由 Open 附上可用实现清单后拒绝启动。
	raw, err := requestlog.LoadRawConfig(cfg.RequestLogConfig, cfg.RequestLogConfigFile)
	if err != nil {
		return err
	}
	plugin, err := requestlog.Open(context.Background(), cfg.RequestLog, raw)
	if err != nil {
		return err
	}
	writer := requestlog.NewWriter(plugin)
	// R46：none 不启动 idle 写入器；停机时 Writer.Stop 内部仍会调用 Start 兜底排空，
	// 且 nonePlugin.Retention()==0 不会启动清理循环。非 none 才显式拉起消费者（R18）。
	if cfg.RequestLog != "none" {
		writer.Start()
	}
	// R31：none 时传 nil，两个请求日志读接口不注册（返回 404，语义诚实）；
	// /version 的能力开关也由同一个 reader 判定，避免能力声明与路由注册不一致。
	var reader requestlog.Reader
	if cfg.RequestLog != "none" {
		reader = plugin
	}

	// 日志回调：装载原始配置（可能含 Langfuse 凭据，绝不打印）、按名选择实现、启动异步投递器。
	callbackRaw, err := callback.LoadRawConfig(cfg.CallbackConfig, cfg.CallbackConfigFile)
	if err != nil {
		return err
	}
	callbackPlugin, err := callback.Open(context.Background(), cfg.Callback, callbackRaw)
	if err != nil {
		return err
	}
	callbackDispatcher := callback.NewDispatcher(callbackPlugin)
	if cfg.Callback != "none" {
		callbackDispatcher.Start()
	}

	mux := http.NewServeMux()
	// Prometheus 指标端点：与 /healthz、/version 同级，默认要求 admin token。
	metricsCollector := metrics.NewCollector()
	rules, err := metrics.LoadRules(cfg.AlertConfig, cfg.AlertConfigFile)
	if err != nil {
		return fmt.Errorf("load alert rules: %w", err)
	}
	mux.Handle("GET /metrics", metricsHandler(store, cfg.MetricsPublic, metricsCollector))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	// 构建信息：免鉴权公开，供运维脚本与镜像核对；不含配置、依赖或内部端点，
	// 仅附带可选能力开关（features）供前端隐藏未启用的入口。
	mux.HandleFunc("GET /version", versionHandler(reader))

	// Responses 有状态能力：站点级存储开关 + 保留期清理循环（保留期 0 = 永不清理）。
	proxyHandler := proxy.NewHandler(store, usage, cfg.QuotaExceededStatus)
	// 限流与路由运行态共享同一个 Redis client；未配置 URL 时各自退化为进程内实现。
	var redisClient *redis.Client
	if cfg.RedisURL != "" {
		opts, err := redis.ParseURL(cfg.RedisURL)
		if err != nil {
			return fmt.Errorf("parse redis url: %w", err)
		}
		// 开启后 ctx deadline 才会成为 socket 读写 deadline，限流与指标的超时方能生效。
		opts.ContextTimeoutEnabled = true
		redisClient = redis.NewClient(opts)
		pingCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if err := redisClient.Ping(pingCtx).Err(); err != nil {
			slog.Warn("redis ping failed; shared rate-limit/routing state will fail open until redis recovers", "error", err)
		}
		cancel()
	} else {
		slog.Info("redis is not configured; alert evaluation runs in single-instance mode")
	}
	// 告警聚合器：client 为 nil 时 NewAggregator 返回 nil 指针，若直接赋给接口参数会得到
	// 「非 nil 接口持有 nil 指针」，评估器会误判为集群模式，故仅在有 Redis 时装配。
	instance := metrics.NewInstanceID()
	var agg metrics.AlertAggregator
	if redisClient != nil {
		agg = metrics.NewAggregator(redisClient, instance)
	}
	eval := metrics.NewEvaluator(metricsCollector, rules, agg, instance)
	// 告警事件转成站内通知与邮件：必须在 Start 前装配。
	eval.SetAlertNotifier(notifySvc)
	metricsCollector.SetRequestHook(eval.OnRequest)
	usage.SetObserver(metricsCollector)
	proxyHandler.SetMetricsObserver(metricsCollector)
	eval.Start()
	// 成本告警评估器：同样在 Start 前装配通知订阅方，评估循环按固定周期评估并驱动状态机。
	finopsEval := finops.NewEvaluator(store)
	finopsEval.SetNotifier(notifySvc)
	finopsEval.Start()
	slog.Info("finops cost alert evaluator started")
	// 可逆令牌化的映射存储：未配主密钥时 NewWithClient 返回 nil（tokenize 全量降级为
	// 不可逆 mask）；单实例且未配 Redis 时回退内存实现并告警。注入后 Reload 一次，
	// 让本次加载的快照条目拿到 vault（引擎首次 Start 早于此处）。
	vault := tokenvault.NewWithClient(redisClient)
	if vault != nil {
		eng.SetTokenVault(vault)
		if err := eng.Reload(context.Background()); err != nil {
			return fmt.Errorf("reload guardrail engine after tokenvault wiring: %w", err)
		}
		defer func() {
			if err := vault.Close(); err != nil {
				slog.Warn("tokenvault close failed", "error", err)
			}
		}()
	}
	var rl ratelimit.Limiter
	if redisClient != nil {
		rl = ratelimit.NewWithClient(redisClient)
	} else {
		slog.Warn("redis is not configured; rate limits are enforced per instance only")
		rl = ratelimit.NewMemory()
	}
	defer rl.Close()
	proxyHandler.SetRateLimiter(rl)
	// 登录限流使用独立实例：登录 scope 键可由未认证请求控制，不能与数据面共享内存桶表，
	// 否则淘汰登录桶可能重置已认证的代理限流计数。Redis 模式下复用同一 client 跨副本共享。
	loginLimiter := ratelimit.NewMemory()
	if redisClient != nil {
		loginLimiter = ratelimit.NewWithClient(redisClient)
	}
	defer loginLimiter.Close()
	// 路由运行态指标借用同一个 client；nil 时返回内存实现，Close 不关闭借用 client。
	routeMetrics := routemetrics.NewWithClient(redisClient)
	if redisClient != nil {
		defer redisClient.Close()
	}
	defer routeMetrics.Close()
	proxyHandler.SetRouterMetrics(routeMetrics)
	// 路由决策缓存：按分类频率复用上次选中的候选。nil client 时返回内存实现，
	// Close 不关闭借用的 client（与路由运行态指标同口径）。
	routeCache := routecache.NewWithClient(redisClient)
	defer routeCache.Close()
	proxyHandler.SetRouteCache(routeCache)
	proxyHandler.SetGuardrailEngine(eng)
	proxyHandler.SetAgentContextEngine(agentContextEng)
	proxyHandler.SetAgentUAEngine(agentUAEng)
	// auto 伪模型路由取价目：与记账共用同一个 billingSource，复用其缓存与失效机制。
	proxyHandler.SetAutoPriceSource(billingSource)
	proxyHandler.SetQuotaCostEstimator(biller)
	proxyHandler.SetQuotaFailOpen(cfg.QuotaFailOpen)
	proxyHandler.SetMaxRequestBodyBytes(int64(cfg.MaxRequestBodyMB) << 20)
	if err := proxyHandler.SetResponseStorage(cfg.AllowResponseStorage); err != nil {
		return fmt.Errorf("configure response storage: %w", err)
	}
	if err := proxyHandler.SetResponseBackgroundTimeout(cfg.ResponseBackgroundTimeout); err != nil {
		return fmt.Errorf("configure response background timeout: %w", err)
	}
	proxyHandler.StartResponseRetention(time.Duration(cfg.ResponseRetentionDays) * 24 * time.Hour)
	defer proxyHandler.StopResponseRetention()
	proxyHandler.Register(mux)
	// 路由策略目录与预览由数据面实现、管理面暴露：在此桥接，避免管理面依赖数据面内部结构。
	admin.SetServiceModelStrategies(proxyHandler)
	admin.SetServiceModelPreviewer(proxyHandler)
	// MCP 网关：在 proxy.NewHandler 之后装配，注册表、下游路由与审计写入器始终装配；
	// 没有登记任何 MCP 服务器时只是空注册表，不影响既有数据面。
	// admin.Register 由它统一调用，同时传入护栏引擎、Agent 上下文引擎与 User-Agent 规则引擎，
	// 以注册 /admin/guardrails/*、运行记录、/admin/agent-context/* 路由并支持设置里的规则热更新。
	agw := agentgw.NewGateway(store)
	gw, err := registerMCPGateway(context.Background(), mux, store, billingSource, reader, cfg, eng, agentContextEng, agw, agentUAEng)
	if err != nil {
		return err
	}
	// 派生投影 worker 放所有可能失败的初始化之后再启动，启动失败路径不会遗留后台 goroutine；
	// 停机时在共享 shutdownCtx 下于数据面排空后停止（见下方 stopGuardrail 之后）。
	usageWorker := accounting.NewWorker(store)
	usageWorker.Start()
	userapi.Register(mux, store, loginLimiter)

	// 管控 WebUI：静态资源挂在 /ui/，根路径跳转过去；其余未匹配路径保持 404。
	mux.Handle("/ui/", webui.Handler())
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/ui/", http.StatusFound)
			return
		}
		http.NotFound(w, r)
	})

	// R2：在构造 http.Server 之前确定 Handler，不在构造后再赋值。
	// 回调必须在 requestlog 外层：先由它设置请求 ID，内层 requestlog 复用同一个 ID。
	var handler http.Handler = mux
	if cfg.RequestLog != "none" {
		handler = requestlog.Middleware(handler, writer, int64(cfg.MaxRequestBodyMB)<<20)
	}
	if cfg.Callback != "none" {
		handler = callback.Middleware(handler, callbackDispatcher)
	}
	// 指标中间件置于最外层：保证观测到客户端实际看到的状态码与完整墙钟耗时，
	// 且不依赖 -request-log / -callback 开关，默认部署始终生效。
	handler = metrics.Middleware(handler, metricsCollector)

	srv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		slog.Info(
			"gateway listening",
			"addr",
			cfg.Addr,
			"db_type",
			cfg.DBType,
			"timezone",
			cfg.Timezone,
			"allow_private_upstreams",
			cfg.AllowPrivateUpstreams,
			"allow_response_storage",
			cfg.AllowResponseStorage,
			"response_retention_days",
			cfg.ResponseRetentionDays,
			"response_background_timeout",
			cfg.ResponseBackgroundTimeout.String(),
			"guardrail_run_retention_days",
			cfg.GuardrailRunRetentionDays,
			"request_log",
			cfg.RequestLog,
			"callback",
			cfg.Callback,
			"metrics_public",
			cfg.MetricsPublic,
			"quota_fail_open",
			cfg.QuotaFailOpen,
			// 配置条数；评估器还会剔除带模型过滤的规则，故不等于实际生效条数。
			"alert_rules_configured",
			len(rules),
		)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	// 监听失败也要走同一条停机序列：否则 eng.Stop 被跳过，运行记录写入器不排空，
	// 尾部审计静默丢失。错误在序列跑完后原样返回。
	var runErr error
	select {
	case err := <-errCh:
		runErr = err
	case <-ctx.Done():
	}

	// 优雅停机：停新请求 → 关闭 MCP 下游会话并排空审计队列 → 排空请求日志与回调事件 →
	// 停告警与成本告警评估循环 → 卸载事件投递器 → 卸载通知服务并等待邮件 worker 退出 →
	// 排空护栏运行记录、停止用量派生投影 worker 并排空事件队列（共用同一 10s 停机预算）→ 退出。
	slog.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		// 仍有在途请求（如长流式连接）未结束：超时后放行，由进程退出终止。
		slog.Warn("http server shutdown incomplete", "error", err)
	}
	// 关闭 MCP 下游会话并排空审计队列：与其余 Stop 共用同一 10s 停机预算；
	// 未启用时只构造了空骨架，仍走同一条排空路径。
	if err := gw.Close(shutdownCtx); err != nil {
		slog.Warn("mcp gateway close incomplete", "error", err)
	}
	// 停止 Agent 调用审计写入器并等待排空；与其余 Stop 共用同一 10s 停机预算。
	if err := agw.Stop(shutdownCtx); err != nil {
		slog.Warn("agent gateway stop incomplete", "error", err)
	}
	// 排空请求日志：与其余 Stop 共用同一 10s 停机预算；plugin.Close() 由 writer.Stop 负责。
	writer.Stop(shutdownCtx)
	// 排空回调事件：callbackDispatcher.Stop 负责 Close 插件，同样受停机预算约束。
	callbackDispatcher.Stop(shutdownCtx)
	// 评估循环停止后才能卸载事件投递器，否则最后一轮 alert 事件会落到 no-op 出口。
	eval.Stop(shutdownCtx)
	// 先停成本告警评估循环，再卸载事件投递器，保证最后一轮告警事件与通知出口仍可用。
	finopsEval.Stop(shutdownCtx)
	event.SetDefault(nil)
	// 卸载通知默认实例并等待邮件 worker 退出（共用同一 10s 停机预算，先于 store 关闭）。
	notify.SetDefault(nil)
	notifySvc.Stop(shutdownCtx)
	// 共用同一 10s 预算，且排在 srv.Shutdown 排空数据面 handler 之后：
	// 先排空 logging_only 队列，再停引擎运行记录写入器（顺序见 stopGuardrail）。
	stopGuardrail(shutdownCtx, eng)
	// 派生投影 worker 放在 srv.Shutdown 排空数据面 handler 之后停止，仍共用同一 10s 预算。
	usageWorker.Stop(shutdownCtx)
	dispatcher.Stop(shutdownCtx)
	slog.Info("stopped",
		"webhook_dropped", dispatcher.Dropped(),
		"request_log_dropped", writer.Dropped(),
		"callback_dropped", callbackDispatcher.Dropped(),
		"mcp_dropped", gw.Dropped(),
	)
	return runErr
}

// metricsHandler 装配 /metrics：默认经 admin 鉴权，显式 public 时免鉴权供内网抓取。
func metricsHandler(store *model.Store, public bool, c *metrics.Collector) http.Handler {
	if public {
		return c.Handler()
	}
	return auth.RequireAdmin(store, c.Handler())
}

// guardrailRunPruneInterval 是护栏运行记录的清理周期（与 webhook 投递记录清理一致，每小时一次）。
const guardrailRunPruneInterval = time.Hour

// stopGuardrail 执行护栏侧的停机序列：先排空 logging_only 队列，再停引擎。
//
// eng.Stop 只排空 guardrail_runs 写入器；LoggingDispatcher 是独立的有界队列，
// 不排空它的话尾部日志副本审计会静默丢失。顺序不可交换：dispatcher 的异步扫描
// 还会写运行记录，必须先等它跑完再 close 运行记录队列。两者共用停机 ctx 预算，
// 错误只记 Warn，不中断其余 shutdown 步骤。
func stopGuardrail(ctx context.Context, eng *guardrail.Engine) {
	if err := eng.LoggingDispatcher().Stop(ctx); err != nil {
		slog.Warn("guardrail logging dispatcher drain incomplete", "error", err)
	}
	if err := eng.Stop(ctx); err != nil {
		slog.Warn("guardrail engine stop incomplete", "error", err)
	}
}

// guardrailRunPruneStopTimeout 是清理循环退出等待的兜底上界：
// 这个 defer 在 10s 停机预算之外执行，不能让底层驱动忽略 cancel 时无限挂住 run()。
const guardrailRunPruneStopTimeout = 5 * time.Second

// startGuardrailRunRetention 在 retention > 0 时启动过期运行记录清理循环。
// 返回停用函数（cancel + 有界等待 goroutine 退出），由调用方 defer；≤ 0 时不启动任何 goroutine。
// 清理 DB 调用必须带可取消的 ctx：cancel 能中止在途 DELETE，循环才会及时退出
// （既有 prune 循环用 Background 但不等待 goroutine，等待方不能照抄）。
func startGuardrailRunRetention(store *model.Store, retention time.Duration) func() {
	if retention <= 0 {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	// 启动即清一次（覆盖停机期间累积的旧记录），不依赖 goroutine 的调度时序；
	// 形态照 event/dispatcher.go 的 pruneLoop（周期清理 + 失败只 slog.Warn）。
	pruneGuardrailRuns(ctx, store, retention)
	go func() {
		defer close(done)
		ticker := time.NewTicker(guardrailRunPruneInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				pruneGuardrailRuns(ctx, store, retention)
			case <-ctx.Done():
				return
			}
		}
	}()
	return func() {
		cancel()
		select {
		case <-done:
		case <-time.After(guardrailRunPruneStopTimeout):
			slog.Warn("guardrail run retention loop did not stop in time")
		}
	}
}

// pruneGuardrailRuns 删除创建时间早于「现在 − 保留期」的运行记录；失败只记 Warn（不中断循环）。
func pruneGuardrailRuns(ctx context.Context, store *model.Store, retention time.Duration) {
	before := time.Now().UTC().Add(-retention)
	n, err := store.DeleteGuardrailRunsBefore(ctx, before)
	if err != nil {
		slog.Warn("prune guardrail runs failed", "error", err)
		return
	}
	if n > 0 {
		slog.Info("pruned guardrail runs", "rows", n, "retention", retention.String())
	}
}

// registerMCPGateway 装配 MCP/Agent 网关与管理面路由，返回 MCP Gateway 供停机排空。
//
// guardrails、agentContext 与 agentUA 一并传给 admin.Register 以注册护栏、Agent 上下文管理路由
// 并在设置更新后同步刷新 User-Agent 规则引擎。
// MCP 网关始终装配，初始化失败时拒绝启动。
func registerMCPGateway(
	ctx context.Context,
	mux *http.ServeMux,
	store *model.Store,
	src *billing.StoreSource,
	logs requestlog.Reader,
	cfg *config.Config,
	guardrails *guardrail.Engine,
	agentContext *agentcontext.Engine,
	agw *agentgw.Gateway,
	agentUA *agentua.Engine,
) (*mcp.Gateway, error) {
	gw := mcp.NewGateway(store)
	if err := gw.ReloadRegistry(ctx); err != nil {
		return nil, fmt.Errorf("initialize mcp gateway: %w", err)
	}
	gw.Register(mux)
	gw.Start(cfg.MCPCallRetentionDays)
	if agw != nil {
		if err := agw.ReloadRegistry(ctx); err != nil {
			return nil, fmt.Errorf("initialize agent gateway: %w", err)
		}
		agw.Register(mux)
		agw.Start(cfg.AgentCallRetentionDays)
	}
	admin.Register(mux, store, src, logs, gw, guardrails, agw, agentContext, agentUA)
	return gw, nil
}

// bootstrapAdmin 确保存在初始管理员：
//   - 已存在任一 admin：跳过（指定了 -init-admin-token 时仅提示忽略）；
//   - 不存在：使用指定 token 创建，或自动生成并打印一次（明文不落库）。
//
// 返回实际采取的处置（existing / configured / generated），供启动安全自检报告使用。
func bootstrapAdmin(ctx context.Context, store *model.Store, initToken string) (bootstrapOutcome, error) {
	n, err := store.CountUsersByRole(ctx, model.RoleAdmin)
	if err != nil {
		return "", err
	}
	if n > 0 {
		if initToken != "" {
			slog.Info("admin already exists, -init-admin-token ignored")
		}
		return bootstrapExisting, nil
	}

	token := initToken
	generated := false
	if token == "" {
		t, _, _, err := model.GenerateToken(model.TokenPrefixAccess)
		if err != nil {
			return "", err
		}
		token = t
		generated = true
	}
	admin := &model.User{
		Username:     "admin",
		Role:         model.RoleAdmin,
		Enabled:      true,
		APITokenHash: model.HashToken(token),
	}
	if err := store.CreateUser(ctx, admin); err != nil {
		return "", fmt.Errorf("create bootstrap admin: %w", err)
	}
	if generated {
		fmt.Printf("initial admin token (shown once): %s\n", token)
		slog.Info("bootstrap admin created", "token", "generated")
		return bootstrapGenerated, nil
	}
	slog.Info("bootstrap admin created", "token", "from -init-admin-token")
	return bootstrapConfigured, nil
}
