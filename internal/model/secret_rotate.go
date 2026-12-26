//
//
// Tencent is pleased to support the open source community by making Tencent Cloud AIGate available.
//
// Copyright (C) 2026 Tencent.
// All rights reserved.
//
// If you have downloaded a copy of the Tencent Cloud AIGate source code from Tencent,
// please note that Tencent Cloud AIGate source code is licensed under the Apache 2.0 License.
// A copy of the Apache 2.0 License is included in this file.
//
//

package model

import (
	"context"
	"fmt"
	"log/slog"

	"aigate/internal/crypto"
)

// RotateResult 汇总一次密文轮换的结果。
// Unrecoverable 是终态（损坏密文或未知 key-id，不重试、不阻断完成）；
// Failed 是单行条件更新失败（可重试）；Skipped 含明文、已是当前密钥的 v2 与并发改写冲突。
type RotateResult struct {
	Migrated      int
	Skipped       int
	Unrecoverable int
	Failed        int
}

// SecretColumnCounts 汇总单列密文的分类计数。
type SecretColumnCounts struct {
	Table, Column                               string
	Plaintext, CurrentKey, LegacyV1, UnknownKey int
}

// RotateSecrets 把 credentials.secrets_json、webhooks.secret 与 settings.smtp_password 中
// 旧密钥加密的密文就地重加密为当前密钥的 v2 密文。
//
// 仅扫描非空值：明文与已是当前密钥的 v2 计入 Skipped（不重加密）；v1 或旧密钥 v2 经
// crypto.Reencrypt 重加密后按「id + 原值」条件更新，条件不匹配（并发改写）计入 Skipped，
// 单行 DB 更新失败计入 Failed 并告警、不中断；损坏或未知 key-id 的行计入 Unrecoverable
// 并告警（绝不记录密文值），不重试也不阻断整体完成。未启用主密钥返回 ErrMasterKeyNotConfigured；
// 扫描失败或 ctx 取消时返回 (result, err)（ctx 取消后不再处理剩余行）。
func RotateSecrets(ctx context.Context, store *Store) (RotateResult, error) {
	var result RotateResult
	if !crypto.Enabled() {
		return result, ErrMasterKeyNotConfigured
	}
	if err := rotateSecretColumn(ctx, store, "credentials", "secrets_json",
		func(t *Credential) uint { return t.ID },
		func(t *Credential) string { return t.SecretsJSON },
		&result); err != nil {
		return result, err
	}
	if err := rotateSecretColumn(ctx, store, "webhooks", "secret",
		func(t *Webhook) uint { return t.ID },
		func(t *Webhook) string { return t.Secret },
		&result); err != nil {
		return result, err
	}
	if err := rotateSecretColumn(ctx, store, "settings", "smtp_password",
		func(t *Setting) uint { return t.ID },
		func(t *Setting) string { return t.SMTPPassword },
		&result); err != nil {
		return result, err
	}
	return result, nil
}

// rotateSecretColumn 对单表单列执行密文轮换：只扫描非空行（与 ReencryptSecrets 口径一致，
// 走 Model 查询自动过滤软删行），逐行分类累加到 result；仅扫描失败时返回 err。
func rotateSecretColumn[T any](
	ctx context.Context,
	store *Store,
	table, column string,
	idOf func(t *T) uint,
	valueOf func(t *T) string,
	result *RotateResult,
) error {
	var rows []T
	if err := store.db.WithContext(ctx).Model(new(T)).
		Select("id", column).
		Where(column+" <> ?", "").
		Find(&rows).Error; err != nil {
		return fmt.Errorf("scan %s for secret rotation: %w", table, err)
	}
	for i := range rows {
		// 停机/取消后立即停止，不再对剩余行逐条告警并拖延退出。
		if err := ctx.Err(); err != nil {
			return err
		}
		row := &rows[i]
		id := idOf(row)
		oldValue := valueOf(row)
		newValue, changed, reencryptErr := crypto.Reencrypt(oldValue)
		if reencryptErr != nil {
			result.Unrecoverable++
			slog.Warn("secret rotation skipped unrecoverable value",
				"table", table, "id", id, "error", reencryptErr)
			continue
		}
		if !changed {
			result.Skipped++
			continue
		}
		updated, updateErr := updateSecretIfUnchanged(ctx, store, table, column, id, oldValue, newValue)
		if updateErr != nil {
			result.Failed++
			slog.Warn("secret rotation update failed",
				"table", table, "id", id, "error", updateErr)
			continue
		}
		if !updated {
			// 轮换期间该行被并发改写：不覆盖新值，跳过本次。
			result.Skipped++
			continue
		}
		result.Migrated++
	}
	return nil
}

