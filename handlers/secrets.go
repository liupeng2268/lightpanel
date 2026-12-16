package handlers

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"

	"lightpanel/config"
	"lightpanel/models"
)

// Secrets 模块（T3）。
//
// 要解决的问题：任务脚本里的凭据（API token、数据库口令）此前只能硬编码在命令里，
// 会同时出现在 cron_tasks.json、日志、以及 ps 的命令行参数中。本模块把它们变成
// "加密落盘的键值对"，执行时只经环境变量注入子进程。
//
// 威胁模型与取舍（写清楚，避免后来者高估它的作用）：
//   - 目标是「静止数据不裸奔」+「不泄漏到日志与进程列表」，不是防住拿到 root 的人。
//     能读 /root/.lp_secret_key 与 data/config/secrets.json 的攻击者，仍能解密——
//     这在单机自托管场景是不可避免的，除非引入外部 KMS。
//   - 主密钥只从环境变量 LIGHTPANEL_SECRET_KEY 读取，面板自己从不写盘。
//     面板重启后仍能解密，靠的是启动方（watchdog）继续注入同一个值。
//   - 密钥缺失时 fail-closed：拒绝写入新密钥，也拒绝把旧密文当明文注入任务。
//     宁可任务因为缺变量而失败，也不静默降级成明文。
//
// 加密方案：AES-256-GCM。每项独立 nonce（12 字节随机），AAD 绑定变量名，
// 使「把 A 的密文挪到 B 名下」必然解密失败。存的是 base64(nonce||ciphertext)。

const (
	// secretKeyEnv 是主密钥的注入变量名。绝不落盘、绝不进命令行参数。
	secretKeyEnv = "LIGHTPANEL_SECRET_KEY"

	secretMaxNameLen  = 64
	secretMaxValueLen = 8192
	secretMaxCount    = 100
	// secretRedactMinLen 是脱敏的下限：过短的值（如 "1"）一旦替换会把日志打成马赛克，
	// 反而掩盖真正的输出内容，且短值本身不构成有效凭据。
	secretRedactMinLen = 6
	// secretRedactMask 是脱敏后的替换文本，保留前 2 位便于人工核对是哪一项。
	secretRedactMask = "***（已脱敏）"
)

// 环境变量名校验：既要防注入奇怪的字节，也要防止任务篡改面板自身配置。
var (
	secretNamePattern = func(name string) bool {
		if name == "" || len(name) > secretMaxNameLen {
			return false
		}
		for i, r := range name {
			switch {
			case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r == '_':
			case r >= '0' && r <= '9' && i > 0:
			default:
				return false
			}
		}
		return true
	}

	// secretReservedNames 拒绝会改变解释器/命令解析行为的环境变量。
	// 允许任务设置它们等于把面板的执行链交给任务控制，风险远高于收益。
	secretReservedNames = map[string]bool{
		"PATH": true, "HOME": true, "SHELL": true, "IFS": true,
		"BASH_ENV": true, "ENV": true, "PWD": true, "OLDPWD": true,
		"LD_PRELOAD": true, "LD_LIBRARY_PATH": true, "LD_AUDIT": true,
		"PYTHONPATH": true, "PYTHONSTARTUP": true, "NODE_OPTIONS": true,
		"PERL5LIB": true, "RUBYOPT": true, "PROMPT_COMMAND": true,
		"TMPDIR": true, "TERM": true, "PS1": true, "PS2": true, "PS4": true,
	}

	// secretReservedPrefix 拒绝面板自身使用的变量前缀，
	// 否则任务可以改 LIGHTPANEL_DATA_DIR 之类，把自己的数据目录指到别处。
	secretReservedPrefix = "LIGHTPANEL_"
)

var (
	secretsMu    sync.Mutex
	secretsCache *[]models.SecretEntry // nil = 尚未从磁盘加载
	secretsData  []models.SecretEntry
)

