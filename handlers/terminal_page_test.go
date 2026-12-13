package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTerminalPageDisabledShowsHint(t *testing.T) {
	InitTemplates()
	req := httptest.NewRequest(http.MethodGet, "/terminal", nil)
	rec := httptest.NewRecorder()
	terminalPage(rec, req)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 %d，期望 200", rec.Code)
	}
	if !strings.Contains(body, "终端未启用") {
		t.Fatalf("未启用时应展示提示，实际响应不含「终端未启用」")
	}
}

// 启用分支含 terminal-host 与 terminal.js 引用；渲染一遍防止模板语法或字段名写错。
func TestTerminalPageEnabledRendersHost(t *testing.T) {
	InitTemplates()
	var out strings.Builder
	data := map[string]any{
		"Sidebar":         "",
		"Topbar":          "",
		"TerminalEnabled": true,
		"IdleTimeoutSec":  600,
	}
	if err := htmlRender.ExecuteTemplate(&out, "terminal", data); err != nil {
		t.Fatal(err)
	}
	body := out.String()
	for _, want := range []string{"terminal-host", "terminal.js", "空闲 600 秒"} {
		if !strings.Contains(body, want) {
			t.Fatalf("启用分支缺少 %q", want)
		}
	}
}
