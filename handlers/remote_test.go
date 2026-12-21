package handlers

// 节点互联 + 远程执行（C3）测试。
// 重点不是"接口能跑通"，而是三条边界必须失效时报错而不是静默降级：
//   1. 未启用 / 缺令牌 → 拒绝（403），不给任何可执行路径；
//   2. 令牌不匹配 → 401，且窗口内多次失败后临时拒绝（防爆破）；
//   3. 节点令牌与主密钥都不进子进程环境。

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"lightpanel/config"
	"lightpanel/models"
)

const testRemoteToken = "lp-test-remote-token-0123456789"

// useRemoteDir 把配置与数据目录指到临时目录：remote 的三个路径函数都从 config.ConfigDir 派生，
// 改一处就够，不会漏掉某个文件写到真实 data/；DataDir 一并指过去是因为远程命令的工作目录用它。
func useRemoteDir(t *testing.T) {
	t.Helper()
	oldData, oldCfg := config.DataDir, config.ConfigDir
	config.DataDir = t.TempDir()
	config.ConfigDir = filepath.Join(config.DataDir, "config")
	resetRemoteNodesCache()
	resetRemoteAuthState()
	t.Cleanup(func() {
		config.DataDir, config.ConfigDir = oldData, oldCfg
		resetRemoteNodesCache()
		resetRemoteAuthState()
	})
}

func TestRemoteTokenTooShortRejected(t *testing.T) {
	useRemoteDir(t)
	t.Setenv(remoteTokenEnv, "abc")
	_, err := remoteToken()
	if err == nil {
		t.Fatal("4 字节令牌竟然通过——短令牌等于没有")
	}
	if !strings.Contains(err.Error(), "16") {
		t.Fatalf("错误文案应说明长度要求，得到 %q", err.Error())
	}
}

func TestRemoteDefaultDisabledAndTokenRequired(t *testing.T) {
	useRemoteDir(t)
	os.Unsetenv(remoteTokenEnv)

	if cfg := loadRemoteConfig(); cfg.Enabled || cfg.AcceptExec {
		t.Fatalf("默认必须两项都关闭，得到 %+v", cfg)
	}
	if err := remoteInboundReady(); err == nil {
		t.Fatal("未启用时入站竟然可用")
	}
	if err := remoteOutboundReady(); err == nil {
		t.Fatal("未启用时出站竟然可用")
	}

	// 只开开关、没有令牌：依然不可用（开关不是凭据）。
	if err := saveRemoteConfig(models.RemoteConfig{Enabled: true, AcceptExec: true}); err != nil {
		t.Fatal(err)
	}
	if err := remoteInboundReady(); err == nil {
		t.Fatal("缺令牌时入站竟然可用")
	}
	if remoteTokenReady() {
		t.Fatal("remoteTokenReady 在没有环境变量时返回 true")
	}
}

