package handlers

import (
	"encoding/json"
	"os"
	"os/exec"
	"time"

	"github.com/creack/pty"
	"github.com/gorilla/websocket"

	"lightpanel/models"
)

// ringBuffer 是定长环形缓冲：容量写死，超出时丢最旧留最新。
// 这是内存口径的关键——终端输出是流式，若不设上限，持续输出 cat /dev/urandom 一条
// 命令就能无界堆积吃满容器内存触发 OOM（连面板一起带走）。
//
// 当前数据通路里它不在常态路径：PTY 输出是读一块就同步写 WS，写阻塞即天然背压，
// 不存在应用侧堆积队列（见 pumpPTYToWS 注释）。保留它（已测试）是为了给 Task 10
// 背压验证提供上限语义对照，以及后续需要在 WS 写失败后保留最近输出做状态行提示时复用。
type ringBuffer struct {
	buf      []byte
	capacity int
}

func newRingBuffer(capacity int) *ringBuffer {
	return &ringBuffer{buf: make([]byte, 0, capacity), capacity: capacity}
}

// write 语义与逐字节「超容量丢最旧」完全一致：容量 4 写 "abcd"+"ef" 得 "cdef"。
// 但不做逐字节前移（64KB 容量下是 O(n²)）：整块写入按三种情形一次算清保留区间。
func (rb *ringBuffer) write(p []byte) {
	if rb.capacity <= 0 || len(p) == 0 {
		return
	}
	// 情形一：本块 ≥ 容量 → 旧缓冲全被挤掉，只留本块最后 capacity 字节。
	if len(p) >= rb.capacity {
		rb.buf = append(rb.buf[:0], p[len(p)-rb.capacity:]...)
		return
	}
	// 情形二：旧缓冲 + 新块合计 ≤ 容量 → 纯追加。
	free := rb.capacity - len(rb.buf)
	if len(p) <= free {
		rb.buf = append(rb.buf, p...)
		return
	}
	// 情形三：需要丢 drop 个最旧字节，把保留的旧数据整体前移 drop 位再追加。
	drop := len(p) - free
	copy(rb.buf, rb.buf[drop:])
	rb.buf = append(rb.buf[:len(rb.buf)-drop], p...)
}

func (rb *ringBuffer) bytes() []byte {
	out := make([]byte, len(rb.buf))
	copy(out, rb.buf)
	return out
}

// terminalSession 是一条终端 WebSocket 连接对应的 PTY 会话。
// 生命周期由 terminalWS 托管：调用方用 defer 保证槽位归还与 conn 关闭，
// run panic 也不会占死会话。
type terminalSession struct {
	conn *websocket.Conn
	cfg  models.TerminalConfig
	ptmx *os.File
	cmd  *exec.Cmd
}

func newTerminalSession(conn *websocket.Conn, cfg models.TerminalConfig) *terminalSession {
	// 限制单帧读入上限：gorilla 会把整帧读进内存才返回，不设上限时
	// 认证用户发一个超大帧即可撑爆进程内存（OOM）。超限时 ReadMessage
	// 返回错误且连接不可再用（ErrReadLimit），pumpWSToPTY 走 err 路径断开。
	conn.SetReadLimit(4096)
	return &terminalSession{conn: conn, cfg: cfg}
}

