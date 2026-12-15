package handlers

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// 新路由 /cron 的页面渲染测试（规范 D2：新增路由必须带测试）。
func TestCronPageRenders(t *testing.T) {
	InitTemplates()
	cronTestEnv(t)
	// 先建一个任务，页面才有卡片可断言（空态分支单独测）
	rec := cronPost(t, apiCronCreate, url.Values{
		"name": {"页面任务"}, "schedule": {"* * * * *"}, "command": {"echo hi"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("建任务失败: %s", rec.Body.String())
	}

	req := httptest.NewRequest(http.MethodGet, "/cron", nil)
	rec = httptest.NewRecorder()
	cronPage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"定时任务", "新建任务", "cron.js", `data-action="run"`, `data-action="logs"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("页面缺少 %q", want)
		}
	}
}

// 空态：还没有任务时展示引导卡而不是空白。
func TestCronPageEmptyState(t *testing.T) {
	InitTemplates()
	cronTestEnv(t)
	req := httptest.NewRequest(http.MethodGet, "/cron", nil)
	rec := httptest.NewRecorder()
	cronPage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "还没有定时任务") {
		t.Fatalf("空态应展示引导卡")
	}
}

func TestCronPageRejectsNonGET(t *testing.T) {
	InitTemplates()
	req := httptest.NewRequest(http.MethodPost, "/cron", nil)
	rec := httptest.NewRecorder()
	cronPage(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST 状态码 = %d，期望 405", rec.Code)
	}
}

func TestCronPreviewAPI(t *testing.T) {
	InitTemplates()
	// 空格必须编码，否则 httptest 会把路径解析坏
	req := httptest.NewRequest(http.MethodGet, "/api/cron/preview?schedule="+url.QueryEscape("*/5 * * * *"), nil)
	rec := httptest.NewRecorder()
	apiCronPreview(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "next_run_text") {
		t.Fatalf("预览响应缺少 next_run_text: %s", rec.Body.String())
	}
	// 非法表达式：ok=false
	req = httptest.NewRequest(http.MethodGet, "/api/cron/preview?schedule="+url.QueryEscape("bad"), nil)
	rec = httptest.NewRecorder()
	apiCronPreview(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":false`) {
		t.Fatalf("非法表达式应返回 ok=false，实际 %d: %s", rec.Code, rec.Body.String())
	}
}

func TestCronLogsAPIUnknownTask(t *testing.T) {
	InitTemplates()
	req := httptest.NewRequest(http.MethodGet, "/api/cron/logs/nonexistent", nil)
	rec := httptest.NewRecorder()
	apiCronLogs(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("未知任务日志应 404，实际 %d", rec.Code)
	}
}
