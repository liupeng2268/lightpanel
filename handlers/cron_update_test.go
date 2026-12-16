package handlers

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"lightpanel/models"
)

// 校验函数必须把校验后的字段一并返回：只返回 timeout 会让编辑接口把
// 名称/表达式/命令写成空值（alt.25 修过的真实缺陷）。
func TestValidateCronTaskCarriesFields(t *testing.T) {
	got, err := validateCronTask("  备份  ", " 0 3 * * * ", " tar -czf a.tgz data ", 60, 2, 3)
	if err != nil {
		t.Fatalf("校验应通过: %v", err)
	}
	if got.Name != "备份" || got.Schedule != "0 3 * * *" || got.Command != "tar -czf a.tgz data" || got.TimeoutSec != 60 {
		t.Fatalf("校验结果应带回全部字段，得到 %+v", got)
	}
	if got.NotifyOn != 2 || got.FailNotify != 3 {
		t.Fatalf("校验结果应带回通知规则，得到 %+v", got)
	}
}

// 编辑任务只能改四个可编辑字段，启用状态与运行历史必须保留。
func TestAPICronUpdatePreservesRuntimeState(t *testing.T) {
	cronTestEnv(t)

	rec := cronPost(t, apiCronCreate, url.Values{
		"name": {"备份"}, "schedule": {"0 3 * * *"}, "command": {"true"}, "timeout_sec": {"60"},
	})
	var created struct {
		OK bool   `json:"ok"`
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || !created.OK || created.ID == "" {
		t.Fatalf("创建失败: %v / %s", err, rec.Body.String())
	}

	// 制造一份"运行过"的历史，并手动停用，验证编辑后两者都不丢
	cronMu.Lock()
	tk := findCronTask(created.ID)
	tk.LastRunAt, tk.LastStatus, tk.LastExit, tk.LastDurSec = 1797390000, "失败", 2, 7
	cronMu.Unlock()

	rec = cronPost(t, apiCronUpdate, url.Values{
		"id": {created.ID}, "name": {"每日备份"}, "schedule": {"30 4 * * *"},
		"command": {"echo hi"}, "timeout_sec": {"120"},
	})
	var upd struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &upd); err != nil || !upd.OK {
		t.Fatalf("编辑失败: %v / %s", err, rec.Body.String())
	}

	cronMu.Lock()
	defer cronMu.Unlock()
	got := findCronTask(created.ID)
	if got == nil {
		t.Fatal("编辑后任务丢失")
	}
	if got.Name != "每日备份" || got.Schedule != "30 4 * * *" || got.Command != "echo hi" || got.TimeoutSec != 120 {
		t.Errorf("可编辑字段未更新: %+v", got)
	}
	if !got.Enabled {
		t.Error("编辑不应把任务改成停用")
	}
	if got.LastRunAt != 1797390000 || got.LastStatus != "失败" || got.LastExit != 2 || got.LastDurSec != 7 {
		t.Errorf("运行历史被覆盖: %+v", got)
	}
	if got.CreatedAt == 0 {
		t.Error("创建时间被清空")
	}
	if got.NextRunAt == 0 {
		t.Error("启用中的任务编辑后应重算下次运行时间")
	}
	if hour := time.Unix(got.NextRunAt, 0).In(cronLocation()).Hour(); hour != 4 {
		t.Errorf("按新表达式应在 04:30 触发，得到 %d 点", hour)
	}
}

// 任务表未加载时创建任务，不能把磁盘上已有的任务覆盖掉。
func TestAPICronCreateKeepsExistingTasks(t *testing.T) {
	cronTestEnv(t)
	cronMu.Lock()
	cronTasks = []models.CronTask{{ID: "old", Name: "旧任务", Schedule: "* * * * *", Command: "true", TimeoutSec: 5, Enabled: true}}
	cronTasksLoaded = true
	if err := saveCronTasksLocked(); err != nil {
		t.Fatalf("预置任务表失败: %v", err)
	}
	// 模拟"接口先于调度器被调用"：内存清空但磁盘仍有任务
	cronTasks, cronTasksLoaded = nil, false
	cronMu.Unlock()

	rec := cronPost(t, apiCronCreate, url.Values{
		"name": {"新任务"}, "schedule": {"* * * * *"}, "command": {"true"}, "timeout_sec": {"30"},
	})
	var out struct {
		OK bool `json:"ok"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || !out.OK {
		t.Fatalf("创建失败: %v / %s", err, rec.Body.String())
	}
	tasks := loadCronTasks()
	if len(tasks) != 2 {
		t.Fatalf("应保留旧任务并新增一条，得到 %d 条: %+v", len(tasks), tasks)
	}
	names := map[string]bool{}
	for _, tk := range tasks {
		names[tk.Name] = true
	}
	if !names["旧任务"] || !names["新任务"] {
		t.Errorf("任务表内容不完整: %v", names)
	}
}

// 编辑不存在的任务要明确报错，不能静默成功。
func TestAPICronUpdateMissingTask(t *testing.T) {
	cronTestEnv(t)
	loadCronTasks()
	rec := cronPost(t, apiCronUpdate, url.Values{
		"id": {"nope"}, "name": {"x"}, "schedule": {"* * * * *"}, "command": {"true"}, "timeout_sec": {"30"},
	})
	if rec.Code < 400 {
		t.Errorf("编辑不存在的任务应返回错误状态，得到 %d: %s", rec.Code, rec.Body.String())
	}
}

// 停用状态下编辑：不应重算下次运行时间（保持 0），启用后由 toggle 重算。
func TestAPICronUpdateOnDisabledTask(t *testing.T) {
	cronTestEnv(t)
	rec := cronPost(t, apiCronCreate, url.Values{
		"name": {"t"}, "schedule": {"0 3 * * *"}, "command": {"true"}, "timeout_sec": {"60"},
	})
	var created struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	cronPost(t, apiCronToggle, url.Values{"id": {created.ID}, "enabled": {"0"}})

	cronPost(t, apiCronUpdate, url.Values{
		"id": {created.ID}, "name": {"t2"}, "schedule": {"0 5 * * *"}, "command": {"true"}, "timeout_sec": {"60"},
	})
	cronMu.Lock()
	defer cronMu.Unlock()
	got := findCronTask(created.ID)
	if got.Enabled {
		t.Fatal("停用状态应保持")
	}
	if got.NextRunAt != 0 {
		t.Errorf("停用任务编辑后不应有下次运行时间，得到 %d", got.NextRunAt)
	}
}

// 保证测试文件不依赖 handlers 之外的辅助函数签名变化。
var _ http.HandlerFunc = apiCronUpdate
