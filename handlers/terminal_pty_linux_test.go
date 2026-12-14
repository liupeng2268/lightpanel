//go:build linux

package handlers

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
)

// readPTY 在超时窗口内尽量读完 PTY 输出。
// 子进程退出后再读会得到 EIO，视作读结束。
func readPTY(t *testing.T, f *os.File, d time.Duration) string {
	t.Helper()
	var sb strings.Builder
	buf := make([]byte, 1024)
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		_ = f.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
		n, err := f.Read(buf)
		if n > 0 {
			sb.Write(buf[:n])
		}
		if err != nil {
			break
		}
	}
	return sb.String()
}

// TestStartWithSizeGivesShellRealWinsize 复现生产启动路径的最关键一步：
// 用 pty.StartWithSize 按指定尺寸启动 shell，shell 里第一次 stty size 就必须
// 返回该尺寸——这正是「提示符不再显示两遍」的前提（readline 一开始的行数认知正确）。
//
// 该测试只在 Linux 跑（PTY 是 unix 语义），交叉编译后在沙盒内执行即验证了
// proot 受限容器下的真实行为。
func TestStartWithSizeGivesShellRealWinsize(t *testing.T) {
	cases := []struct {
		name     string
		rows     int
		cols     int
		wantSize string
	}{
		// 前端缺失/非法尺寸时的回退值
		{"回退默认 24x80", 0, 0, "24 80"},
		// 手机竖屏的典型窄尺寸：PS1 会折行，是原 bug 的触发场景
		{"窄屏 40x46", 40, 46, "40 46"},
		// 桌面宽屏
		{"宽屏 50x200", 50, 200, "50 200"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, cols := resolveWinsize(c.rows, c.cols)

			cmd := exec.Command("/bin/bash", "-c", "stty size")
			cmd.Env = append(os.Environ(), "TERM=xterm-256color")

			ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: r, Cols: cols})
			if err != nil {
				t.Fatalf("StartWithSize 失败: %v", err)
			}
			defer func() { _ = ptmx.Close() }()

			out := readPTY(t, ptmx, 3*time.Second)
			_ = cmd.Wait()

			got := strings.TrimSpace(strings.SplitN(out, "\n", 2)[0])
			// stty size 输出前可能有回显/控制序列，取最后一个含两个数字的行
			for _, line := range strings.Split(out, "\n") {
				line = strings.TrimSpace(line)
				if line == c.wantSize {
					got = line
					break
				}
			}
			if got != c.wantSize {
				t.Fatalf("shell 内 stty size = %q，期望 %q（启动尺寸未生效）\n原始输出: %q", got, c.wantSize, out)
			}
		})
	}
}
