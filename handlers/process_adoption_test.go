package handlers

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lightpanel/config"
	"lightpanel/models"
)

// 这些用例对应规范 D3 的三类边界，以及 E1 的「认领失败不得重复拉起」。
// 每个用例使用唯一的命令行判别 token，避免与并行测试遗留的 helper 进程互相认领。

func uniqueToken(t *testing.T) string {
	t.Helper()
	return fmt.Sprintf("lp-adopt-%d", time.Now().UnixNano())
}

func helperCommand(t *testing.T, token string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return `"` + exe + `" -test.run=TestManagedProcessHelper -- wait-` + token
}

func startHelper(t *testing.T, token string) *exec.Cmd {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=TestManagedProcessHelper", "--", "wait-"+token)
	cmd.Env = append(os.Environ(), "LP_TEST_HELPER=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.Process != nil {
			killAppProcess(cmd.Process.Pid)
			_ = cmd.Wait()
		}
	})
	time.Sleep(250 * time.Millisecond)
	return cmd
}

// D3 边界 1：进程存活但没有 pid.pid（watchdog / setsid / systemd 拉起）。
func TestAdoptExternalProcessWithoutIdentityFile(t *testing.T) {
	token := uniqueToken(t)
	cmd := startHelper(t, token)
	app := models.Project{Path: t.TempDir(), Cmd: helperCommand(t, token)}

	appOpMu.Lock()
	checkAppStatus(&app)
	appOpMu.Unlock()

	if app.PID == 0 {
		t.Fatal("external process without pid.pid was not adopted")
	}
	if app.Status != "运行中" {
		t.Fatalf("status = %q, want 运行中", app.Status)
	}
	base, tail := commandSignature(app.Cmd)
	if !commandLineMatches(app.PID, base, tail) {
		t.Fatalf("adopted PID %d does not match command signature", app.PID)
	}
	identity := readProcessIdentity(&app)
	if identity.PID != app.PID || identity.Started <= 0 {
		t.Fatalf("adopted process did not get a valid pid.pid: %+v", identity)
	}
	if app.PID != cmd.Process.Pid {
		t.Logf("adopted PID %d (helper shell/process PID %d)", app.PID, cmd.Process.Pid)
	}
}

// D3 边界 2：pid.pid 存在但进程已死。
func TestStaleIdentityFileIsDiscarded(t *testing.T) {
	token := uniqueToken(t)
	dir := t.TempDir()
	// 取一个极可能不存在的 PID；用命令行判别 token 确保不会误认领别的进程。
	dead := 999999
	if isProcessAlive(dead) {
		t.Skipf("PID %d unexpectedly alive", dead)
	}
	if err := WriteJSON(filepath.Join(dir, "pid.pid"), processIdentity{PID: dead, Started: time.Now().UnixMilli()}); err != nil {
		t.Fatal(err)
	}
	app := models.Project{Path: dir, Cmd: helperCommand(t, token)}

	appOpMu.Lock()
	checkAppStatus(&app)
	appOpMu.Unlock()

	if app.PID != 0 {
		t.Fatalf("stale identity was adopted as PID %d", app.PID)
	}
	if app.Status != "已停止" {
		t.Fatalf("status = %q, want 已停止", app.Status)
	}
	if _, err := os.Stat(filepath.Join(dir, "pid.pid")); !os.IsNotExist(err) {
		t.Fatal("stale pid.pid was not removed")
	}
}

