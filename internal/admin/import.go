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

package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"aigate/internal/httpx"
	"aigate/internal/model"
)

// 导入条目的种类与动作（响应 details[].kind / details[].action 的取值）。
const (
	importKindGroup         = "group"
	importKindUser          = "user"
	importKindCredential    = "credential"
	importKindProviderModel = "provider_model"
	importKindServiceModel  = "service_model"
	importKindTarget        = "target"
	importKindKey           = "key"

	importActionCreated = "created"
	importActionSkipped = "skipped"
	importActionError   = "error"

	// autoServiceModelSkipMessage 是自动 ensure 遇到同名手工路由实例时的 details 文案
	// （按 skipped 告警，不计入 errors）。
	autoServiceModelSkipMessage = "auto service model skipped: name key already taken"

	// derivedTargetSkipMessage 是导入的 targets 条目指向派生策略路由时的 skipped 文案。
	derivedTargetSkipMessage = "candidate targets are derived from keyword rules"
)

// importRequest 是 `POST /admin/import` 的请求体（五段业务实体 + 分组 + 用户）。
//
// 处理顺序固定为 groups → users → credentials → provider-models → service-models →
// targets → keys：后者的引用可以指向本次刚创建的实体。dry_run=true 时只做校验与计划，
// 不写入任何数据。
type importRequest struct {
	DryRun         bool                  `json:"dry_run"`
	UserGroups     []importGroup         `json:"user_groups"`
	Users          []importUser          `json:"users"`
	Credentials    []importCredential    `json:"credentials"`
	ProviderModels []importProviderModel `json:"provider_models"` // renamed:asserts-absence
	ServiceModels  []importServiceModel  `json:"service_models"`  // renamed:asserts-absence
	Targets        []importTarget        `json:"targets"`
	Keys           []importKey           `json:"keys"`
}

// importGroup 是待导入的分组；name 为幂等键。
type importGroup struct {
	Name            string `json:"name"`
	TokenQuotaRules string `json:"token_quota_rules"`
}

// importUser 是待导入的用户；group 按名字引用（可指向库中已有分组）。
// 导入的用户不设置邮箱与密码（也不生成访问 token）；管理员需先通过
// PUT /admin/users/{id} 设置登录凭据，之后本人才能登录并自助创建 token。
type importUser struct {
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Role        string `json:"role"`
	Group       string `json:"group"`
}

// importCredential 是待导入的上游凭据；name 为幂等键。
// secrets 沿用 `/admin/credentials` 的多密钥项契约（key/value/location），不做简化。
type importCredential struct {
	Name        string             `json:"name"`
	Description string             `json:"description"`
	Secrets     []model.SecretItem `json:"secrets"`
	Enabled     *bool              `json:"enabled"`
}

// importProviderModel 是待导入的上游模型（供应商 + 单密钥 + 单上游模型）；
// (provider, model_id) 为幂等键，credential 按凭据**名**引用（可指向库中已有凭据）。
// 上游密钥只经凭据引用，模型行本身不再保存任何密钥。
type importProviderModel struct {
	Provider      string   `json:"provider"`
	ModelID       string   `json:"model_id"`
	ModelName     string   `json:"model_name"`
	URL           string   `json:"url"`
	Credential    string   `json:"credential"`
	ProtocolTypes []string `json:"protocol_types"`
	QuotaDay      *int     `json:"quota_day"`
	Enabled       *bool    `json:"enabled"`
	// 以下四项为可选能力声明（与 POST /admin/provider-models 同一校验口径）；省略表示不配置。
	ContextWindow   *int      `json:"context_window"`
	MaxOutputTokens *int      `json:"max_output_tokens"`
	SupportsImage   *bool     `json:"supports_image"`
	EffortLevels    *[]string `json:"effort_levels"`
	// CompatOptions 模型级兼容选项（与 POST /admin/provider-models 同一校验口径）；省略表示不配置。
	CompatOptions *json.RawMessage `json:"compat_options"`
}

// importServiceModel 是待导入的下游对外模型；name_key（name 归一化）为幂等键。
type importServiceModel struct {
	Name                    string    `json:"name"`
	DisplayName             string    `json:"display_name"`
	Description             string    `json:"description"`
	Enabled                 *bool     `json:"enabled"`
	RoutingStrategy         string    `json:"routing_strategy"`
	RoutingStrategyArgs     string    `json:"routing_strategy_args"`
	ClassificationFrequency string    `json:"classification_frequency"`
	ContextWindow           *int      `json:"context_window"`
	MaxOutputTokens         *int      `json:"max_output_tokens"`
	SupportsImage           *bool     `json:"supports_image"`
	EffortLevels            *[]string `json:"effort_levels"`
	Aliases                 []string  `json:"aliases"`
}

// importTarget 是待导入的关联边；三元组 (service_model, provider, model_id)
// 为幂等键（service_model 按下游名引用、上游按 (provider, model_id) 引用）。
type importTarget struct {
	ServiceModel string `json:"service_model"`
	Provider     string `json:"provider"`
	ModelID      string `json:"model_id"`
	Priority     int    `json:"priority"`
	Tier         string `json:"tier"`
	Enabled      *bool  `json:"enabled"`
}

// importKey 是待导入的数据面密钥；token 为明文（哈希后比对幂等键），user/group 按名字引用，
// 下游名（ai_model 的 down 行）按名字引用（只表达可见性，路由由下游名的关联边决定）。
type importKey struct {
	Name          string   `json:"name"`
	User          string   `json:"user"`
	Group         string   `json:"group"`
	MaxTokens     int      `json:"max_tokens"`
	Token         string   `json:"token"`
	ServiceModels []string `json:"service_models"` // renamed:asserts-absence
}

