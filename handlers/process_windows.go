package handlers

import (
	"context"
	"github.com/shirou/gopsutil/v3/process"
	"os/exec"
	"strconv"
)

// Windows is supported for local development; production targets remain Linux.
func shellCommand(ctx context.Context, command string) *exec.Cmd {
	return exec.CommandContext(ctx, "cmd.exe", "/C", command)
}
func isProcessAlive(pid int) bool {
	if pid <= 1 {
		return false
	}
	ok, _ := process.PidExists(int32(pid))
	return ok
}
func killAppProcess(pid int) {
	if pid > 1 {
		_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
	}
}
