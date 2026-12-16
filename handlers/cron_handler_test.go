package handlers

import (
	"encoding/json"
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

// cronTestEnv 把任务表与日志目录指到临时位置，避免污染真实配置。
func cronTestEnv(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	config.ConfigCron = filepath.Join(dir, "cron_tasks.json")
	config.ConfigCronSet = filepath.Join(dir, "cron_settings.json")
	config.CronLogsDir = filepath.Join(dir, "cron_logs")
	cronMu.Lock()
	cronTasks, cronTasksLoaded, cronRunning = nil, false, map[string]bool{}
	cronMu.Unlock()
	resetCronSettings()
	t.Cleanup(func() {
		cronMu.Lock()
		cronTasks, cronTasksLoaded, cronRunning = nil, false, map[string]bool{}
		cronMu.Unlock()
		resetCronSettings()
	})
}

func cronPost(t *testing.T, h http.HandlerFunc, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	h(rec, req)
	return rec
}

func blockingCmd() string {
	if runtime.GOOS == "windows" {
		return "ping -n 4 127.0.0.1 > nul"
	}
	return "sleep 3"
}

// waitFor 轮询直到条件成立或超时（executeCronTask 在 goroutine 里完成）。
func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("等待条件超时")
}

func TestCronCreateValidation(t *testing.T) {
	cronTestEnv(t)

	// 非法表达式：400 + JSON 错误
	rec := cronPost(t, apiCronCreate, url.Values{
		"name": {"任务A"}, "schedule": {"bad-expr"}, "command": {"echo hi"},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("非法表达式状态码 = %d，期望 400", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "cron 表达式") {
		t.Fatalf("应返回表达式错误，实际: %s", rec.Body.String())
	}

	// 合法创建：200 + id，且任务表落盘
	rec = cronPost(t, apiCronCreate, url.Values{
		"name": {"任务A"}, "schedule": {"*/5 * * * *"}, "command": {"echo hi"},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("创建状态码 = %d，期望 200，%s", rec.Code, rec.Body.String())
	}
	tasks := loadCronTasks()
	if len(tasks) != 1 || tasks[0].Name != "任务A" {
		t.Fatalf("任务表 = %+v", tasks)
	}
	if !tasks[0].Enabled || tasks[0].NextRunAt == 0 {
		t.Fatalf("新建任务应启用并算出下次运行: %+v", tasks[0])
	}

	// 空命令：400
	rec = cronPost(t, apiCronCreate, url.Values{
		"name": {"任务B"}, "schedule": {"* * * * *"}, "command": {"  "},
	})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("空命令状态码 = %d，期望 400", rec.Code)
	}
}

func TestCronManualRunExecutes(t *testing.T) {
	cronTestEnv(t)
	rec := cronPost(t, apiCronCreate, url.Values{
		"name": {"回显任务"}, "schedule": {"* * * * *"}, "command": {"echo cron-ok"},
	})
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("解析创建响应失败: %v", err)
	}

	rec = cronPost(t, apiCronRun, url.Values{"id": {created.ID}})
	if rec.Code != http.StatusOK {
		t.Fatalf("手动运行状态码 = %d，%s", rec.Code, rec.Body.String())
	}

	waitFor(t, 5*time.Second, func() bool {
		tasks := loadCronTasks()
		return len(tasks) == 1 && tasks[0].LastStatus == "成功"
	})

	tasks := loadCronTasks()
	if tasks[0].LastExit != 0 || tasks[0].LastRunAt == 0 {
		t.Fatalf("执行结果未记录: %+v", tasks[0])
	}
	// 日志两份文件（.log + .meta.json）都应落盘
	dir := filepath.Join(config.CronLogsDir, created.ID)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) < 2 {
		t.Fatalf("日志目录内容 = %v err=%v", entries, err)
	}
	var metaName string
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".meta.json") {
			metaName = e.Name()
		}
	}
	if metaName == "" {
		t.Fatalf("日志目录缺少 .meta.json: %v", entries)
	}
	data, _ := os.ReadFile(filepath.Join(dir, metaName))
	var run models.CronRun
	if err := json.Unmarshal(data, &run); err != nil || !strings.Contains(run.Output, "cron-ok") {
		t.Fatalf("日志元数据应含输出: data=%s", data)
	}
}