// updateSecretIfUnchanged 仅当目标行当前值仍等于 oldValue 时才写入 newValue，
// 避免轮换覆盖并发写入的新值；返回是否真正更新（RowsAffected > 0）。
// table 与 column 只允许内部固定标识，不接收外部输入。
func updateSecretIfUnchanged(
	ctx context.Context,
	store *Store,
	table, column string,
	id uint,
	oldValue, newValue string,
) (bool, error) {
	res := store.db.WithContext(ctx).
		Table(table).
		Where("id = ? AND "+column+" = ?", id, oldValue).
		Update(column, newValue)
	if res.Error != nil {
		return false, fmt.Errorf("conditional update %s.%s id %d: %w", table, column, id, res.Error)
	}
	return res.RowsAffected > 0, nil
}

// CountSecretRows 按固定顺序（credentials、webhooks、settings）统计三列非空密文的分类计数。
// 空值忽略；非密文计入 Plaintext；enc:v1 计入 LegacyV1；启用加密且 key-id 等于当前主密钥的
// v2 计入 CurrentKey；其余（旧密钥 v2、未知 key-id、畸形 v2 与禁用加密时的全部 v2）计入 UnknownKey。
func CountSecretRows(ctx context.Context, store *Store) ([]SecretColumnCounts, error) {
	counts := []SecretColumnCounts{
		{Table: "credentials", Column: "secrets_json"},
		{Table: "webhooks", Column: "secret"},
		{Table: "settings", Column: "smtp_password"},
	}
	if err := countSecretColumn(ctx, store, "credentials", "secrets_json",
		func(t *Credential) string { return t.SecretsJSON }, &counts[0]); err != nil {
		return counts, err
	}
	if err := countSecretColumn(ctx, store, "webhooks", "secret",
		func(t *Webhook) string { return t.Secret }, &counts[1]); err != nil {
		return counts, err
	}
	if err := countSecretColumn(ctx, store, "settings", "smtp_password",
		func(t *Setting) string { return t.SMTPPassword }, &counts[2]); err != nil {
		return counts, err
	}
	return counts, nil
}

// countSecretColumn 扫描单列非空值并按密文状态累加计数；仅扫描失败时返回 err。
func countSecretColumn[T any](
	ctx context.Context,
	store *Store,
	table, column string,
	valueOf func(t *T) string,
	counts *SecretColumnCounts,
) error {
	var rows []T
	if err := store.db.WithContext(ctx).Model(new(T)).
		Select("id", column).
		Where(column+" <> ?", "").
		Find(&rows).Error; err != nil {
		return fmt.Errorf("scan %s for ciphertext classification: %w", table, err)
	}
	enabled := crypto.Enabled()
	currentKeyID := crypto.KeyID()
	for i := range rows {
		stored := valueOf(&rows[i])
		switch {
		case !crypto.IsSealed(stored):
			counts.Plaintext++
		case crypto.IsLegacyCiphertext(stored):
			counts.LegacyV1++
		case enabled && crypto.CiphertextKeyID(stored) == currentKeyID:
			counts.CurrentKey++
		default:
			counts.UnknownKey++
		}
	}
	return nil
}
