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

package agentgw_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"aigate/internal/agentgw"
	"aigate/internal/model"
	"aigate/internal/provider"
)

func allowCardTestLoopback(t *testing.T) {
	t.Helper()
	provider.SetAllowPrivateUpstreams(true)
	t.Cleanup(func() { provider.SetAllowPrivateUpstreams(false) })
}

func newCardTestStore(t *testing.T) *model.Store {
	t.Helper()
	store, err := model.Open(model.DBTypeSQLite, filepath.Join(t.TempDir(), "agentgw-card.db"))
	if err != nil {
		t.Fatalf("open test store: %v", err)
	}
	if err := store.AutoMigrate(); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func mustCreateCardTestCredential(t *testing.T, store *model.Store, enabled bool, items ...model.SecretItem) uint {
	t.Helper()
	cred := &model.Credential{Name: "card-test", Enabled: enabled}
	if err := cred.SetSecrets(items); err != nil {
		t.Fatalf("set secrets: %v", err)
	}
	if err := store.CreateCredential(context.Background(), cred); err != nil {
		t.Fatalf("create credential: %v", err)
	}
	if !enabled {
		if _, err := store.UpdateCredential(context.Background(), cred.ID, map[string]any{"enabled": false}); err != nil {
			t.Fatalf("disable credential: %v", err)
		}
	}
	return cred.ID
}

func decodeCardTestJSON(t *testing.T, raw []byte) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("decode JSON: %v (raw=%s)", err, raw)
	}
	return out
}

