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

package main

import (
	"context"
	"log/slog"
	"time"

	"aigate/internal/crypto"
	"aigate/internal/model"
)

// secretRotationRetryInterval 是密钥轮换失败后的重试间隔：单行更新失败或扫描出错时
// 按此间隔重试，直到成功或进程停机（ctx 取消）。
const secretRotationRetryInterval = time.Minute

// runSecretRotation 循环调用 model.RotateSecrets，直到可恢复的失败全部消除或 ctx 取消。
//
// err==nil && Failed==0 视为完成：记录计数后返回；Unrecoverable 是终态（损坏或未知
// key-id 的密文），不重试，但额外告警提示必须在移除 -previous-master-key 前人工修复。
// err!=nil || Failed>0 记 Warn 后按 retryInterval 重试；ctx 取消时立即返回。
// 日志只含计数与错误摘要，绝不输出明文或密文值。
func runSecretRotation(ctx context.Context, store *model.Store, retryInterval time.Duration) {
	for {
		res, err := model.RotateSecrets(ctx, store)
		if err == nil && res.Failed == 0 {
			// 完成提示须与计数同条输出：运维需先清理 tokenvault 中旧密钥加密的条目，
			// 才能移除 -previous-master-key（详见 docs/deploy）。
			slog.Info(
				"master key rotation finished: remove -previous-master-key only after clearing old tokenvault entries (see docs/deploy)",
				"migrated", res.Migrated,
				"skipped", res.Skipped,
				"unrecoverable", res.Unrecoverable,
			)
			if res.Unrecoverable > 0 {
				slog.Warn(
					"secret rotation found unrecoverable ciphertext; repair those rows before removing -previous-master-key",
					"unrecoverable", res.Unrecoverable,
				)
			}
			return
		}
		if ctx.Err() != nil {
			// 停机取消：不再记「失败重试」告警，直接退出。
			return
		}
		if err != nil {
			slog.Warn("master key rotation failed; retrying", "error", err)
		} else {
			slog.Warn("master key rotation had failed rows; retrying",
				"failed", res.Failed, "migrated", res.Migrated)
		}
		timer := time.NewTimer(retryInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// startSecretRotation 在配置了旧主密钥（-previous-master-key / AIGATE_PREVIOUS_MASTER_KEY）时
// 启动后台在线密钥轮换；未配置时返回 no-op 停止函数，不启动任何 goroutine。
// 返回的 stop 函数取消 ctx 并等待轮换 goroutine 退出，供调用方 defer，
// 从而保证先停轮换再关闭数据库。
func startSecretRotation(store *model.Store, retryInterval time.Duration) func() {
	if crypto.PreviousKeyID() == "" {
		return func() {}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		runSecretRotation(ctx, store, retryInterval)
	}()
	return func() {
		cancel()
		<-done
	}
}
