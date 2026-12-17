package handlers

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"lightpanel/config"
	"lightpanel/models"
)

// secretsTestEnv 把密钥表指到临时文件并把主密钥设为测试值。
// 测试结束必须清干净：主密钥是进程级环境变量，串到别的用例会让"未配置密钥"
// 的分支永远测不到。
func secretsTestEnv(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	old := config.ConfigSecrets
	config.ConfigSecrets = filepath.Join(dir, "secrets.json")
	// ConfigSecrets 在 InitConfig 里才建目录，这里直接建好免得出错。
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	resetSecretsCache()
	t.Setenv(secretKeyEnv, testSecretKey)
	t.Cleanup(func() {
		config.ConfigSecrets = old
		resetSecretsCache()
	})
}

// testSecretKey 是 ≥16 字节的确定值，只用于测试。
const testSecretKey = "unit-test-secret-key-do-not-use-in-prod"

// testKeyBytes 取规范化后的密钥，与生产路径完全一致。
// 直接传 []byte(testSecretKey) 会绕过长度规范化，测的是"非法密钥"而非业务逻辑。
func testKeyBytes(t *testing.T) []byte {
	t.Helper()
	t.Setenv(secretKeyEnv, testSecretKey)
	key, err := secretKey()
	if err != nil {
		t.Fatalf("取测试密钥失败: %v", err)
	}
	return key
}

// ---------- 加解密 ----------

// 密文必须能被同一把钥匙解开；且明文不出现在密文里（防"其实没加密"的低级错误）。
func TestSecretEncryptRoundTrip(t *testing.T) {
	key := testKeyBytes(t)
	plain := "sk-very-secret-token-1234567890"
	ct, err := encryptSecret(key, "API_TOKEN", plain)
	if err != nil {
		t.Fatalf("加密失败: %v", err)
	}
	if strings.Contains(ct, plain) {
		t.Fatal("密文里出现了明文")
	}
	got, err := decryptSecret(key, "API_TOKEN", ct)
	if err != nil {
		t.Fatalf("解密失败: %v", err)
	}
	if got != plain {
		t.Fatalf("解密结果 = %q，期望 %q", got, plain)
	}
}

// 同一明文两次加密必须得到不同密文（nonce 随机）。
// 若相同，说明 nonce 是固定的——GCM 下这等于把密钥流复用，是严重缺陷。
func TestSecretEncryptUsesFreshNonce(t *testing.T) {
	key := testKeyBytes(t)
	a, _ := encryptSecret(key, "K", "same-value")
	b, _ := encryptSecret(key, "K", "same-value")
	if a == b {
		t.Fatal("两次加密得到相同密文，nonce 未随机化")
	}
}

// AAD 绑定变量名：把 A 的密文挪到 B 名下必须失败。
// 否则攻击者（或有权限的误操作）能把低权限变量的密文冒充成高权限变量。
func TestSecretCipherBoundToName(t *testing.T) {
	key := testKeyBytes(t)
	ct, err := encryptSecret(key, "LOW_PRIV", "value-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decryptSecret(key, "HIGH_PRIV", ct); err == nil {
		t.Fatal("密文换名后仍能解密，AAD 未绑定变量名")
	}
}

// 换钥匙必须解不开，且报错文案要能指向原因（用户据此知道"换过密钥"）。
func TestSecretDecryptFailsWithWrongKey(t *testing.T) {
	ct, err := encryptSecret(testKeyBytes(t), "K", "v")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(secretKeyEnv, "another-key-at-least-16-bytes")
	wrong, err := secretKey()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := decryptSecret(wrong, "K", ct); err == nil {
		t.Fatal("错误密钥却解密成功")
	}
}

// ---------- 密钥读取 ----------

// 未配置密钥时必须报错，而不是返回空 key 去"假装加密"。
func TestSecretKeyMissingFailsClosed(t *testing.T) {
	t.Setenv(secretKeyEnv, "")
	if _, err := secretKey(); err == nil {
		t.Fatal("未配置主密钥应返回错误（不允许明文降级）")
	}
}