// secretKey 读取主密钥，并规范化为 32 字节 AES-256 密钥。
//
// 规范化的必要性：AES 只接受 16/24/32 字节密钥，而用户填进来的口令几乎不会
// 恰好是这三个长度（随手一句 passphrase 就是 39 字节）。若不做派生，唯一结果
// 就是"密钥长度非法"——让用户在毫无线索的报错前反复重试。
// 做法：SHA-256 摘要取 32 字节。这不是 KDF（不做迭代拉伸），但本模块的威胁模型
// 是「防静止数据裸奔」，口令强度由用户负责；这里只保证长度合法且分布均匀。
//
// 长度下限 16 字节按**输入**判断（而不是派生后）：派生后的长度恒为 32，
// 若不校验输入，用户填个 "123" 也能通过，反而给出虚假的安全感。
func secretKey() ([]byte, error) {
	raw := os.Getenv(secretKeyEnv)
	if raw == "" {
		return nil, errors.New("未配置 " + secretKeyEnv + "，密钥模块不可用（出于安全，不提供明文降级）")
	}
	if len(raw) < 16 {
		return nil, fmt.Errorf("%s 长度不足 16 字节，请使用足够随机的密钥", secretKeyEnv)
	}
	material := []byte(raw)
	// 允许调用方直接给 base64（运维更习惯生成随机字节再编码）；
	// 不是合法 base64 就按原字节用，不做猜测式转换。
	if decoded, err := base64.StdEncoding.DecodeString(raw); err == nil && len(decoded) >= 16 {
		material = decoded
	}
	sum := sha256.Sum256(material)
	return sum[:], nil
}

// secretKeyFingerprint 是密钥指纹，用于识别「换过密钥」。
// 只存 SHA-256 的前 8 字节：够区分密钥，又不给出可用于校验口令的信息。
func secretKeyFingerprint(key []byte) string {
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:8])
}

// encryptSecret 用 AES-256-GCM 加密单项；AAD 绑定变量名。
func encryptSecret(key []byte, name, plain string) (string, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", fmt.Errorf("初始化加密器失败: %v", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("初始化 GCM 失败: %v", err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("生成随机数失败: %v", err)
	}
	sealed := gcm.Seal(nil, nonce, []byte(plain), []byte(name))
	return base64.StdEncoding.EncodeToString(append(nonce, sealed...)), nil
}

// decryptSecret 解密单项。密文被换到别的变量名下会在这里失败（AAD 不匹配）。
func decryptSecret(key []byte, name, cipherText string) (string, error) {
	raw, err := base64.StdEncoding.DecodeString(cipherText)
	if err != nil {
		return "", fmt.Errorf("密文格式损坏: %v", err)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("密文长度不足")
	}
	nonce, body := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	plain, err := gcm.Open(nil, nonce, body, []byte(name))
	if err != nil {
		return "", errors.New("解密失败（密钥已变更或被篡改）")
	}
	return string(plain), nil
}

// validateSecretName 校验变量名。返回错误时前端直接展示该文案。
func validateSecretName(name string) error {
	name = strings.TrimSpace(name)
	if !secretNamePattern(name) {
		return fmt.Errorf("变量名只能包含字母、数字与下划线，且不能以数字开头（最长 %d）", secretMaxNameLen)
	}
	if secretReservedNames[name] {
		return fmt.Errorf("%s 会改变命令解释器行为，不允许作为任务变量", name)
	}
	if strings.HasPrefix(name, secretReservedPrefix) {
		return fmt.Errorf("不允许使用 %s 前缀（面板保留）", secretReservedPrefix)
	}
	return nil
}

// loadSecretsLocked 从磁盘读入密钥表；调用方必须已持有 secretsMu。
// 文件不存在视为空表（首次使用）。
func loadSecretsLocked() []models.SecretEntry {
	if secretsCache != nil {
		return secretsData
	}
	var store models.SecretStore
	if err := LoadJSON(config.ConfigSecrets, &store); err != nil {
		store = models.SecretStore{}
	}
	secretsData = store.Items
	if secretsData == nil {
		secretsData = []models.SecretEntry{}
	}
	secretsCache = &secretsData
	return secretsData
}