func TestDiscoverCardSelectsJSONRPCAndFallsBack(t *testing.T) {
	allowCardTestLoopback(t)
	store := newCardTestStore(t)

	t.Run("selects first JSONRPC interface from well-known card", func(t *testing.T) {
		const card = `{
			"name": "weather",
			"protocolVersion": "0.3.0",
			"supportedInterfaces": [
				{"url": "https://agent.example.test/rpc-first", "protocolBinding": "JSONRPC", "protocolVersion": "1.0.0"},
				{"url": "https://agent.example.test/rpc-second", "protocolBinding": "JSONRPC", "protocolVersion": "2.0.0"}
			]
		}`
		var gotPath string
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			if r.URL.Path != "/.well-known/agent-card.json" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, card)
		}))
		defer up.Close()

		got, err := agentgw.DiscoverCard(context.Background(), store, up.URL, model.AgentAuthModeNone, 0, 2*time.Second)
		if err != nil {
			t.Fatalf("DiscoverCard: %v", err)
		}
		if gotPath != "/.well-known/agent-card.json" {
			t.Fatalf("requested path = %q, want well-known agent-card", gotPath)
		}
		if got.JSONRPCURL != "https://agent.example.test/rpc-first" {
			t.Errorf("JSONRPCURL = %q, want first JSONRPC interface", got.JSONRPCURL)
		}
		// 混血卡片顶层声明 0.3，对外版本以卡片声明为准且规范化为 Major.Minor。
		if got.ProtocolVersion != "0.3" {
			t.Errorf("ProtocolVersion = %q, want card version 0.3", got.ProtocolVersion)
		}
		if !reflect.DeepEqual(decodeCardTestJSON(t, got.Card), decodeCardTestJSON(t, []byte(card))) {
			t.Errorf("Card snapshot changed: %s", got.Card)
		}
	})

	t.Run("falls back to legacy well-known path", func(t *testing.T) {
		const legacyCard = `{
			"name": "legacy",
			"url": "https://legacy.example.test/rpc",
			"preferredTransport": "JSONRPC",
			"protocolVersion": "0.3.0"
		}`
		var gotPath string
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			gotPath = r.URL.Path
			if r.URL.Path != "/.well-known/agent.json" {
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, legacyCard)
		}))
		defer up.Close()

		got, err := agentgw.DiscoverCard(context.Background(), store, up.URL+"/", model.AgentAuthModeNone, 0, 2*time.Second)
		if err != nil {
			t.Fatalf("DiscoverCard: %v", err)
		}
		if gotPath != "/.well-known/agent.json" {
			t.Fatalf("requested path = %q, want legacy agent.json", gotPath)
		}
		if got.JSONRPCURL != "https://legacy.example.test/rpc" {
			t.Errorf("JSONRPCURL = %q", got.JSONRPCURL)
		}
		if got.ProtocolVersion != "0.3" {
			t.Errorf("ProtocolVersion = %q, want 0.3", got.ProtocolVersion)
		}
	})

	t.Run("uses v0.3 url with empty preferredTransport", func(t *testing.T) {
		const card = `{"url": "https://v03.example.test/rpc", "protocolVersion": "0.3.0"}`
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/.well-known/agent-card.json" {
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, card)
		}))
		defer up.Close()

		got, err := agentgw.DiscoverCard(context.Background(), store, up.URL, model.AgentAuthModeNone, 0, 2*time.Second)
		if err != nil {
			t.Fatalf("DiscoverCard: %v", err)
		}
		if got.JSONRPCURL != "https://v03.example.test/rpc" || got.ProtocolVersion != "0.3" {
			t.Errorf("got url=%q version=%q", got.JSONRPCURL, got.ProtocolVersion)
		}
	})

	t.Run("falls back to additionalInterfaces and top-level version", func(t *testing.T) {
		const card = `{
			"url": "https://legacy.example.test/rpc",
			"preferredTransport": "HTTP+JSON",
			"protocolVersion": "0.3.0",
			"additionalInterfaces": [
				{"url": "https://grpc.example.test/rpc", "transport": "GRPC"},
				{"url": "https://jsonrpc.example.test/rpc", "transport": "JSONRPC"}
			]
		}`
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/.well-known/agent-card.json" {
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, card)
		}))
		defer up.Close()

		got, err := agentgw.DiscoverCard(context.Background(), store, up.URL, model.AgentAuthModeNone, 0, 2*time.Second)
		if err != nil {
			t.Fatalf("DiscoverCard: %v", err)
		}
		if got.JSONRPCURL != "https://jsonrpc.example.test/rpc" {
			t.Errorf("JSONRPCURL = %q, want additionalInterfaces JSONRPC entry", got.JSONRPCURL)
		}
		if got.ProtocolVersion != "0.3" {
			t.Errorf("ProtocolVersion = %q, want top-level fallback 0.3", got.ProtocolVersion)
		}
	})

	t.Run("rejects card without JSON-RPC interface", func(t *testing.T) {
		const card = `{"name": "nope", "url": "https://x.example.test/rpc", "preferredTransport": "GRPC"}`
		up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, card)
		}))
		defer up.Close()

		_, err := agentgw.DiscoverCard(context.Background(), store, up.URL, model.AgentAuthModeNone, 0, 2*time.Second)
		if err == nil || !strings.Contains(err.Error(), "agent has no JSON-RPC interface") {
			t.Fatalf("err = %v, want no JSON-RPC interface", err)
		}
	})
}

