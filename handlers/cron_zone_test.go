package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"lightpanel/models"
)

// resetCronSettings 清掉时区缓存，让测试重新从（临时）配置文件读取。
func resetCronSettings() {
	cronSetMu.Lock()
	cronSetData, cronSetLoc = nil, nil
	cronSetMu.Unlock()
}

func TestOffsetLabel(t *testing.T) {
	cases := []struct {
		sec  int
		want string
	}{
		{0, "+00:00"},
		{8 * 3600, "+08:00"},
		{-5*3600 - 30*60, "-05:30"},
		{5*3600 + 45*60, "+05:45"},
		{-1 * 3600, "-01:00"},
	}
	for _, c := range cases {
		if got := offsetLabel(c.sec); got != c.want {
			t.Errorf("offsetLabel(%d) = %q, want %q", c.sec, got, c.want)
		}
	}
}

// 时区为空时跟随服务器本地时区，且描述里必须出现"服务器本地"字样，
// 避免界面把"跟随系统"说成一个具体时区。
func TestCronZoneFollowHost(t *testing.T) {
	cronTestEnv(t)
	info := cronZoneInfoNow()
	if !info.FollowHost || info.TimeZone != "" {
		t.Fatalf("默认应为跟随服务器，得到 %+v", info)
	}
	if !strings.Contains(info.Label, "服务器本地") {
		t.Errorf("label 应说明跟随服务器本地，得到 %q", info.Label)
	}
	if !strings.Contains(info.Label, "UTC"+offsetLabel(info.OffsetSec)) {
		t.Errorf("label 应带偏移量，得到 %q", info.Label)
	}
}

// 切到 Asia/Shanghai 后，同一 cron 表达式的下次运行必须按东八区解释。
func TestCronTimezoneAffectsNextRun(t *testing.T) {
	cronTestEnv(t)
	if err := cronSettingsSet("Asia/Shanghai"); err != nil {
		t.Fatalf("设置时区失败: %v", err)
	}
	info := cronZoneInfoNow()
	if info.OffsetSec != 8*3600 {
		t.Fatalf("Asia/Shanghai 偏移应为 28800，得到 %d（label=%s）", info.OffsetSec, info.Label)
	}
	// 以固定时刻为基准：2026-12-16 12:00 UTC = 2026-12-16 20:00 CST
	base := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC).In(cronLocation())
	next, err := nextCronRun("0 3 * * *", base)
	if err != nil {
		t.Fatalf("计算下次运行失败: %v", err)
	}
	if got := next.Format("2006-01-02 15:04"); got != "2026-12-17 03:00" {
		t.Errorf("东八区下次运行应为 2026-12-17 03:00，得到 %s", got)
	}
	if got := time.Unix(next.Unix(), 0).UTC().Format("15:04"); got != "19:00" {
		t.Errorf("东八区 03:00 应对应 UTC 19:00（前一天），得到 %s", got)
	}
}

// 非法时区必须被拒绝，且不会污染当前生效的时区。
func TestCronTimezoneRejectsInvalid(t *testing.T) {
	cronTestEnv(t)
	if err := cronSettingsSet("Asia/Shanghai"); err != nil {
		t.Fatalf("设置时区失败: %v", err)
	}
	err := cronSettingsSet("Mars/Olympus")
	if err == nil {
		t.Fatal("非法时区应报错")
	}
	if !strings.Contains(err.Error(), "IANA") {
		t.Errorf("错误信息应提示 IANA 名称，得到 %v", err)
	}
	if got := cronSettingsGet().TimeZone; got != "Asia/Shanghai" {
		t.Errorf("非法设置后时区不应变化，得到 %q", got)
	}
}

