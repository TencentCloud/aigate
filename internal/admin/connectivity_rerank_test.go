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

package admin_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

type rerankProbeRequest struct {
	path string
	body map[string]any
}

func TestModelConnectivity_RerankUpstream(t *testing.T) {
	allowPrivateUpstreamsForTest(t)
	srv, _, adminToken := newAdminServer(t)

	got := make(chan rerankProbeRequest, 1)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		got <- rerankProbeRequest{path: r.URL.Path, body: body}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"rerank-1","results":[{"index":0,"relevance_score":0.9}]}`))
	}))
	defer upstream.Close()

	id := createProbeModel(t, srv, adminToken, "m-rerank", "cohere-rerank", upstream.URL+"/v1")
	status, resp := probeModel(t, srv, adminToken, id)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200 (probe result in body)", status)
	}
	if !resp.OK {
		t.Fatalf("ok = false, message = %q", resp.Message)
	}
	if resp.LatencyMS <= 0 {
		t.Fatalf("latency_ms = %d, want > 0", resp.LatencyMS)
	}
	if resp.Reply == "" {
		t.Fatal("reply is empty")
	}
	if resp.UpstreamModel != "rerank-1" {
		t.Fatalf("upstream_model = %q, want rerank-1", resp.UpstreamModel)
	}
	rec := <-got
	if rec.path != "/v1/rerank" {
		t.Fatalf("probe path = %q, want /v1/rerank", rec.path)
	}
	if rec.body["model"] != "m-rerank" || rec.body["query"] == nil || rec.body["top_n"] != float64(1) {
		t.Fatalf("probe body = %v, want model/query/top_n", rec.body)
	}
	if docs, ok := rec.body["documents"].([]any); !ok || len(docs) != 1 {
		t.Fatalf("probe documents = %v, want one document", rec.body["documents"])
	}
}

func TestModelConnectivity_RerankRequiresResults(t *testing.T) {
	allowPrivateUpstreamsForTest(t)

	for _, tc := range []struct {
		name    string
		modelID string
		body    string
	}{
		{name: "empty results", modelID: "rerank-empty", body: `{"results":[]}`},
		{name: "not JSON", modelID: "rerank-not-json", body: `not json`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _, adminToken := newAdminServer(t)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.body))
			}))
			defer upstream.Close()

			id := createProbeModel(t, srv, adminToken, "m-"+tc.modelID, "cohere-rerank", upstream.URL+"/v1")
			status, resp := probeModel(t, srv, adminToken, id)
			if status != http.StatusOK {
				t.Fatalf("status = %d, want 200 (probe result in body)", status)
			}
			if resp.OK || resp.ErrorKind != "upstream_client" || resp.Message == "" {
				t.Fatalf("resp = %+v, want ok=false kind=upstream_client message", resp)
			}
		})
	}
}