// importSummary 是导入结果的计数汇总。
type importSummary struct {
	Created int `json:"created"`
	Skipped int `json:"skipped"`
	Errors  int `json:"errors"`
}

// importDetail 是单条导入条目的结果明细。
// ref 只承载非敏感标识（名字 / provider+model_id / token 展示前缀），绝不回显 token 明文。
type importDetail struct {
	Kind    string `json:"kind"`
	Ref     string `json:"ref"`
	Action  string `json:"action"`
	Message string `json:"message,omitempty"`
}

// importResponse 是 `POST /admin/import` 的响应体。
type importResponse struct {
	DryRun  bool           `json:"dry_run"`
	Summary importSummary  `json:"summary"`
	Details []importDetail `json:"details"`
}

// importRun 承载一次导入的进度：既有实体的解析表 + 逐条结果。
// 同一份 payload 内重复出现的幂等键按「已存在」处理（第二次记为 skipped）。
type importRun struct {
	ctx    context.Context
	store  *model.Store
	dryRun bool
	// quotaUnit 是本次导入开始时的全局预算计量单位（已按缺省回退 token），
	// 导入的分组规则统一按该单位校验。
	quotaUnit string

	summary importSummary
	details []importDetail

	groupIDs             map[string]uint          // 分组名 → ID
	userIDs              map[string]uint          // 用户名 → ID
	credentialIDs        map[string]uint          // 凭据名 → ID
	providerModelIDs     map[string]uint          // provider/model_id → ID（上游模型幂等键）
	providerModelKeys    map[uint]string          // ID → provider/model_id（关联边幂等键的反查表）
	serviceModelIDs      map[string]uint          // name_key → ID（下游名幂等键与引用解析表）
	targetKeys           map[string]struct{}      // 关联边幂等键
	derivedServiceModels map[string]struct{}      // 本次由策略规则派生候选边的下游名 name_key
	keyHashes            map[string]struct{}      // 密钥 token 哈希
	autoServiceModels    map[string]model.AIModel // auto_key → 既有自动路由实例（dry-run 预览）
	newProviderGroups    []importNewProviderGroup // 本次新建的上游模型组（延迟 ensure）
}

// importNewProviderGroup 记录本次导入新建的上游模型组：显式 service-models / targets
// 处理完成后按组 ensure 其自动路由实例与候选边。
type importNewProviderGroup struct {
	provider    string
	modelID     string
	providerKey string // importProviderModelKey(provider, modelID)
}

// importPlannedServiceModel 记录 dry-run 已计划但尚未落库的下游模型名与别名。
type importPlannedServiceModel struct {
	nameKey string
	aliases []string
}

// importServiceModelConflict 构造与 model 层同口径的冲突错误（哨兵后缀由
// cleanServiceModelConflict 清洗），让 payload 内部冲突与真实导入的明细文案一致。
func importServiceModelConflict(format string, args ...any) error {
	return fmt.Errorf("%s: %w", fmt.Sprintf(format, args...), model.ErrServiceModelConflict)
}

// plannedServiceModelAliasConflicts 对本次 dry-run 已计划的行做与
// checkServiceModelAliasConflictsTx 同口径的命名空间校验：规范名撞已计划别名、
// 别名撞自身规范名/已计划规范名/已计划别名。
func plannedServiceModelAliasConflicts(
	planned []importPlannedServiceModel, nameKey string, aliases []string,
) error {
	names := make(map[string]bool, len(planned))
	existing := make(map[string]bool)
	for _, row := range planned {
		names[row.nameKey] = true
		for _, alias := range row.aliases {
			existing[model.NormalizeServiceModelName(alias)] = true
		}
	}
	if existing[nameKey] {
		return importServiceModelConflict("name %q conflicts with an existing alias", nameKey)
	}
	for _, alias := range aliases {
		if key := model.NormalizeServiceModelName(alias); key == nameKey || names[key] || existing[key] {
			return importServiceModelConflict("alias %q conflicts with an existing service model or alias", alias)
		}
	}
	return nil
}

// handleImport 实现 `POST /admin/import`：一次性导入存量（分组/用户/凭据/上下游模型与边/密钥）。
//
// 语义要点：
//   - dry_run=true 只返回计划，不写库；
//   - 单条失败（引用缺失 / 非法字段 / 非法配额规则 / 非法策略配置）记入 details 并继续处理其余条目；
//   - 请求本身成功即返回 200，逐条结果在 body 的 summary/details 中；
//   - token 明文只用于计算哈希与展示前缀，不落库、不回显、不写日志；凭据明文同理。
func handleImport(store *model.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req importRequest
		if err := httpx.DecodeJSON(r, &req); err != nil {
			httpx.WriteError(w, http.StatusBadRequest, err.Error())
			return
		}
		run, err := newImportRun(r.Context(), store, req.DryRun)
		if err != nil {
			writeInternalError(w, err)
			return
		}
		run.importGroups(req.UserGroups)
		run.importUsers(req.Users)
		run.importCredentials(req.Credentials)
		run.importProviderModels(req.ProviderModels)
		run.importServiceModels(req.ServiceModels, req.Targets)
		run.importTargets(req.Targets)
		run.importAutoServiceModels()
		run.importKeys(req.Keys)

		details := run.details
		if details == nil {
			details = []importDetail{}
		}
		if req.DryRun {
			// 预演只返回计划，不写库，也不落审计行。
			skipAudit(r)
		} else {
			refs, truncated := importAuditCreatedRefs(run.details)
			changes := []auditChange{
				{Field: "created", Before: nil, After: run.summary.Created},
				{Field: "skipped", Before: nil, After: run.summary.Skipped},
				{Field: "errors", Before: nil, After: run.summary.Errors},
				{Field: "created_refs", Before: nil, After: refs},
			}
			if truncated {
				changes = append(changes, auditChange{Field: "created_refs_truncated", Before: nil, After: true})
			}
			setAudit(r, auditActionImport, auditResourceImport, 0, "import", changes...)
		}
		httpx.WriteJSON(w, http.StatusOK, importResponse{
			DryRun:  req.DryRun,
			Summary: run.summary,
			Details: details,
		})
	}
}

