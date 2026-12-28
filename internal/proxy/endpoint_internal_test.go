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

// 本文件以白盒方式钉住端点 context 辅助函数：写入后可读、未挂载为空串、后写覆盖前写。

import (
	"context"
	"testing"
)

func TestEndpointContext(t *testing.T) {
	if got := endpointFromContext(context.Background()); got != "" {
		t.Fatalf("endpointFromContext(background) = %q, want empty", got)
	}

	endpoints := []string{
		"/v1/chat/completions",
		"/v1/messages",
		"/v1/responses",
		"/v1/decisions",
		"/v1/systemone",
		"/v1/embeddings",
		"/v1/images/generations",
		"/v1/rerank",
	}
	for _, endpoint := range endpoints {
		ctx := withEndpoint(context.Background(), endpoint)
		if got := endpointFromContext(ctx); got != endpoint {
			t.Fatalf("endpointFromContext(%q) = %q", endpoint, got)
		}
	}

	ctx := withEndpoint(withEndpoint(context.Background(), "/v1/chat/completions"), "/v1/rerank")
	if got := endpointFromContext(ctx); got != "/v1/rerank" {
		t.Fatalf("endpointFromContext(nested) = %q, want /v1/rerank", got)
	}
}
