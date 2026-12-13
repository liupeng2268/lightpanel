package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// /api/system 是系统监控页 5 秒局部刷新的数据源。
// 键名必须与前端取值一致（小写），否则前端拿到 "RssBytes" 这类 Go 风格键会静默取到 undefined。
func TestApiSystemJSONShape(t *testing.T) {
	rec := httptest.NewRecorder()
	apiSystem(rec, httptest.NewRequest(http.MethodGet, "/api/system", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", rec.Code)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q，期望 no-store（监控数据不能被边缘缓存）", got)
	}

	var payload map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	for _, key := range []string{"cpu", "mem", "disk", "processes", "procs", "container", "updated_at"} {
		if _, ok := payload[key]; !ok {
			t.Fatalf("响应缺少字段 %q", key)
		}
	}

	// 进程列表至少含被测进程自身，可用来校验键名。
	var procs []map[string]json.RawMessage
	if err := json.Unmarshal(payload["procs"], &procs); err != nil {
		t.Fatalf("procs 不是数组: %v", err)
	}
	if len(procs) == 0 {
		t.Fatal("procs 为空：至少应包含本测试进程")
	}
	for _, key := range []string{"pid", "name", "cpu", "mem_percent", "rss_bytes", "mem_text", "owner"} {
		if _, ok := procs[0][key]; !ok {
			t.Fatalf("进程项缺少字段 %q", key)
		}
	}
	if raw := string(payload["procs"]); strings.Contains(raw, `"RssBytes"`) || strings.Contains(raw, `"MemText"`) {
		t.Fatalf("进程项仍在用 Go 风格键名，前端取不到值：%s", raw[:min(len(raw), 200)])
	}
}

func TestApiSystemRejectsNonGET(t *testing.T) {
	rec := httptest.NewRecorder()
	apiSystem(rec, httptest.NewRequest(http.MethodPost, "/api/system", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("状态码 = %d，期望 405", rec.Code)
	}
}