// maxImportAuditRefs 是审计 changes 中新建实体标识列表的长度上限。
const maxImportAuditRefs = 50

// importAuditCreatedRefs 提取本次真实新建的实体标识（kind:ref），超限截断并由调用方标注。
func importAuditCreatedRefs(details []importDetail) ([]string, bool) {
	refs := make([]string, 0, len(details))
	truncated := false
	for _, detail := range details {
		if detail.Action != importActionCreated {
			continue
		}
		if len(refs) >= maxImportAuditRefs {
			truncated = true
			break
		}
		ref := detail.Ref
		if detail.Kind != "" {
			ref = detail.Kind + ":" + ref
		}
		refs = append(refs, truncateAuditField(ref))
	}
	return refs, truncated
}

// newImportRun 预载既有实体的幂等键（分组名 / 用户名 / 凭据名 / provider+model_id /
// name_key / 关联边幂等键 / token 哈希）。
func newImportRun(ctx context.Context, store *model.Store, dryRun bool) (*importRun, error) {
	quotaUnit, err := currentQuotaUnit(ctx, store)
	if err != nil {
		return nil, err
	}
	run := &importRun{
		ctx:                  ctx,
		store:                store,
		dryRun:               dryRun,
		quotaUnit:            quotaUnit,
		groupIDs:             map[string]uint{},
		userIDs:              map[string]uint{},
		credentialIDs:        map[string]uint{},
		providerModelIDs:     map[string]uint{},
		providerModelKeys:    map[uint]string{},
		serviceModelIDs:      map[string]uint{},
		targetKeys:           map[string]struct{}{},
		derivedServiceModels: map[string]struct{}{},
		keyHashes:            map[string]struct{}{},
		autoServiceModels:    map[string]model.AIModel{},
	}

	groups, err := store.ListGroups(ctx)
	if err != nil {
		return nil, err
	}
	for i := range groups {
		run.groupIDs[groups[i].Name] = groups[i].ID
	}

	users, err := store.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	for i := range users {
		run.userIDs[users[i].Username] = users[i].ID
	}

	credentials, err := store.ListCredentials(ctx)
	if err != nil {
		return nil, err
	}
	for i := range credentials {
		run.credentialIDs[credentials[i].Name] = credentials[i].ID
	}

	models, err := store.ListProviderModels(ctx)
	if err != nil {
		return nil, err
	}
	for i := range models {
		key := importProviderModelKey(models[i].Provider, models[i].ModelID)
		run.providerModelIDs[key] = models[i].ID
		run.providerModelKeys[models[i].ID] = key
	}

	serviceModels, err := store.ListServiceModels(ctx)
	if err != nil {
		return nil, err
	}
	for i := range serviceModels {
		run.serviceModelIDs[serviceModels[i].NameKey] = serviceModels[i].ID
		if routeDerivesCandidates(ctx, serviceModels[i].RoutingStrategy, serviceModels[i].RoutingStrategyArgs) {
			run.derivedServiceModels[serviceModels[i].NameKey] = struct{}{}
		}
		if serviceModels[i].AutoKey != nil {
			run.autoServiceModels[*serviceModels[i].AutoKey] = serviceModels[i]
		}
		edges, err := store.ListAIModelTargets(ctx, serviceModels[i].ID)
		if err != nil {
			return nil, err
		}
		for j := range edges {
			providerKey, ok := run.providerModelKeys[edges[j].UpstreamID]
			if !ok {
				// 上游行已不存在（历史脏边）：用 ID 兜底，至少保持本次导入内部自洽。
				providerKey = fmt.Sprintf("id:%d", edges[j].UpstreamID)
			}
			run.targetKeys[importTargetKey(
				serviceModels[i].NameKey, providerKey,
			)] = struct{}{}
		}
	}

	keys, err := store.ListAPIKeys(ctx)
	if err != nil {
		return nil, err
	}
	for i := range keys {
		if keys[i].ProxyTokenHash != "" {
			run.keyHashes[keys[i].ProxyTokenHash] = struct{}{}
		}
	}
	return run, nil
}

// record 记录一条结果明细并同步计数。
func (r *importRun) record(kind, ref, action, message string) {
	r.details = append(r.details, importDetail{Kind: kind, Ref: ref, Action: action, Message: message})
	switch action {
	case importActionCreated:
		r.summary.Created++
	case importActionSkipped:
		r.summary.Skipped++
	case importActionError:
		r.summary.Errors++
	}
}