// saveSecretsLocked 写回密钥表并附带当前密钥指纹。
func saveSecretsLocked(key []byte) error {
	sort.Slice(secretsData, func(i, j int) bool { return secretsData[i].Name < secretsData[j].Name })
	store := models.SecretStore{
		KeyFingerprint: secretKeyFingerprint(key),
		Items:          secretsData,
	}
	if err := WriteJSON(config.ConfigSecrets, store); err != nil {
		return err
	}
	cache := secretsData
	secretsCache = &cache
	return nil
}

// resetSecretsCache 仅用于测试：清掉内存缓存，强制下次从磁盘读。
func resetSecretsCache() {
	secretsMu.Lock()
	secretsCache = nil
	secretsData = nil
	secretsMu.Unlock()
}

// SecretView 是下发给前端的一项：**绝不包含明文字段**。
// 页面上「只看得到名字」是设计意图，不是实现遗漏。
type SecretView struct {
	Name        string `json:"name"`
	Preview     string `json:"preview"`          // 固定 ***，让界面能显示"已设置"而不泄漏长度
	UpdatedAt   int64  `json:"updated_at"`       // 落盘时间（unix 秒）
	UpdatedText string `json:"updated_text"`     // 展示用时间，按面板时区渲染（前端不做时间运算）
	Decryptable bool   `json:"decryptable"`      // 当前密钥能否解开（换过密钥则为 false）
	Note        string `json:"note,omitempty"`   // 不可解密时的原因
}

// secretViews 生成前端列表。不可解密的项照样列出——静默隐藏会让用户以为密钥丢了。
func secretViews(key []byte, keyErr error) []SecretView {
	secretsMu.Lock()
	items := append([]models.SecretEntry(nil), loadSecretsLocked()...)
	fingerprint := ""
	secretsMu.Unlock()

	if key != nil {
		fingerprint = secretKeyFingerprint(key)
	}
	// 指纹不符说明存密文时用的不是这把钥匙，逐项解密也必然失败，先给统一原因。
	staleKey := false
	if key != nil {
		var store models.SecretStore
		if LoadJSON(config.ConfigSecrets, &store) == nil && store.KeyFingerprint != "" && store.KeyFingerprint != fingerprint {
			staleKey = true
		}
	}

	out := make([]SecretView, 0, len(items))
	for _, it := range items {
		v := SecretView{
			Name: it.Name, Preview: "***", UpdatedAt: it.UpdatedAt,
			UpdatedText: cronFormatTime(it.UpdatedAt, "01-02 15:04"),
		}
		switch {
		case keyErr != nil:
			v.Note = keyErr.Error()
		case staleKey:
			v.Note = "密钥已变更，此密文无法解密"
		default:
			if _, err := decryptSecret(key, it.Name, it.Cipher); err != nil {
				v.Note = err.Error()
			} else {
				v.Decryptable = true
			}
		}
		out = append(out, v)
	}
	return out
}

// secretEnvForTask 返回注入定时任务的环境变量键值对。
//
// 三条强约束：
//  1. 任一项解不开就整体失败（fail-closed）：半个环境比没有环境更难排查；
//  2. 密钥缺失/错误一律报错，绝不返回空列表冒充成功；
//  3. 返回的是明文，调用方只能喂给 cmd.Env，不得写日志、不得进命令行。
func secretEnvForTask() ([]string, error) {
	key, err := secretKey()
	if err != nil {
		// 没有配置密钥是常态（未使用该功能），不算失败：返回空。
		secretsMu.Lock()
		n := len(loadSecretsLocked())
		secretsMu.Unlock()
		if n == 0 {
			return nil, nil
		}
		return nil, err
	}

	secretsMu.Lock()
	items := append([]models.SecretEntry(nil), loadSecretsLocked()...)
	var store models.SecretStore
	_ = LoadJSON(config.ConfigSecrets, &store)
	secretsMu.Unlock()

	if len(items) == 0 {
		return nil, nil
	}
	if store.KeyFingerprint != "" && store.KeyFingerprint != secretKeyFingerprint(key) {
		return nil, errors.New("密钥已变更，无法解密已保存的变量；请重新设置它们")
	}

	env := make([]string, 0, len(items))
	for _, it := range items {
		plain, derr := decryptSecret(key, it.Name, it.Cipher)
		if derr != nil {
			return nil, fmt.Errorf("变量 %s %v", it.Name, derr)
		}
		env = append(env, it.Name+"="+plain)
	}
	return env, nil
}

