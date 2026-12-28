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

package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"gorm.io/gorm"
)

// ErrNameKeyTaken 表示归一化后的下游名已被占用。
var ErrNameKeyTaken = errors.New("service model name already taken")

// ErrServiceModelConflict 表示下游模型的规范名/别名与既有别名冲突。
var ErrServiceModelConflict = errors.New("service model alias conflict")

// serviceModelConflict 构造冲突错误：既可用 errors.Is 判定哨兵，也保留
// ValidationError 语义，让管理面沿用 IsValidationError → 400 的既有映射。
func serviceModelConflict(format string, args ...any) error {
	return fmt.Errorf("%w: %w", invalidInput(format, args...), ErrServiceModelConflict)
}

// ParseServiceModelAliases 解析别名存储值（JSON 字符串数组）。
// 空串、"[]" 与非法存储值一律返回非 nil 空切片，避免脏数据影响解析链路。
func ParseServiceModelAliases(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return []string{}
	}
	var aliases []string
	if err := json.Unmarshal([]byte(raw), &aliases); err != nil {
		return []string{}
	}
	// 不在此处 trim/丢弃空项：写入路径还要靠 NormalizeServiceModelAliases 报出非法别名。
	if aliases == nil {
		return []string{}
	}
	return aliases
}

// NormalizeServiceModelAliases trim 并校验别名，保持输入顺序。
// 空项、超过名称上限（191 rune）与归一化后重复一律返回校验错误。
func NormalizeServiceModelAliases(raw []string) ([]string, error) {
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, alias := range raw {
		alias = strings.TrimSpace(alias)
		if alias == "" {
			return nil, invalidInput("service model alias must not be empty")
		}
		key := NormalizeServiceModelName(alias)
		if utf8.RuneCountInString(alias) > serviceModelNameMaxRunes ||
			utf8.RuneCountInString(key) > serviceModelNameMaxRunes {
			return nil, invalidInput("service model alias %q exceeds %d runes", alias, serviceModelNameMaxRunes)
		}
		if seen[key] {
			return nil, invalidInput("duplicate service model alias %q", alias)
		}
		seen[key] = true
		out = append(out, alias)
	}
	return out, nil
}

// EncodeServiceModelAliases 把别名切片编码为存储值；空切片存成空串（与零值一致）。
func EncodeServiceModelAliases(aliases []string) string {
	if len(aliases) == 0 {
		return ""
	}
	b, err := json.Marshal(aliases)
	if err != nil {
		// []string 的 JSON 编码不会失败，异常时按未配置处理。
		return ""
	}
	return string(b)
}

// fieldsUint 读取更新字段里的非负整数，兼容 JSON 解码常见的 float64/int 与数字字符串；
// 非法类型、负数、非整数与越界值明确报错。
func fieldsUint(v any, key string) (uint, error) {
	var n uint64
	switch x := v.(type) {
	case uint:
		n = uint64(x)
	case uint64:
		n = x
	case int:
		if x < 0 {
			return 0, invalidInput("%s must be >= 0", key)
		}
		n = uint64(x)
	case int64:
		if x < 0 {
			return 0, invalidInput("%s must be >= 0", key)
		}
		n = uint64(x)
	case float64:
		if x < 0 || x != math.Trunc(x) || x >= float64(^uint64(0)) {
			return 0, invalidInput("invalid %s: expected a non-negative integer, got %v", key, x)
		}
		n = uint64(x)
	case string:
		u, err := strconv.ParseUint(strings.TrimSpace(x), 10, strconv.IntSize)
		if err != nil {
			return 0, invalidInput("invalid %s %q", key, x)
		}
		return uint(u), nil
	default:
		return 0, invalidInput("invalid %s: expected unsigned integer, got %T", key, v)
	}
	if uint64(uint(n)) != n {
		return 0, invalidInput("%s is out of range", key)
	}
	return uint(n), nil
}

// NormalizeServiceModelName 归一化下游名：小写、trim、'/' 与 ':' 等价 '-'。
// 与 name_key 的唯一性口径、数据面匹配口径完全一致。
func NormalizeServiceModelName(name string) string {
	return normalizeModelKey(name)
}

// copyUpdateFields 复制更新字段，避免把派生列写回调用方的 map。
func copyUpdateFields(fields map[string]any) map[string]any {
	out := make(map[string]any, len(fields)+1)
	for k, v := range fields {
		out[k] = v
	}
	return out
}

// fieldsString 读取更新字段里的字符串；非字符串明确报错，不静默丢弃。
func fieldsString(v any, key string) (string, error) {
	s, ok := v.(string)
	if !ok {
		return "", invalidInput("invalid %s: expected string, got %T", key, v)
	}
	return s, nil
}