func (r *importRun) importGroups(items []importGroup) {
	for _, item := range items {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			r.record(importKindGroup, "", importActionError, "name is required")
			continue
		}
		if _, exists := r.groupIDs[name]; exists {
			r.record(importKindGroup, name, importActionSkipped, "group already exists")
			continue
		}
		rules, err := normalizeGroupRules(item.TokenQuotaRules, r.quotaUnit)
		if err != nil {
			r.record(importKindGroup, name, importActionError, err.Error())
			continue
		}
		if r.dryRun {
			r.groupIDs[name] = 0 // 预演占位：仅用于后续引用可解析
			r.record(importKindGroup, name, importActionCreated, "")
			continue
		}
		g := &model.Group{Name: name, TokenQuotaRules: rules}
		if err := r.store.CreateGroup(r.ctx, g); err != nil {
			r.record(importKindGroup, name, importActionError, err.Error())
			continue
		}
		r.groupIDs[name] = g.ID
		r.record(importKindGroup, name, importActionCreated, "")
	}
}

func (r *importRun) importUsers(items []importUser) {
	for _, item := range items {
		name := strings.TrimSpace(item.Username)
		if name == "" {
			r.record(importKindUser, "", importActionError, "name is required")
			continue
		}
		if _, exists := r.userIDs[name]; exists {
			r.record(importKindUser, name, importActionSkipped, "user already exists")
			continue
		}
		role := strings.TrimSpace(item.Role)
		if role == "" {
			role = model.RoleUser
		}
		if !validRole(role) {
			r.record(importKindUser, name, importActionError, invalidRoleMessage)
			continue
		}
		groupID, ok := r.resolveGroup(item.Group)
		if !ok {
			r.record(importKindUser, name, importActionError, "group not found: "+strings.TrimSpace(item.Group))
			continue
		}
		if r.dryRun {
			r.userIDs[name] = 0
			r.record(importKindUser, name, importActionCreated, "")
			continue
		}
		u := &model.User{
			Username:    name,
			DisplayName: strings.TrimSpace(item.DisplayName),
			Role:        role,
			GroupID:     groupID,
			Enabled:     true,
		}
		if err := r.store.CreateUser(r.ctx, u); err != nil {
			r.record(importKindUser, name, importActionError, err.Error())
			continue
		}
		r.userIDs[name] = u.ID
		r.record(importKindUser, name, importActionCreated, "")
	}
}

// importCredentials 导入上游凭据：name 为幂等键，secrets 沿用多密钥项契约（原样校验与加密落库）。
func (r *importRun) importCredentials(items []importCredential) {
	for _, item := range items {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			r.record(importKindCredential, "", importActionError, "name is required")
			continue
		}
		if _, exists := r.credentialIDs[name]; exists {
			r.record(importKindCredential, name, importActionSkipped, "credential already exists")
			continue
		}
		secrets, err := normalizeSecrets(item.Secrets)
		if err != nil {
			r.record(importKindCredential, name, importActionError, err.Error())
			continue
		}
		if r.dryRun {
			r.credentialIDs[name] = 0
			r.record(importKindCredential, name, importActionCreated, "")
			continue
		}
		c := &model.Credential{
			Name:        name,
			Description: strings.TrimSpace(item.Description),
			Enabled:     true,
		}
		if err := c.SetSecrets(secrets); err != nil {
			r.record(importKindCredential, name, importActionError, err.Error())
			continue
		}
		if err := r.store.CreateCredential(r.ctx, c); err != nil {
			r.record(importKindCredential, name, importActionError, err.Error())
			continue
		}
		// enabled 带 default 标签，显式 false 在 INSERT 时会被 GORM 跳过，创建后补一次定向更新。
		if item.Enabled != nil && !*item.Enabled {
			updated, err := r.store.UpdateCredential(r.ctx, c.ID, map[string]any{"enabled": false})
			if err != nil {
				r.record(importKindCredential, name, importActionError, err.Error())
				continue
			}
			c = updated
		}
		r.credentialIDs[name] = c.ID
		r.record(importKindCredential, name, importActionCreated, "")
	}
}

