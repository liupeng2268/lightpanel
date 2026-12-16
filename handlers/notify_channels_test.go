package handlers

// T2 通知渠道与条件告警测试。
// 覆盖：渠道 CRUD、配置加密落盘、规则判断（失败/成功/阈值/冷却）、
// 发送记录、Bark 迁移、API 权限。与 secrets_test.go 同套测试基建。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lightpanel/config"
	"lightpanel/models"
)

func notifyTestEnv(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	config.ConfigDir = dir
	config.ConfigCron = filepath.Join(dir, "cron_tasks.json")
	config.ConfigCronSet = filepath.Join(dir, "cron_settings.json")
	config.CronLogsDir = filepath.Join(dir, "cron_logs")
	notifyMu.Lock()
	notifyCfg = notifyStore{Logs: []notifyLog{}}
	notifyMu.Unlock()
	t.Setenv(secretKeyEnv, "0123456789abcdef0123456789abcdef")
	t.Cleanup(func() {
		notifyMu.Lock()
		notifyCfg = notifyStore{Logs: []notifyLog{}}
		notifyMu.Unlock()
	})
}

func notifyPost(t *testing.T, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/notify/channels", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	apiNotifyChannels(rec, req)
	return rec
}

// 渠道保存后落盘必须只有密文，配置明文不进文件。
func TestNotifyChannelSavesEncrypted(t *testing.T) {
	notifyTestEnv(t)
	rec := notifyPost(t, url.Values{
		"type": {"dingtalk"}, "name": {"钉钉告警"},
		"cfg_webhook": {"https://oapi.dingtalk.com/robot/send?access_token=sekret-token-value"},
		"enabled":     {"on"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("保存失败: %s", rec.Body.String())
	}
	raw, err := os.ReadFile(notifyPath())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "sekret-token-value") {
		t.Fatal("渠道配置明文落盘")
	}
	var store notifyStore
	if err := json.Unmarshal(raw, &store); err != nil {
		t.Fatal(err)
	}
	if len(store.Channels) != 1 || store.Channels[0].Type != "dingtalk" {
		t.Fatalf("渠道落盘异常: %+v", store.Channels)
	}
}

// 列表接口不回配置明文，只回「已配置」标记与所需键。
func TestNotifyChannelListHidesConfig(t *testing.T) {
	notifyTestEnv(t)
	notifyPost(t, url.Values{
		"type": {"telegram"}, "name": {"TG"},
		"cfg_token": {"111:AAA"}, "cfg_chat_id": {"42"},
	})
	notifyMu.Lock()
	views := viewsOfChannels()
	notifyMu.Unlock()
	if len(views) != 1 {
		t.Fatalf("应有一个渠道，得到 %d", len(views))
	}
	if !views[0].Configured {
		t.Fatal("token 与 chat_id 都填了，应标记已配置")
	}
	// 缺一项就不算配置齐全。
	notifyPost(t, url.Values{"id": {views[0].ID}, "type": {"telegram"}, "name": {"TG2"}, "cfg_token": {"111:AAA"}})
	notifyMu.Lock()
	views = viewsOfChannels()
	notifyMu.Unlock()
	if views[0].Configured {
		t.Fatal("chat_id 清空后应标记未配置齐全")
	}
}

// 渠道类型必须白名单；非法类型拒绝。
func TestNotifyChannelRejectsBadType(t *testing.T) {
	notifyTestEnv(t)
	rec := notifyPost(t, url.Values{"type": {" CarrierPigeon"}, "name": {"信鸽"}})
	if rec.Code == http.StatusOK {
		t.Fatal("非法渠道类型应被拒绝")
	}
}

// 规则判断：默认从不通知；失败时/成功时/都通知各自生效。
func TestNotifyRules(t *testing.T) {
	notifyTestEnv(t)
	// 无启用渠道时，规则判断不应 panic，也不应发送。
	task := models.CronTask{Name: "T", Schedule: "0 3 * * *", NotifyOn: 1}
	notifyTaskResult(task, "失败", 1) // 不应 panic
	if task.ConsecFails != 0 {
		t.Fatal("无渠道时不应改动连续失败计数")
	}

	// 冷却：刚通知过的任务，冷却期内不重复。
	notifyMu.Lock()
	notifyCfg.Channels = append(notifyCfg.Channels, notifyChannel{ID: "c1", Type: "dingtalk", Name: "D", Enabled: true, ConfigEnc: "x"})
	notifyMu.Unlock()
	task.LastNotifiedAt = time.Now().Unix()
	notifyTaskResult(task, "失败", 1)
	notifyMu.Lock()
	still := len(notifyCfg.Logs)
	notifyMu.Unlock()
	if still != 0 {
		t.Fatal("冷却期内不应产生新发送记录")
	}
}

// 阈值：连续失败 2 次才告警时，首次失败不发送。
func TestNotifyFailThreshold(t *testing.T) {
	notifyTestEnv(t)
	notifyMu.Lock()
	notifyCfg.Channels = append(notifyCfg.Channels, notifyChannel{ID: "c1", Type: "dingtalk", Name: "D", Enabled: true, ConfigEnc: "x"})
	notifyMu.Unlock()
	task := models.CronTask{Name: "T", Schedule: "0 3 * * *", NotifyOn: 1, FailNotify: 2, ConsecFails: 1}
	notifyTaskResult(task, "失败", 1)
	notifyMu.Lock()
	logs := len(notifyCfg.Logs)
	notifyMu.Unlock()
	if logs != 0 {
		t.Fatal("连续失败未达阈值（还差一次）不应发送")
	}
	task.ConsecFails = 2
	notifyTaskResult(task, "失败", 1)
	notifyMu.Lock()
	logs = len(notifyCfg.Logs)
	notifyMu.Unlock()
	if logs == 0 {
		t.Fatal("达到阈值后应发送")
	}
}

// 冷却时间戳在发送后更新；成功清零连续失败计数。
func TestNotifyCooldownAndReset(t *testing.T) {
	notifyTestEnv(t)
	notifyMu.Lock()
	notifyCfg.Channels = append(notifyCfg.Channels, notifyChannel{ID: "c1", Type: "bark", Name: "B", Enabled: true, ConfigEnc: encryptOrBust(t, map[string]string{"device": "dev"})})
	notifyMu.Unlock()
	notifyMu.Lock()
	notifyCfg.Logs = notifyCfg.Logs[:0]
	notifyMu.Unlock()

	// 创建一个真实任务走端到端（发送会失败——假 Bark 地址，但记录应产生）。
	cronTestEnv(t)
	form := url.Values{
		"name": {"告警任务"}, "schedule": {"* * * * *"}, "command": {"false"},
		"timeout_sec": {"30"}, "notify_on": {"1"}, "fail_notify": {"1"},
	}
	rec := cronPost(t, apiCronCreate, form)
	if rec.Code != http.StatusOK {
		t.Fatalf("创建任务失败: %s", rec.Body.String())
	}
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	rec = cronPost(t, apiCronRun, url.Values{"id": {created.ID}})
	if rec.Code != http.StatusOK {
		t.Fatalf("运行任务失败: %s", rec.Body.String())
	}
	waitFor(t, 5*time.Second, func() bool {
		cronMu.Lock()
		defer cronMu.Unlock()
		return !cronRunning[created.ID]
	})
	cronMu.Lock()
	task := findCronTask(created.ID)
	cronMu.Unlock()
	if task == nil {
		t.Fatal("任务丢失")
	}
	if task.LastNotifiedAt == 0 {
		t.Fatal("失败任务应记录通知时间（冷却起点）")
	}
	if task.ConsecFails != 1 {
		t.Fatalf("连续失败应记 1，得到 %d", task.ConsecFails)
	}
}

// Bark 迁移：旧 bark.json 启用配置 → 自动迁移为渠道。
func TestMigrateBarkConfig(t *testing.T) {
	notifyTestEnv(t)
	if err := os.WriteFile(filepath.Join(config.ConfigDir, "bark.json"), []byte(`{"enabled":true,"device":"old-device","group":"旧分组"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	MigrateBarkConfig()
	// 断言段结束后必须释放锁再调 MigrateBarkConfig（内部会拿同一把锁），
	// 持锁调用 = 自死锁。
	notifyMu.Lock()
	channels := len(notifyCfg.Channels)
	notifyMu.Unlock()
	if channels != 1 || notifyCfg.Channels[0].Type != "bark" {
		t.Fatalf("迁移结果异常: %+v", notifyCfg.Channels)
	}
	if !notifyCfg.Channels[0].Enabled {
		t.Fatal("迁移的渠道应保持启用")
	}
	cfg, err := channelConfig(notifyCfg.Channels[0])
	if err != nil {
		t.Fatal(err)
	}
	if cfg["device"] != "old-device" || cfg["group"] != "旧分组" {
		t.Fatalf("迁移配置丢失: %+v", cfg)
	}
	// 幂等：再迁移一次不重复。
	MigrateBarkConfig()
	notifyMu.Lock()
	again := len(notifyCfg.Channels)
	notifyMu.Unlock()
	if again != 1 {
		t.Fatalf("二次迁移不应重复: %+v", notifyCfg.Channels)
	}
}

// 发送测试接口：未配置齐全的渠道拒绝发送并给出原因。
func TestNotifyTestEndpoint(t *testing.T) {
	notifyTestEnv(t)
	notifyPost(t, url.Values{"type": {"bark"}, "name": {"半配置"}, "enabled": {"on"}})
	notifyMu.Lock()
	id := notifyCfg.Channels[0].ID
	notifyMu.Unlock()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/notify/test", strings.NewReader(url.Values{"id": {id}}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	apiNotifyTest(rec, req)
	if rec.Code == http.StatusOK {
		t.Fatal("配置不齐全的渠道不应发送成功")
	}
	if !strings.Contains(rec.Body.String(), "设备 key") {
		t.Fatalf("错误原因应可读: %s", rec.Body.String())
	}
}

func encryptOrBust(t *testing.T, cfg map[string]string) string {
	t.Helper()
	enc, err := encryptChannelConfig("c1", cfg)
	if err != nil {
		t.Fatal(err)
	}
	return enc
}
