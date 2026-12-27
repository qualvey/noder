package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// TestMountSPA_FallbackRules 覆盖 SPA 兜底规则（2026-12-27 二级路由白屏事故回归）：
// 资产/扩展名路径未命中文件必须 404 而非回 index.html；深层前端路由必须拿到 index。
func TestMountSPA_FallbackRules(t *testing.T) {
	r := chi.NewMux()
	mountSPA(r)

	cases := []struct {
		name       string
		path       string
		wantStatus int
		wantCT     string // 子串包含；空=不查
	}{
		{"missing asset js is 404 not html", "/agents/assets/index-abc123.js", http.StatusNotFound, ""},
		{"missing asset css is 404", "/assets/index-abc123.css", http.StatusNotFound, ""},
		{"missing static file is 404", "/static/missing.png", http.StatusNotFound, ""},
		{"unknown api is json 404", "/api/does-not-exist", http.StatusNotFound, ""},
		{"agent detail deep link serves index", "/agents/c6a3f2a1b2c3", http.StatusOK, "text/html"},
		{"tools deep link serves index", "/tools/watermark", http.StatusOK, "text/html"},
		{"root serves index", "/", http.StatusOK, "text/html"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, c.path, nil)
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != c.wantStatus {
				t.Fatalf("GET %s: status = %d, want %d (body %.120q)", c.path, rec.Code, c.wantStatus, rec.Body.String())
			}
			if c.wantCT != "" && !strings.Contains(rec.Header().Get("Content-Type"), c.wantCT) {
				t.Fatalf("GET %s: Content-Type = %q, want contains %q", c.path, rec.Header().Get("Content-Type"), c.wantCT)
			}
			if c.wantStatus == http.StatusNotFound && strings.Contains(rec.Header().Get("Content-Type"), "text/html") {
				t.Fatalf("GET %s: 404 must not be text/html (SPA 掩盖错误), got body %.120q", c.path, rec.Body.String())
			}
		})
	}
}