// CreateServiceModel 创建下游模型并生成 name_key；归一化撞名返回 ErrNameKeyTaken，
// 别名与规范名/别名命名空间冲突返回 ErrServiceModelConflict。
func (s *Store) CreateServiceModel(ctx context.Context, m *AIModel) error {
	m.NameKey = NormalizeServiceModelName(m.Name)
	if m.NameKey == "" {
		return invalidInput("service model name is required")
	}
	aliases, err := NormalizeServiceModelAliases(ParseServiceModelAliases(m.Aliases))
	if err != nil {
		return err
	}
	m.Aliases = EncodeServiceModelAliases(aliases)
	// 下游模型在单表里以 model_type='down' 落库：这是 checkNameKeyUnique 的过滤依据，
	// 也是数据面区分 up/down 的唯一判据。
	m.ModelType = AIModelKindDown
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := checkNameKeyUniqueTx(tx, 0, m.NameKey); err != nil {
			return err
		}
		if err := checkServiceModelAliasConflictsTx(tx, 0, m.NameKey, aliases); err != nil {
			return err
		}
		if err := tx.Create(m).Error; err != nil {
			if IsDuplicated(err) {
				return ErrNameKeyTaken
			}
			return fmt.Errorf("create service model: %w", err)
		}
		return nil
	})
}

// checkNameKeyUnique 校验 name_key 未被其他下游模型占用（自身除外）。
//
// 只比较 down 行：合并后 up 行的 name_key 恒为空串，不加 model_type 过滤会把所有 up 行
// 算成「同名占用」，任何创建都会撞名。库级唯一索引 uk_ai_model_active_name_key 已兜底并发
// 竞争；这条检查用于在写入前返回友好的 ErrNameKeyTaken，所有写 down 行的路径都应保留它。
func (s *Store) checkNameKeyUnique(ctx context.Context, selfID uint, nameKey string) error {
	return checkNameKeyUniqueTx(s.db.WithContext(ctx), selfID, nameKey)
}

// checkNameKeyUniqueTx 与 checkNameKeyUnique 同口径，但跑在调用方的事务里：
// 自动路由实例的写入路径需要与同一事务内的其他写操作共享锁与快照。
func checkNameKeyUniqueTx(tx *gorm.DB, selfID uint, nameKey string) error {
	var n int64
	q := tx.Model(&AIModel{}).
		Where("name_key = ? AND model_type = ?", nameKey, AIModelKindDown)
	if selfID != 0 {
		q = q.Where("id <> ?", selfID)
	}
	if err := q.Count(&n).Error; err != nil {
		return fmt.Errorf("check service model name: %w", err)
	}
	if n > 0 {
		return ErrNameKeyTaken
	}
	return nil
}

// ErrNotDownstreamModel 表示命中的 ai_model 行不是下游模型（up 行）。
// 管理面据此把「种类不符」映射成 404（资源不在该视图里），而不是 500。
var ErrNotDownstreamModel = errors.New("not a downstream model")

// GetServiceModel 按 ID 读取下游模型；命中的行不是 down 行时返回 ErrNotDownstreamModel。
func (s *Store) GetServiceModel(ctx context.Context, id uint) (*AIModel, error) {
	var m AIModel
	if err := s.db.WithContext(ctx).First(&m, id).Error; err != nil {
		return nil, err
	}
	if !m.IsDown() {
		return nil, ErrNotDownstreamModel
	}
	return &m, nil
}

// GetServiceModelByNameKey 按归一化后的名字精确匹配下游模型（只匹配 down 行：
// up 行的 name_key 恒为空串，不过滤会把任意空名请求命中到 up 行）。
func (s *Store) GetServiceModelByNameKey(ctx context.Context, nameKey string) (*AIModel, error) {
	var m AIModel
	if err := s.db.WithContext(ctx).
		Where("name_key = ? AND model_type = ?", NormalizeServiceModelName(nameKey), AIModelKindDown).
		First(&m).Error; err != nil {
		return nil, err
	}
	return &m, nil
}

// serviceModelAliasRow 是别名匹配阶段只加载的轻量行（避免热路径全行扫描）。
type serviceModelAliasRow struct {
	ID      uint
	Aliases string
}

// GetServiceModelByAlias 按归一化别名匹配未软删的 down 行；不过滤 enabled，
// 停用语义由调用方 LookupServiceModel 沿用既有 !Enabled → ErrUnknownModel 检查。
// 两段查询：先只取 id/aliases 定位第一条命中，再按 ID 取整行；
// 未命中返回 gorm.ErrRecordNotFound。
func (s *Store) GetServiceModelByAlias(ctx context.Context, alias string) (*AIModel, error) {
	want := NormalizeServiceModelName(alias)
	if want == "" {
		return nil, gorm.ErrRecordNotFound
	}
	var rows []serviceModelAliasRow
	if err := s.db.WithContext(ctx).Model(&AIModel{}).
		Select("id", "aliases").
		Where("model_type = ? AND aliases <> ?", AIModelKindDown, "").
		Order("id ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list service models by alias: %w", err)
	}
	var id uint
	for i := range rows {
		for _, stored := range ParseServiceModelAliases(rows[i].Aliases) {
			if NormalizeServiceModelName(stored) == want {
				id = rows[i].ID
				break
			}
		}
		if id != 0 {
			break
		}
	}
	if id == 0 {
		return nil, gorm.ErrRecordNotFound
	}
	var m AIModel
	if err := s.db.WithContext(ctx).
		Where("id = ? AND model_type = ?", id, AIModelKindDown).
		First(&m).Error; err != nil {
		return nil, err
	}
	return &m, nil
}