func TestDiscoverCardRejectsCredentialCrossOrigin(t *testing.T) {
	allowCardTestLoopback(t)
	store := newCardTestStore(t)
	credID := mustCreateCardTestCredential(t, store, true,
		model.SecretItem{Key: "Authorization", Value: "Bearer secret", Location: model.SecretLocationHeader})

	var interfaceHit bool
	var mu sync.Mutex
	interfaceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		interfaceHit = true
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer interfaceSrv.Close()

	card := `{"name":"weather","supportedInterfaces":[{"url":"` + interfaceSrv.URL + `/rpc","protocolBinding":"JSONRPC"}]}`
	cardSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, card)
	}))
	defer cardSrv.Close()

	_, err := agentgw.DiscoverCard(context.Background(), store, cardSrv.URL, model.AgentAuthModeCredential, credID, 2*time.Second)
	if err == nil {
		t.Fatal("expected cross-origin interface to be rejected")
	}
	if !strings.Contains(err.Error(), "different origin") {
		t.Fatalf("err = %v, want different origin", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if interfaceHit {
		t.Fatal("interface origin must not be contacted during discovery")
	}
}

func TestCredentialHeaders(t *testing.T) {
	allowCardTestLoopback(t)
	store := newCardTestStore(t)
	credID := mustCreateCardTestCredential(t, store, true,
		model.SecretItem{Key: "Authorization", Value: "Bearer top-secret", Location: model.SecretLocationHeader},
		model.SecretItem{Key: "X-Empty-Location", Value: "also-secret"},
		model.SecretItem{Key: "X-Query", Value: "not-a-header", Location: "query"})

	var (
		mu      sync.Mutex
		lastHdr http.Header
		srv     *httptest.Server
	)
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		lastHdr = r.Header.Clone()
		mu.Unlock()
		card := `{"supportedInterfaces":[{"url":"` + srv.URL + `/rpc","protocolBinding":"JSONRPC"}]}`
		_, _ = io.WriteString(w, card)
	}))
	defer srv.Close()

	headersOf := func() http.Header {
		mu.Lock()
		defer mu.Unlock()
		return lastHdr
	}

	if _, err := agentgw.DiscoverCard(context.Background(), store, srv.URL, model.AgentAuthModeCredential, credID, 2*time.Second); err != nil {
		t.Fatalf("credential discovery: %v", err)
	}
	hdr := headersOf()
	if got := hdr.Get("Authorization"); got != "Bearer top-secret" {
		t.Errorf("Authorization = %q, want injected credential", got)
	}
	if got := hdr.Get("X-Empty-Location"); got != "also-secret" {
		t.Errorf("X-Empty-Location = %q, want injected credential", got)
	}
	if got := hdr.Get("X-Query"); got != "" {
		t.Errorf("X-Query = %q, non-header location must not be injected", got)
	}

	mu.Lock()
	lastHdr = nil
	mu.Unlock()
	if _, err := agentgw.DiscoverCard(context.Background(), store, srv.URL, model.AgentAuthModeNone, credID, 2*time.Second); err != nil {
		t.Fatalf("none discovery: %v", err)
	}
	if got := headersOf().Get("Authorization"); got != "" {
		t.Errorf("none mode leaked credential header: %q", got)
	}
}