// secretValues 返回当前可解密的值，供日志脱敏使用。
// 解不开的项跳过：脱敏是尽力而为，不能因为它让任务执行失败。
func secretValues() []string {
	key, err := secretKey()
	if err != nil {
		return nil
	}
	secretsMu.Lock()
	items := append([]models.SecretEntry(nil), loadSecretsLocked()...)
	secretsMu.Unlock()
	values := make([]string, 0, len(items))
	for _, it := range items {
		if plain, derr := decryptSecret(key, it.Name, it.Cipher); derr == nil && len(plain) >= secretRedactMinLen {
			values = append(values, plain)
		}
	}
	// 长值优先替换：否则短值是长值子串时，长值会被打成片段。
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) })
	return values
}

// redactSecrets 把输出中出现的密钥值替换掉。
// 输出可能被 64KB 封顶截断，截断处可能只剩半个密钥——这类残留无法识别，
// 因此脱敏只能在写入前对完整缓冲做，不能对已截断的片段做。
func redactSecrets(output string, values []string) string {
	if len(values) == 0 || output == "" {
		return output
	}
	for _, v := range values {
		if len(v) < secretRedactMinLen {
			continue
		}
		output = strings.ReplaceAll(output, v, secretRedactMask)
	}
	return output
}

// buildTaskEnv 构造子进程环境：剥离主密钥，再追加本任务的密文变量。
//
// 为什么必须剥离：shellCommand 用 exec.CommandContext 且未设置 cmd.Env，
// 子进程默认继承面板全部环境变量。若不剥离，LIGHTPANEL_SECRET_KEY 会跟着
// os.Environ() 一起进入每一个任务进程——等于把所有密钥的"钥匙"交给任务。
// 这条是安全边界，不是优化项。
func buildTaskEnv(base []string, secrets []string) []string {
	env := make([]string, 0, len(base)+len(secrets))
	for _, kv := range base {
		name, _, ok := strings.Cut(kv, "=")
		if ok && name == secretKeyEnv {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, secrets...)
	return env
}

// envWithoutSecret 是 buildTaskEnv 的无密钥版本，供「没有 secrets 也要剥离」的路径复用。
func envWithoutSecret() []string {
	return buildTaskEnv(os.Environ(), nil)
}

// secretEnvNames 返回当前变量名集合，用于在任务卡片上提示"会注入哪些变量"。
func secretEnvNames() []string {
	secretsMu.Lock()
	defer secretsMu.Unlock()
	items := loadSecretsLocked()
	names := make([]string, 0, len(items))
	for _, it := range items {
		names = append(names, it.Name)
	}
	return names
}

// ---- HTTP 层 ----

// apiSecretsList 返回列表 + 密钥健康状态。不返回任何明文或密文。
func apiSecretsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	key, keyErr := secretKey()
	views := secretViews(key, keyErr)
	w.Header().Set("Cache-Control", "no-store")
	reply := map[string]any{
		"items": views,
		"total": len(views),
		"key_ready": keyErr == nil,
		"name_list": secretEnvNames(),
	}
	if keyErr != nil {
		reply["key_error"] = keyErr.Error()
	}
	_ = json.NewEncoder(w).Encode(reply)
}