func (r *importRun) importProviderModels(items []importProviderModel) {
	for _, item := range items {
		modelID := strings.TrimSpace(item.ModelID)
		provider := strings.TrimSpace(item.Provider)
		ref := importModelRef(provider, modelID)
		if modelID == "" {
			r.record(importKindProviderModel, ref, importActionError, "model_id is required")
			continue
		}
		key := importProviderModelKey(provider, modelID)
		if _, exists := r.providerModelIDs[key]; exists {
			r.record(importKindProviderModel, ref, importActionSkipped, "model already exists")
			continue
		}
		// 复用模型创建的纯字段校验（url / protocol_types / 能力声明 / effort_levels 同口径）。
		protocols, protocolMsg := normalizeModelProtocols(item.ProtocolTypes)
		if protocolMsg != "" {
			r.record(importKindProviderModel, ref, importActionError, protocolMsg)
			continue
		}
		if msg := validateModelCreate(&modelCreateRequest{
			ModelID: modelID, URL: item.URL, ProtocolTypes: item.ProtocolTypes,
			ContextWindow: item.ContextWindow, MaxOutputTokens: item.MaxOutputTokens,
			EffortLevels: item.EffortLevels,
		}); msg != "" {
			r.record(importKindProviderModel, ref, importActionError, msg)
			continue
		}
		compat, _, err := resolveCompatOptions(item.CompatOptions)
		if err != nil {
			r.record(importKindProviderModel, ref, importActionError, err.Error())
			continue
		}
		credentialID, ok := r.resolveCredential(item.Credential)
		if !ok {
			r.record(importKindProviderModel, ref, importActionError,
				"credential not found: "+strings.TrimSpace(item.Credential))
			continue
		}
		billingMode, msg := resolveBillingMode(protocols[0], "")
		if msg != "" {
			r.record(importKindProviderModel, ref, importActionError, msg)
			continue
		}
		m := &model.AIModel{
			ModelType:     model.AIModelKindUp,
			Provider:      provider,
			ModelID:       modelID,
			ModelName:     item.ModelName,
			URL:           item.URL,
			CredentialID:  credentialID,
			Protocols:     protocols,
			BillingMode:   billingMode,
			CompatOptions: compat,
			QuotaDay:      -1,
			Enabled:       true,
		}
		if item.QuotaDay != nil {
			m.QuotaDay = *item.QuotaDay
		}
		if item.Enabled != nil {
			m.Enabled = *item.Enabled
		}
		if item.ContextWindow != nil {
			m.ContextWindow = *item.ContextWindow
		}
		if item.MaxOutputTokens != nil {
			m.MaxOutputTokens = *item.MaxOutputTokens
		}
		if item.SupportsImage != nil {
			m.SupportsImage = *item.SupportsImage
		}
		if item.EffortLevels != nil {
			m.EffortLevels = model.JoinEffortLevels(*item.EffortLevels)
		}
		if r.dryRun {
			r.providerModelIDs[key] = 0
			r.newProviderGroups = append(r.newProviderGroups, importNewProviderGroup{
				provider: provider, modelID: modelID, providerKey: key,
			})
			r.record(importKindProviderModel, ref, importActionCreated, "")
			continue
		}
		if err := r.store.CreateProviderModel(r.ctx, m); err != nil {
			r.record(importKindProviderModel, ref, importActionError, err.Error())
			continue
		}
		// 带 default 标签的零值字段在 INSERT 时会被 GORM 跳过，显式零值需补一次定向更新。
		if patch := importModelZeroPatch(item); len(patch) > 0 {
			updated, err := r.store.UpdateProviderModel(r.ctx, m.ID, patch)
			if err != nil {
				r.record(importKindProviderModel, ref, importActionError, err.Error())
				continue
			}
			m = updated
		}
		r.providerModelIDs[key] = m.ID
		r.newProviderGroups = append(r.newProviderGroups, importNewProviderGroup{
			provider: provider, modelID: modelID, providerKey: key,
		})
		r.record(importKindProviderModel, ref, importActionCreated, "")
	}
}

// importAutoServiceModels 为本次新建的上游模型组延迟 ensure 自动路由实例（在显式
// service-models / targets 之后执行，显式同名实例优先：冲突按 skipped 告警且不接管、不挂边）。
func (r *importRun) importAutoServiceModels() {
	for _, g := range r.newProviderGroups {
		if r.dryRun {
			r.previewAutoServiceModel(g)
			continue
		}
		r.ensureAutoServiceModel(g)
	}
}

// ensureAutoServiceModel 真实模式：按上游模型组 ensure 并记录自动创建的实例/候选边。
// 单组失败只记该组 error，不影响其余条目。
func (r *importRun) ensureAutoServiceModel(g importNewProviderGroup) {
	autoName := model.AutoServiceModelName(g.provider, g.modelID)
	res, err := r.store.EnsureAutoServiceModelForGroup(r.ctx, g.provider, g.modelID)
	if err != nil {
		r.record(importKindServiceModel, autoName, importActionError, err.Error())
		return
	}
	if res.Skipped {
		r.record(importKindServiceModel, autoName, importActionSkipped, autoServiceModelSkipMessage)
		return
	}
	svc := res.ServiceModel
	if svc == nil {
		r.record(importKindServiceModel, autoName, importActionError, "auto service model result missing")
		return
	}
	r.recordAutoServiceModel(svc, res.Created)
	nameKey := svc.NameKey
	if nameKey == "" {
		nameKey = model.NormalizeServiceModelName(svc.Name)
	}
	targetRef := importTargetRef(svc.Name, importModelRef(g.provider, g.modelID))
	for range res.CreatedTargets {
		r.recordAutoTarget(nameKey, g.providerKey, targetRef)
	}
}

// previewAutoServiceModel 预演模式：只读计算自动创建明细，叠加本次导入已计划的路由实例
// 与关联边，不写库。
func (r *importRun) previewAutoServiceModel(g importNewProviderGroup) {
	autoName := model.AutoServiceModelName(g.provider, g.modelID)
	autoKey := model.AutoServiceModelKey(g.provider, g.modelID)
	res, err := r.store.PreviewAutoEnsure(r.ctx, g.provider, g.modelID)
	if err != nil && !model.IsNotFound(err) {
		r.record(importKindServiceModel, autoName, importActionError, err.Error())
		return
	}
	if model.IsNotFound(err) {
		// 本组上游模型只在本次 dry_run 中计划新建（尚未落库）：按 auto_key / name_key 与
		// 本次已计划的路由实例补出 ensure 预期（与 ensureAutoServiceModelsTx 同口径）。
		if sm, ok := r.autoServiceModels[autoKey]; ok {
			res = model.AutoEnsureResult{ServiceModel: &sm}
		} else if _, taken := r.serviceModelIDs[model.NormalizeServiceModelName(autoName)]; taken {
			res = model.AutoEnsureResult{Skipped: true}
		} else {
			res = model.AutoEnsureResult{Created: true}
		}
	}
	if res.Skipped {
		r.record(importKindServiceModel, autoName, importActionSkipped, autoServiceModelSkipMessage)
		return
	}
	svcName := autoName
	svcNameKey := model.NormalizeServiceModelName(autoName)
	if res.ServiceModel != nil {
		svcName = res.ServiceModel.Name
		svcNameKey = res.ServiceModel.NameKey
		if svcNameKey == "" {
			svcNameKey = model.NormalizeServiceModelName(svcName)
		}
	}
	if res.Created {
		r.record(importKindServiceModel, svcName, importActionCreated, "")
		r.serviceModelIDs[svcNameKey] = 0
	} else if res.ServiceModel != nil {
		r.serviceModelIDs[svcNameKey] = res.ServiceModel.ID
	}
	if res.Created || res.ServiceModel != nil {
		r.recordAutoTarget(
			svcNameKey, g.providerKey,
			importTargetRef(svcName, importModelRef(g.provider, g.modelID)),
		)
	}
}