func TestDiscoverCardCredentialValidation(t *testing.T) {
	allowCardTestLoopback(t)
	store := newCardTestStore(t)
	disabledID := mustCreateCardTestCredential(t, store, false,
		model.SecretItem{Key: "Authorization", Value: "Bearer x", Location: model.SecretLocationHeader})
	const cardURL = "https://agent.example.test"

	tests := []struct {
		name         string
		authMode     string
		credentialID uint
		wantErr      string
	}{
		{name: "credential mode needs id", authMode: model.AgentAuthModeCredential, credentialID: 0, wantErr: "credential id is required"},
		{name: "unknown credential", authMode: model.AgentAuthModeCredential, credentialID: 99999, wantErr: "load credential"},
		{name: "disabled credential", authMode: model.AgentAuthModeCredential, credentialID: disabledID, wantErr: "disabled"},
		{name: "unsupported auth mode", authMode: "basic", credentialID: 0, wantErr: "unsupported auth mode"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := agentgw.DiscoverCard(context.Background(), store, cardURL, tc.authMode, tc.credentialID, time.Second)
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

func TestRewriteCardV1(t *testing.T) {
	const card = `{
		"name": "upstream-weather",
		"description": "upstream description",
		"version": "1.0.0",
		"protocolVersion": "1.0",
		"url": "https://rpc.example.test/rpc",
		"preferredTransport": "JSONRPC",
		"supportedInterfaces": [
			{"url": "https://rpc.example.test/rpc", "protocolBinding": "JSONRPC", "protocolVersion": "1.0"}
		],
		"additionalInterfaces": [
			{"url": "https://rpc.example.test/alt", "transport": "JSONRPC"}
		],
		"skills": [{"id": "forecast", "name": "Forecast"}],
		"provider": {"organization": "Upstream Corp", "url": "https://upstream.example.test"},
		"documentationUrl": "https://upstream.example.test/docs",
		"signatures": [{"protected": "p", "signature": "s"}],
		"supportsAuthenticatedExtendedCard": true,
		"securitySchemes": {"upstream": {"type": "apiKey"}},
		"security": [{"upstream": []}]
	}`
	in := decodeCardTestJSON(t, []byte(card))
	out, err := agentgw.RewriteCard(json.RawMessage(card), "https://gateway.example.test/", "weather", "Gateway description", "1.0")
	if err != nil {
		t.Fatalf("RewriteCard: %v", err)
	}
	got := decodeCardTestJSON(t, out)

	for _, removed := range []string{"url", "preferredTransport", "additionalInterfaces", "signatures"} {
		if _, ok := got[removed]; ok {
			t.Errorf("top-level %q should be removed", removed)
		}
	}
	ifaces, ok := got["supportedInterfaces"].([]any)
	if !ok || len(ifaces) != 1 {
		t.Fatalf("supportedInterfaces = %#v, want exactly one interface", got["supportedInterfaces"])
	}
	iface, ok := ifaces[0].(map[string]any)
	if !ok {
		t.Fatalf("interface is not an object: %#v", ifaces[0])
	}
	if iface["url"] != "https://gateway.example.test/a2a/weather" {
		t.Errorf("interface url = %#v, want gateway url", iface["url"])
	}
	if iface["protocolBinding"] != "JSONRPC" {
		t.Errorf("protocolBinding = %#v, want JSONRPC", iface["protocolBinding"])
	}
	if iface["protocolVersion"] != "1.0" {
		t.Errorf("protocolVersion = %#v, want 1.0", iface["protocolVersion"])
	}
	if got["description"] != "Gateway description" {
		t.Errorf("description = %#v, want override", got["description"])
	}
	// 1.0 卡片不得混入 0.3 专属字段。
	for _, removed := range []string{"protocolVersion", "supportsAuthenticatedExtendedCard", "security"} {
		if _, ok := got[removed]; ok {
			t.Errorf("%q is a v0.3 field and must not appear in a v1 card", removed)
		}
	}
	if want := map[string]any{"AIGateApiKey": map[string]any{"httpAuthSecurityScheme": map[string]any{"scheme": "Bearer"}}}; !reflect.DeepEqual(got["securitySchemes"], want) {
		t.Errorf("securitySchemes = %#v, want %#v", got["securitySchemes"], want)
	}
	if want := []any{map[string]any{"schemes": map[string]any{"AIGateApiKey": map[string]any{"list": []any{}}}}}; !reflect.DeepEqual(got["securityRequirements"], want) {
		t.Errorf("securityRequirements = %#v, want %#v", got["securityRequirements"], want)
	}
	for _, key := range []string{"name", "version", "skills", "provider", "documentationUrl"} {
		if !reflect.DeepEqual(got[key], in[key]) {
			t.Errorf("%s changed: got %#v, want %#v", key, got[key], in[key])
		}
	}
	if s := string(out); strings.Contains(s, "rpc.example.test") {
		t.Errorf("rewritten card leaks upstream interface URL: %s", s)
	}

	t.Run("keeps upstream description when override empty", func(t *testing.T) {
		keep, err := agentgw.RewriteCard(json.RawMessage(card), "https://gateway.example.test", "weather", "", "1.0")
		if err != nil {
			t.Fatalf("RewriteCard: %v", err)
		}
		if got := decodeCardTestJSON(t, keep); got["description"] != "upstream description" {
			t.Errorf("description = %#v, want preserved upstream description", got["description"])
		}
	})
}

func TestRewriteCardV03(t *testing.T) {
	const card = `{
		"name": "upstream-weather",
		"description": "upstream description",
		"version": "0.3.0",
		"protocolVersion": "0.3.0",
		"url": "https://upstream.example.test/rpc",
		"preferredTransport": "HTTP+JSON",
		"additionalInterfaces": [
			{"url": "https://upstream.example.test/a", "transport": "GRPC"},
			{"url": "https://upstream.example.test/b", "transport": "JSONRPC"}
		],
		"skills": [{"id": "forecast"}],
		"supportsAuthenticatedExtendedCard": true,
		"securitySchemes": {"upstream": {"type": "apiKey"}},
		"security": [{"upstream": []}]
	}`
	out, err := agentgw.RewriteCard(json.RawMessage(card), "https://gateway.example.test", "weather", "", "0.3.0")
	if err != nil {
		t.Fatalf("RewriteCard: %v", err)
	}
	got := decodeCardTestJSON(t, out)

	if got["url"] != "https://gateway.example.test/a2a/weather" {
		t.Errorf("url = %#v, want gateway url", got["url"])
	}
	if got["preferredTransport"] != "JSONRPC" {
		t.Errorf("preferredTransport = %#v, want JSONRPC", got["preferredTransport"])
	}
	if _, ok := got["supportedInterfaces"]; ok {
		t.Error("v0.3 output must not gain supportedInterfaces")
	}
	extra, ok := got["additionalInterfaces"].([]any)
	if !ok || len(extra) != 1 {
		t.Fatalf("additionalInterfaces = %#v, want exactly one", got["additionalInterfaces"])
	}
	entry, ok := extra[0].(map[string]any)
	if !ok {
		t.Fatalf("additionalInterfaces[0] is not an object: %#v", extra[0])
	}
	if entry["url"] != "https://gateway.example.test/a2a/weather" || entry["transport"] != "JSONRPC" {
		t.Errorf("additionalInterfaces[0] = %#v, want gateway url with JSONRPC", entry)
	}
	if got["supportsAuthenticatedExtendedCard"] != false {
		t.Errorf("supportsAuthenticatedExtendedCard = %#v, want false", got["supportsAuthenticatedExtendedCard"])
	}
	if got["protocolVersion"] != "0.3" {
		t.Errorf("protocolVersion = %#v, want normalized 0.3", got["protocolVersion"])
	}
	if got["description"] != "upstream description" {
		t.Errorf("description = %#v, want preserved", got["description"])
	}
	for _, removed := range []string{"supportedInterfaces", "securityRequirements"} {
		if _, ok := got[removed]; ok {
			t.Errorf("%q is a v1 field and must not appear in a v0.3 card", removed)
		}
	}
	if want := map[string]any{"AIGateApiKey": map[string]any{"type": "http", "scheme": "Bearer"}}; !reflect.DeepEqual(got["securitySchemes"], want) {
		t.Errorf("securitySchemes = %#v, want %#v", got["securitySchemes"], want)
	}
	if want := []any{map[string]any{"AIGateApiKey": []any{}}}; !reflect.DeepEqual(got["security"], want) {
		t.Errorf("security = %#v, want %#v", got["security"], want)
	}
	if s := string(out); strings.Contains(s, "upstream.example.test") {
		t.Errorf("rewritten card leaks upstream URL: %s", s)
	}

	t.Run("does not add additionalInterfaces when absent", func(t *testing.T) {
		const minimal = `{"name":"x","url":"https://upstream.example.test/rpc","preferredTransport":"JSONRPC"}`
		out, err := agentgw.RewriteCard(json.RawMessage(minimal), "https://gateway.example.test", "x", "", "")
		if err != nil {
			t.Fatalf("RewriteCard: %v", err)
		}
		got := decodeCardTestJSON(t, out)
		if _, ok := got["additionalInterfaces"]; ok {
			t.Errorf("additionalInterfaces unexpectedly added: %#v", got["additionalInterfaces"])
		}
	})
}

func TestRewriteCardInvalid(t *testing.T) {
	for _, raw := range []string{"", "null", "[]", "not json"} {
		if _, err := agentgw.RewriteCard(json.RawMessage(raw), "https://gateway.example.test", "x", "", ""); err == nil {
			t.Errorf("RewriteCard(%q) succeeded, want error", raw)
		}
	}
}

func TestBaseURL(t *testing.T) {
	r := httptest.NewRequest(http.MethodGet, "http://gateway.example.test/a2a/weather/.well-known/agent-card.json", nil)
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("X-Forwarded-Host", "evil.example.test")
	if got := agentgw.BaseURL(r); got != "http://gateway.example.test" {
		t.Errorf("BaseURL = %q, want http://gateway.example.test ignoring forwarded headers", got)
	}

	secure := httptest.NewRequest(http.MethodGet, "https://gateway.example.test/a2a/weather", nil)
	secure.TLS = &tls.ConnectionState{}
	secure.Host = "edge.example.test:8443"
	if got := agentgw.BaseURL(secure); got != "https://edge.example.test:8443" {
		t.Errorf("BaseURL = %q, want https://edge.example.test:8443", got)
	}
}

func TestDiscoverCardRejectsCrossOriginRedirect(t *testing.T) {
	allowCardTestLoopback(t)
	store := newCardTestStore(t)
	credID := mustCreateCardTestCredential(t, store, true,
		model.SecretItem{Key: "Authorization", Value: "Bearer secret", Location: model.SecretLocationHeader})

	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.WriteString(w, `{"url":"`+r.Host+`/rpc"}`)
	}))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/card", http.StatusFound)
	}))
	defer origin.Close()

	for _, tc := range []struct {
		name         string
		authMode     string
		credentialID uint
	}{
		{name: "none", authMode: model.AgentAuthModeNone},
		{name: "credential", authMode: model.AgentAuthModeCredential, credentialID: credID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := agentgw.DiscoverCard(context.Background(), store, origin.URL+"/card",
				tc.authMode, tc.credentialID, 2*time.Second)
			if err == nil || !strings.Contains(err.Error(), "cross-origin redirect") {
				t.Fatalf("err = %v, want cross-origin redirect rejection", err)
			}
		})
	}
	if got := hits.Load(); got != 0 {
		t.Errorf("cross-origin target hit %d times, want 0", got)
	}
}

