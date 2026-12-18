package handlers

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"lightpanel/config"
	"lightpanel/models"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func TestFormatSizePreservesFraction(t *testing.T) {
	if got := formatSize(1536); got != "1.5 KB" {
		t.Fatalf("got %q", got)
	}
}

func TestConcurrentJSONWritesRemainValid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	var wg sync.WaitGroup
	for i := 0; i < 24; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := WriteJSON(path, map[string]int{"value": i}); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	var got map[string]int
	if err := LoadJSON(path, &got); err != nil {
		t.Fatal(err)
	}
	leftovers, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".json-*"))
	if len(leftovers) > 0 {
		t.Fatalf("temporary files leaked: %v", leftovers)
	}
}

func TestArchiveRejectsEscapes(t *testing.T) {
	root := filepath.Join(t.TempDir(), "apps")
	os.MkdirAll(root, 0755)
	for _, name := range []string{"../apps-other/pwn", "../pwn", "/tmp/pwn", "C:/pwn", "..\\pwn"} {
		if _, err := archiveTarget(root, name); err == nil {
			t.Errorf("accepted %q", name)
		}
		var b bytes.Buffer
		tw := tar.NewWriter(&b)
		tw.WriteHeader(&tar.Header{Name: name, Mode: 0600, Size: 1})
		tw.Write([]byte("x"))
		tw.Close()
		if extractTarReader(&b, root) {
			t.Errorf("tar accepted %q", name)
		}
	}
	if _, err := archiveTarget(root, "nested/app"); err != nil {
		t.Fatal(err)
	}
}

func TestZipRejectsPrefixSibling(t *testing.T) {
	dir := t.TempDir()
	var data bytes.Buffer
	zw := zip.NewWriter(&data)
	f, _ := zw.Create("../apps-evil/file")
	f.Write([]byte("x"))
	zw.Close()
	archive := filepath.Join(dir, "archive.zip")
	os.WriteFile(archive, data.Bytes(), 0600)
	if extractZip(archive, filepath.Join(dir, "apps")) {
		t.Fatal("zip escaped destination")
	}
}

func TestArchiveRejectsExistingSymlinks(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "link")); err != nil {
		t.Skip("symlinks unavailable: " + err.Error())
	}
	if _, err := archiveTarget(root, "link/file"); err == nil {
		t.Fatal("accepted symlink ancestor")
	}
}

func TestBackupRoundTripAndLegacyPrefix(t *testing.T) {
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, "config", "sessions"), 0700)
	os.MkdirAll(filepath.Join(root, "apps", "demo"), 0755)
	os.WriteFile(filepath.Join(root, "config", "apps.json"), []byte(`{"demo":{"cmd":"./run"}}`), 0600)
	os.WriteFile(filepath.Join(root, "config", "sessions", "secret.json"), []byte(`{}`), 0600)
	os.WriteFile(filepath.Join(root, "apps", "demo", "run"), []byte("hello"), 0755)
	os.WriteFile(filepath.Join(root, "apps", "demo", "pid.pid"), []byte("123"), 0600)
	var buffer bytes.Buffer
	if err := writeBackup(&buffer, root); err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(&buffer)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	stage := t.TempDir()
	if err := stageRestore(gz, stage); err != nil {
		t.Fatal(err)
	}
	value, err := os.ReadFile(filepath.Join(stage, "apps", "demo", "run"))
	if err != nil || string(value) != "hello" {
		t.Fatalf("missing restored binary: %s %v", value, err)
	}
	for _, name := range []string{"config/sessions/secret.json", "apps/demo/pid.pid", "data"} {
		if _, err := os.Stat(filepath.Join(stage, name)); !os.IsNotExist(err) {
			t.Fatalf("unexpected backup entry %s", name)
		}
	}
	var legacy bytes.Buffer
	tw := tar.NewWriter(&legacy)
	payload := []byte(`{"legacy":{"cmd":"./run"}}`)
	tw.WriteHeader(&tar.Header{Name: "data/config/apps.json", Mode: 0600, Size: int64(len(payload))})
	tw.Write(payload)
	tw.Close()
	stage = t.TempDir()
	if err := stageRestore(&legacy, stage); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(stage, "config", "apps.json")); err != nil {
		t.Fatal(err)
	}
}