// recordAutoServiceModel 记录自动路由实例的 created 明细并登记引用解析表。
func (r *importRun) recordAutoServiceModel(svc *model.AIModel, created bool) {
	nameKey := svc.NameKey
	if nameKey == "" {
		nameKey = model.NormalizeServiceModelName(svc.Name)
	}
	r.serviceModelIDs[nameKey] = svc.ID
	if created {
		r.record(importKindServiceModel, svc.Name, importActionCreated, "")
	}
}

// recordAutoTarget 记录自动候选边（预演/真实均以 created 计入计划或结果），并更新幂等键表。
// providerModelID 身份统一用模型组的 (provider, model_id)（组内变体共享同一身份）。
func (r *importRun) recordAutoTarget(nameKey, providerKey, ref string) {
	key := importTargetKey(nameKey, providerKey)
	if _, exists := r.targetKeys[key]; exists {
		return
	}
	r.targetKeys[key] = struct{}{}
	r.record(importKindTarget, ref, importActionCreated, "")
}

// importPlannedTargets 按下游名归一化键索引本次导入请求声明的关联边，
// 供保存路由时按「最终目标集合」校验层级引用与默认模型（dry-run 与真实执行共用）。
func (r *importRun) importPlannedTargets(
	items []importServiceModel, targets []importTarget,
) map[string][]model.AIModelTarget {
	names := make(map[string]struct{}, len(items))
	for _, item := range items {
		names[model.NormalizeServiceModelName(strings.TrimSpace(item.Name))] = struct{}{}
	}
	out := make(map[string][]model.AIModelTarget)
	for _, item := range targets {
		nameKey := model.NormalizeServiceModelName(strings.TrimSpace(item.ServiceModel))
		if _, ok := names[nameKey]; !ok {
			continue
		}
		enabled := true
		if item.Enabled != nil {
			enabled = *item.Enabled
		}
		providerKey := importProviderModelKey(strings.TrimSpace(item.Provider), strings.TrimSpace(item.ModelID))
		upstreamID, ok := r.providerModelIDs[providerKey]
		if !ok {
			// 上游引用缺失的边会在 target 条目上单独报错，不参与路由聚合校验。
			continue
		}
		out[nameKey] = append(out[nameKey], model.AIModelTarget{
			// 关联边尚未落库，ID 以 0 占位；校验文案里的 id 仅用于定位。
			UpstreamID: upstreamID,
			Tier:       strings.TrimSpace(item.Tier),
			Enabled:    enabled,
		})
	}
	return out
}