// 过短的密钥（如用户随手填 "123456"）按未配置处理：
// 它提供的熵还不如密码，给用户"已加密"的错觉更危险。
func TestSecretKeyTooShortRejected(t *testing.T) {
	t.Setenv(secretKeyEnv, "short")
	if _, err := secretKey(); err == nil {
		t.Fatal("过短密钥应被拒绝")
	}
}

func TestSecretKeyAcceptsBase64(t *testing.T) {
	raw := make([]byte, 32)
	if _, err := io.ReadFull(rand.Reader, raw); err != nil {
		t.Fatal(err)
	}
	t.Setenv(secretKeyEnv, base64.StdEncoding.EncodeToString(raw))
	key, err := secretKey()
	if err != nil {
		t.Fatalf("base64 密钥应被接受: %v", err)
	}
	if len(key) != 32 {
		t.Fatalf("密钥应规范化为 32 字节（AES-256），得到 %d", len(key))
	}
}

// 任意长度的口令都必须能被规范化成合法 AES 密钥。
// 否则用户填一句 passphrase 就会撞上 "invalid key size"——一个他无从下手的报错。
func TestSecretKeyNormalizesAnyLength(t *testing.T) {
	for _, raw := range []string{
		"exactly-32-bytes-long-key-values!", // 32
		"unit-test-secret-key-do-not-use-in-prod",
		strings.Repeat("x", 100),
	} {
		t.Setenv(secretKeyEnv, raw)
		key, err := secretKey()
		if err != nil {
			t.Fatalf("%q 应可用: %v", raw, err)
		}
		if len(key) != 32 {
			t.Fatalf("%q 规范化后应为 32 字节，得到 %d", raw, len(key))
		}
	}
}

// 规范化必须是确定的：同一口令每次派生出同一把钥匙，
// 否则面板重启后全部密文立刻解不开。
func TestSecretKeyDerivationIsStable(t *testing.T) {
	t.Setenv(secretKeyEnv, testSecretKey)
	a, _ := secretKey()
	b, _ := secretKey()
	if string(a) != string(b) {
		t.Fatal("同一口令两次派生结果不同，重启后将无法解密")
	}
}

// ---------- 变量名校验 ----------

func TestValidateSecretName(t *testing.T) {
	cases := []struct {
		name string
		ok   bool
	}{
		{"API_TOKEN", true},
		{"a", true},
		{"_PRIVATE", true},
		{"token_2", true},
		{"", false},
		{"2TOKEN", false},          // 数字开头
		{"MY-TOKEN", false},        // 连字符
		{"MY TOKEN", false},        // 空格
		{"PATH", false},            // 会改变解释器行为
		{"LD_PRELOAD", false},      // 动态库注入
		{"BASH_ENV", false},        // 隐式脚本执行
		{"LIGHTPANEL_PORT", false}, // 面板保留前缀
		{strings.Repeat("A", 65), false},
	}
	for _, c := range cases {
		err := validateSecretName(c.name)
		if c.ok && err != nil {
			t.Errorf("%q 应通过校验，得到 %v", c.name, err)
		}
		if !c.ok && err == nil {
			t.Errorf("%q 应被拒绝", c.name)
		}
	}
}

// ---------- 环境构造 ----------