func TestCronManualRunRejectsOverlap(t *testing.T) {
	cronTestEnv(t)
	rec := cronPost(t, apiCronCreate, url.Values{
		"name": {"长任务"}, "schedule": {"* * * * *"}, "command": {blockingCmd()},
	})
	var created struct {
		ID string `json:"id"`
	}
	json.Unmarshal(rec.Body.Bytes(), &created)

	if rec := cronPost(t, apiCronRun, url.Values{"id": {created.ID}}); rec.Code != http.StatusOK {
		t.Fatalf("首次运行应成功: %s", rec.Body.String())
	}
	// 紧接着第二次：应被「正在执行中」拒绝
	rec = cronPost(t, apiCronRun, url.Values{"id": {created.ID}})
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "正在执行中") {
		t.Fatalf("重叠运行应被拒绝，实际 %d: %s", rec.Code, rec.Body.String())
	}
	// 等长任务结束，避免拖慢后续用例
	waitFor(t, 8*time.Second, func() bool {
		cronMu.Lock()
		running := cronRunning[created.ID]
		cronMu.Unlock()
		return !running
	})
}

func TestCronTickDisabledSkipsEnabledFires(t *testing.T) {
	cronTestEnv(t)
	rec := cronPost(t, apiCronCreate, url.Values{
		"name": {"调度任务"}, "schedule": {"* * * * *"}, "command": {"echo tick"},
	})
	var created struct {
		ID string `json:"id"`
	}
	json.Unmarshal(rec.Body.Bytes(), &created)

	// 停用：即使到点也不执行
	if rec := cronPost(t, apiCronToggle, url.Values{"id": {created.ID}, "enabled": {"0"}}); rec.Code != http.StatusOK {
		t.Fatalf("停用失败: %s", rec.Body.String())
	}
	now := time.Now()
	cronTick(now.Add(-time.Minute))
	time.Sleep(300 * time.Millisecond) // 给调度留出窗口
	tasks := loadCronTasks()
	if tasks[0].LastRunAt != 0 {
		t.Fatalf("停用的任务不应执行，LastRunAt=%d", tasks[0].LastRunAt)
	}

	// 启用并把到点时刻拨到过去：调度器应触发
	if rec := cronPost(t, apiCronToggle, url.Values{"id": {created.ID}, "enabled": {"1"}}); rec.Code != http.StatusOK {
		t.Fatalf("启用失败: %s", rec.Body.String())
	}
	cronMu.Lock()
	if cur := findCronTask(created.ID); cur != nil {
		cur.NextRunAt = now.Add(-time.Minute).Unix()
	}
	cronMu.Unlock()
	cronTick(now)
	waitFor(t, 5*time.Second, func() bool {
		tasks := loadCronTasks()
		return len(tasks) == 1 && tasks[0].LastStatus == "成功"
	})
}

func TestCronRecoveryRecomputesNextRun(t *testing.T) {
	cronTestEnv(t)
	// 模拟重启前的落盘状态：启用但 NextRunAt 缺失
	if err := os.MkdirAll(filepath.Dir(config.ConfigCron), 0755); err != nil {
		t.Fatal(err)
	}
	tasks := []models.CronTask{{
		ID: "abc12345", Name: "恢复任务", Schedule: "0 3 * * *",
		Command: "echo hi", TimeoutSec: 300, Enabled: true, CreatedAt: 1,
	}}
	if err := WriteJSON(config.ConfigCron, tasks); err != nil {
		t.Fatal(err)
	}
	recoverCronTasks()
	got := loadCronTasks()
	if len(got) != 1 || got[0].NextRunAt == 0 {
		t.Fatalf("重启后应重算 NextRunAt: %+v", got)
	}
}

func TestCronDeleteRemovesTaskAndLogs(t *testing.T) {
	cronTestEnv(t)
	rec := cronPost(t, apiCronCreate, url.Values{
		"name": {"待删"}, "schedule": {"* * * * *"}, "command": {"echo bye"},
	})
	var created struct {
		ID string `json:"id"`
	}
	json.Unmarshal(rec.Body.Bytes(), &created)

	// 先跑一次，让日志目录有内容
	cronPost(t, apiCronRun, url.Values{"id": {created.ID}})
	// LastStatus 在 executeCronTask 里先写、执行槽（cronRunning）后释放（defer），
	// 只等"成功"会撞上"任务正在执行中，无法删除"——必须连执行槽一起等。
	waitFor(t, 5*time.Second, func() bool {
		cronMu.Lock()
		defer cronMu.Unlock()
		return len(cronTasks) == 1 && cronTasks[0].LastStatus == "成功" && !cronRunning[created.ID]
	})

	rec = cronPost(t, apiCronDelete, url.Values{"id": {created.ID}})
	if rec.Code != http.StatusOK {
		t.Fatalf("删除状态码 = %d，%s", rec.Code, rec.Body.String())
	}
	if got := loadCronTasks(); len(got) != 0 {
		t.Fatalf("删除后任务表应为空: %+v", got)
	}
	if _, err := os.Stat(filepath.Join(config.CronLogsDir, created.ID)); !os.IsNotExist(err) {
		t.Fatalf("删除任务应同时清理日志目录: %v", err)
	}
}