func (r *importRun) importServiceModels(items []importServiceModel, targets []importTarget) {
	plannedTargets := r.importPlannedTargets(items, targets)
	// dry-run 已计划的行：与库内既有命名空间同样参与本次 payload 的冲突校验。
	var planned []importPlannedServiceModel
	for _, item := range items {
		name := strings.TrimSpace(item.Name)
		nameKey := model.NormalizeServiceModelName(name)
		if nameKey == "" {
			r.record(importKindServiceModel, "", importActionError, "name is required")
			continue
		}
		if _, exists := r.serviceModelIDs[nameKey]; exists {
			r.record(importKindServiceModel, name, importActionSkipped, "service model already exists")
			continue
		}
		m := &model.AIModel{
			ModelType:               model.AIModelKindDown,
			Name:                    name,
			DisplayName:             strings.TrimSpace(item.DisplayName),
			Description:             strings.TrimSpace(item.Description),
			Enabled:                 true,
			RoutingStrategy:         strings.TrimSpace(item.RoutingStrategy),
			RoutingStrategyArgs:     item.RoutingStrategyArgs,
			ClassificationFrequency: strings.TrimSpace(item.ClassificationFrequency),
			Aliases:                 model.EncodeServiceModelAliases(item.Aliases),
		}
		if item.Enabled != nil {
			m.Enabled = *item.Enabled
		}
		if item.ContextWindow != nil {
			m.ContextWindow = *item.ContextWindow
		}
		if item.MaxOutputTokens != nil {
			m.MaxOutputTokens = *item.MaxOutputTokens
		}
		if item.SupportsImage != nil {
			m.SupportsImage = *item.SupportsImage
		}
		if item.EffortLevels != nil {
			if msg := model.ValidateEffortLevels(*item.EffortLevels); msg != "" {
				r.record(importKindServiceModel, name, importActionError, msg)
				continue
			}
			m.EffortLevels = model.JoinEffortLevels(*item.EffortLevels)
		}
		// 与 POST /admin/service-models 同一校验口径（含策略语义校验与配置规范化）。
		if msg := applyServiceModelValidation(r.ctx, m); msg != "" {
			r.record(importKindServiceModel, name, importActionError, msg)
			continue
		}
		derivedIDs, derived, deriveMsg, err := deriveStrategyTargets(
			r.ctx, r.store, 0, m.RoutingStrategy, m.RoutingStrategyArgs)
		if err != nil {
			r.record(importKindServiceModel, name, importActionError, err.Error())
			continue
		}
		if deriveMsg != "" {
			r.record(importKindServiceModel, name, importActionError, deriveMsg)
			continue
		}
		// 配置了 tiers 的决策路由：按最终目标集合校验层级引用与默认模型。
		if msg := validateDecisionRouteTargetsList(m.RoutingStrategyArgs, plannedTargets[nameKey]); msg != "" {
			r.record(importKindServiceModel, name, importActionError, msg)
			continue
		}
		if r.dryRun {
			aliases := model.ParseServiceModelAliases(m.Aliases)
			if err := r.store.CheckServiceModelAliasConflicts(r.ctx, 0, nameKey, aliases); err != nil {
				r.record(importKindServiceModel, name, importActionError, cleanServiceModelConflict(err))
				continue
			}
			if err := plannedServiceModelAliasConflicts(planned, nameKey, aliases); err != nil {
				r.record(importKindServiceModel, name, importActionError, cleanServiceModelConflict(err))
				continue
			}
			r.serviceModelIDs[nameKey] = 0
			if derived {
				r.derivedServiceModels[nameKey] = struct{}{}
			}
			planned = append(planned, importPlannedServiceModel{nameKey: nameKey, aliases: aliases})
			r.record(importKindServiceModel, name, importActionCreated, "")
			continue
		}
		if err := r.store.CreateServiceModel(r.ctx, m); err != nil {
			r.record(importKindServiceModel, name, importActionError, cleanServiceModelConflict(err))
			continue
		}
		if derived {
			if err := r.store.SyncAIModelTargets(r.ctx, m.ID, derivedIDs); err != nil {
				r.record(importKindServiceModel, name, importActionError, err.Error())
				continue
			}
			r.derivedServiceModels[nameKey] = struct{}{}
		}
		r.serviceModelIDs[nameKey] = m.ID
		r.record(importKindServiceModel, name, importActionCreated, "")
	}
}

// routeDerivesCandidates 报告一个服务模型的策略配置是否属于派生策略（候选边由规则派生）。
// 导入时据此识别既有的 keyword 路由，其显式 targets 条目一律记为 skipped。
// 策略能力未装配（仅测试环境可能）或策略未知时视为非派生。
func routeDerivesCandidates(ctx context.Context, strategy, args string) bool {
	if routerStrategies == nil {
		return false
	}
	_, derived, err := routerStrategies.DeriveTargets(ctx, strategy, args)
	return err == nil && derived
}

func (r *importRun) importTargets(items []importTarget) {
	for _, item := range items {
		serviceName := strings.TrimSpace(item.ServiceModel)
		nameKey := model.NormalizeServiceModelName(serviceName)
		provider := strings.TrimSpace(item.Provider)
		modelID := strings.TrimSpace(item.ModelID)
		providerRef := importModelRef(provider, modelID)
		ref := importTargetRef(serviceName, providerRef)
		serviceModelID, ok := r.serviceModelIDs[nameKey]
		if !ok {
			r.record(importKindTarget, serviceName, importActionError,
				"service model not found: "+serviceName)
			continue
		}
		// 派生策略路由的目标由规则决定：先于上游存在性校验跳过，即使该上游不存在也不报错。
		if _, derived := r.derivedServiceModels[nameKey]; derived {
			r.record(importKindTarget, ref, importActionSkipped, derivedTargetSkipMessage)
			continue
		}
		providerKey := importProviderModelKey(provider, modelID)
		providerModelID, ok := r.providerModelIDs[providerKey]
		if !ok {
			r.record(importKindTarget, ref, importActionError,
				"provider model not found: "+providerRef)
			continue
		}
		tier := strings.TrimSpace(item.Tier)
		if utf8.RuneCountInString(tier) > maxTargetTierLength {
			r.record(importKindTarget, ref, importActionError, targetTierTooLongMsg)
			continue
		}
		key := importTargetKey(nameKey, providerKey)
		if _, exists := r.targetKeys[key]; exists {
			r.record(importKindTarget, ref, importActionSkipped, "target already exists")
			continue
		}
		r.targetKeys[key] = struct{}{}
		if r.dryRun {
			r.record(importKindTarget, ref, importActionCreated, "")
			continue
		}
		edge := &model.AIModelTarget{
			RouterID:   serviceModelID,
			UpstreamID: providerModelID,
			Priority:   item.Priority,
			Tier:       tier,
			Enabled:    true,
		}
		if item.Enabled != nil {
			edge.Enabled = *item.Enabled
		}
		if err := r.store.CreateAIModelTarget(r.ctx, edge); err != nil {
			// 回滚预登记：落库失败的行不应让后续同幂等键被误判为已存在。
			delete(r.targetKeys, key)
			r.record(importKindTarget, ref, importActionError, err.Error())
			continue
		}
		r.record(importKindTarget, ref, importActionCreated, "")
	}
}

