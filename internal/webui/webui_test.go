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

package webui_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"testing"

	"aigate/internal/webui"
)

var scriptTagRE = regexp.MustCompile(`(?is)<script\b[^>]*>`)

// serve 用给定路径请求 Handler 并返回响应。
func serve(t *testing.T, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	webui.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

// requireDist 要求前端产物已构建。CI 的 go 任务只验证可编译（dist 仅含 .gitkeep），
// 此时 /ui/ 返回占位页，首页内容断言需要跳过。
func requireDist(t *testing.T) {
	t.Helper()
	if _, err := os.Stat("dist/index.html"); err != nil {
		t.Skip("webui dist not built; run pnpm --dir webui build")
	}
}

func TestHandlerServesIndex(t *testing.T) {
	rec := serve(t, "/ui/")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("content-type = %q, want text/html", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("cache-control = %q, want no-cache", cc)
	}
	body, _ := io.ReadAll(rec.Body)
	if !strings.Contains(string(body), "<html") {
		t.Fatalf("body does not look like an html page")
	}
}

// TestHandlerSetsSecurityHeaders 覆盖静态托管的所有响应都带最小安全头（含占位页与 404）。
func TestHandlerSetsSecurityHeaders(t *testing.T) {
	for _, target := range []string{"/ui/", "/ui/keys", "/ui/assets/missing-abc123.js"} {
		rec := serve(t, target)
		head := rec.Header()
		if got := head.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Fatalf("%s: x-content-type-options = %q, want nosniff", target, got)
		}
		if got := head.Get("X-Frame-Options"); got != "DENY" {
			t.Fatalf("%s: x-frame-options = %q, want DENY", target, got)
		}
		if got := head.Get("Content-Security-Policy"); !strings.Contains(got, "frame-ancestors 'none'") {
			t.Fatalf("%s: content-security-policy = %q, want frame-ancestors 'none'", target, got)
		}
		if got := head.Get("Referrer-Policy"); got != "no-referrer" {
			t.Fatalf("%s: referrer-policy = %q, want no-referrer", target, got)
		}
	}
}

func TestHandlerFallsBackForClientRoutes(t *testing.T) {
	for _, target := range []string{"/ui/keys", "/ui/models/42/edit"} {
		rec := serve(t, target)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200 fallback", target, rec.Code)
		}
	}
}

func TestHandlerReturns404ForMissingAssets(t *testing.T) {
	rec := serve(t, "/ui/assets/missing-abc123.js")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestHandlerRejectsPathTraversal(t *testing.T) {
	rec := serve(t, "/ui/../../go.mod")
	if rec.Code == http.StatusOK {
		body, _ := io.ReadAll(rec.Body)
		if strings.Contains(string(body), "module aigate") {
			t.Fatalf("served a file outside dist")
		}
	}
}

// TestHandlerCSPAllowsOnlySelfScripts 断言主题脚本外置后 CSP 未放宽：script-src 只允许同源脚本。
func TestHandlerCSPAllowsOnlySelfScripts(t *testing.T) {
	for _, target := range []string{"/ui/", "/ui/keys", "/ui/theme-init.js", "/ui/assets/missing-abc123.js"} {
		csp := serve(t, target).Header().Get("Content-Security-Policy")
		if got := cspDirective(csp, "script-src"); got != "'self'" {
			t.Fatalf("%s: script-src = %q, want %q (CSP: %q)", target, got, "'self'", csp)
		}
	}
}

// cspDirective 取出 CSP 中指定指令的值（不含指令名）。
func cspDirective(csp, name string) string {
	for _, directive := range strings.Split(csp, ";") {
		directive = strings.TrimSpace(directive)
		if strings.HasPrefix(directive, name+" ") {
			return strings.TrimSpace(strings.TrimPrefix(directive, name))
		}
	}
	return ""
}

// TestIndexHasNoInlineScript 断言返回的首页没有内联脚本，外部主题脚本先于模块入口加载。
func TestIndexHasNoInlineScript(t *testing.T) {
	requireDist(t)
	rec := serve(t, "/ui/")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body, _ := io.ReadAll(rec.Body)
	html := string(body)
	tags := scriptTagRE.FindAllString(html, -1)
	if len(tags) == 0 {
		t.Fatalf("index.html has no script tags")
	}
	for _, tag := range tags {
		if !strings.Contains(tag, "src=") {
			t.Fatalf("index.html contains an inline script: %s", tag)
		}
	}
	themeAt := strings.Index(html, `src="/ui/theme-init.js"`)
	moduleAt := strings.Index(html, `type="module"`)
	if themeAt < 0 || moduleAt < 0 || themeAt > moduleAt {
		t.Fatalf("theme-init.js must be referenced before the module entry (theme=%d, module=%d)", themeAt, moduleAt)
	}
}

// TestThemeInitScriptServed 断言外部主题脚本经 /ui/ 正常提供且保持原有 localStorage 键与 dark class 逻辑。
func TestThemeInitScriptServed(t *testing.T) {
	requireDist(t)
	rec := serve(t, "/ui/theme-init.js")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
		t.Fatalf("content-type = %q, want a JavaScript type", ct)
	}
	body, _ := io.ReadAll(rec.Body)
	js := string(body)
	for _, want := range []string{`"aigate.ui.theme"`, `classList.add("dark")`, "colorScheme"} {
		if !strings.Contains(js, want) {
			t.Fatalf("theme-init.js does not contain %s", want)
		}
	}
}

// TestThemeInitSourceIsExternal 在未构建前端产物的环境下同样防止内联主题脚本回归。
func TestThemeInitSourceIsExternal(t *testing.T) {
	index, err := os.ReadFile("../../webui/index.html")
	if err != nil {
		t.Fatalf("read webui/index.html: %v", err)
	}
	html := string(index)
	tags := scriptTagRE.FindAllString(html, -1)
	if len(tags) == 0 {
		t.Fatalf("webui/index.html has no script tags")
	}
	for _, tag := range tags {
		if !strings.Contains(tag, "src=") {
			t.Fatalf("webui/index.html contains an inline script: %s", tag)
		}
	}
	if !strings.Contains(html, `src="/theme-init.js"`) {
		t.Fatalf("webui/index.html does not reference /theme-init.js")
	}
	js, err := os.ReadFile("../../webui/public/theme-init.js")
	if err != nil {
		t.Fatalf("read webui/public/theme-init.js: %v", err)
	}
	for _, want := range []string{`"aigate.ui.theme"`, `classList.add("dark")`, "colorScheme"} {
		if !strings.Contains(string(js), want) {
			t.Fatalf("webui/public/theme-init.js does not contain %s", want)
		}
	}
}
