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

import (
	"fmt"
	"testing"

	"aigate/internal/model"
	"aigate/internal/provider"
)

func TestRerankGuard_ProtocolFamilyRejection(t *testing.T) {
	if got := provider.ProtocolFamily(model.ModelTypeRerank); got != provider.FamilyRerank {
		t.Fatalf("ProtocolFamily(%q) = %q, want %q", model.ModelTypeRerank, got, provider.FamilyRerank)
	}
	if !provider.IsRerankModelType(model.ModelTypeRerank) {
		t.Fatal("IsRerankModelType(cohere-rerank) = false")
	}
	if got := fmt.Sprintf(msgNotRerankModel, model.ModelTypeRerank); got != "model type cohere-rerank does not support rerank" {
		t.Fatalf("rerank guard message = %q", got)
	}
}