func TestDiscoverCardRejectsOversizedBody(t *testing.T) {
	allowCardTestLoopback(t)
	store := newCardTestStore(t)
	body := `{"url":"https://agent.example.test/rpc","pad":"` + strings.Repeat("a", 1<<20) + `"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, body)
	}))
	defer srv.Close()

	_, err := agentgw.DiscoverCard(context.Background(), store, srv.URL+"/card",
		model.AgentAuthModeNone, 0, 2*time.Second)
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("err = %v, want body exceeds size limit", err)
	}
}

// TestRewriteCardMixedInterfacesFollowsDeclaredVersion 覆盖把 1.0 的
// supportedInterfaces 混写进 0.3 卡片的上游：对外形状必须按声明版本生成，
// 不得输出 0.3/1.0 字段混血的卡片。
func TestRewriteCardMixedInterfacesFollowsDeclaredVersion(t *testing.T) {
	const card = `{
		"name": "dsh-a2a-agent",
		"description": "DeepSeek Harness agent over A2A",
		"version": "0.1.0",
		"url": "http://upstream.example.test:41241/a2a/",
		"preferredTransport": "JSONRPC",
		"protocolVersion": "0.3",
		"capabilities": {"streaming": true, "pushNotifications": false},
		"supportedInterfaces": [
			{"url": "http://upstream.example.test:41241/a2a/", "protocolBinding": "JSONRPC", "protocolVersion": "1.0"},
			{"url": "http://upstream.example.test:41241/a2a/", "protocolBinding": "JSONRPC", "protocolVersion": "0.3"}
		],
		"securitySchemes": {},
		"security": []
	}`
	out, err := agentgw.RewriteCard(json.RawMessage(card), "http://gateway.example.test:8080", "dsh", "", "0.3")
	if err != nil {
		t.Fatalf("RewriteCard: %v", err)
	}
	got := decodeCardTestJSON(t, out)
	if got["url"] != "http://gateway.example.test:8080/a2a/dsh" {
		t.Errorf("url = %#v, want gateway url", got["url"])
	}
	if got["preferredTransport"] != "JSONRPC" {
		t.Errorf("preferredTransport = %#v, want JSONRPC", got["preferredTransport"])
	}
	if got["protocolVersion"] != "0.3" {
		t.Errorf("protocolVersion = %#v, want 0.3", got["protocolVersion"])
	}
	for _, removed := range []string{"supportedInterfaces", "securityRequirements"} {
		if _, ok := got[removed]; ok {
			t.Errorf("%q must not appear in a v0.3 card", removed)
		}
	}
	if _, ok := got["security"]; !ok {
		t.Error("v0.3 card must declare security")
	}
	if s := string(out); strings.Contains(s, "upstream.example.test") {
		t.Errorf("rewritten card leaks upstream URL: %s", s)
	}
}