// buildTaskEnv 最关键的安全行为：主密钥必须被剥离。
// 这条测试就是"别把钥匙交给任务"这条边界的守卫。
func TestBuildTaskEnvStripsMasterKey(t *testing.T) {
	base := []string{
		"HOME=/root",
		"LIGHTPANEL_SECRET_KEY=super-secret-master",
		"LIGHTPANEL_PORT=31957",
		"PATH=/usr/bin",
	}
	got := buildTaskEnv(base, []string{"API_TOKEN=abc123"})

	for _, kv := range got {
		if strings.HasPrefix(kv, secretKeyEnv+"=") {
			t.Fatalf("主密钥泄漏进任务环境: %q", kv)
		}
	}
	// 其他变量必须保留：剥离过狠会让任务失去 PATH 之类的必需品。
	joined := strings.Join(got, "\n")
	for _, want := range []string{"HOME=/root", "LIGHTPANEL_PORT=31957", "PATH=/usr/bin", "API_TOKEN=abc123"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("环境缺少 %q，得到 %v", want, got)
		}
	}
}

// 没有密钥时也要剥离（路径复用 envWithoutSecret）。
func TestEnvWithoutSecretStrips(t *testing.T) {
	t.Setenv(secretKeyEnv, "master-key-value-here")
	for _, kv := range envWithoutSecret() {
		if strings.HasPrefix(kv, secretKeyEnv+"=") {
			t.Fatal("envWithoutSecret 未剥离主密钥")
		}
	}
}

// ---------- 脱敏 ----------

func TestRedactSecrets(t *testing.T) {
	values := []string{"sk-abcdef123456", "short", "12345"} // 后两个短于 6 字节
	out := redactSecrets("token=sk-abcdef123456 and short and 12345 end", values)
	if strings.Contains(out, "sk-abcdef123456") {
		t.Fatalf("长密钥未被打码: %q", out)
	}
	// 短值不参与打码：否则日志会变成马赛克，且短值不构成有效凭据。
	if !strings.Contains(out, "short") || !strings.Contains(out, "12345") {
		t.Fatalf("过短的值不该被打码: %q", out)
	}
	if !strings.Contains(out, secretRedactMask) {
		t.Fatalf("应出现脱敏标记: %q", out)
	}
}

// 空值列表 / 空输出必须原样返回，不能因为脱敏把日志写坏。
func TestRedactSecretsNoop(t *testing.T) {
	if got := redactSecrets("", []string{"abc"}); got != "" {
		t.Fatalf("空输出应原样返回，得到 %q", got)
	}
	if got := redactSecrets("hello", nil); got != "hello" {
		t.Fatalf("无密钥值时应原样返回，得到 %q", got)
	}
}

// ---------- 存储与 API ----------