// 视图里的时间文本必须按配置时区渲染，否则界面与调度会各说一套。
func TestTaskViewsUseConfiguredZone(t *testing.T) {
	cronTestEnv(t)
	if err := cronSettingsSet("Asia/Shanghai"); err != nil {
		t.Fatalf("设置时区失败: %v", err)
	}
	// 动态取「下一个 03:00」：硬编码日期会在当天 03:00 之后误判为已过期
	//（本测试 12-17 当天就踩过）。last 取前一个 03:00。
	nextTime, nErr := nextCronRun("0 3 * * *", cronNow())
	if nErr != nil {
		t.Fatal(nErr)
	}
	nextUnix := nextTime.Unix()
	lastUnix := nextTime.Add(-24 * time.Hour).Unix()
	views := taskViews([]models.CronTask{{
		ID: "t1", Name: "备份", Schedule: "0 3 * * *", Enabled: true,
		NextRunAt: nextUnix, LastRunAt: lastUnix, LastStatus: "失败", LastExit: 2,
	}})
	if len(views) != 1 {
		t.Fatalf("期望 1 个视图，得到 %d", len(views))
	}
	if views[0].NextRunText != nextTime.Format("01-02 15:04") {
		t.Errorf("next_run_text 应按东八区渲染，得到 %q", views[0].NextRunText)
	}
	if !strings.HasPrefix(views[0].LastRunText, nextTime.Add(-24*time.Hour).Format("01-02 15:04")) || !strings.Contains(views[0].LastRunText, "退出码 2") {
		t.Errorf("last_run_text 应含东八区时间与退出码，得到 %q", views[0].LastRunText)
	}
	if views[0].NextRunPassed {
		t.Error("下次运行在未来，不应标记为已过期")
	}
}

// 下次运行时间落在过去，说明调度器没推进，视图要如实标记（前端据此提示）。
func TestTaskViewsFlagStaleNextRun(t *testing.T) {
	cronTestEnv(t)
	past := time.Now().Add(-time.Hour).Unix()
	views := taskViews([]models.CronTask{{ID: "t1", Name: "旧任务", Schedule: "* * * * *", Enabled: true, NextRunAt: past}})
	if !views[0].NextRunPassed {
		t.Error("已过期且启用中的任务应标记 next_run_passed")
	}
	views = taskViews([]models.CronTask{{ID: "t2", Name: "停用任务", Schedule: "* * * * *", Enabled: false, NextRunAt: past}})
	if views[0].NextRunPassed {
		t.Error("停用任务不应标记 next_run_passed")
	}
}

func cronPostJSON(t *testing.T, h http.HandlerFunc, form url.Values) map[string]any {
	t.Helper()
	rec := cronPost(t, h, form)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是 JSON: %v（body=%s）", err, rec.Body.String())
	}
	return out
}

// 切换时区接口：落盘 + 重算启用任务的 NextRunAt（停用任务不动）。
func TestAPICronSetTimezone(t *testing.T) {
	cronTestEnv(t)
	cronMu.Lock()
	cronTasks = []models.CronTask{
		{ID: "on", Name: "启用", Schedule: "0 3 * * *", Command: "true", TimeoutSec: 5, Enabled: true, NextRunAt: 1},
		{ID: "off", Name: "停用", Schedule: "0 3 * * *", Command: "true", TimeoutSec: 5, Enabled: false, NextRunAt: 1},
	}
	cronTasksLoaded = true
	_ = saveCronTasksLocked()
	cronMu.Unlock()

	out := cronPostJSON(t, apiCronSetTimezone, url.Values{"timezone": {"Asia/Shanghai"}})
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("切换时区应成功: %v", out)
	}
	tzInfo, _ := out["timezone"].(map[string]any)
	if tzInfo == nil || tzInfo["timezone"] != "Asia/Shanghai" {
		t.Fatalf("响应应回带时区信息: %v", out["timezone"])
	}

	// 落盘校验：配置写进 cron_settings.json
	saved := cronSettingsGet()
	if saved.TimeZone != "Asia/Shanghai" {
		t.Errorf("时区未持久化，得到 %q", saved.TimeZone)
	}

	// 重算校验：启用任务的 NextRunAt 必须是东八区 03:00，且不再是 1
	cronMu.Lock()
	defer cronMu.Unlock()
	for _, tk := range cronTasks {
		switch tk.ID {
		case "on":
			if tk.NextRunAt == 1 {
				t.Error("启用任务的下次运行时间未重算")
			}
			if got := time.Unix(tk.NextRunAt, 0).In(cronLocation()).Hour(); got != 3 {
				t.Errorf("启用任务下次运行应在东八区 03:00，得到 %d 点", got)
			}
		case "off":
			if tk.NextRunAt != 1 {
				t.Errorf("停用任务不应被重算，得到 %d", tk.NextRunAt)
			}
		}
	}
}