// run 建立 PTY、拉起 shell，并双向泵数据，直到任一侧结束或空闲超时。
func (s *terminalSession) run() {
	shell := pickShell()
	cmd := exec.Command(shell)
	cmd.Env = append(os.Environ(), "TERM=xterm-256color")

	ptmx, err := pty.Start(cmd)
	if err != nil {
		s.writeErr("无法启动终端: " + err.Error())
		return
	}
	s.ptmx, s.cmd = ptmx, cmd
	defer func() {
		_ = ptmx.Close()
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()

	// proot 沙盒的 PTY 初始尺寸是 rows 0 cols 0。bash 在这个尺寸下打印首屏
	// 提示符会按异常列数排版（表现为光标停在提示符中间、与可见文本错位），
	// 要等前端 resize 消息到达后才由 SIGWINCH 重绘纠正。
	// 先给一个安全默认尺寸，让首屏从一开始就是正常排版；前端随后会用真实尺寸覆盖。
	_ = pty.Setsize(ptmx, &pty.Winsize{Rows: 30, Cols: 100})

	done := make(chan struct{})
	go func() { s.pumpPTYToWS(ptmx); close(done) }()
	s.pumpWSToPTY(ptmx, done)
	// PTY 侧结束（如用户输入 exit）时，WS 读侧可能仍阻塞在 ReadMessage，
	// 空闲 deadline 长达 600s，期间会话槽一直被占用。这里主动关 conn：
	// gorilla 的 Close 幂等，且能让并发中的 ReadMessage 立即返回错误，
	// pumpWSToPTY 随之返回，run 结束后由 terminalWS 的 defer 归还槽位。
	_ = s.conn.Close()
}

// pumpPTYToWS 读 PTY 输出写回 WS。
//
// 背压口径：每读一块就直接同步写 WS，WriteMessage 阻塞即形成天然背压——
// WS 写不出去（客户端卡死/慢消费）时读侧自然停住，PTY 内核缓冲有限，
// 缓冲满后 PTY 子进程的 write 会阻塞，应用内存不随之增长。
// 应用侧不造无界队列：环形缓冲仅用于「WS 写失败后保留最近输出以供状态行提示」
// 的场景（当前未接通，见 ringBuffer 注释），不是常态路径。
func (s *terminalSession) pumpPTYToWS(ptmx *os.File) {
	buf := make([]byte, 4096)
	for {
		n, err := ptmx.Read(buf)
		if n > 0 {
			_ = s.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			// PTY 输出可能含非法 UTF-8（控制字节/转义序列），用二进制帧
			// 避免 gorilla 按 TextMessage 校验把字节替换成 U+FFFD。
			if werr := s.conn.WriteMessage(websocket.BinaryMessage, buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// pumpWSToPTY 读 WS 输入写 PTY。支持 JSON 控制消息与裸输入：
//   - {"type":"resize","rows":24,"cols":80} → TIOCSWINSZ
//   - 其他消息按原始字节写入 PTY
//
// 单条消息超过 4096 字节直接丢弃（防超大帧）。空闲超时以 WS 读侧为准：
// 每轮循环把读 deadline 重置为 now+IdleTimeoutSec，收到任意消息（含 resize）即刷新；
// 读超时（net.Error.Timeout()）即断开会话。PTY 输出侧不算活动（保持简单）。
func (s *terminalSession) pumpWSToPTY(ptmx *os.File, done <-chan struct{}) {
	idle := s.idleTimeout()
	for {
		select {
		case <-done:
			return
		default:
		}
		_ = s.conn.SetReadDeadline(time.Now().Add(idle))
		_, msg, err := s.conn.ReadMessage()
		if err != nil {
			return // 含读超时与超帧上限（SetReadLimit 后连接不可再用）
		}
		// SetReadLimit(4096) 已在 newTerminalSession 设置，超限帧读侧即报错断开；
		// 此检查仅作纵深防御。
		if len(msg) > 4096 {
			continue
		}
		// JSON 控制消息解析（resize）。
		if len(msg) > 0 && msg[0] == '{' {
			var ctl struct {
				Type string `json:"type"`
				Rows int    `json:"rows"`
				Cols int    `json:"cols"`
			}
			if json.Unmarshal(msg, &ctl) == nil && ctl.Type == "resize" {
				s.resize(ptmx, ctl.Rows, ctl.Cols)
				continue
			}
		}
		if _, err := ptmx.Write(msg); err != nil {
			return
		}
	}
}

// idleTimeout 返回空闲超时时长；配置为 0 或负数时取默认 600s。
func (s *terminalSession) idleTimeout() time.Duration {
	if s.cfg.IdleTimeoutSec <= 0 {
		return 600 * time.Second
	}
	return time.Duration(s.cfg.IdleTimeoutSec) * time.Second
}

// resize 通过 TIOCSWINSZ 设置 PTY 窗口尺寸（creack/pty 内部会向子进程发 SIGWINCH）。
func (s *terminalSession) resize(ptmx *os.File, rows, cols int) {
	if rows <= 0 || cols <= 0 || rows > 500 || cols > 1000 {
		return // 防御非法尺寸
	}
	_ = pty.Setsize(ptmx, &pty.Winsize{Rows: uint16(rows), Cols: uint16(cols)})
}

func (s *terminalSession) writeErr(msg string) {
	_ = s.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = s.conn.WriteMessage(websocket.TextMessage, []byte("\x00err\x00"+msg))
}

func pickShell() string {
	if _, err := os.Stat("/bin/bash"); err == nil {
		return "/bin/bash"
	}
	return "/bin/sh"
}
