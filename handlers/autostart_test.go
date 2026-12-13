package handlers

import (
	"os"
	"path/filepath"
	"testing"

	"lightpanel/config"
	"lightpanel/models"
)

// autoStartApps 的写回契约（Phase 6）：
//  1. 认领到外部进程（launchApp 返回 false 但回填 PID）必须写回 apps.json 并补 pid.pid；
//  2. 未标记自启的应用不得被认领或改写；
//  3. 启动失败且无字段变化时不得重写配置（避免无意义写盘与 mtime 抖动）。

func setupAutoStart(t *testing.T, apps map[string]models.Project) string {
	t.Helper()
	old := config.ConfigApps
	dir := t.TempDir()
	config.ConfigApps = filepath.Join(dir, "apps.json")
	if err := WriteJSON(config.ConfigApps, apps); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { config.ConfigApps = old })
	return config.ConfigApps
}

func readAppsConfig(t *testing.T) map[string]models.Project {
	t.Helper()
	var apps map[string]models.Project
	if err := LoadJSON(config.ConfigApps, &apps); err != nil {
		t.Fatal(err)
	}
	return apps
}

// 认领成功必须落盘：这是 Phase 6 的核心缺陷（磁盘「已停止 / pid=0」而进程实际在跑）。
func TestAutoStartPersistsAdoptedPID(t *testing.T) {
	token := uniqueToken(t)
	helper := startHelper(t, token)
	appPath := t.TempDir()
	setupAutoStart(t, map[string]models.Project{
		"adopted": {Path: appPath, Cmd: helperCommand(t, token), AutoStart: true},
	})

	autoStartApps()

	got := readAppsConfig(t)["adopted"]
	if got.PID != helper.Process.Pid {
		t.Fatalf("apps.json 未回写认领到的 PID：want %d, got %d", helper.Process.Pid, got.PID)
	}
	if got.Status != "运行中" {
		t.Fatalf("apps.json 状态未回写：got %q", got.Status)
	}
	if _, err := os.Stat(filepath.Join(appPath, "pid.pid")); err != nil {
		t.Fatalf("认领后应补写 pid.pid 标记：%v", err)
	}
}

// 未标记自启的应用即使有匹配进程也不得被认领，配置保持字节不变。
func TestAutoStartIgnoresNonAutoStartApp(t *testing.T) {
	token := uniqueToken(t)
	_ = startHelper(t, token)
	appPath := t.TempDir()
	setupAutoStart(t, map[string]models.Project{
		"manual": {Path: appPath, Cmd: helperCommand(t, token), AutoStart: false},
	})
	before, err := os.ReadFile(config.ConfigApps)
	if err != nil {
		t.Fatal(err)
	}

	autoStartApps()

	after, err := os.ReadFile(config.ConfigApps)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("AutoStart=false 的应用不应被认领或改写配置")
	}
	if got := readAppsConfig(t)["manual"].PID; got != 0 {
		t.Fatalf("AutoStart=false 不应回填 PID：got %d", got)
	}
	if _, err := os.Stat(filepath.Join(appPath, "pid.pid")); !os.IsNotExist(err) {
		t.Fatal("AutoStart=false 不应补写 pid.pid")
	}
}

// 启动失败且没有可探测的命令时，不改写配置。
func TestAutoStartSkipsWriteWhenLaunchFails(t *testing.T) {
	appPath := t.TempDir()
	setupAutoStart(t, map[string]models.Project{
		"broken": {Path: appPath, Cmd: "", AutoStart: true},
	})
	before, err := os.ReadFile(config.ConfigApps)
	if err != nil {
		t.Fatal(err)
	}

	autoStartApps()

	after, err := os.ReadFile(config.ConfigApps)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Fatal("启动失败且无字段变化时不应重写 apps.json")
	}
	if got := readAppsConfig(t)["broken"]; got.PID != 0 {
		t.Fatalf("启动失败不应产生 PID：got %d", got.PID)
	}
}

// 多个应用时只回写发生变化的条目，未变化条目保持原值。
func TestAutoStartWritesBackOnlyChangedApps(t *testing.T) {
	token := uniqueToken(t)
	helper := startHelper(t, token)
	adoptedPath, idlePath := t.TempDir(), t.TempDir()
	setupAutoStart(t, map[string]models.Project{
		"adopted": {Path: adoptedPath, Cmd: helperCommand(t, token), AutoStart: true},
		"idle":    {Path: idlePath, Cmd: "", AutoStart: true, Status: "已停止", PID: 0},
	})

	autoStartApps()

	apps := readAppsConfig(t)
	if apps["adopted"].PID != helper.Process.Pid {
		t.Fatalf("adopted 未回写：got %d", apps["adopted"].PID)
	}
	if apps["idle"].PID != 0 || apps["idle"].Status != "已停止" {
		t.Fatalf("idle 不应被改动：got pid=%d status=%q", apps["idle"].PID, apps["idle"].Status)
	}
}
