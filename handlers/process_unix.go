//go:build !windows

package handlers

import (
	"context"
	"lightpanel/models"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func shellCommand(ctx context.Context, command string) *exec.Cmd {
	shell := "sh"
	if path, err := exec.LookPath("bash"); err == nil {
		shell = path
	}
	cmd := exec.CommandContext(ctx, shell, "-c", command)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	return cmd
}

// isProcessAlive 排除僵尸进程：kill(pid,0) 对僵尸仍返回成功，
// 但它已经退出，不能被认领为运行中的应用（规范 D3 边界 2）。
func isProcessAlive(pid int) bool {
	if pid <= 1 || syscall.Kill(pid, 0) != nil {
		return false
	}
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return true // 非 Linux 或非 /proc 环境，保留原有判定
	}
	if i := strings.LastIndexByte(string(data), ')'); i >= 0 && i+2 < len(data) {
		return data[i+2] != 'Z'
	}
	return true
}
func killByPid(pid int) {
	if pid > 1 {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
}
func killAppProcess(pid int) {
	if pid <= 1 {
		return
	}
	group, err := syscall.Getpgid(pid)
	target := pid
	if err == nil && group == pid {
		target = -pid
	}
	_ = syscall.Kill(target, syscall.SIGTERM)
	for i := 0; i < 20; i++ {
		if syscall.Kill(target, 0) != nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = syscall.Kill(target, syscall.SIGKILL)
}
func processBelongsToApp(pid int, app *models.Project) bool { return managedIdentityMatches(pid, app) }
