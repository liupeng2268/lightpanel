package handlers

// T4 脚本区测试。覆盖：文件名校验（路径穿越）、单文件/总量上限、
// 保存/读取/删除/上传/下载、API 行为。

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lightpanel/config"
)

func scriptsTestEnv(t *testing.T) {
	t.Helper()
	oldData, oldCfg := config.DataDir, config.ConfigDir
	dir := t.TempDir()
	config.DataDir = dir
	config.ConfigDir = filepath.Join(dir, "config")
	t.Cleanup(func() { config.DataDir, config.ConfigDir = oldData, oldCfg })
}

func postForm(t *testing.T, h http.HandlerFunc, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

// 路径穿越：文件名校验必须拒绝所有变体。
func TestScriptNameRejectsTraversal(t *testing.T) {
	scriptsTestEnv(t)
	bad := []string{
		"../escape.sh", "a/../b.sh", "a/b.sh", `a\b.sh`, "a\\b.sh",
		"..", ".", "a..b.sh", "a b.sh", "a\tb.sh", "a\nb.sh",
		"a:b.sh", "a*b.sh", "a?b.sh", "a\"b.sh", "a<b.sh", "a|b.sh",
		strings.Repeat("x", 129),
	}
	for _, name := range bad {
		if err := validateScriptName(name); err == nil {
			t.Errorf("文件名 %q 应被拒绝", name)
		}
	}
	good := []string{"backup.sh", "notify.py", "脚本一.sh", "a-b_c.js", "x.sql", "bin"}
	for _, name := range good {
		if err := validateScriptName(name); err != nil {
			t.Errorf("文件名 %q 应被接受: %v", name, err)
		}
	}
}

// safeScriptPath 越界核验：路径必须仍在脚本目录内。
func TestSafeScriptPathStaysInside(t *testing.T) {
	scriptsTestEnv(t)
	good, err := safeScriptPath("ok.sh")
	if err != nil {
		t.Fatal(err)
	}
	dir := scriptsDir()
	if !strings.HasPrefix(good, filepath.Clean(dir)+string(os.PathSeparator)) {
		t.Fatalf("路径 %q 不在脚本目录 %q 内", good, dir)
	}
	if _, err := safeScriptPath(filepath.Join("sub", "x.sh")); err == nil {
		t.Fatal("子目录名应被拒")
	}
}

// 保存 → 落盘 → 列表可见，运行命令渲染正确。
func TestScriptSaveRoundTrip(t *testing.T) {
	scriptsTestEnv(t)
	rec := postForm(t, apiScriptSave, url.Values{
		"name": {"hello.sh"}, "content": {"#!/bin/bash\necho hi"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("保存失败: %s", rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(scriptsDir(), "hello.sh")); err != nil {
		t.Fatal("文件未落盘")
	}
	rec = httptest.NewRecorder()
	apiScriptsList(rec, httptest.NewRequest(http.MethodGet, "/api/scripts", nil))
	var data struct {
		Scripts []scriptInfo `json:"scripts"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	if len(data.Scripts) != 1 || data.Scripts[0].Name != "hello.sh" {
		t.Fatalf("列表异常: %+v", data.Scripts)
	}
	if !strings.Contains(data.Scripts[0].Command, "bash ") {
		t.Fatalf("运行命令应渲染为 bash: %q", data.Scripts[0].Command)
	}
}

// 单文件上限：超过 1MB 拒绝。
func TestScriptSaveEnforcesFileLimit(t *testing.T) {
	scriptsTestEnv(t)
	big := strings.Repeat("x", scriptsMaxFileBytes+1)
	rec := postForm(t, apiScriptSave, url.Values{
		"name": {"big.sh"}, "content": {big},
	})
	if rec.Code == http.StatusOK {
		t.Fatal("超限文件应被拒绝")
	}
}

// 总量上限：脚本区总量超 64MB 拒绝新建。
func TestScriptSaveEnforcesTotalLimit(t *testing.T) {
	scriptsTestEnv(t)
	os.MkdirAll(scriptsDir(), 0755)
	big := filepath.Join(scriptsDir(), "filler.bin")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(f, io.LimitReader(strings.NewReader(strings.Repeat("x", scriptsMaxTotal)), scriptsMaxTotal)); err != nil {
		t.Fatal(err)
	}
	f.Close()
	rec := postForm(t, apiScriptSave, url.Values{
		"name": {"new.sh"}, "content": {"echo hi"},
	})
	if rec.Code == http.StatusOK {
		t.Fatal("总量超限时新建应被拒绝")
	}
}

// 删除：穿越拒绝；正常删除生效。
func TestScriptDelete(t *testing.T) {
	scriptsTestEnv(t)
	rec := postForm(t, apiScriptDelete, url.Values{"name": {"../../etc/passwd"}})
	if rec.Code == http.StatusOK {
		t.Fatal("穿越删除应被拒绝")
	}
	os.MkdirAll(scriptsDir(), 0755)
	os.WriteFile(filepath.Join(scriptsDir(), "todelete.sh"), []byte("x"), 0600)
	rec = postForm(t, apiScriptDelete, url.Values{"name": {"todelete.sh"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("删除失败: %s", rec.Body.String())
	}
	if _, err := os.Stat(filepath.Join(scriptsDir(), "todelete.sh")); !os.IsNotExist(err) {
		t.Fatal("文件仍存在")
	}
}

// 下载仅限脚本区内（穿越返回 404 而非内容）。
func TestScriptDownloadConfined(t *testing.T) {
	scriptsTestEnv(t)
	os.MkdirAll(scriptsDir(), 0755)
	os.WriteFile(filepath.Join(scriptsDir(), "dl.sh"), []byte("#!/bin/bash"), 0600)

	rec := httptest.NewRecorder()
	apiScriptDownload(rec, httptest.NewRequest(http.MethodGet, "/api/scripts/download?name=dl.sh", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "#!/bin/bash") {
		t.Fatalf("正常下载失败: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	apiScriptDownload(rec, httptest.NewRequest(http.MethodGet, "/api/scripts/download?name=../../etc/hostname", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("穿越下载应 404，得到 %d", rec.Code)
	}
}

// 上传：multipart 单文件落盘，内容完整。
func TestScriptUpload(t *testing.T) {
	scriptsTestEnv(t)
	body := &strings.Builder{}
	body.WriteString("--boundary\r\n")
	body.WriteString("Content-Disposition: form-data; name=\"file\"; filename=\"up.sh\"\r\n")
	body.WriteString("Content-Type: text/x-sh\r\n\r\n")
	body.WriteString("#!/bin/bash\necho uploaded\r\n")
	body.WriteString("--boundary--\r\n")

	req := httptest.NewRequest(http.MethodPost, "/api/scripts/upload", strings.NewReader(body.String()))
	req.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")
	rec := httptest.NewRecorder()
	apiScriptUpload(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("上传失败: %s", rec.Body.String())
	}
	content, err := os.ReadFile(filepath.Join(scriptsDir(), "up.sh"))
	if err != nil || !strings.Contains(string(content), "uploaded") {
		t.Fatalf("上传内容异常: %v %q", err, content)
	}
}
