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

package agentgw

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"aigate/internal/model"
)

// credentialHeaders 读取凭据库中 header 位置的密钥项并汇总为注入上游的请求头。
// 凭据不存在、停用或解密失败直接报错，绝不回落到其他凭据；location 为空按 header 处理。
func credentialHeaders(ctx context.Context, store *model.Store, credentialID uint) (map[string]string, error) {
	if store == nil {
		return nil, errors.New("credential store is not configured")
	}
	if credentialID == 0 {
		return nil, errors.New("credential id is required")
	}
	cred, err := store.GetCredentialByID(ctx, credentialID)
	if err != nil {
		return nil, fmt.Errorf("load credential %d: %w", credentialID, err)
	}
	if !cred.Enabled {
		return nil, fmt.Errorf("credential %d is disabled", cred.ID)
	}
	items, err := cred.GetSecrets()
	if err != nil {
		return nil, fmt.Errorf("decrypt credential %d: %w", cred.ID, err)
	}
	headers := make(map[string]string)
	for _, item := range items {
		location := strings.ToLower(strings.TrimSpace(item.Location))
		if location != "" && location != model.SecretLocationHeader {
			continue
		}
		key := strings.TrimSpace(item.Key)
		if key == "" {
			continue
		}
		headers[key] = item.Value
	}
	return headers, nil
}
