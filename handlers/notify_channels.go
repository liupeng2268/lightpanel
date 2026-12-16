package handlers

// T2 多渠道通知 + 条件告警。
// 设计要点：
//   1. 渠道是注册表（钉钉/企微/TG/Bark），新增渠道 = 加一个 adapter，不动发送主链路。
//   2. 渠道配置里的 token/webhook 是凭据，用 T3 的 AES-256-GCM 加密落盘，
//      列表接口只回「已配置/未配置」，不回明文——与 Secrets 同一条安全边界。
//   3. 出网统一走 remoteClient()（公共 IP 校验 + 10s 超时），不继承环境代理，
//      与应用下载/更新同一条出网通道（沙盒实测四域名直连可达）。
//   4. 发送失败不静默：写进发送记录，面板可见，避免"以为发了其实没发"。

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"log"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"lightpanel/config"
	"lightpanel/models"
)

const (
	notifyLogKeep = 50          // 发送记录保留条数
	notifyCooldown = 600        // 同任务同渠道冷却秒数（防轰炸）
	notifyMaxBody = 2000        // 单条消息正文上限（钉钉/TG 都有长度限制）
	notifyMaxChannels = 20      // 渠道总数上限
	notifyMaxNameLen = 40       // 渠道显示名上限
)

// notifyChannel 是渠道配置（落盘结构）。
// ConfigEnc 是 AES 加密后的 JSON（{"webhook":"...","token":"..."}），
// 明文只在发送瞬间存在于内存。
type notifyChannel struct {
	ID        string `json:"id"`
	Type      string `json:"type"` // dingtalk/wecom/telegram/bark
	Name      string `json:"name"`
	Enabled   bool   `json:"enabled"`
	ConfigEnc string `json:"config_enc"`
	CreatedAt int64  `json:"created_at"`
}

type notifyStore struct {
	Channels []notifyChannel `json:"channels"`
	Logs     []notifyLog    `json:"logs"`
}

type notifyLog struct {
	ID      string `json:"id"`
	Channel string `json:"channel"` // 渠道显示名
	Type    string `json:"type"`    // text/markdown
	Title   string `json:"title"`
	Body    string `json:"body"`
	OK      bool   `json:"ok"`
	Err     string `json:"err,omitempty"`
	At      int64  `json:"at"`
}

var (
	notifyMu  sync.Mutex
	notifyCfg notifyStore
)

func notifyPath() string { return config.ConfigDir + "/notify_channels.json" }

// loadNotifyLocked 读取渠道与发送记录。调用方持锁。
func loadNotifyLocked() {
	_ = LoadJSON(notifyPath(), &notifyCfg)
	if notifyCfg.Logs == nil {
		notifyCfg.Logs = []notifyLog{}
	}
}

func saveNotifyLocked() error {
	return WriteJSON(notifyPath(), notifyCfg)
}

// channelConfig 解密渠道配置。密钥不可用时返回错误（fail-closed）。
func channelConfig(c notifyChannel) (map[string]string, error) {
	if c.ConfigEnc == "" {
		return map[string]string{}, nil
	}
	key, err := secretKey()
	if err != nil {
		return nil, err
	}
	plain, err := decryptSecret(key, "notify:"+c.ID, c.ConfigEnc)
	if err != nil {
		return nil, fmt.Errorf("渠道配置解密失败（密钥变更或数据损坏）: %w", err)
	}
	var cfg map[string]string
	if err := json.Unmarshal([]byte(plain), &cfg); err != nil {
		return nil, fmt.Errorf("渠道配置解析失败: %w", err)
	}
	return cfg, nil
}

// encryptChannelConfig 加密渠道配置 JSON。
func encryptChannelConfig(id string, cfg map[string]string) (string, error) {
	if len(cfg) == 0 {
		return "", nil
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		return "", err
	}
	key, err := secretKey()
	if err != nil {
		return "", err
	}
	return encryptSecret(key, "notify:"+id, string(data))
}