func TestRestoreRejectsInvalidConfig(t *testing.T) {
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	tw.WriteHeader(&tar.Header{Name: "config/apps.json", Size: 1, Mode: 0600})
	tw.Write([]byte("{"))
	tw.Close()
	if err := stageRestore(&b, t.TempDir()); err == nil {
		t.Fatal("invalid JSON accepted")
	}
}

func TestAllTemplatesRender(t *testing.T) {
	InitTemplates()
	data := map[string]any{"Apps": map[string]models.Project{"a\"<b": {Cmd: "./run --x <value>", Status: "已停止"}}, "Cpu": 1.0, "Mem": 2.0, "Disk": 3.0, "ProcNum": 4, "Ctr": buildContainerView(), "LockTime": 0, "Sources": []models.StoreSource{}, "Tasks": []models.DownloadTask{}, "History": []models.DownloadHistory{}, "Procs": []models.ProcInfo{}, "Pages": []string{}, "Name": "a\"<b", "App": models.StoreApp{}, "CSRFToken": "test"}
	for _, name := range []string{"index", "login", "store", "store_params", "source", "system", "log_list", "log", "setting", "edit", "downloads", "analyze", "cron", "secrets", "notify", "scripts"} {
		t.Run(name, func(t *testing.T) {
			local := make(map[string]any)
			for k, v := range data {
				local[k] = v
			}
			if name == "store" {
				local["Deployed"] = map[string]bool{}
				local["Apps"] = []models.StoreApp{{Name: "Example", Desc: "Demo"}}
			}
			var out bytes.Buffer
			if err := htmlRender.ExecuteTemplate(&out, name, local); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(out.String(), "ZgotmplZ") {
				t.Fatal("template contextual escaping failure")
			}
		})
	}
}