// 保存后：落盘是密文、列表不含明文、能注入任务环境。
func TestSecretSaveEncryptsAtRest(t *testing.T) {
	secretsTestEnv(t)
	rec := cronPost(t, apiSecretSave, url.Values{"name": {"API_TOKEN"}, "value": {"plain-secret-value"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("保存状态码 = %d，%s", rec.Code, rec.Body.String())
	}

	// 磁盘上不能出现明文
	raw, err := os.ReadFile(config.ConfigSecrets)
	if err != nil {
		t.Fatalf("密钥表未落盘: %v", err)
	}
	if strings.Contains(string(raw), "plain-secret-value") {
		t.Fatal("密钥表里出现了明文")
	}

	// 列表接口不能返回明文
	req := httptest.NewRequest(http.MethodGet, "/api/secrets", nil)
	out := httptest.NewRecorder()
	apiSecretsList(out, req)
	if strings.Contains(out.Body.String(), "plain-secret-value") {
		t.Fatal("列表接口泄漏了明文")
	}

	// 注入任务环境时能拿到明文
	env, err := secretEnvForTask()
	if err != nil {
		t.Fatalf("生成任务环境失败: %v", err)
	}
	if !strings.Contains(strings.Join(env, "\n"), "API_TOKEN=plain-secret-value") {
		t.Fatalf("任务环境缺少变量: %v", env)
	}
}

// 编辑时 value 留空 = 保持原值。用户改个名字不该被迫重输一遍密钥。
func TestSecretSaveEmptyValueKeepsOriginal(t *testing.T) {
	secretsTestEnv(t)
	cronPost(t, apiSecretSave, url.Values{"name": {"TOKEN"}, "value": {"original-value"}})

	rec := cronPost(t, apiSecretSave, url.Values{"original_name": {"TOKEN"}, "name": {"TOKEN"}, "value": {""}})
	if rec.Code != http.StatusOK {
		t.Fatalf("留空更新失败: %s", rec.Body.String())
	}
	env, err := secretEnvForTask()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(env, "\n"), "TOKEN=original-value") {
		t.Fatalf("留空更新应保留原值，得到 %v", env)
	}
}

// 改名必须重新加密：密文绑定变量名，直接搬密文会解不开。
func TestSecretRenameReencrypts(t *testing.T) {
	secretsTestEnv(t)
	cronPost(t, apiSecretSave, url.Values{"name": {"OLD_NAME"}, "value": {"v1-value"}})

	rec := cronPost(t, apiSecretSave, url.Values{"original_name": {"OLD_NAME"}, "name": {"NEW_NAME"}, "value": {""}})
	if rec.Code != http.StatusOK {
		t.Fatalf("改名失败: %s", rec.Body.String())
	}
	env, err := secretEnvForTask()
	if err != nil {
		t.Fatalf("改名后应能解密: %v", err)
	}
	joined := strings.Join(env, "\n")
	if !strings.Contains(joined, "NEW_NAME=v1-value") || strings.Contains(joined, "OLD_NAME=") {
		t.Fatalf("改名结果不对: %v", env)
	}
}

// 未配置密钥时保存必须失败——不允许明文降级。
func TestSecretSaveRejectedWithoutKey(t *testing.T) {
	dir := t.TempDir()
	old := config.ConfigSecrets
	config.ConfigSecrets = filepath.Join(dir, "secrets.json")
	resetSecretsCache()
	t.Cleanup(func() { config.ConfigSecrets = old; resetSecretsCache() })
	t.Setenv(secretKeyEnv, "")

	rec := cronPost(t, apiSecretSave, url.Values{"name": {"T"}, "value": {"v"}})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("无密钥时保存应被拒绝，得到 %d: %s", rec.Code, rec.Body.String())
	}
	if _, err := os.Stat(config.ConfigSecrets); err == nil {
		t.Fatal("被拒绝的保存不该产生文件")
	}
}

// 换过密钥后：列表里必须逐项标为不可用，且注入直接报错（fail-closed）。
// 若这里静默返回空环境，任务会以"变量未设置"失败，排查方向完全错。
func TestSecretKeyRotationDetected(t *testing.T) {
	secretsTestEnv(t)
	cronPost(t, apiSecretSave, url.Values{"name": {"TOKEN"}, "value": {"value-before-rotation"}})

	// 换一把钥匙，清缓存让视图重新读盘比对指纹
	t.Setenv(secretKeyEnv, "rotated-secret-key-at-least-16")
	resetSecretsCache()

	key, keyErr := secretKey()
	views := secretViews(key, keyErr)
	if len(views) != 1 {
		t.Fatalf("应仍列出该项（静默隐藏会让人以为密钥丢了），得到 %d", len(views))
	}
	if views[0].Decryptable {
		t.Fatal("换密钥后不应仍标记可解密")
	}
	if views[0].Note == "" {
		t.Fatal("不可用时应给出原因")
	}

	if _, err := secretEnvForTask(); err == nil {
		t.Fatal("换密钥后注入必须报错，不允许注入空环境冒充成功")
	}
}

