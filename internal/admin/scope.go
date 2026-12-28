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

// 部门作用域基础设施：group_admin 只能操作其绑定分组及其后代分组内的资源。
// 作用域在请求入口统一解析并注入 context，handler 通过 scopeFromRequest 读取；
// admin 的作用域为全部资源。

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"aigate/internal/auth"
	"aigate/internal/httpx"
	"aigate/internal/model"
)

// errAdminScopeForbidden 表示当前角色不具备管理作用域（非 admin/group_admin 或缺少身份）。
var errAdminScopeForbidden = errors.New("actor has no admin scope")

// adminScope 是请求级的管理作用域：all 表示系统管理员可访问全部资源；
// 否则 groups 为 group_admin 绑定分组及其全部后代分组的集合。
type adminScope struct {
	all    bool
	groups map[uint]struct{}
}

// allowsGroup 报告作用域是否覆盖指定分组。
func (s adminScope) allowsGroup(id uint) bool {
	if s.all {
		return true
	}
	_, ok := s.groups[id]
	return ok
}

// resolveAdminScope 解析 actor 的管理作用域：admin 全量，group_admin 按绑定分组展开子树，
// 未知或已软删除的分组不授予作用域；其他角色返回 errAdminScopeForbidden。
func resolveAdminScope(ctx context.Context, store *model.Store, actor *model.User) (adminScope, error) {
	if actor == nil {
		return adminScope{}, errAdminScopeForbidden
	}
	switch actor.Role {
	case model.RoleAdmin:
		return adminScope{all: true}, nil
	case model.RoleGroupAdmin:
		ids, err := store.ListAdminGroupIDs(ctx, actor.ID)
		if err != nil {
			return adminScope{}, fmt.Errorf("resolve admin scope: %w", err)
		}
		scope := adminScope{groups: make(map[uint]struct{}, len(ids))}
		if len(ids) == 0 {
			return scope, nil
		}
		tree, err := store.LoadGroupTree(ctx)
		if err != nil {
			return adminScope{}, fmt.Errorf("resolve admin scope: %w", err)
		}
		for _, id := range ids {
			// 未知或已删除的绑定分组及其脏数据后代不授予作用域。
			if len(tree.ChainFromRoot(id)) == 0 {
				continue
			}
			for _, groupID := range tree.SubtreeIDs(id) {
				if len(tree.ChainFromRoot(groupID)) == 0 {
					continue
				}
				scope.groups[groupID] = struct{}{}
			}
		}
		return scope, nil
	default:
		return adminScope{}, errAdminScopeForbidden
	}
}

// adminScopeKey 是 context 中管理作用域的私有键类型（仅本包可构造）。
type adminScopeKey struct{}

// scopedHandler 在受限路由入口解析当前登录用户的管理作用域并注入请求 context；
// 缺少身份或角色不具备作用域时返回 403，作用域解析失败返回 500。
func scopedHandler(store *model.Store, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		actor, ok := auth.UserFromContext(r.Context())
		if !ok || actor == nil {
			httpx.WriteError(w, http.StatusForbidden, "insufficient role")
			return
		}
		scope, err := resolveAdminScope(r.Context(), store, actor)
		if err != nil {
			if errors.Is(err, errAdminScopeForbidden) {
				httpx.WriteError(w, http.StatusForbidden, "insufficient role")
				return
			}
			writeInternalError(w, err)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), adminScopeKey{}, scope)))
	}
}

// scopeFromRequest 取出 scopedHandler 注入的管理作用域；未经过 scopedHandler 时返回 false。
func scopeFromRequest(r *http.Request) (adminScope, bool) {
	scope, ok := r.Context().Value(adminScopeKey{}).(adminScope)
	return scope, ok
}

// scopeAllowsProject 报告管理作用域是否覆盖该项目：系统管理员不受限，
// 受限角色仅覆盖位于绑定分组及其后代分组内的项目。
func scopeAllowsProject(scope adminScope, project *model.User) bool {
	if project == nil || project.Type != model.UserTypeProject {
		return false
	}
	return scope.allowsGroup(project.GroupID)
}

// scopeAllowsKey 报告管理作用域是否覆盖该密钥：系统管理员不受限，
// 受限角色仅覆盖属主为作用域内项目的密钥（普通用户密钥不可见）。
func scopeAllowsKey(scope adminScope, key *model.APIKey, owner *model.User) bool {
	if scope.all {
		return true
	}
	return key != nil && scopeAllowsProject(scope, owner)
}