// 切到跟随时区（空串）也要能落盘，并且不报错。
func TestAPICronSetTimezoneFollowHost(t *testing.T) {
	cronTestEnv(t)
	if err := cronSettingsSet("Asia/Tokyo"); err != nil {
		t.Fatalf("设置时区失败: %v", err)
	}
	out := cronPostJSON(t, apiCronSetTimezone, url.Values{"timezone": {""}})
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("切换为跟随服务器应成功: %v", out)
	}
	if got := cronSettingsGet().TimeZone; got != "" {
		t.Errorf("应清空时区配置，得到 %q", got)
	}
}

// 预览接口要把绝对时间戳一起下发，前端才能换算本地时间。
func TestAPICronPreviewReturnsUnix(t *testing.T) {
	cronTestEnv(t)
	if err := cronSettingsSet("Asia/Shanghai"); err != nil {
		t.Fatalf("设置时区失败: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/?schedule="+url.QueryEscape("*/5 * * * *"), nil)
	rec := httptest.NewRecorder()
	apiCronPreview(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("响应不是 JSON: %v", err)
	}
	if ok, _ := out["ok"].(bool); !ok {
		t.Fatalf("预览应成功: %v", out)
	}
	ts, _ := out["next_run_at"].(float64)
	if ts <= 0 {
		t.Fatalf("预览应返回 next_run_at 时间戳，得到 %v", out["next_run_at"])
	}
	got := time.Unix(int64(ts), 0).In(cronLocation())
	if got.Second() != 0 || got.Minute()%5 != 0 {
		t.Errorf("*/5 的下次运行应对齐到 5 分钟整点，得到 %s", got.Format("15:04:05"))
	}
}

// 时区候选列表必须能真正解析出偏移（内嵌 tzdata 是否生效的守门测试）。
func TestCronZoneOptionsResolvable(t *testing.T) {
	cronTestEnv(t)
	opts := cronZoneOptions()
	if len(opts) == 0 {
		t.Fatal("时区候选为空")
	}
	hasShanghai := false
	for _, o := range opts {
		if o.Name == "Asia/Shanghai" {
			hasShanghai = true
			if !strings.Contains(o.Label, "UTC+08:00") {
				t.Errorf("上海时区标签应含 UTC+08:00，得到 %q", o.Label)
			}
		}
		if o.Label == "" {
			t.Errorf("候选 %s 缺少标签", o.Name)
		}
	}
	if !hasShanghai {
		t.Error("候选中应包含 Asia/Shanghai")
	}
	// 兜底：LoadLocation 在无 /usr/share/zoneinfo 的镜像里也必须成功（time/tzdata）
	if _, err := time.LoadLocation("Asia/Shanghai"); err != nil {
		t.Fatalf("内嵌 tzdata 未生效: %v", err)
	}
}

func TestCronFormatTimeZero(t *testing.T) {
	cronTestEnv(t)
	if got := cronFormatTime(0, "01-02 15:04"); got != "—" {
		t.Errorf("零值应渲染为 —，得到 %q", got)
	}
	ts := time.Date(2026, 12, 16, 3, 0, 0, 0, time.UTC).Unix()
	want := time.Unix(ts, 0).In(cronLocation()).Format("01-02 15:04")
	if got := cronFormatTime(ts, "01-02 15:04"); got != want {
		t.Errorf("格式化结果不一致: got %q want %q", got, want)
	}
}