// D3 边界 3：PID 被复用——pid.pid 里的 PID 还活着，但创建时间不匹配。
func TestReusedPIDWithMismatchedStartTimeIsRejected(t *testing.T) {
	token := uniqueToken(t)
	dir := t.TempDir()
	if err := WriteJSON(filepath.Join(dir, "pid.pid"), processIdentity{PID: os.Getpid(), Started: 12345}); err != nil {
		t.Fatal(err)
	}
	app := models.Project{Path: dir, Cmd: helperCommand(t, token)}

	appOpMu.Lock()
	checkAppStatus(&app)
	appOpMu.Unlock()

	if app.PID == os.Getpid() {
		t.Fatal("reused PID with mismatched start time was adopted")
	}
	if app.PID != 0 {
		t.Fatalf("unexpected adoption of PID %d", app.PID)
	}
	if _, err := os.Stat(filepath.Join(dir, "pid.pid")); !os.IsNotExist(err) {
		t.Fatal("mismatched pid.pid was not removed")
	}
}

// E1：认领失败且端口已被占用时，必须拒绝重复拉起。
func TestPortOccupiedPreventsDuplicateLaunch(t *testing.T) {
	token := uniqueToken(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	if !portInUse(port) {
		t.Fatal("portInUse failed to detect own listener")
	}

	dir := t.TempDir()
	app := models.Project{Path: dir, Cmd: helperCommand(t, token), Port: port}

	appOpMu.Lock()
	started := launchApp(t.Name(), &app)
	appOpMu.Unlock()

	if started {
		t.Fatal("launchApp started a duplicate process on an occupied port")
	}
	logData, err := os.ReadFile(filepath.Join(dir, "run.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(logData), "拒绝重复拉起") {
		t.Fatalf("missing refusal reason in run.log: %s", logData)
	}
	if owner := portOwnerPid(port); owner <= 0 {
		t.Log("portOwnerPid returned 0 on this platform; diagnostic only")
	}
}

// 关停：SIGTERM 路径调用的 StopAllManagedApps 必须停进程、清标记、落盘已停止。
func TestStopAllManagedAppsStopsChildren(t *testing.T) {
	token := uniqueToken(t)
	dir := t.TempDir()
	old := config.ConfigApps
	config.ConfigApps = filepath.Join(dir, "apps.json")
	t.Cleanup(func() { config.ConfigApps = old })

	app := models.Project{Path: dir, Cmd: helperCommand(t, token), AutoStart: true}
	if err := WriteJSON(config.ConfigApps, map[string]models.Project{"stop-test": app}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("LP_TEST_HELPER", "1")

	appOpMu.Lock()
	started := launchApp("stop-test", &app)
	appOpMu.Unlock()
	if !started {
		t.Fatal("launch failed")
	}
	pid := app.PID
	if pid <= 1 || !isProcessAlive(pid) {
		t.Fatalf("child process %d not running", pid)
	}

	// StopAllManagedApps 内部自行持有 appOpMu，调用方不得重复加锁。
	StopAllManagedApps()

	if isProcessAlive(pid) {
		t.Fatalf("child process %d still alive after StopAllManagedApps", pid)
	}
	if _, err := os.Stat(filepath.Join(dir, "pid.pid")); !os.IsNotExist(err) {
		t.Fatal("pid.pid not removed on stop")
	}
	var apps map[string]models.Project
	if err := LoadJSON(config.ConfigApps, &apps); err != nil {
		t.Fatal(err)
	}
	stored := apps["stop-test"]
	if stored.PID != 0 || stored.Status != "已停止" {
		t.Fatalf("persisted state = PID %d / %q", stored.PID, stored.Status)
	}
}

// 命令行签名解析的纯逻辑校验（无需进程表）。
func TestCommandSignature(t *testing.T) {
	cases := []struct {
		cmd  string
		base string
		tail []string
	}{
		{`"/opt/openlist/openlist" server`, "openlist", nil},
		{`./app -- --flag value`, "app", []string{"--flag", "value"}},
		{``, "", nil},
	}
	for _, c := range cases {
		base, tail := commandSignature(c.cmd)
		if base != c.base || strings.Join(tail, ",") != strings.Join(c.tail, ",") {
			t.Errorf("commandSignature(%q) = (%q, %v), want (%q, %v)", c.cmd, base, tail, c.base, c.tail)
		}
	}
}