func TestCSRFRequiresExplicitTokenAndPost(t *testing.T) {
	setupTestAccount(t)
	old := sessionDir
	sessionDir = t.TempDir()
	defer func() { sessionDir = old }()
	record := httptest.NewRecorder()
	createSession(record, false)
	cookies := record.Result().Cookies()
	token := ""
	for _, cookie := range cookies {
		if cookie.Name == "lp_csrf" {
			token = cookie.Value
		}
	}
	handler := authWithCSRF(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	for _, tc := range []struct {
		method   string
		explicit bool
		want     int
	}{{"POST", false, 403}, {"POST", true, 204}, {"GET", true, 405}} {
		req := httptest.NewRequest(tc.method, "/start/demo", nil)
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
		if tc.explicit {
			req.Header.Set("X-CSRF-Token", token)
		}
		out := httptest.NewRecorder()
		handler(out, req)
		if out.Code != tc.want {
			t.Errorf("%s explicit=%v: %d != %d", tc.method, tc.explicit, out.Code, tc.want)
		}
	}
}

func TestForwardedIPRequiresTrustedProxy(t *testing.T) {
	t.Setenv("LIGHTPANEL_TRUST_PROXY", "")
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "10.1.2.3:42"
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	if getClientIP(req) != "10.1.2.3" {
		t.Fatal("trusted spoofed forwarded IP")
	}
}

func TestMissingAppActionReportsFailure(t *testing.T) {
	old := config.ConfigApps
	config.ConfigApps = filepath.Join(t.TempDir(), "apps.json")
	defer func() { config.ConfigApps = old }()
	WriteJSON(config.ConfigApps, map[string]models.Project{})
	req := httptest.NewRequest("POST", "/start/missing", nil)
	req.Header.Set("Accept", "application/json")
	out := httptest.NewRecorder()
	startApp(out, req)
	if out.Code == 200 {
		t.Fatal("missing application reported success")
	}
	var result map[string]any
	if json.Unmarshal(out.Body.Bytes(), &result) != nil || result["ok"] != false {
		t.Fatal(out.Body.String())
	}
}

func TestStaticAssetsEmbedded(t *testing.T) {
	for _, name := range []string{"panel.css", "shell.js", "apps.js", "create.js", "cron.js", "secrets.js", "system.js", "terminal.js", "notify.js", "scripts.js"} {
		r := httptest.NewRequest("GET", "/static/"+name, nil)
		w := httptest.NewRecorder()
		staticHandler().ServeHTTP(w, r)
		if w.Code != 200 || w.Body.Len() == 0 {
			t.Fatalf("missing %s", name)
		}
	}
}

// 抽屉回归（2026-12-18）：notify/scripts 曾误用 <aside class="drawer"> + .open，
// 但公共 CSS 的 .drawer 是 <dialog> 样式（showModal/[open] 驱动），
// 结果表单一进页面就常驻显示、JS 还引用了不存在的 backdrop 元素导致整页脚本崩。
// 这里断言抽屉页的模板/脚本契约，防止再犯。
func TestDrawerPagesUseDialogContract(t *testing.T) {
	pages := []struct {
		tmpl, js, id string
	}{
		{"web/templates/notify.html", "web/static/notify.js", "ch-drawer"},
		{"web/templates/scripts.html", "web/static/scripts.js", "ed-drawer"},
		{"web/templates/cron.html", "web/static/cron.js", "taskDrawer"},
	}
	for _, p := range pages {
		t.Run(p.id, func(t *testing.T) {
			tpl, err := webFiles.ReadFile(p.tmpl)
			if err != nil {
				t.Fatal(err)
			}
			body := string(tpl)
			if !strings.Contains(body, `<dialog class="drawer" id="`+p.id+`"`) {
				t.Fatalf("%s 的抽屉必须是 <dialog class=\"drawer\">（公共 CSS 依赖 dialog 的 [open]/backdrop）", p.tmpl)
			}
			if strings.Contains(body, "drawer-backdrop") {
				t.Fatalf("%s 不应有假的 backdrop 元素（dialog 原生 ::backdrop）", p.tmpl)
			}
			js, err := webFiles.ReadFile(p.js)
			if err != nil {
				t.Fatal(err)
			}
			code := string(js)
			if !strings.Contains(code, "showModal()") || !strings.Contains(code, ".close()") {
				t.Fatalf("%s 应用 showModal()/close() 控制抽屉", p.js)
			}
			if strings.Contains(code, "classList.add('open')") || strings.Contains(code, "classList.add(\"open\")") {
				t.Fatalf("%s 不应再用 .open class 控制抽屉", p.js)
			}
		})
	}
}

// 侧栏序号回归（2026-12-18）：曾用 string(rune('1'+index)) 生成序号，
// 第 10/11 项会变成 ':'/';'（截图里显示成两个点）。必须逐项显示 1..N。
func TestSidebarNumbersStayNumeric(t *testing.T) {
	html := sidebarHTML("/")
	if strings.Contains(html, `class="nav-icon">:`) || strings.Contains(html, `class="nav-icon">;`) {
		t.Fatal("侧栏序号出现了 ':' / ';'，字符偏移未修")
	}
	for i := 1; i <= 9; i++ {
		if !strings.Contains(html, `class="nav-icon">`+strconv.Itoa(i)+`<`) {
			t.Fatalf("侧栏缺少序号 %d", i)
		}
	}
	// 当前 11 个固定菜单项，第 10/11 必须是 "10"/"11" 而不是标点。
	for _, n := range []string{"10", "11"} {
		if !strings.Contains(html, `class="nav-icon">`+n+`<`) {
			t.Fatalf("侧栏缺少两位数序号 %s", n)
		}
	}
}

// 侧栏/顶栏回归（2026-12-18）：notify/scripts 两页初版漏了 {{.Sidebar}}/{{.Topbar}}，
// 整页没有侧栏且有布局错位。所有独立页面模板都必须带这套布局骨架。
func TestStandalonePagesIncludeLayoutChrome(t *testing.T) {
	for _, name := range []string{"secrets", "notify", "scripts", "cron"} {
		t.Run(name, func(t *testing.T) {
			raw, err := webFiles.ReadFile("web/templates/" + name + ".html")
			if err != nil {
				t.Fatal(err)
			}
			body := string(raw)
			for _, token := range []string{"{{.Sidebar}}", "{{.Topbar}}", `<div class="main">`, `<div class="content">`} {
				if !strings.Contains(body, token) {
					t.Fatalf("%s 模板缺少布局骨架 %s（侧栏/顶栏会消失）", name, token)
				}
			}
		})
	}
}
