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
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"aigate/internal/agentgw"
	"aigate/internal/model"
)

func TestCardSkillCount(t *testing.T) {
	tests := []struct {
		name string
		card string
		want int
	}{
		{name: "two skills", card: `{"skills":[{"id":"a"},{"name":"b"}]}`, want: 2},
		{name: "missing skills", card: `{}`, want: 0},
		{name: "skills null", card: `{"skills":null}`, want: 0},
		{name: "skills not array", card: `{"skills":"x"}`, want: 0},
		{name: "invalid json", card: `not json`, want: 0},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := agentgw.CardSkillCount(json.RawMessage(tc.card)); got != tc.want {
				t.Errorf("CardSkillCount(%s) = %d, want %d", tc.card, got, tc.want)
			}
		})
	}
}

func TestClassifyCardProbeError(t *testing.T) {
	allowCardTestLoopback(t)
	store := newCardTestStore(t)

	discover := func(ctx context.Context, cardURL, authMode string, credentialID uint, timeout time.Duration) (error, string) {
		t.Helper()
		_, err := agentgw.DiscoverCard(ctx, store, cardURL, authMode, credentialID, timeout)
		if err == nil {
			t.Fatal("DiscoverCard succeeded, want error")
		}
		return err, agentgw.ClassifyCardProbeError(err)
	}

	t.Run("status codes", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			status int
			want   string
		}{
			{name: "401", status: http.StatusUnauthorized, want: agentgw.ProbeErrorUnauthorized},
			{name: "403", status: http.StatusForbidden, want: agentgw.ProbeErrorUnauthorized},
			{name: "500", status: http.StatusInternalServerError, want: agentgw.ProbeErrorUnreachable},
			{name: "404", status: http.StatusNotFound, want: agentgw.ProbeErrorInvalidCard},
		} {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.WriteHeader(tc.status)
				}))
				defer srv.Close()
				err, got := discover(context.Background(), srv.URL+"/card", model.AgentAuthModeNone, 0, 2*time.Second)
				if got != tc.want {
					t.Fatalf("ClassifyCardProbeError(%v) = %q, want %q", err, got, tc.want)
				}
			})
		}
	})

	t.Run("200 with invalid card body", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			body string
		}{
			{name: "not a JSON object", body: `[]`},
			{name: "missing JSON-RPC interface", body: `{"name":"nope","url":"https://x.example.test/rpc","preferredTransport":"GRPC"}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					_, _ = io.WriteString(w, tc.body)
				}))
				defer srv.Close()
				err, got := discover(context.Background(), srv.URL+"/card", model.AgentAuthModeNone, 0, 2*time.Second)
				if got != agentgw.ProbeErrorInvalidCard {
					t.Fatalf("ClassifyCardProbeError(%v) = %q, want %q", err, got, agentgw.ProbeErrorInvalidCard)
				}
			})
		}
	})

	t.Run("oversized body", func(t *testing.T) {
		body := `{"url":"https://agent.example.test/rpc","pad":"` + strings.Repeat("a", 1<<20) + `"}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, body)
		}))
		defer srv.Close()
		err, got := discover(context.Background(), srv.URL+"/card", model.AgentAuthModeNone, 0, 2*time.Second)
		if got != agentgw.ProbeErrorInvalidCard {
			t.Fatalf("ClassifyCardProbeError(%v) = %q, want %q", err, got, agentgw.ProbeErrorInvalidCard)
		}
	})

	t.Run("cross-origin redirect", func(t *testing.T) {
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"url":"https://agent.example.test/rpc"}`)
		}))
		defer target.Close()
		origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/card", http.StatusFound)
		}))
		defer origin.Close()
		err, got := discover(context.Background(), origin.URL+"/card", model.AgentAuthModeNone, 0, 2*time.Second)
		if got != agentgw.ProbeErrorUnreachable {
			t.Fatalf("ClassifyCardProbeError(%v) = %q, want %q", err, got, agentgw.ProbeErrorUnreachable)
		}
	})

	t.Run("preflight config errors", func(t *testing.T) {
		for _, tc := range []struct {
			name         string
			cardURL      string
			authMode     string
			credentialID uint
			want         string
		}{
			{name: "invalid card_url", cardURL: "ftp://example.test/card", authMode: model.AgentAuthModeNone, want: agentgw.ProbeErrorInvalidConfig},
			{name: "credential id missing", cardURL: "https://agent.example.test/card", authMode: model.AgentAuthModeCredential, credentialID: 0, want: agentgw.ProbeErrorInvalidConfig},
			{name: "credential not found", cardURL: "https://agent.example.test/card", authMode: model.AgentAuthModeCredential, credentialID: 99999, want: agentgw.ProbeErrorUnauthorized},
		} {
			t.Run(tc.name, func(t *testing.T) {
				err, got := discover(context.Background(), tc.cardURL, tc.authMode, tc.credentialID, 2*time.Second)
				if got != tc.want {
					t.Fatalf("ClassifyCardProbeError(%v) = %q, want %q", err, got, tc.want)
				}
			})
		}
	})

	t.Run("timeout", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			time.Sleep(100 * time.Millisecond)
			_, _ = io.WriteString(w, `{"url":"https://agent.example.test/rpc"}`)
		}))
		defer srv.Close()
		err, got := discover(context.Background(), srv.URL+"/card", model.AgentAuthModeNone, 0, 20*time.Millisecond)
		if got != agentgw.ProbeErrorTimeout {
			t.Fatalf("ClassifyCardProbeError(%v) = %q, want %q", err, got, agentgw.ProbeErrorTimeout)
		}
	})

	t.Run("candidate fallback combinations", func(t *testing.T) {
		for _, tc := range []struct {
			name       string
			modern     int
			modernBody string
			legacy     int
			legacyBody string
			want       string
			wantErrSub string
		}{
			{name: "401 then 404", modern: http.StatusUnauthorized, legacy: http.StatusNotFound, want: agentgw.ProbeErrorUnauthorized, wantErrSub: "unexpected status 404"},
			{name: "500 then 404", modern: http.StatusInternalServerError, legacy: http.StatusNotFound, want: agentgw.ProbeErrorUnreachable, wantErrSub: "unexpected status 404"},
			{name: "404 then 500", modern: http.StatusNotFound, legacy: http.StatusInternalServerError, want: agentgw.ProbeErrorUnreachable, wantErrSub: "unexpected status 500"},
			{
				name:       "401 then 200 invalid card",
				modern:     http.StatusUnauthorized,
				legacy:     http.StatusOK,
				legacyBody: `[]`,
				want:       agentgw.ProbeErrorUnauthorized,
				wantErrSub: "agent card is not a JSON object",
			},
			{
				name:       "500 then 200 missing JSON-RPC interface",
				modern:     http.StatusInternalServerError,
				legacy:     http.StatusOK,
				legacyBody: `{"name":"nope","url":"https://x.example.test/rpc","preferredTransport":"GRPC"}`,
				want:       agentgw.ProbeErrorUnreachable,
				wantErrSub: "agent has no JSON-RPC interface",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch r.URL.Path {
					case "/.well-known/agent-card.json":
						if tc.modern == http.StatusOK {
							_, _ = io.WriteString(w, tc.modernBody)
							return
						}
						w.WriteHeader(tc.modern)
					case "/.well-known/agent.json":
						if tc.legacy == http.StatusOK {
							_, _ = io.WriteString(w, tc.legacyBody)
							return
						}
						w.WriteHeader(tc.legacy)
					default:
						http.NotFound(w, r)
					}
				}))
				defer srv.Close()
				err, got := discover(context.Background(), srv.URL, model.AgentAuthModeNone, 0, 2*time.Second)
				if got != tc.want {
					t.Fatalf("ClassifyCardProbeError(%v) = %q, want %q", err, got, tc.want)
				}
				if !strings.Contains(err.Error(), tc.wantErrSub) {
					t.Fatalf("err = %v, want last candidate error containing %q", err, tc.wantErrSub)
				}
			})
		}
	})

	t.Run("first candidate 2xx invalid card does not fall back", func(t *testing.T) {
		var legacyHits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/.well-known/agent-card.json":
				_, _ = io.WriteString(w, `[]`)
			case "/.well-known/agent.json":
				legacyHits.Add(1)
				_, _ = io.WriteString(w, `{"url":"https://agent.example.test/rpc"}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		err, got := discover(context.Background(), srv.URL, model.AgentAuthModeNone, 0, 2*time.Second)
		if got != agentgw.ProbeErrorInvalidCard {
			t.Fatalf("ClassifyCardProbeError(%v) = %q, want %q", err, got, agentgw.ProbeErrorInvalidCard)
		}
		if legacyHits.Load() != 0 {
			t.Fatalf("legacy candidate requested %d times, want 0", legacyHits.Load())
		}
	})

	t.Run("context canceled", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, `{"url":"https://agent.example.test/rpc"}`)
		}))
		defer srv.Close()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err, got := discover(ctx, srv.URL+"/card", model.AgentAuthModeNone, 0, 2*time.Second)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want errors.Is(err, context.Canceled)", err)
		}
		if got != agentgw.ProbeErrorUnreachable {
			t.Fatalf("ClassifyCardProbeError(%v) = %q, want %q", err, got, agentgw.ProbeErrorUnreachable)
		}
	})

	t.Run("unknown error", func(t *testing.T) {
		if got := agentgw.ClassifyCardProbeError(errors.New("boom")); got != agentgw.ProbeErrorInvalidCard {
			t.Fatalf("ClassifyCardProbeError(errors.New(\"boom\")) = %q, want %q", got, agentgw.ProbeErrorInvalidCard)
		}
	})
}