// channelView 是下发给前端的渠道：**不回配置明文**。
type channelView struct {
	ID      string   `json:"id"`
	Type    string   `json:"type"`
	Name    string   `json:"name"`
	Enabled bool     `json:"enabled"`
	Configured bool `json:"configured"` // 配置是否齐全（webhook/token 已填）
	Keys    []string `json:"keys"`      // 需要的配置项（前端按类型渲染表单）
	CreatedAt int64 `json:"created_at"`
}

func channelKeysOf(t string) []string {
	switch t {
	case "dingtalk":
		return []string{"webhook"}
	case "wecom":
		return []string{"webhook"}
	case "telegram":
		return []string{"token", "chat_id"}
	case "bark":
		return []string{"device", "group"}
	}
	return nil
}

func validChannelType(t string) bool {
	_, ok := channelAdapters[t]
	return ok
}

// channelConfigured 判断配置项是否齐全（不含解密内容，只看键是否存在）。
func channelConfigured(c notifyChannel) bool {
	cfg, err := channelConfig(c)
	if err != nil {
		return false
	}
	for _, k := range channelKeysOf(c.Type) {
		if strings.TrimSpace(cfg[k]) == "" {
			return false
		}
	}
	return true
}

func viewsOfChannels() []channelView {
	out := make([]channelView, 0, len(notifyCfg.Channels))
	for _, c := range notifyCfg.Channels {
		out = append(out, channelView{
			ID: c.ID, Type: c.Type, Name: c.Name, Enabled: c.Enabled,
			Configured: channelConfigured(c), Keys: channelKeysOf(c.Type), CreatedAt: c.CreatedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// ---------- 渠道 adapter ----------

type channelAdapter struct {
	name     string
	validate func(cfg map[string]string) error
	send     func(cfg map[string]string, title, body string) error
}

var channelAdapters = map[string]channelAdapter{
	"dingtalk": {
		name: "钉钉",
		validate: func(cfg map[string]string) error {
			if !strings.HasPrefix(strings.TrimSpace(cfg["webhook"]), "https://") {
				return fmt.Errorf("钉钉 webhook 必须以 https:// 开头")
			}
			return nil
		},
		send: func(cfg map[string]string, title, body string) error {
			payload := map[string]any{
				"msgtype": "markdown",
				"markdown": map[string]string{"title": title, "text": body},
			}
			return postJSON(strings.TrimSpace(cfg["webhook"]), payload)
		},
	},
	"wecom": {
		name: "企业微信",
		validate: func(cfg map[string]string) error {
			if !strings.HasPrefix(strings.TrimSpace(cfg["webhook"]), "https://") {
				return fmt.Errorf("企微 webhook 必须以 https:// 开头")
			}
			return nil
		},
		send: func(cfg map[string]string, title, body string) error {
			payload := map[string]any{
				"msgtype": "markdown",
				"markdown": map[string]string{"content": fmt.Sprintf("## %s\n%s", title, body)},
			}
			return postJSON(strings.TrimSpace(cfg["webhook"]), payload)
		},
	},
	"telegram": {
		name: "Telegram",
		validate: func(cfg map[string]string) error {
			if strings.TrimSpace(cfg["token"]) == "" || strings.TrimSpace(cfg["chat_id"]) == "" {
				return fmt.Errorf("telegram 需要 bot token 与 chat id")
			}
			return nil
		},
		send: func(cfg map[string]string, title, body string) error {
			api := "https://api.telegram.org/bot" + strings.TrimSpace(cfg["token"]) + "/sendMessage"
			payload := map[string]any{
				"chat_id": strings.TrimSpace(cfg["chat_id"]),
				"text":    title + "\n\n" + body,
			}
			return postJSON(api, payload)
		},
	},
	"bark": {
		name: "Bark",
		validate: func(cfg map[string]string) error {
			if strings.TrimSpace(cfg["device"]) == "" {
				return fmt.Errorf("bark 需要设备 key")
			}
			return nil
		},
		send: func(cfg map[string]string, title, body string) error {
			device := strings.TrimSpace(cfg["device"])
			if !strings.HasPrefix(device, "http") {
				device = "https://api.day.app/" + device
			}
			payload := map[string]any{"title": title, "body": body}
			if g := strings.TrimSpace(cfg["group"]); g != "" {
				payload["group"] = g
			}
			return postJSON(device, payload)
		},
	},
}

// postJSON 向公共网络地址 POST JSON（走 remoteClient 的公共 IP 校验）。
func postJSON(url string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	resp, err := remoteClient(10 * time.Second).Post(url, "application/json", bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("请求失败: %w", err)
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("服务端返回 %d", resp.StatusCode)
	}
	return nil
}

// ---------- 发送主链路 ----------

// sendViaChannel 向指定渠道发送。失败写记录（面板可见），返回错误。
func sendViaChannel(id string, title, body string) error {
	notifyMu.Lock()
	defer notifyMu.Unlock()
	loadNotifyLocked()

	var target *notifyChannel
	for i := range notifyCfg.Channels {
		if notifyCfg.Channels[i].ID == id {
			target = &notifyCfg.Channels[i]
			break
		}
	}
	if target == nil {
		return fmt.Errorf("渠道 %s 不存在", id)
	}
	if !target.Enabled {
		return fmt.Errorf("渠道 %s 未启用", target.Name)
	}
	cfg, err := channelConfig(*target)
	if err != nil {
		recordNotify(target.Name, "text", title, body, false, err.Error())
		return err
	}
	if err := channelAdapters[target.Type].validate(cfg); err != nil {
		recordNotify(target.Name, "text", title, body, false, err.Error())
		return err
	}
	body = truncateBody(body)
	if err := channelAdapters[target.Type].send(cfg, title, body); err != nil {
		recordNotify(target.Name, "text", title, body, false, err.Error())
		return err
	}
	recordNotify(target.Name, "text", title, body, true, "")
	return nil
}

func truncateBody(s string) string {
	if len(s) > notifyMaxBody {
		return s[:notifyMaxBody] + "\n…（已截断）"
	}
	return s
}

// recordNotify 追加一条发送记录（保留最近 notifyLogKeep 条）并立即落盘。
// 不落盘的话，GET 接口的 loadNotifyLocked 会从磁盘重读、把内存记录冲掉，
// 记录永远看不见——违背"发送失败不静默、面板可见"的设计意图。
func recordNotify(channel, typ, title, body string, ok bool, errMsg string) {
	notifyCfg.Logs = append(notifyCfg.Logs, notifyLog{
		ID:      fmt.Sprintf("%d", time.Now().UnixNano()),
		Channel: channel, Type: typ, Title: title, Body: body, OK: ok, Err: errMsg,
		At: time.Now().Unix(),
	})
	if len(notifyCfg.Logs) > notifyLogKeep {
		notifyCfg.Logs = notifyCfg.Logs[len(notifyCfg.Logs)-notifyLogKeep:]
	}
	_ = saveNotifyLocked()
}

// notifyTaskResult 判断任务执行结果是否需要告警，并发送。
// 规则（任务级，默认关）：
//   - NotifyOn: 0 从不 / 1 失败时 / 2 成功时 / 3 都通知
//   - FailThreshold: 连续失败 N 次才告警（1 = 首次失败即告警）
//   - 冷却：同任务同渠道 notifyCooldown 秒内不重复发送（防轰炸）
func notifyTaskResult(t models.CronTask, status string, exitCode int) {
	if t.NotifyOn == 0 {
		return
	}
	failed := status == "失败"
	if t.NotifyOn == 1 && !failed {
		return
	}
	if t.NotifyOn == 2 && failed {
		return
	}
	if failed && t.FailNotify > 1 && t.ConsecFails < t.FailNotify {
		return
	}

	notifyMu.Lock()
	loadNotifyLocked()
	// 持锁拷贝渠道快照后立即释放：sendViaChannel 内部会再次拿锁，
	// 持锁调用会自死锁；无锁读 notifyCfg 则有数据竞争。
	snapshot := append([]notifyChannel(nil), notifyCfg.Channels...)
	notifyMu.Unlock()

	now := time.Now().Unix()
	if t.LastNotifiedAt != 0 && now-t.LastNotifiedAt < notifyCooldown {
		return
	}

	title := fmt.Sprintf("⏰ %s · %s", t.Name, status)
	if failed {
		title = fmt.Sprintf("⚠️ %s 执行失败（退出码 %d）", t.Name, exitCode)
	}
	body := fmt.Sprintf("**任务**：%s\n**计划**：%s\n**结果**：%s（退出码 %d）\n**耗时**：%ds\n**时间**：%s",
		t.Name, describeSchedule(t.Schedule), status, exitCode, t.LastDurSec, cronFormatTime(now, "01-02 15:04:05"))

	var errs []string
	for _, c := range snapshot {
		if !c.Enabled {
			continue
		}
		if err := sendViaChannel(c.ID, title, body); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", c.Name, err))
		}
	}

	cronMu.Lock()
	if cur := findCronTask(t.ID); cur != nil {
		cur.LastNotifiedAt = now
		if failed {
			cur.ConsecFails++
		} else {
			cur.ConsecFails = 0
		}
		if err := saveCronTasksLocked(); err != nil {
			log.Printf("[notify] 任务 %s 通知状态写回失败: %v", t.Name, err)
		}
	}
	cronMu.Unlock()

	if len(errs) > 0 {
		log.Printf("[notify] 任务 %s 告警发送失败: %s", t.Name, strings.Join(errs, "; "))
	}
}

// sendTestMessage 向渠道发送测试消息（配置页的「发送测试」按钮）。
func sendTestMessage(id string) error {
	return sendViaChannel(id, "🔔 渠道测试", "这是一条来自朱雀面板的测试消息。收到它说明渠道配置正确。")
}

// ---------- API ----------

// apiNotifyChannels GET 列出渠道（不含配置明文），POST 保存（新建或整体更新）。
func apiNotifyChannels(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		notifyMu.Lock()
		defer notifyMu.Unlock()
		loadNotifyLocked()
		keyReady := true
		if _, err := secretKey(); err != nil {
			keyReady = false
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"channels": viewsOfChannels(),
			"types":    channelTypeList(),
			"logs":     notifyCfg.Logs,
			"key_ready": keyReady,
		})
		return
	}
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	id := strings.TrimSpace(r.Form.Get("id"))
	ctype := strings.TrimSpace(r.Form.Get("type"))
	name := strings.TrimSpace(r.Form.Get("name"))
	if name == "" || len(name) > notifyMaxNameLen {
		cronJSONError(w, fmt.Errorf("渠道名称必须为 1-%d 个字符", notifyMaxNameLen))
		return
	}
	if !validChannelType(ctype) {
		cronJSONError(w, fmt.Errorf("不支持的渠道类型: %s", ctype))
		return
	}
	notifyMu.Lock()
	defer notifyMu.Unlock()
	loadNotifyLocked()
	isNew := id == ""
	if isNew {
		if len(notifyCfg.Channels) >= notifyMaxChannels {
			cronJSONError(w, fmt.Errorf("渠道数量上限 %d", notifyMaxChannels))
			return
		}
		// 先定 id 再加密：AAD 绑定 notify:<id>，顺序颠倒会让落盘后解不开。
		id = generateSessionToken()[:8]
	}
	cfg := map[string]string{}
	for _, k := range channelKeysOf(ctype) {
		if v := strings.TrimSpace(r.Form.Get("cfg_"+k)); v != "" {
			cfg[k] = v
		}
	}
	enc, err := encryptChannelConfig(id, cfg)
	if err != nil {
		cronJSONError(w, fmt.Errorf("渠道配置加密失败（密钥不可用）: %v", err))
		return
	}
	if isNew {
		notifyCfg.Channels = append(notifyCfg.Channels, notifyChannel{
			ID: id, Type: ctype, Name: name, Enabled: r.Form.Get("enabled") == "on",
			ConfigEnc: enc, CreatedAt: time.Now().Unix(),
		})
	} else {
		idx := -1
		for i := range notifyCfg.Channels {
			if notifyCfg.Channels[i].ID == id {
				idx = i
				break
			}
		}
		if idx < 0 {
			cronJSONError(w, fmt.Errorf("渠道 %s 不存在", id))
			return
		}
		c := &notifyCfg.Channels[idx]
		c.Type, c.Name = ctype, name
		if enc != "" {
			c.ConfigEnc = enc
		}
		if v := r.Form.Get("enabled"); v != "" {
			c.Enabled = v == "on"
		}
	}
	if err := saveNotifyLocked(); err != nil {
		cronJSONError(w, fmt.Errorf("保存渠道失败: %v", err))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": id})
}

// apiNotifyDelete 删除渠道。
func apiNotifyDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	id := strings.TrimSpace(r.Form.Get("id"))
	notifyMu.Lock()
	defer notifyMu.Unlock()
	loadNotifyLocked()
	out := notifyCfg.Channels[:0]
	found := false
	for _, c := range notifyCfg.Channels {
		if c.ID == id {
			found = true
			continue
		}
		out = append(out, c)
	}
	if !found {
		cronJSONError(w, fmt.Errorf("渠道 %s 不存在", id))
		return
	}
	notifyCfg.Channels = out
	if err := saveNotifyLocked(); err != nil {
		cronJSONError(w, fmt.Errorf("保存渠道失败: %v", err))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

// apiNotifyTest 向渠道发送测试消息（配置页的「发送测试」按钮）。
func apiNotifyTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	id := strings.TrimSpace(r.Form.Get("id"))
	if err := sendTestMessage(id); err != nil {
		cronJSONError(w, err)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

// channelTypeList 返回支持的渠道类型（前端渲染表单用）。
func channelTypeList() []map[string]any {
	out := []map[string]any{}
	for t, a := range channelAdapters {
		out = append(out, map[string]any{"type": t, "name": a.name, "keys": channelKeysOf(t)})
	}
	sort.Slice(out, func(i, j int) bool { return out[i]["name"].(string) < out[j]["name"].(string) })
	return out
}

// migrateBarkConfig 把旧版 bark.json 迁移为渠道（一次性，幂等）。
// 旧配置不丢：迁移后保留 bark.json 文件本身，只是不再读它。
func MigrateBarkConfig() {
	notifyMu.Lock()
	defer notifyMu.Unlock()
	loadNotifyLocked()
	for _, c := range notifyCfg.Channels {
		if c.Type == "bark" {
			return // 已有 Bark 渠道，不重复迁移
		}
	}
	raw, err := os.ReadFile(config.ConfigDir + "/bark.json")
	if err != nil {
		return // 没配过 Bark，无事可做
	}
	var old BarkConfig
	if err := json.Unmarshal(raw, &old); err != nil || !old.Enabled || old.Device == "" {
		return
	}
	cfg := map[string]string{"device": old.Device}
	if old.Group != "" {
		cfg["group"] = old.Group
	}
	id := generateSessionToken()[:8]
	enc, err := encryptChannelConfig(id, cfg)
	if err != nil {
		log.Printf("[notify] Bark 渠道迁移失败（密钥不可用）: %v", err)
		return
	}
	notifyCfg.Channels = append(notifyCfg.Channels, notifyChannel{
		ID: id, Type: "bark", Name: "Bark（迁移自旧配置）", Enabled: true,
		ConfigEnc: enc, CreatedAt: time.Now().Unix(),
	})
	if err := saveNotifyLocked(); err != nil {
		log.Printf("[notify] Bark 渠道迁移保存失败: %v", err)
		return
	}
	log.Printf("[notify] 已把旧 Bark 配置迁移为渠道 %s", id)
}

// ---------- 页面 ----------

// notifyPage 渲染 /notify 渠道页。
func notifyPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	data := map[string]any{
		"Sidebar": template.HTML(sidebarHTML("/notify")),
		"Topbar":  template.HTML(topbarHTML("通知渠道")),
	}
	_ = htmlRender.ExecuteTemplate(w, "notify", data)
}