// CheckServiceModelAliasConflicts 只读校验规范名与别名是否撞库中既有命名空间
// （selfID=0 表示不排除任何行），供导入 dry-run 复用写路径的同一口径。
func (s *Store) CheckServiceModelAliasConflicts(
	ctx context.Context, selfID uint, nameKey string, aliases []string,
) error {
	return checkServiceModelAliasConflictsTx(s.db.WithContext(ctx), selfID, nameKey, aliases)
}

// checkServiceModelAliasConflictsTx 在调用方的事务内校验规范名与别名共用命名空间。
//
// 覆盖：规范名撞其他行别名；每个别名撞自身规范名、其他行 name_key 或其他行别名。
// 口径与 checkNameKeyUniqueTx 一致：所有未软删的 down 行（含 enabled=false）都参与。
func checkServiceModelAliasConflictsTx(tx *gorm.DB, selfID uint, nameKey string, aliases []string) error {
	q := tx.Model(&AIModel{}).Where("model_type = ?", AIModelKindDown)
	if selfID != 0 {
		q = q.Where("id <> ?", selfID)
	}
	var rows []AIModel
	if err := q.Select("name_key", "aliases").Find(&rows).Error; err != nil {
		return fmt.Errorf("check service model aliases: %w", err)
	}
	names := make(map[string]bool, len(rows))
	existing := make(map[string]bool)
	for _, row := range rows {
		names[row.NameKey] = true
		for _, alias := range ParseServiceModelAliases(row.Aliases) {
			existing[NormalizeServiceModelName(alias)] = true
		}
	}
	if existing[nameKey] {
		return serviceModelConflict("name %q conflicts with an existing alias", nameKey)
	}
	for _, alias := range aliases {
		if key := NormalizeServiceModelName(alias); key == nameKey || names[key] || existing[key] {
			return serviceModelConflict("alias %q conflicts with an existing service model or alias", alias)
		}
	}
	return nil
}

// ListServiceModels 列出全部下游模型（按 ID 升序）。
func (s *Store) ListServiceModels(ctx context.Context) ([]AIModel, error) {
	var rows []AIModel
	if err := s.db.WithContext(ctx).Where("model_type = ?", AIModelKindDown).
		Order("id ASC").Find(&rows).Error; err != nil {
		return nil, fmt.Errorf("list service models: %w", err)
	}
	return rows, nil
}

// UpdateServiceModel 按字段更新下游模型；fields 含 name 时同步重算 name_key 并校验撞名，
// 含 aliases 时规范化别名并校验命名空间冲突；未涉及两者时别名保持不变。
func (s *Store) UpdateServiceModel(ctx context.Context, id uint, fields map[string]any) (*AIModel, error) {
	updates := copyUpdateFields(fields)
	// name_key 是只读派生列，只允许随 name 一起重算。
	delete(updates, "name_key")
	// 冲突校验需要当前行的规范名与别名，先读取当前行。
	current, err := s.GetServiceModel(ctx, id)
	if err != nil {
		return nil, err
	}
	nameKey := current.NameKey
	_, nameChanged := updates["name"]
	if v, ok := updates["name"]; ok {
		name, err := fieldsString(v, "name")
		if err != nil {
			return nil, err
		}
		nameKey = NormalizeServiceModelName(name)
		if nameKey == "" {
			return nil, invalidInput("service model name is required")
		}
		updates["name_key"] = nameKey
	}
	aliases := ParseServiceModelAliases(current.Aliases)
	_, aliasesChanged := updates["aliases"]
	if v, ok := updates["aliases"]; ok {
		raw, err := fieldsString(v, "aliases")
		if err != nil {
			return nil, err
		}
		aliases, err = NormalizeServiceModelAliases(ParseServiceModelAliases(raw))
		if err != nil {
			return nil, err
		}
		updates["aliases"] = EncodeServiceModelAliases(aliases)
	}
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if nameChanged {
			if err := checkNameKeyUniqueTx(tx, id, nameKey); err != nil {
				return err
			}
		}
		if nameChanged || aliasesChanged {
			if err := checkServiceModelAliasConflictsTx(tx, id, nameKey, aliases); err != nil {
				return err
			}
		}
		if len(updates) == 0 {
			return nil
		}
		if err := tx.Model(&AIModel{}).
			Where("id = ? AND model_type = ?", id, AIModelKindDown).
			Updates(updates).Error; err != nil {
			if IsDuplicated(err) {
				return ErrNameKeyTaken
			}
			return fmt.Errorf("update service model: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.GetServiceModel(ctx, id)
}
