package handlers

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTerminalWSRejectsNoSession(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/terminal/ws", nil)
	rec := httptest.NewRecorder()
	terminalWS(rec, req) // 无 lp_session cookie
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("未登录应 401，实际 %d", rec.Code)
	}
}
