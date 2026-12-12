package handlers

import (
	"io/fs"
	"strings"
	"testing"
)

// 静态资源必须带内容指纹查询串：面板在 Cloudflare 后面，边缘缓存会复用旧脚本，
// 只发 ETag 拦不住（实测：HTML 新版 + apps.js 旧版 → 新按钮点了没反应）。
func TestAssetAddsContentFingerprint(t *testing.T) {
	got := asset("apps.js")
	if !strings.HasPrefix(got, "/static/apps.js?v=") {
		t.Fatalf("asset() = %q，期望 /static/apps.js?v=<指纹>", got)
	}
	if len(strings.TrimPrefix(got, "/static/apps.js?v=")) < 8 {
		t.Fatalf("指纹过短: %q", got)
	}
	if again := asset("apps.js"); again != got {
		t.Fatalf("同一进程内指纹应稳定：%q ≠ %q", got, again)
	}
	if asset("/panel.css") != "/static/panel.css?v="+staticAssetVersion() {
		t.Fatalf("带前导斜杠的入参应被规范化: %q", asset("/panel.css"))
	}
}

// 模板里不允许再有裸静态引用，否则那一条会绕过指纹、被 CDN 复用旧版本。
func TestTemplatesUseAssetHelper(t *testing.T) {
	entries, err := fs.ReadDir(webFiles, "web/templates")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		raw, readErr := fs.ReadFile(webFiles, "web/templates/"+entry.Name())
		if readErr != nil {
			t.Fatal(readErr)
		}
		src := string(raw)
		for _, bare := range []string{`href="/static/`, `src="/static/`} {
			if strings.Contains(src, bare) {
				t.Fatalf("%s 存在未加指纹的静态引用: %s", entry.Name(), bare)
			}
		}
	}
}
