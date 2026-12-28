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

package billing

import (
	"context"
	"fmt"
	"time"
)

// EstimatePlatformNanos 按给定模型、时刻与估算 token 计算平台结算币种纳元，
// 供配额 cost 预占在准入前一次性估价。
//
// fail-closed 语义：Compute 的错误（无生效价目、缺汇率 ErrMissingRate 等）原样返回；
// 即使 Compute 成功，只要模型币种或平台币种缺失也返回错误，绝不把无法定价的模型当作 0 放行。
// 合法免费模型（币种完整且金额为 0）返回 0,nil。
func (e *Engine) EstimatePlatformNanos(ctx context.Context, modelID uint, at time.Time, tokens Tokens) (int64, error) {
	res, err := e.Compute(ctx, modelID, Input{At: at, Tokens: tokens})
	if err != nil {
		return 0, err
	}
	if res.PlatformCurrency == "" || res.ModelCurrency == "" {
		return 0, fmt.Errorf(
			"estimate platform nanos for model %d: missing currency (model=%q platform=%q)",
			modelID, res.ModelCurrency, res.PlatformCurrency,
		)
	}
	return res.PlatformNanos, nil
}