func TestRemoteSaveCorrectsAcceptExecWithoutEnabled(t *testing.T) {
	useRemoteDir(t)
	// 模拟设置页只勾了 accept_exec：必须把 enabled 一起打开，
	// 否则存下一份永远不会生效的配置。
	r := httptest.NewRequest("POST", "/setting/save-remote", strings.NewReader("accept_exec=1"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	saveRemote(w, r)
	cfg := loadRemoteConfig()
	if !cfg.Enabled || !cfg.AcceptExec {
		t.Fatalf("应为 true/true，得到 %+v", cfg)
	}
}

func TestRemoteURLRejectsPrivateAndPaths(t *testing.T) {
	for _, bad := range []string{
		"", "ftp://example.com", "http://127.0.0.1:31957", "http://localhost",
		"http://192.168.1.10", "http://10.0.0.5", "http://example.com/api/remote/exec",
		"http://user:pass@example.com", "http://100.64.1.2",
	} {
		if err := validateRemoteNodeURL(bad); err == nil {
			t.Errorf("竟然接受了 %q", bad)
		}
	}
	for _, good := range []string{"https://panel.example.com", "http://example.com", "https://panel.example.com/"} {
		if err := validateRemoteNodeURL(good); err != nil {
			t.Errorf("错误拒绝 %q: %v", good, err)
		}
	}
}

func TestRemoteNodeAddRequiresOutboundAndEncryptsToken(t *testing.T) {
	useRemoteDir(t)
	t.Setenv(remoteTokenEnv, testRemoteToken)
	t.Setenv(secretKeyEnv, "lp-test-master-key-0123456789abcdef")

	if err := saveRemoteConfig(models.RemoteConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}

	add := func(body string) (int, map[string]any) {
		r := httptest.NewRequest("POST", "/api/remote/node/add", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		apiRemoteNodeAdd(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	if code, out := add("name=office&url=http://127.0.0.1&token="+testRemoteToken); code != http.StatusBadRequest {
		t.Fatalf("私网地址应被拒绝，得到 %d %v", code, out)
	}
	if code, out := add("name=&url=https://panel.example.com&token="+testRemoteToken); code != http.StatusBadRequest {
		t.Fatalf("空名字应被拒绝，得到 %d %v", code, out)
	}
	if code, out := add("name=office&url=https://panel.example.com&token=short"); code != http.StatusBadRequest {
		t.Fatalf("短令牌应被拒绝，得到 %d %v", code, out)
	}
	code, out := add("name=office&url=https://panel.example.com&token=" + testRemoteToken)
	if code != http.StatusOK || out["ok"] != true {
		t.Fatalf("登记失败：%d %v", code, out)
	}

	// 落盘文件里不得出现明文令牌；同时必须能解回来。
	raw, err := os.ReadFile(remoteNodesPath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), testRemoteToken) {
		t.Fatal("节点令牌以明文落盘")
	}
	remoteNodesMu.Lock()
	nodes := loadRemoteNodesLocked()
	if len(nodes) != 1 {
		remoteNodesMu.Unlock()
		t.Fatalf("应有 1 个节点，得到 %d", len(nodes))
	}
	plain, err := remoteNodeToken(nodes[0])
	remoteNodesMu.Unlock()
	if err != nil || plain != testRemoteToken {
		t.Fatalf("令牌解密失败：%v / %q", err, plain)
	}

	// 列表视图不得包含令牌字段（明文或密文都不行）。
	list := remoteNodeViews()
	enc, _ := json.Marshal(list)
	if strings.Contains(string(enc), testRemoteToken) || strings.Contains(string(enc), "token_enc") {
		t.Fatalf("列表接口泄漏令牌：%s", enc)
	}
	if len(list) != 1 || !list[0].TokenReady {
		t.Fatalf("列表状态不对：%+v", list)
	}
}

func TestRemoteNodeAddBlockedWhenDisabled(t *testing.T) {
	useRemoteDir(t)
	t.Setenv(remoteTokenEnv, testRemoteToken)
	r := httptest.NewRequest("POST", "/api/remote/node/add", strings.NewReader("name=a&url=https://panel.example.com&token="+testRemoteToken))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	apiRemoteNodeAdd(w, r)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "未启用") {
		t.Fatalf("未启用时竟然可以登记节点：%d %s", w.Code, w.Body.String())
	}
}

// ---- 入站 ----

func TestRemoteInboundRejectsWhenDisabled(t *testing.T) {
	useRemoteDir(t)
	t.Setenv(remoteTokenEnv, testRemoteToken)
	r := httptest.NewRequest("POST", "/api/remote/exec", strings.NewReader(`{"command":"echo hi"}`))
	r.Header.Set(remoteTokenHeader, testRemoteToken)
	w := httptest.NewRecorder()
	remoteExecInbound(w, r)
	if w.Code != http.StatusForbidden {
		t.Fatalf("未启用时必须 403，得到 %d %s", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), "hi") {
		t.Fatal("拒绝响应里竟然带了命令输出")
	}
}

func TestRemoteInboundRejectsWrongToken(t *testing.T) {
	useRemoteDir(t)
	t.Setenv(remoteTokenEnv, testRemoteToken)
	if err := saveRemoteConfig(models.RemoteConfig{Enabled: true, AcceptExec: true}); err != nil {
		t.Fatal(err)
	}
	call := func(token string) int {
		r := httptest.NewRequest("POST", "/api/remote/exec", strings.NewReader(`{"command":"echo nope"}`))
		r.Header.Set(remoteTokenHeader, token)
		w := httptest.NewRecorder()
		remoteExecInbound(w, r)
		return w.Code
	}
	if code := call("wrong-token-value-123456"); code != http.StatusUnauthorized {
		t.Fatalf("错误令牌必须 401，得到 %d", code)
	}
	if code := call(""); code != http.StatusUnauthorized {
		t.Fatalf("空令牌必须 401，得到 %d", code)
	}
	// 连续失败到阈值后临时拒绝：防爆破的守卫本身也要可验证。
	for i := 0; i < remoteFailLimit; i++ {
		call("wrong-token-value-123456")
	}
	if code := call(testRemoteToken); code != http.StatusTooManyRequests {
		t.Fatalf("失败超过阈值后应 429，得到 %d", code)
	}
}

func TestRemoteInboundExecutesAndAudits(t *testing.T) {
	useRemoteDir(t)
	t.Setenv(remoteTokenEnv, testRemoteToken)
	if err := saveRemoteConfig(models.RemoteConfig{Enabled: true, AcceptExec: true}); err != nil {
		t.Fatal(err)
	}
	marker := "lp-remote-inbound-" + strconv.Itoa(os.Getpid())
	r := httptest.NewRequest("POST", "/api/remote/exec", strings.NewReader(`{"command":"echo `+marker+`","seconds":5,"source":"node-a"}`))
	r.Header.Set(remoteTokenHeader, testRemoteToken)
	w := httptest.NewRecorder()
	remoteExecInbound(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("应 200，得到 %d %s", w.Code, w.Body.String())
	}
	var out struct {
		OK     *bool  `json:"ok"`
		Status string `json:"status"`
		Exit   int    `json:"exit"`
		Output string `json:"output"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.OK == nil || !*out.OK || !strings.Contains(out.Output, marker) {
		t.Fatalf("执行结果不对：%+v", out)
	}

	var logs []models.RemoteAudit
	if err := LoadJSON(remoteAuditPath(), &logs); err != nil {
		t.Fatal(err)
	}
	if len(logs) != 1 || logs[0].Dir != "inbound" || logs[0].Source != "node-a" {
		t.Fatalf("审计不对：%+v", logs)
	}
}

func TestRemoteInboundRejectsEmptyAndOversizedCommand(t *testing.T) {
	useRemoteDir(t)
	t.Setenv(remoteTokenEnv, testRemoteToken)
	if err := saveRemoteConfig(models.RemoteConfig{Enabled: true, AcceptExec: true}); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{}`, `{"command":"   "}`, `{"command":"` + strings.Repeat("x", remoteExecCmdMax+1) + `"}`} {
		r := httptest.NewRequest("POST", "/api/remote/exec", strings.NewReader(body))
		r.Header.Set(remoteTokenHeader, testRemoteToken)
		w := httptest.NewRecorder()
		remoteExecInbound(w, r)
		if w.Code != http.StatusBadRequest {
			t.Errorf("应 400，得到 %d（body %s）", w.Code, body[:min(len(body), 40)])
		}
	}
}

func TestRemoteInboundMethodMustBePost(t *testing.T) {
	useRemoteDir(t)
	r := httptest.NewRequest("GET", "/api/remote/exec", nil)
	w := httptest.NewRecorder()
	remoteExecInbound(w, r)
	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET 必须 405，得到 %d", w.Code)
	}
}

func TestRemoteStatusForPeerGatesOnToken(t *testing.T) {
	useRemoteDir(t)
	t.Setenv(remoteTokenEnv, testRemoteToken)
	if err := saveRemoteConfig(models.RemoteConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	get := func(token string) (int, map[string]any) {
		r := httptest.NewRequest("GET", "/api/remote/status", nil)
		r.Header.Set(remoteTokenHeader, token)
		w := httptest.NewRecorder()
		remoteStatusForPeer(w, r)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}
	if code, _ := get(""); code != http.StatusUnauthorized {
		t.Fatalf("无令牌必须 401，得到 %d", code)
	}
	code, out := get(testRemoteToken)
	if code != http.StatusOK || out["ok"] != true {
		t.Fatalf("正确令牌应 200，得到 %d %v", code, out)
	}
	// 状态接口不得回账号、密钥或资源明细。
	body, _ := json.Marshal(out)
	for _, forbidden := range []string{"username", "password", "secret", "memory", "disk"} {
		if strings.Contains(strings.ToLower(string(body)), forbidden) {
			t.Fatalf("状态接口出现了不该有的字段 %q：%s", forbidden, body)
		}
	}
}

// ---- 出站 ----

func TestRemoteProbeAndDispatchAgainstPeer(t *testing.T) {
	useRemoteDir(t)
	t.Setenv(remoteTokenEnv, testRemoteToken)
	t.Setenv(secretKeyEnv, "lp-test-master-key-0123456789abcdef")
	if err := saveRemoteConfig(models.RemoteConfig{Enabled: true, AcceptExec: true}); err != nil {
		t.Fatal(err)
	}

	// 用一个真实的本面板 handler 当对端：httptest 服务器走回环，
	// 因此必须把出站客户端换成普通客户端（见 remoteHTTPClient 的注释）。
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/remote/status":
			if r.Header.Get(remoteTokenHeader) != testRemoteToken {
				writeRemoteJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "节点令牌不匹配"})
				return
			}
			writeRemoteJSON(w, http.StatusOK, map[string]any{"ok": true, "version": "v9.9.9-test", "accept_exec": true})
		case "/api/remote/exec":
			if r.Header.Get(remoteTokenHeader) != testRemoteToken {
				writeRemoteJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "节点令牌不匹配"})
				return
			}
			var req struct{ Command, Source string }
			_ = json.NewDecoder(r.Body).Decode(&req)
			writeRemoteJSON(w, http.StatusOK, map[string]any{
				"ok": true, "status": "成功", "exit": 0,
				"output": "peer ran: " + req.Command, "truncated": false,
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer peer.Close()

	old := remoteHTTPClient
	remoteHTTPClient = func(time.Duration) *http.Client { return peer.Client() }
	defer func() { remoteHTTPClient = old }()

	id := newRemoteNodeID()
	enc, err := encryptRemoteNodeToken(id, testRemoteToken)
	if err != nil {
		t.Fatal(err)
	}
	remoteNodesMu.Lock()
	remoteNodesData = []models.RemoteNode{{ID: id, Name: "peer", URL: peer.URL, TokenEnc: enc, CreatedAt: 1}}
	if err := saveRemoteNodesLocked(); err != nil {
		remoteNodesMu.Unlock()
		t.Fatal(err)
	}
	remoteNodesMu.Unlock()

	// 探活
	r := httptest.NewRequest("POST", "/api/remote/probe", strings.NewReader("id="+id))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	apiRemoteProbe(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("探活应 200，得到 %d %s", w.Code, w.Body.String())
	}
	remoteNodesMu.Lock()
	n := findRemoteNodeLocked(id)
	if n == nil || !n.LastProbeOK || n.LastVersion != "v9.9.9-test" {
		remoteNodesMu.Unlock()
		t.Fatalf("探活结果未回写：%+v", n)
	}
	remoteNodesMu.Unlock()

	// 派发
	r = httptest.NewRequest("POST", "/api/remote/dispatch", strings.NewReader("id="+id+"&command=uptime&seconds=5"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	apiRemoteDispatch(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("派发应 200，得到 %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "peer ran: uptime") {
		t.Fatalf("派发结果不对：%s", w.Body.String())
	}

	// 审计必须有 outbound 一条
	var logs []models.RemoteAudit
	if err := LoadJSON(remoteAuditPath(), &logs); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range logs {
		if a.Dir == "outbound" && a.Node == "peer" {
			found = true
		}
	}
	if !found {
		t.Fatalf("缺少出站审计：%+v", logs)
	}
}

func TestRemoteDispatchReportsUnreachable(t *testing.T) {
	useRemoteDir(t)
	t.Setenv(remoteTokenEnv, testRemoteToken)
	t.Setenv(secretKeyEnv, "lp-test-master-key-0123456789abcdef")
	if err := saveRemoteConfig(models.RemoteConfig{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	id := newRemoteNodeID()
	enc, err := encryptRemoteNodeToken(id, testRemoteToken)
	if err != nil {
		t.Fatal(err)
	}
	remoteNodesMu.Lock()
	remoteNodesData = []models.RemoteNode{{ID: id, Name: "dead", URL: "http://127.0.0.1:1", TokenEnc: enc, CreatedAt: 1}}
	if err := saveRemoteNodesLocked(); err != nil {
		remoteNodesMu.Unlock()
		t.Fatal(err)
	}
	remoteNodesMu.Unlock()

	r := httptest.NewRequest("POST", "/api/remote/dispatch", strings.NewReader("id="+id+"&command=echo+hi&seconds=1"))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	apiRemoteDispatch(w, r)
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "不可达") {
		t.Fatalf("不可达必须明确报错，得到 %d %s", w.Code, w.Body.String())
	}
}

// ---- 环境剥离 ----

func TestRemoteTaskEnvStripsBothKeys(t *testing.T) {
	t.Setenv(secretKeyEnv, "master-key-should-not-leak-123456")
	t.Setenv(remoteTokenEnv, "node-token-should-not-leak-1234")
	env, err := remoteTaskEnv()
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(env, "\n")
	if strings.Contains(joined, secretKeyEnv+"=") {
		t.Fatal("主密钥泄漏进远程任务环境")
	}
	if strings.Contains(joined, remoteTokenEnv+"=") {
		t.Fatal("节点令牌泄漏进远程任务环境")
	}
	if !strings.Contains(joined, "PATH=") {
		t.Fatal("剥离过狠：任务环境丢了 PATH")
	}
}

func TestRemoteCommandRedactionCoversNodeToken(t *testing.T) {
	t.Setenv(remoteTokenEnv, testRemoteToken)
	out := redactRemoteCommand("curl -H 'X-Remote-Token: " + testRemoteToken + "' https://example.com")
	if strings.Contains(out, testRemoteToken) {
		t.Fatalf("审计文本里还有令牌明文：%q", out)
	}
	if !strings.Contains(out, secretRedactMask) {
		t.Fatalf("应出现脱敏标记：%q", out)
	}
}

func TestRemoteExecSecondsClamps(t *testing.T) {
	if got := remoteExecSeconds(""); got != remoteDefaultSec {
		t.Fatalf("缺失应给默认，得到 %d", got)
	}
	if got := remoteExecSeconds("0"); got != remoteDefaultSec {
		t.Fatalf("0 应给默认，得到 %d", got)
	}
	if got := remoteExecSeconds("-5"); got != remoteDefaultSec {
		t.Fatalf("负数应给默认，得到 %d", got)
	}
	if got := remoteExecSeconds("999999"); got != remoteMaxSec {
		t.Fatalf("超上限应夹到 %d，得到 %d", remoteMaxSec, got)
	}
	if got := remoteExecSeconds("45"); got != 45 {
		t.Fatalf("合法值应保持，得到 %d", got)
	}
}

func TestRemoteLimitedWriterTruncates(t *testing.T) {
	var w remoteLimitedWriter
	w.buf = &bytes.Buffer{}
	// 一次性写入超过上限：必须只留上限内的字节并标记截断。
	n, err := w.Write([]byte(strings.Repeat("a", remoteExecMaxOut+100)))
	if err != nil || n != remoteExecMaxOut+100 {
		t.Fatalf("Write 返回值不对：%d %v", n, err)
	}
	if w.buf.Len() != remoteExecMaxOut {
		t.Fatalf("缓冲长度 %d，应为 %d", w.buf.Len(), remoteExecMaxOut)
	}
	if !w.stopped {
		t.Fatal("未标记截断")
	}
	// 截断后继续写不能再增加缓冲。
	_, _ = w.Write([]byte("more"))
	if w.buf.Len() != remoteExecMaxOut {
		t.Fatalf("截断后仍在写入：%d", w.buf.Len())
	}
}

func TestRemoteConcurrencyLimit(t *testing.T) {
	resetRemoteAuthState()
	for i := 0; i < remoteExecMaxConc; i++ {
		if !claimRemoteExec() {
			t.Fatalf("第 %d 个槽应能占到", i+1)
		}
	}
	if claimRemoteExec() {
		t.Fatal("超过上限竟然还能占槽")
	}
	releaseRemoteExec()
	if !claimRemoteExec() {
		t.Fatal("释放后应能再占一个")
	}
	resetRemoteAuthState()
}

func TestRemotePageRenders(t *testing.T) {
	useRemoteDir(t)
	t.Setenv(remoteTokenEnv, testRemoteToken)
	InitTemplates()

	// 未启用：显示引导，不出现表单。
	w := httptest.NewRecorder()
	remotePage(w, httptest.NewRequest("GET", "/remote", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "节点互联未启用") {
		t.Fatalf("未启用时应显示引导，得到 %d", w.Code)
	}
	if strings.Contains(w.Body.String(), "rm-form") {
		t.Fatal("未启用时竟然渲染了登记表单")
	}

	// 启用：渲染列表容器与抽屉。
	if err := saveRemoteConfig(models.RemoteConfig{Enabled: true, AcceptExec: true}); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	remotePage(w, httptest.NewRequest("GET", "/remote", nil))
	body := w.Body.String()
	if !strings.Contains(body, `id="rm-form"`) || !strings.Contains(body, `<dialog class="drawer" id="rm-drawer"`) {
		t.Fatal("启用后缺少登记抽屉")
	}
	if strings.Contains(body, "ZgotmplZ") {
		t.Fatal("模板上下文转义失败")
	}
}
