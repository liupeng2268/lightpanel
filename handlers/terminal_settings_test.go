package handlers

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"lightpanel/config"
)

func TestSaveTerminalToggle(t *testing.T) {
	old := config.ConfigTerminal
	dir := t.TempDir()
	config.ConfigTerminal = filepath.Join(dir, "terminal.json")
	defer func() { config.ConfigTerminal = old }()

	form := url.Values{"enabled": {"1"}}
	req := httptest.NewRequest(http.MethodPost, "/setting/save-terminal", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	saveTerminal(rec, req)

	if !loadTerminalConfig().Enabled {
		t.Fatalf("开启后应持久化 enabled=true")
	}

	// 关闭分支：不带 enabled 字段
	form2 := url.Values{}
	req2 := httptest.NewRequest(http.MethodPost, "/setting/save-terminal", strings.NewReader(form2.Encode()))
	req2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec2 := httptest.NewRecorder()
	saveTerminal(rec2, req2)
	if loadTerminalConfig().Enabled {
		t.Fatalf("关闭后应持久化 enabled=false")
	}
}
