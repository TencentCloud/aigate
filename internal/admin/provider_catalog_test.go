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
	"net/http"
	"testing"

	"aigate/internal/providercatalog"
)

func TestGetProviderCatalog(t *testing.T) {
	srv, _, token := newAdminServer(t)
	status, raw := doRequest(t, srv, http.MethodGet, "/admin/provider-catalog", token, nil)
	if status != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body=%s)", status, raw)
	}
	var got providercatalog.Catalog
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode catalog: %v", err)
	}
	if len(got.Providers) == 0 || got.Version == "" {
		t.Fatalf("empty catalog returned: %+v", got)
	}
	found := false
	foundPeakPricing := false
	for _, p := range got.Providers {
		if p.Key == "openai" && len(p.Models) > 0 {
			found = true
		}
		if p.Key != "deepseek" {
			continue
		}
		for _, m := range p.Models {
			if m.ID != "deepseek-flash" {
				continue
			}
			if m.Pricing == nil || m.Pricing.Currency != "CNY" || m.Pricing.PeakHours == nil || len(m.Pricing.Rates) == 0 {
				t.Fatalf("deepseek-flash pricing over HTTP = %+v", m.Pricing)
			}
			foundPeakPricing = true
		}
	}
	if !found {
		t.Fatalf("catalog response missing openai provider with models")
	}
	if !foundPeakPricing {
		t.Fatalf("catalog response missing deepseek-flash with CNY peak pricing")
	}
}

func TestGetProviderCatalogRequiresAdmin(t *testing.T) {
	srv, _ := newTestServer(t)
	status, _ := doRequest(t, srv, http.MethodGet, "/admin/provider-catalog", "", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", status)
	}
}