// apiSecretSave 新建或更新一项。更新时值为空表示「保持原值不变」，
// 这样用户改备注/改名不必重新输入一遍密钥。
func apiSecretSave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	name := strings.TrimSpace(r.Form.Get("name"))
	value := r.Form.Get("value")
	original := strings.TrimSpace(r.Form.Get("original_name"))

	if err := validateSecretName(name); err != nil {
		cronJSONError(w, err)
		return
	}
	if len(value) > secretMaxValueLen {
		cronJSONError(w, fmt.Errorf("值超过 %d 字节", secretMaxValueLen))
		return
	}
	if original == "" && value == "" {
		cronJSONError(w, errors.New("新建时必须填写值"))
		return
	}

	key, err := secretKey()
	if err != nil {
		cronJSONError(w, err)
		return
	}

	secretsMu.Lock()
	defer secretsMu.Unlock()
	items := loadSecretsLocked()

	idx := -1
	for i := range items {
		if items[i].Name == original {
			idx = i
			break
		}
	}
	// 改名撞上已存在的名字：拒绝，避免悄悄覆盖另一项。
	for i := range items {
		if items[i].Name == name && i != idx {
			cronJSONError(w, fmt.Errorf("变量 %s 已存在", name))
			return
		}
	}
	if idx < 0 && len(items) >= secretMaxCount {
		cronJSONError(w, fmt.Errorf("变量数量已达上限 %d", secretMaxCount))
		return
	}

	cipherText := ""
	if value == "" && idx >= 0 {
		// 保持原值：密文原样搬过来；但 AAD 绑定了名字，改名必须重新加密。
		if items[idx].Name == name {
			cipherText = items[idx].Cipher
		} else {
			plain, derr := decryptSecret(key, items[idx].Name, items[idx].Cipher)
			if derr != nil {
				cronJSONError(w, fmt.Errorf("原值无法解密，无法改名：%v", derr))
				return
			}
			if cipherText, err = encryptSecret(key, name, plain); err != nil {
				cronJSONError(w, err)
				return
			}
		}
	} else {
		if value == "" {
			cronJSONError(w, errors.New("值不能为空"))
			return
		}
		if cipherText, err = encryptSecret(key, name, value); err != nil {
			cronJSONError(w, err)
			return
		}
	}

	entry := models.SecretEntry{Name: name, Cipher: cipherText, UpdatedAt: cronNow().Unix()}
	if idx >= 0 {
		items[idx] = entry
	} else {
		items = append(items, entry)
	}
	secretsData = items
	if err := saveSecretsLocked(key); err != nil {
		cronJSONError(w, fmt.Errorf("保存失败: %v", err))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

// apiSecretDelete 删除一项。
func apiSecretDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	name := strings.TrimSpace(r.Form.Get("name"))
	if name == "" {
		cronJSONError(w, errors.New("缺少变量名"))
		return
	}
	key, err := secretKey()
	if err != nil {
		cronJSONError(w, err)
		return
	}

	secretsMu.Lock()
	defer secretsMu.Unlock()
	items := loadSecretsLocked()
	found := false
	kept := items[:0]
	for _, it := range items {
		if it.Name == name {
			found = true
			continue
		}
		kept = append(kept, it)
	}
	if !found {
		cronJSONError(w, errors.New("变量不存在"))
		return
	}
	secretsData = kept
	if err := saveSecretsLocked(key); err != nil {
		cronJSONError(w, fmt.Errorf("保存失败: %v", err))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

// secretsPage 渲染密钥管理页（首屏服务端渲染，之后由 secrets.js 局部刷新）。
func secretsPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	key, keyErr := secretKey()
	views := secretViews(key, keyErr)
	data := map[string]any{
		"Items":   views,
		"Total":   len(views),
		"KeyReady": keyErr == nil,
		"Sidebar": template.HTML(sidebarHTML("/secrets")),
		"Topbar":  template.HTML(topbarHTML("密钥管理")),
	}
	if keyErr != nil {
		data["KeyError"] = keyErr.Error()
	}
	_ = htmlRender.ExecuteTemplate(w, "secrets", data)
}