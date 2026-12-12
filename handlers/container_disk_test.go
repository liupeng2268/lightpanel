package handlers

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiskQuotaBytesFromEnv(t *testing.T) {
	cases := map[string]uint64{
		"":      0,
		"15360": 15 * 1024 * 1024 * 1024,
		"0":     0,
		"abc":   0,
		"-1":    0,
		" 512\n": 512 * 1024 * 1024,
	}
	for raw, want := range cases {
		t.Setenv(diskQuotaEnv, raw)
		if got := diskQuotaBytes(); got != want {
			t.Fatalf("LIGHTPANEL_DISK_QUOTA_MB=%q → %d，期望 %d", raw, got, want)
		}
	}
}

func TestDiskViewWithoutQuota(t *testing.T) {
	value, note, percent := diskView(0, 345*1024*1024)
	if value != "未提供" {
		t.Fatalf("无配额时值应为「未提供」，得到 %q", value)
	}
	if percent != 0 {
		t.Fatalf("无配额时不应有百分比，得到 %d", percent)
	}
	if !strings.Contains(note, diskQuotaEnv) {
		t.Fatalf("无配额时应提示注入变量，得到 %q", note)
	}
}

func TestDiskViewWithQuotaClampsPercent(t *testing.T) {
	quota := uint64(15 * 1024 * 1024 * 1024)
	value, note, percent := diskView(quota, int64(quota)+1024)
	if value != "15.0 GB" {
		t.Fatalf("配额文案 = %q，期望 15.0 GB", value)
	}
	if percent != 100 {
		t.Fatalf("超额应封顶 100，得到 %d", percent)
	}
	if !strings.Contains(note, "面板数据") {
		t.Fatalf("口径说明缺失: %q", note)
	}
}

func TestWalkDirSizeSkipsMissingRoot(t *testing.T) {
	if got := walkDirSize(filepath.Join(t.TempDir(), "not-exist")); got != 0 {
		t.Fatalf("目录不存在应返回 0，得到 %d", got)
	}
}

func TestDataDirUsageCountsRegularFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "apps", "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "apps", "demo", "bin"), []byte(strings.Repeat("x", 1000)), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := walkDirSize(root); got != 1002 {
		t.Fatalf("目录占用 = %d，期望 1002", got)
	}
}

// 嵌入资源没有 ModTime，必须自带 ETag 并强制回源校验，
// 否则新旧脚本会混用（HTML 已含容器标签而 apps.js 仍是旧版，点了没反应）。
func TestStaticHandlerSendsETagAndRevalidates(t *testing.T) {
	request := func(ifNoneMatch string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/static/apps.js", nil)
		if ifNoneMatch != "" {
			r.Header.Set("If-None-Match", ifNoneMatch)
		}
		w := httptest.NewRecorder()
		staticHandler().ServeHTTP(w, r)
		return w
	}

	first := request("")
	if first.Code != 200 || first.Body.Len() == 0 {
		t.Fatalf("首次请求应返回内容，得到 %d", first.Code)
	}
	if got := first.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q，期望 no-cache", got)
	}
	etag := first.Header().Get("ETag")
	if len(etag) < 4 || !strings.HasPrefix(etag, `"`) {
		t.Fatalf("ETag 缺失或格式错误: %q", etag)
	}

	if again := request(etag); again.Code != 304 || again.Body.Len() != 0 {
		t.Fatalf("带相同 ETag 应 304，得到 %d / %d 字节", again.Code, again.Body.Len())
	}
	if changed := request(`"deadbeef"`); changed.Code != 200 {
		t.Fatalf("ETag 不匹配应重新下发，得到 %d", changed.Code)
	}
}