// 删除后任务环境里不应再有该变量。
func TestSecretDelete(t *testing.T) {
	secretsTestEnv(t)
	cronPost(t, apiSecretSave, url.Values{"name": {"TOKEN"}, "value": {"v1-value"}})

	rec := cronPost(t, apiSecretDelete, url.Values{"name": {"TOKEN"}})
	if rec.Code != http.StatusOK {
		t.Fatalf("删除失败: %s", rec.Body.String())
	}
	env, err := secretEnvForTask()
	if err != nil {
		t.Fatalf("删空后应无错误: %v", err)
	}
	if len(env) != 0 {
		t.Fatalf("删除后不该再有变量: %v", env)
	}
	// 重复删除要明确报错，而不是静默成功（否则前端会显示"已删除"但实际什么都没发生）
	rec = cronPost(t, apiSecretDelete, url.Values{"name": {"TOKEN"}})
	if rec.Code == http.StatusOK {
		t.Fatal("删除不存在的变量应报错")
	}
}

// 未使用密钥功能的环境里（没有任何变量），secretEnvForTask 必须返回空且无错误。
// 否则所有既有任务都会莫名其妙多一条"[密钥] 注入失败"。
func TestSecretEnvEmptyWithoutAnySecret(t *testing.T) {
	dir := t.TempDir()
	old := config.ConfigSecrets
	config.ConfigSecrets = filepath.Join(dir, "secrets.json")
	resetSecretsCache()
	t.Cleanup(func() { config.ConfigSecrets = old; resetSecretsCache() })
	t.Setenv(secretKeyEnv, "")

	env, err := secretEnvForTask()
	if err != nil {
		t.Fatalf("没有密钥变量时不该报错: %v", err)
	}
	if len(env) != 0 {
		t.Fatalf("应为空环境，得到 %v", env)
	}
}

// ---------- 端到端：任务真的拿到变量，且日志里看不到明文 ----------