func (r *importRun) importKeys(items []importKey) {
	for _, item := range items {
		token := strings.TrimSpace(item.Token)
		if token == "" {
			r.record(importKindKey, "", importActionError, "token is required")
			continue
		}
		// ref 只承载展示前缀（见 importTokenRef），绝不回显 token 明文。
		ref := importTokenRef(token)
		hash := model.HashToken(token)
		if _, exists := r.keyHashes[hash]; exists {
			r.record(importKindKey, ref, importActionSkipped, "key already exists")
			continue
		}
		userName := strings.TrimSpace(item.User)
		if userName == "" {
			r.record(importKindKey, ref, importActionError, "user is required")
			continue
		}
		userID, ok := r.userIDs[userName]
		if !ok {
			r.record(importKindKey, ref, importActionError, "user not found: "+userName)
			continue
		}
		groupID, ok := r.resolveGroup(item.Group)
		if !ok {
			r.record(importKindKey, ref, importActionError, "group not found: "+strings.TrimSpace(item.Group))
			continue
		}
		serviceModelIDs, err := r.resolveKeyServiceModels(item.ServiceModels)
		if err != nil {
			r.record(importKindKey, ref, importActionError, err.Error())
			continue
		}
		if r.dryRun {
			r.keyHashes[hash] = struct{}{}
			r.record(importKindKey, ref, importActionCreated, "")
			continue
		}
		key := &model.APIKey{
			Name:             item.Name,
			UserID:           userID,
			GroupID:          groupID,
			ProxyTokenHash:   hash,
			ProxyTokenPrefix: ref,
			MaxTokens:        item.MaxTokens,
			Enabled:          true,
		}
		if err := r.store.CreateAPIKeyWithServiceModels(r.ctx, key, serviceModelIDs); err != nil {
			r.record(importKindKey, ref, importActionError, err.Error())
			continue
		}
		r.keyHashes[hash] = struct{}{}
		r.record(importKindKey, ref, importActionCreated, "")
	}
}

// resolveGroup 按名字解析分组：空名字视为「不指定分组」（0, true）；
// 名字非空时必须在库中（或本次导入已计划）存在，否则返回 (0, false) 由调用方记为错误。
func (r *importRun) resolveGroup(name string) (uint, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, true
	}
	id, ok := r.groupIDs[name]
	return id, ok
}

// resolveCredential 按名字解析凭据：空名字视为「不引用凭据」（0, true）；
// 名字非空时必须在库中（或本次导入已计划）存在，否则返回 (0, false)。
func (r *importRun) resolveCredential(name string) (uint, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return 0, true
	}
	id, ok := r.credentialIDs[name]
	return id, ok
}

// resolveKeyServiceModels 把下游名引用解析为 ID 列表（保序）；任一引用缺失或重复即报错，
// 由调用方记为该密钥条目的错误——与 Store 侧绑定校验同口径，只是提前成更可读的文案。
func (r *importRun) resolveKeyServiceModels(names []string) ([]uint, error) {
	out := make([]uint, 0, len(names))
	// 去重按 name_key 而非 ID：dry_run 下本次新建的下游名还没有 ID（占位 0），
	// 按 ID 去重会把两个不同的下游名误判为重复绑定。
	seen := make(map[string]struct{}, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		nameKey := model.NormalizeServiceModelName(name)
		id, ok := r.serviceModelIDs[nameKey]
		if !ok {
			return nil, fmt.Errorf("service model not found: %s", name)
		}
		if _, dup := seen[nameKey]; dup {
			return nil, fmt.Errorf("duplicate service model binding: %s", name)
		}
		seen[nameKey] = struct{}{}
		out = append(out, id)
	}
	return out, nil
}

// importTokenRef 生成密钥条目的展示标识（details.ref）：
// 统一复用 DisplayTokenPrefix 的掩码口径（长串首 8 + … + 末 4；短串只回末 4），
// 绝不让 token 明文（或其大部分）出现在响应中。
func importTokenRef(token string) string {
	return model.DisplayTokenPrefix(token)
}

// importProviderModelKey 是上游模型的幂等键（provider + model_id）。
func importProviderModelKey(provider, modelID string) string {
	return provider + "\x00" + modelID
}

// importTargetKey 是关联边的幂等键（下游 name_key + 上游 (provider, model_id)）。
//
// 刻意用上游的**身份**而不是数值 ID：dry_run 下本次新建的上游行还没有 ID（占位 0），
// 用 ID 会把「同一下游名指向两个不同上游」的两条边误判为同一条。
func importTargetKey(nameKey, providerKey string) string {
	return fmt.Sprintf("%s\x00%s", nameKey, providerKey)
}

// importTargetRef 是人类可读的关联边标识（用于 details.ref）。
func importTargetRef(serviceName, providerRef string) string {
	return serviceName + "→" + providerRef
}

// importModelRef 是人类可读的上游模型标识（用于 details.ref）。
func importModelRef(provider, modelID string) string {
	switch {
	case provider == "":
		return modelID
	case modelID == "":
		return provider
	default:
		return provider + "/" + modelID
	}
}

// importModelZeroPatch 返回创建后需要补写的零值字段（见 importProviderModels 中说明）。
func importModelZeroPatch(item importProviderModel) map[string]any {
	patch := make(map[string]any)
	if item.Enabled != nil && !*item.Enabled {
		patch["enabled"] = false
	}
	if item.QuotaDay != nil && *item.QuotaDay == 0 {
		patch["quota_day"] = 0
	}
	return patch
}
