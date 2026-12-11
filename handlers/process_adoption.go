package handlers

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	psnet "github.com/shirou/gopsutil/v3/net"
	"github.com/shirou/gopsutil/v3/process"
	"lightpanel/config"
	"lightpanel/models"
)

// 本文件实现规范 D3 要求的三类进程认领边界：
//   1. 进程存活但无 pid.pid（外部 watchdog / setsid / systemd 拉起）
//   2. pid.pid 存在但进程已死
//   3. PID 被复用（创建时间不匹配）
//
// 现有 managedIdentityMatches 只认面板自己写的私有标记文件，无法覆盖第 1 类。
// 这里用「启动命令签名 + 端口归属」作为兜底认领，认领不到就明确报错，绝不盲目再拉一份。

// splitCommandTokens 做最小化的 shell 风格分词：支持单双引号，不解释转义与变量。
// 目的只是提取命令签名，不是实现 shell。
func splitCommandTokens(cmd string) []string {
	var out []string
	var cur strings.Builder
	var quote rune
	for _, r := range cmd {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
				continue
			}
			cur.WriteRune(r)
		case r == '"' || r == '\'':
			quote = r
		case r == ' ' || r == '\t' || r == '\n':
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}

// commandSignature 返回「可执行文件名（小写）」与 `--` 之后的判别参数。
// 判别参数用于区分同一可执行文件的多个实例，例如测试 helper 的 `-- wait`。
func commandSignature(cmd string) (string, []string) {
	tokens := splitCommandTokens(cmd)
	if len(tokens) == 0 {
		return "", nil
	}
	base := strings.ToLower(filepath.Base(tokens[0]))
	if base == "" || base == "." {
		return "", nil
	}
	for i, tok := range tokens {
		if tok == "--" && i+1 < len(tokens) {
			return base, append([]string(nil), tokens[i+1:]...)
		}
	}
	return base, nil
}

// commandLineMatches 判断 pid 的命令行是否匹配签名。
// 对任一 arg 取 basename 比较，可同时命中直接启动的进程，以及 sh -c / cmd /C 的包装层。
func commandLineMatches(pid int, base string, tail []string) bool {
	if base == "" || pid <= 1 {
		return false
	}
	p, err := process.NewProcess(int32(pid))
	if err != nil {
		return false
	}
	args, err := p.CmdlineSlice()
	if err != nil || len(args) == 0 {
		return false
	}
	found := false
	for _, a := range args {
		if strings.ToLower(filepath.Base(a)) == base {
			found = true
			break
		}
	}
	if !found {
		return false
	}
	for _, want := range tail {
		hit := false
		for _, a := range args {
			if a == want {
				hit = true
				break
			}
		}
		if !hit {
			return false
		}
	}
	return true
}

// processListensOnPort 用候选进程的监听端口消歧（多实例场景）。
func processListensOnPort(pid int, port int) bool {
	if pid <= 1 || port <= 0 {
		return false
	}
	p, err := process.NewProcess(int32(pid))
	if err != nil {
		return false
	}
	conns, err := p.Connections()
	if err != nil {
		return false
	}
	for _, c := range conns {
		if c.Laddr.Port == uint32(port) && strings.EqualFold(c.Status, "LISTEN") {
			return true
		}
	}
	return false
}

// adoptByCommand 扫描进程表，按启动命令签名认领外部启动的进程。
// 多个候选且无法用端口区分时返回 0（宁可不认领，也不误杀别人的进程）。
func adoptByCommand(app *models.Project) int {
	base, tail := commandSignature(app.Cmd)
	if base == "" {
		return 0
	}
	procs, err := process.Processes()
	if err != nil {
		return 0
	}
	self := os.Getpid()
	var candidates []int
	for _, p := range procs {
		pid := int(p.Pid)
		if pid <= 1 || pid == self || !isProcessAlive(pid) {
			continue
		}
		if commandLineMatches(pid, base, tail) {
			candidates = append(candidates, pid)
		}
	}
	if len(candidates) == 1 {
		return candidates[0]
	}
	if len(candidates) > 1 && app.Port > 0 {
		for _, pid := range candidates {
			if processListensOnPort(pid, app.Port) {
				return pid
			}
		}
	}
	return 0
}

// portInUse 探测本机 TCP 端口是否已有服务监听。
// 这是「认领失败时拒绝重复拉起」的最后一道闸：见规范 E1。
func portInUse(port int) bool {
	if port <= 0 || port > 65535 {
		return false
	}
	conn, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)), 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// portOwnerPid 返回占用端口的进程 PID，供诊断信息使用；查不到返回 0。
func portOwnerPid(port int) int {
	if port <= 0 {
		return 0
	}
	conns, err := psnet.Connections("tcp")
	if err != nil {
		return 0
	}
	for _, c := range conns {
		if c.Laddr.Port == uint32(port) && strings.EqualFold(c.Status, "LISTEN") && c.Pid > 0 {
			return int(c.Pid)
		}
	}
	return 0
}

// StopAllManagedApps 在面板收到 SIGTERM / SIGINT 时停止全部受管子进程并落盘状态。
// 先递增 generation，使各应用 cmd.Wait 的崩溃重启 goroutine 立即退出，避免关停过程中复活。
func StopAllManagedApps() {
	appOpMu.Lock()
	defer appOpMu.Unlock()
	var apps map[string]models.Project
	if LoadJSON(config.ConfigApps, &apps) != nil {
		return
	}
	for name, app := range apps {
		generations[name]++
		delete(crashCounts, name)
		checkAppStatus(&app)
		if app.PID > 0 {
			killAppProcess(app.PID)
		}
		_ = os.Remove(filepath.Join(app.Path, "pid.pid"))
		app.PID, app.Status = 0, "已停止"
		apps[name] = app
	}
	_ = WriteJSON(config.ConfigApps, apps)
}