// 这是 T3 的验收测试：跑一个真任务，验证
//  1) 环境变量确实注入了子进程；
//  2) 主密钥没有注入；
//  3) 任务把值打印出来后，日志里是打码的。
func TestCronTaskReceivesSecretAndLogRedacted(t *testing.T) {
	cronTestEnv(t)
	secretsTestEnv(t)

	const secretValue = "super-secret-payload-xyz"
	rec := cronPost(t, apiSecretSave, url.Values{"name": {"MY_TOKEN"}, "value": {secretValue}})
	if rec.Code != http.StatusOK {
		t.Fatalf("保存变量失败: %s", rec.Body.String())
	}

	// 同时打印变量值与主密钥（若泄漏，第二项会暴露）。
	// 平台语法不同：Windows 的 shellCommand 走 cmd.exe，不支持 ${VAR:-默认值}。
	command := `printf 'token=%s master=%s\n' "$MY_TOKEN" "$LIGHTPANEL_SECRET_KEY"`
	if runtime.GOOS == "windows" {
		command = `echo token=%MY_TOKEN% master=%LIGHTPANEL_SECRET_KEY%`
	}
	rec = cronPost(t, apiCronCreate, url.Values{
		"name": {"密钥回显"}, "schedule": {"* * * * *"}, "command": {command}, "timeout_sec": {"60"},
	})
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("创建任务失败: %v / %s", err, rec.Body.String())
	}

	rec = cronPost(t, apiCronRun, url.Values{"id": {created.ID}})
	if rec.Code != http.StatusOK {
		t.Fatalf("运行任务失败: %s", rec.Body.String())
	}
	waitFor(t, 10*time.Second, func() bool {
		cronMu.Lock()
		defer cronMu.Unlock()
		return !cronRunning[created.ID]
	})

	// C1：正文在 .log.gz（meta 不再含 Output），走读取接口（负责解压）。
	rec = httptest.NewRecorder()
	apiCronLogs(rec, httptest.NewRequest(http.MethodGet, "/api/cron/logs/"+created.ID, nil))
	var logs struct {
		Runs []models.CronRun `json:"runs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &logs); err != nil || len(logs.Runs) == 0 {
		t.Fatalf("读取日志失败: %v / %s", err, rec.Body.String())
	}
	logged := logs.Runs[0].Output
	if !strings.Contains(logged, secretRedactMask) {
		t.Fatalf("变量值应在日志中打码，实际日志:\n%s", logged)
	}
	if strings.Contains(logged, secretValue) {
		t.Fatalf("日志泄漏了明文密钥:\n%s", logged)
	}
	// 主密钥绝不能出现在任务输出里。这是本模块最重要的一条断言：
	// 一旦剥离逻辑写错，所有密钥的"钥匙"就交给了任务。
	if strings.Contains(logged, testSecretKey) {
		t.Fatalf("主密钥泄漏进了任务进程:\n%s", logged)
	}
}

// 页面渲染（规范 D2：新增路由必须带测试）。
func TestSecretsPageRenders(t *testing.T) {
	InitTemplates()
	secretsTestEnv(t)
	cronPost(t, apiSecretSave, url.Values{"name": {"API_TOKEN"}, "value": {"page-render-value"}})

	req := httptest.NewRequest(http.MethodGet, "/secrets", nil)
	rec := httptest.NewRecorder()
	secretsPage(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"密钥管理", "新建变量", "secrets.js", "API_TOKEN", "可解密"} {
		if !strings.Contains(body, want) {
			t.Fatalf("页面缺少 %q", want)
		}
	}
	// 页面绝不能把明文写进 HTML。
	if strings.Contains(body, "page-render-value") {
		t.Fatal("页面渲染泄漏了明文")
	}
}

// 空态与未配置密钥的引导：两种"没有内容"必须给出不同的可行动提示。
func TestSecretsPageEmptyAndNoKey(t *testing.T) {
	InitTemplates()
	dir := t.TempDir()
	old := config.ConfigSecrets
	config.ConfigSecrets = filepath.Join(dir, "secrets.json")
	resetSecretsCache()
	t.Cleanup(func() { config.ConfigSecrets = old; resetSecretsCache() })

	t.Setenv(secretKeyEnv, "")
	req := httptest.NewRequest(http.MethodGet, "/secrets", nil)
	rec := httptest.NewRecorder()
	secretsPage(rec, req)
	body := rec.Body.String()
	if !strings.Contains(body, "未配置主密钥") || !strings.Contains(body, secretKeyEnv) {
		t.Fatalf("缺少未配置密钥的引导，实际页面片段:\n%s", body[:min(len(body), 600)])
	}

	// 配好密钥但没有任何变量 → 显示空态引导
	t.Setenv(secretKeyEnv, testSecretKey)
	resetSecretsCache()
	rec = httptest.NewRecorder()
	secretsPage(rec, httptest.NewRequest(http.MethodGet, "/secrets", nil))
	if !strings.Contains(rec.Body.String(), "还没有密钥变量") {
		t.Fatal("空态应展示引导卡")
	}
}

func TestSecretsPageRejectsNonGET(t *testing.T) {
	InitTemplates()
	rec := httptest.NewRecorder()
	secretsPage(rec, httptest.NewRequest(http.MethodPost, "/secrets", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST 状态码 = %d，期望 405", rec.Code)
	}
}

// 列表接口在未配置密钥时也要能正常返回（key_ready=false），
// 否则前端只能靠 toast 报错、拿不到结构化的原因。
func TestAPISecretsListWithoutKey(t *testing.T) {
	dir := t.TempDir()
	old := config.ConfigSecrets
	config.ConfigSecrets = filepath.Join(dir, "secrets.json")
	resetSecretsCache()
	t.Cleanup(func() { config.ConfigSecrets = old; resetSecretsCache() })
	t.Setenv(secretKeyEnv, "")

	rec := httptest.NewRecorder()
	apiSecretsList(rec, httptest.NewRequest(http.MethodGet, "/api/secrets", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200", rec.Code)
	}
	var got struct {
		KeyReady bool   `json:"key_ready"`
		KeyError string `json:"key_error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.KeyReady {
		t.Fatal("未配置密钥时 key_ready 应为 false")
	}
	if got.KeyError == "" {
		t.Fatal("应给出未就绪原因")
	}
}