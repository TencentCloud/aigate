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

package proxy

// 本文件钉住协议守卫本身（chat/messages 的 prepareForward、responses 入口、决策入口）：
// 正常路由下非 chat 族候选在 candidatesForKind 阶段就被过滤掉（黑盒得到
// no available upstream model），守卫是候选过滤之外的第二道防线。
// 黑盒到不了守卫，故用同包白盒钉住守卫的判定条件与对外文案常量。

import (
	"fmt"
	"testing"

	"aigate/internal/model"
	"aigate/internal/provider"
)

// TestImageGuard_ProtocolFamilyRejection 钉住守卫的判定条件与文案口径：
//   - chat/messages 入口（prepareForward）与 responses 入口：ProtocolFamily != FamilyChat 拒绝，
//     文案是 msgDecisionOnChatRoute 风格；
//   - 决策入口：ProtocolFamily != FamilyDecision 拒绝，文案是 msgNotDecisionModel；
//   - 生图入口：!IsImageModelType（与 IsEmbeddingModelType 平行）拒绝，文案是 msgNotImageModel。
func TestImageGuard_ProtocolFamilyRejection(t *testing.T) {
	// 生图协议必须落在 image 族，且不等于 chat/decision 族 —— 三处守卫据此拒绝。
	imageModelType := model.ModelTypeImages
	family := provider.ProtocolFamily(imageModelType)
	if family != provider.FamilyImage {
		t.Fatalf("ProtocolFamily(%q) = %q, want %q", imageModelType, family, provider.FamilyImage)
	}
	if family == provider.FamilyChat {
		t.Fatal("image family must not be treated as chat family")
	}
	if family == provider.FamilyDecision {
		t.Fatal("image family must not be treated as decision family")
	}

	// 文案逐字钉住（对外契约值）。
	if got := fmt.Sprintf(msgDecisionOnChatRoute, imageModelType); got != "model type openai-images does not support chat completions" {
		t.Fatalf("chat-route guard message = %q", got)
	}
	if got := fmt.Sprintf(msgNotDecisionModel, imageModelType); got != "model type openai-images does not support decisions" {
		t.Fatalf("decision guard message = %q", got)
	}
	if got := fmt.Sprintf(msgNotImageModel, imageModelType); got != "model type openai-images does not support image generations" {
		t.Fatalf("image-route guard message = %q", got)
	}
}
