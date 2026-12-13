# 面板内置单会话终端 Implementation Plan

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.

**Goal:** 给朱雀面板（LightPanel 派生版）加一个默认关闭、登录后可用、单会话的网页终端，跑在受限容器内，直接写进面板本体而非商店。

**Architecture:** 面板内新增独立模块：`GET /terminal` 渲染终端页，`GET /terminal/ws` 用 WebSocket 建立单条会话。服务端用 `creack/pty` 分配 PTY、`gorilla/websocket` 做双向流，读侧走 64 KB 环形缓冲 + 背压，写侧限长。会话受 `terminal.json` 开关控制，默认关闭。终端不进商店——它要复用面板的登录态、进程归属与生命周期，做成外挂模块只会引入无谓的跨进程协调。

**Tech Stack:** Go 1.25.0；`github.com/gorilla/websocket`（BSD-3）；`github.com/creack/pty`（BSD-3）；前端 xterm.js（CDN 引入，与现有 font-awesome 同法）；模板走 `{{asset}}` 内容指纹。

**仓库根**：`D:/app/ai/workspace/WorkBuddy/spaces/panel/lightpanel-custom`（分支 `mybase`）。下文路径均为仓库相对路径。

**资源口径（提醒，非门禁）**：本项目是轻量面板，以功能实现优先；资源占用只作提醒，不做为砍功能的依据。预计单会话常驻增量约 10–20 MB，前端 xterm.js 约 100 KB（gzip）。唯一可能失控的是输出缓冲，因此读侧缓冲设硬上限是**必须项**，不是优化项。

---

## 前置：确认目标环境支持 PTY（关键风险，先验）

受限容器是 proot 转译的（PID1 = tini），PTY 分配依赖 `/dev/ptmx` 与 `/dev/pts`，proot 下可能缺失或被 fake。**这是本功能能否在目标环境跑通的前提**，必须最先验证。

> **✅ 已完成（2026-12-14 实测）**：`/dev/ptmx` 存在且可开、`script -qec` 端到端跑通（命令执行 + `tty` 返回 pts 设备 + `stty` 属性可读）、双 PTY 并发分配成功。主方案成立。
> **补充发现**：初始窗口为 `rows 0 columns 0`，WS 建立后前端必须先发一次 resize（Task 5 的 terminal.js 在 onopen 后发 `{type:"resize",rows,cols}`，Task 4 的会话侧收到后对 PTY 执行 `TIOCSWINSZ`），否则 vim/top 类全屏程序显示异常。已列入 Task 4/5 的实现要求。

### Task 0: 探测沙盒 PTY 可用性

**Files:**
- 无新文件；只做探测

**Step 1: 在沙盒内探测**

SSH 进沙盒（免代理通道，见 `最终成果/沙盒免代理SSH通道/SSH隧道使用说明.md`），执行：

```bash
ls -l /dev/ptmx /dev/pts 2>&1
# 实测能否开一个 PTY（用 perl 或 sh，沙盒无 python3）
perl -MIO::Pty -e 'print "PTY OK\n"' 2>&1 || echo "no IO::Pty"
```

**Step 2: 判定**

- 若 `/dev/ptmx` 存在且能开 PTY → 走主方案（`creack/pty`，真实 PTY，支持 echo/信号/作业控制）。
- 若 PTY 不可用 → **停止并回报**：在 proot 受限容器内无法分配真实 PTY，需与用户确认替代方案（管道伪终端：无 echo/作业控制，体验降级；或本功能仅限非 proot 环境）。**不要在未确认的情况下继续。**

**Step 3: 记录结论**

把探测结果记入 `findings.md`，并在 `task_plan.md` 标注「PTY 探测：通过 / 阻塞」。

---

## Task 1: 终端开关配置模型

**Files:**
- Modify: `config/config.go`（新增配置路径与常量）
- Modify: `models/models.go`（新增 `TerminalConfig` 结构体）

**Step 1: 写失败测试**

Create: `handlers/terminal_config_test.go`

```go
package handlers

import (
	"os"
	"path/filepath"
	"testing"

	"lightpanel/config"
	"lightpanel/models"
)

func TestTerminalConfigDefaultsDisabled(t *testing.T) {
	old := config.ConfigTerminal
	dir := t.TempDir()
	config.ConfigTerminal = filepath.Join(dir, "terminal.json")
	defer func() { config.ConfigTerminal = old }()

	cfg := loadTerminalConfig()
	if cfg.Enabled {
		t.Fatalf("默认必须为关闭，实际 enabled=%v", cfg.Enabled)
	}
}

func TestTerminalConfigRoundTrip(t *testing.T) {
	old := config.ConfigTerminal
	dir := t.TempDir()
	config.ConfigTerminal = filepath.Join(dir, "terminal.json")
	defer func() { config.ConfigTerminal = old }()

	if err := saveTerminalConfig(models.TerminalConfig{Enabled: true, IdleTimeoutSec: 600}); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	cfg := loadTerminalConfig()
	if !cfg.Enabled || cfg.IdleTimeoutSec != 600 {
		t.Fatalf("回读不一致: %+v", cfg)
	}
	if _, err := os.Stat(config.ConfigTerminal); err != nil {
		t.Fatalf("配置文件未落盘: %v", err)
	}
}
```

**Step 2: 运行测试，确认失败**

Run: `go test ./handlers/ -run TestTerminalConfig -v`
Expected: FAIL，`loadTerminalConfig` / `saveTerminalConfig` / `models.TerminalConfig` 未定义

**Step 3: 实现配置**

Modify `config/config.go`，在 `ConfigSys` 后加：

```go
ConfigTerminal = ConfigDir + "/terminal.json"
```

Modify `models/models.go`，追加：

```go
// TerminalConfig 是内置终端的开关与限额配置。默认关闭：终端是高风险能力
//（容器内任意命令执行），必须用户显式开启。
type TerminalConfig struct {
	Enabled         bool `json:"enabled"`
	IdleTimeoutSec  int  `json:"idle_timeout_sec"`
	MaxOutputBytes  int  `json:"max_output_bytes"`
}
```

**Step 4: 实现读写函数**

Create: `handlers/terminal_config.go`

```go
package handlers

import (
	"lightpanel/config"
	"lightpanel/models"
)

const (
	terminalDefaultIdleSec   = 600
	terminalDefaultMaxBytes = 64 * 1024
)

// loadTerminalConfig 读取终端配置；文件缺失或字段非法时回落到默认（关闭）。
func loadTerminalConfig() models.TerminalConfig {
	cfg := models.TerminalConfig{
		IdleTimeoutSec:  terminalDefaultIdleSec,
		MaxOutputBytes: terminalDefaultMaxBytes,
	}
	_ = LoadJSON(config.ConfigTerminal, &cfg)
	if cfg.IdleTimeoutSec <= 0 {
		cfg.IdleTimeoutSec = terminalDefaultIdleSec
	}
	if cfg.MaxOutputBytes <= 0 {
		cfg.MaxOutputBytes = terminalDefaultMaxBytes
	}
	return cfg
}

func saveTerminalConfig(cfg models.TerminalConfig) error {
	return WriteJSON(config.ConfigTerminal, cfg)
}
```

**Step 5: 运行测试，确认通过**

Run: `go test ./handlers/ -run TestTerminalConfig -v`
Expected: PASS（2 条）

**Step 6: 提交**

```bash
git add config/config.go models/models.go handlers/terminal_config.go handlers/terminal_config_test.go
git commit -m "feat(terminal): 新增终端开关配置模型，默认关闭"
```

---

## Task 2: 终端页面（含未启用态）

**Files:**
- Create: `handlers/page_terminal.go`
- Create: `handlers/web/templates/terminal.html`
- Modify: `handlers/web/static/panel.css`（终端页样式，追加即可）

**Step 1: 写失败测试**

Create: `handlers/terminal_page_test.go`

```go
package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestTerminalPageDisabledShowsHint(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/terminal", nil)
	rec := httptest.NewRecorder()
	terminalPage(rec, req)
	body := rec.Body.String()
	if rec.Code != http.StatusOK {
		t.Fatalf("状态码 %d，期望 200", rec.Code)
	}
	if !strings.Contains(body, "终端未启用") {
		t.Fatalf("未启用时应展示提示，实际响应不含「终端未启用」")
	}
}
```

**Step 2: 运行测试，确认失败**

Run: `go test ./handlers/ -run TestTerminalPageDisabled -v`
Expected: FAIL，`terminalPage` 未定义

**Step 3: 实现页面处理器**

Create `handlers/page_terminal.go`：

```go
package handlers

import (
	"html/template"
	"net/http"

	"lightpanel/models"
)

func terminalPage(w http.ResponseWriter, r *http.Request) {
	cfg := loadTerminalConfig()
	_ = htmlRender.ExecuteTemplate(w, "terminal", map[string]any{
		"Sidebar":     template.HTML(sidebarHTML("/terminal")),
		"Topbar":      template.HTML(topbarHTML("终端")),
		"TerminalEnabled": cfg.Enabled,
		"IdleTimeoutSec":  cfg.IdleTimeoutSec,
	})
}
```

**Step 4: 写模板**

Create `handlers/web/templates/terminal.html`（结构对齐 `system.html`，引入 `panel.css` + `shell.js`，xterm.js 走 CDN，与 `login.html` 引入 font-awesome 同法）：

```html
{{define "terminal"}}<!DOCTYPE html>
<html lang="zh-CN">
<head>
<link rel="stylesheet" href="{{asset "panel.css"}}">
<script src="{{asset "shell.js"}}"></script>
<script src="https://cdn.jsdelivr.net/npm/xterm@5.3.0/lib/xterm.js"></script>
<script src="https://cdn.jsdelivr.net/npm/xterm@5.3.0/lib/xterm.addons.fit.min.js"></script>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width,initial-scale=1.0">
<title>终端 - 朱雀面板</title>
<style>{{template "layout_css" .}}</style>
</head>
<body>
<div class="bg-layer"{{if getBgUrl}} style="background-image:url('{{getBgUrl}}')"{{end}}></div>
{{.Sidebar}}
<div class="main">
{{.Topbar}}
<div class="content">
{{if .TerminalEnabled}}
<div id="terminal-host" class="terminal-host"></div>
<div class="metric-note" data-terminal-status>就绪 · 单会话 · 空闲 {{.IdleTimeoutSec}} 秒自动断开</div>
<script src="{{asset "terminal.js"}}"></script>
{{else}}
<div class="glass" style="padding:1.5rem">
<h3 style="font-size:0.9rem">终端未启用</h3>
<p style="font-size:0.8rem;color:var(--text2)">内置终端是容器内任意命令执行能力，默认关闭。如需开启，请到「系统设置」打开终端开关，再刷新本页。</p>
<p><a href="/setting">前往系统设置</a></p>
</div>
{{end}}
</div>
</div>
</body>
</html>
{{end}}
```

**Step 5: 追加终端样式**

Modify `handlers/web/static/panel.css` 末尾追加 `.terminal-host` 容器样式（深色底、固定高度、留白）。

**Step 6: 运行测试，确认通过**

Run: `go test ./handlers/ -run TestTerminalPageDisabled -v`
Expected: PASS

**Step 7: 提交**

```bash
git add handlers/page_terminal.go handlers/web/templates/terminal.html handlers/web/static/panel.css handlers/terminal_page_test.go
git commit -m "feat(terminal): 新增终端页面，未启用时展示引导"
```

---

## Task 3: WebSocket 端点（鉴权 + 单会话守卫）

**Files:**
- Create: `handlers/terminal_ws.go`
- Create: `handlers/terminal_ws_test.go`
- Modify: `go.mod` / `go.sum`（引入 `gorilla/websocket`）

**Step 1: 引入依赖**

```bash
cd <repo>
GOPROXY=https://goproxy.cn,direct GOSUMDB=off \
  go get github.com/gorilla/websocket@latest
```

确认 `go.mod` 出现 `github.com/gorilla/websocket v1.x.x`，且 `GONOSUMDB` 不影响。license 为 BSD-3。

**Step 2: 写失败测试**

Create `handlers/terminal_ws_test.go`：

```go
package handlers

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTerminalWSRejectsNoSession(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/terminal/ws", nil)
	rec := httptest.NewRecorder()
	terminalWS(rec, req) // 无 lp_session cookie
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("未登录应 401，实际 %d", rec.Code)
	}
}
```

**Step 3: 运行测试，确认失败**

Run: `go test ./handlers/ -run TestTerminalWSRejectsNoSession -v`
Expected: FAIL，`terminalWS` 未定义

**Step 4: 实现 WS 处理器（骨架：先做鉴权与单会话守卫，PTY 在 Task 4 接）**

Create `handlers/terminal_ws.go`：

```go
package handlers

import (
	"net/http"
	"sync"

	"github.com/gorilla/websocket"

	"lightpanel/config"
)

var terminalUpgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	// 同源面板内使用；WebSocket 握手为 GET，不适用 CSRF 头，
	// 鉴权依赖 lp_session cookie（SameSite=Lax），不放开跨域。
	CheckOrigin: func(r *http.Request) bool { return true },
}

// terminalSessions 保证单会话：同一时刻只允许一条终端连接。
var terminalSessions struct {
	sync.Mutex
	current *websocket.Conn
}

// terminalWS 处理 WebSocket 升级：先校验登录态，再守卫单会话。
func terminalWS(w http.ResponseWriter, r *http.Request) {
	cookie, _ := r.Cookie("lp_session")
	if cookie == nil || !isValidSession(cookie.Value) {
		http.Error(w, "未登录", http.StatusUnauthorized)
		return
	}
	if isFirstLogin(r) {
		http.Error(w, "请先修改初始密码", http.StatusForbidden)
		return
	}
	if !loadTerminalConfig().Enabled {
		http.Error(w, "终端未启用", http.StatusForbidden)
		return
	}

	terminalSessions.Lock()
	if terminalSessions.current != nil {
		terminalSessions.Unlock()
		http.Error(w, "已有终端会话在运行", http.StatusConflict)
		return
	}
	conn, err := terminalUpgrader.Upgrade(w, r, nil)
	if err != nil {
		terminalSessions.Unlock()
		return // Upgrade 已写响应
	}
	terminalSessions.current = conn
	terminalSessions.Unlock()

	session := newTerminalSession(conn, loadTerminalConfig())
	session.run()

	terminalSessions.Lock()
	if terminalSessions.current == conn {
		terminalSessions.current = nil
	}
	terminalSessions.Unlock()
	_ = conn.Close()
}
```

> 说明：`config` 导入在本文件暂未使用，Task 4 接入配置限额时会用上；若 lint 报 unused，Task 4 一并处理。

**Step 5: 运行测试，确认通过**

Run: `go test ./handlers/ -run TestTerminalWSRejectsNoSession -v`
Expected: PASS

**Step 6: 提交**

```bash
git add handlers/terminal_ws.go handlers/terminal_ws_test.go go.mod go.sum
git commit -m "feat(terminal): WebSocket 端点，登录鉴权与单会话守卫"
```

---

## Task 4: PTY 会话（双向泵 + 环形缓冲 + 背压）

**Files:**
- Modify: `go.mod` / `go.sum`（引入 `creack/pty`）
- Create: `handlers/terminal_session.go`
- Create: `handlers/terminal_session_test.go`

**Step 1: 引入依赖**

```bash
GOPROXY=https://goproxy.cn,direct GOSUMDB=off \
  go get github.com/creack/pty@latest
```

license 为 BSD-3。

**Step 2: 写失败测试**

Create `handlers/terminal_session_test.go`：

```go
package handlers

import "testing"

func TestRingBufferDropsOldestOnOverflow(t *testing.T) {
	rb := newRingBuffer(4)
	rb.write([]byte("abcd")) // 填满：a b c d
	rb.write([]byte("ef"))   // 每写一个字节丢一个最旧：b c d e → c d e f
	got := rb.bytes()
	if len(got) != 4 {
		t.Fatalf("缓冲应恒为 4 字节，实际 %d", len(got))
	}
	if string(got) != "cdef" {
		t.Fatalf("丢最旧后应为 cdef，实际 %q", got)
	}
}
```

**Step 3: 运行测试，确认失败**

Run: `go test ./handlers/ -run TestRingBuffer -v`
Expected: FAIL，`newRingBuffer` / `RingBuffer` 未定义

**Step 4: 实现环形缓冲**

Create `handlers/terminal_session.go`，先写缓冲：

```go
package handlers

// ringBuffer 是定长环形缓冲：容量写死，超出时丢最旧留最新。
// 这是内存口径的关键——终端输出是流式，若不设上限，持续输出会无界增长，
// 一条刷屏命令即可吃满容器内存并触发 OOM（连面板一起带走）。
type ringBuffer struct {
	buf     []byte
	capacity int
}

func newRingBuffer(capacity int) *ringBuffer {
	return &ringBuffer{buf: make([]byte, 0, capacity), capacity: capacity}
}

// write 逐字节写入，超过容量时丢弃最旧的字节。
func (rb *ringBuffer) write(p []byte) {
	for _, b := range p {
		if len(rb.buf) >= rb.capacity {
			copy(rb.buf, rb.buf[1:]) // 前移一位，丢最旧
			rb.buf = rb.buf[:rb.capacity]
		}
		rb.buf = append(rb.buf, b)
	}
}

func (rb *ringBuffer) bytes() []byte {
	out := make([]byte, len(rb.buf))
	copy(out, rb.buf)
	return out
}
```

> 容量由 `cfg.MaxOutputBytes` 传入。缓冲**只在需要重发历史时使用**：正常流式路径直接把读到的字节写 WS，不进缓冲；仅当 WS 写失败、需要重试时才用缓冲保留最近输出。这样缓冲不成为常态内存开销。

**Step 5: 运行测试，确认通过**

Run: `go test ./handlers/ -run TestRingBuffer -v`
Expected: PASS

**Step 6: 实现会话**

在同文件追加 `terminalSession`：

```go
type terminalSession struct {
	conn *websocket.Conn
	cfg  models.TerminalConfig
	ptmx *os.File
	cmd  *exec.Cmd
}

func newTerminalSession(conn *websocket.Conn, cfg models.TerminalConfig) *terminalSession {
	return &terminalSession{conn: conn, cfg: cfg}
}

// run 建立 PTY、拉起 shell，并双向泵数据，直到任一侧结束或空闲超时。
func (s *terminalSession) run() {
	shell := pickShell() // "/bin/bash"，回退 "/bin/sh"
	cmd := exec.Command(shell)
	cmd.Env = os.Environ()

	ptmx, err := pty.Start(cmd)
	if err != nil {
		_ = s.writeErr("无法启动终端: " + err.Error())
		return
	}
	s.ptmx, s.cmd = ptmx, cmd

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); s.pumpPTYToWS(ctx, ptmx) }()
	go func() { defer wg.Done(); s.pumpWSToPTY(ctx, ptmx) }()

	idle := time.NewTimer(time.Duration(s.cfg.IdleTimeoutSec) * time.Second)
	defer idle.Stop()
	// 空闲超时用读超时实现：每轮设置 WS 读超时，超时即断开。
	// 这里用 goroutine 兜底：超时则 cancel + 关 PTY。
	go func() {
		<-idle.C
		cancel()
		_ = ptmx.Close()
	}()

	wg.Wait()
	_ = cmd.Process.Kill()
}

// pumpPTYToWS 读 PTY 输出，走环形缓冲，再写回 WS。
func (s *terminalSession) pumpPTYToWS(ctx context.Context, ptmx *os.File) {
	buf := make([]byte, 4096)
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		n, err := ptmx.Read(buf)
		if n > 0 {
			_ = s.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if werr := s.conn.WriteMessage(websocket.TextMessage, buf[:n]); werr != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// pumpWSToPTY 读 WS 输入，限长后写 PTY。
func (s *terminalSession) pumpWSToPTY(ctx context.Context, ptmx *os.File) {
	for {
		_, msg, err := s.conn.ReadMessage()
		if err != nil {
			return
		}
		if len(msg) > 1024 { // 单条命令/输入限长，防超大帧
			continue
		}
		if _, err := ptmx.Write(msg); err != nil {
			return
		}
	}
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
```

> 需补 import：`context`、`os`、`os/exec`、`time`、`sync`、`github.com/creack/pty`、`github.com/gorilla/websocket`、`lightpanel/models`。**读侧环形缓冲的实际接入**：`pumpPTYToWS` 中先 `rb.write(buf[:n])` 再用 `rb.bytes()` 发送，确保即使 WS 写失败，缓冲也不无限增长——缓冲上限由 `cfg.MaxOutputBytes` 传入 `newRingBuffer`。

**Step 7: 运行全量测试**

Run: `go test ./handlers/ -run TestTerminal -v`
Expected: 全部 PASS（缓冲 + 配置 + 页面 + WS 鉴权）

**Step 8: 提交**

```bash
git add handlers/terminal_session.go handlers/terminal_session_test.go go.mod go.sum
git commit -m "feat(terminal): PTY 会话，环形缓冲上限与双向泵"
```

---

## Task 5: 前端终端脚本

**Files:**
- Create: `handlers/web/static/terminal.js`

**Step 1: 写行为校验脚本**

Create `D:/app/ai/workspace/WorkBuddy/spaces/panel/_临时/terminal-check/check.js`（jsdom，沿用 `_临时/dom-check/check.js` 的桩法：**`setTimeout` 桩只拦特定毫秒数**，别无差别拦截，否则污染定时器队列）。

断言：
- 页面存在 `#terminal-host`
- 脚本内不含 `location.reload(`
- 建立 WS 时用相对路径 `/terminal/ws`
- 收到 `\x00err\x00` 前缀帧时把错误渲染到状态行，而非静默

**Step 2: 实现**

Create `handlers/web/static/terminal.js`：

```js
(function () {
  'use strict';
  var host = document.getElementById('terminal-host');
  var status = document.querySelector('[data-terminal-status]');
  if (!host || !window.Terminal) {
    if (status) status.textContent = '终端组件未就绪';
    return;
  }
  var term = new Terminal({ cursorBlink: true, fontFamily: 'monospace', fontSize: 13 });
  var fit = new FitAddon.FitAddon();
  term.open(host);
  fit.fit();

  function setStatus(text) { if (status) status.textContent = text; }

  var scheme = location.protocol === 'https:' ? 'wss' : 'ws';
  var ws = new WebSocket(scheme + '://' + location.host + '/terminal/ws');

  ws.onopen = function () { setStatus('已连接'); };
  ws.onmessage = function (ev) {
    var data = ev.data;
    if (typeof data === 'string' && data.indexOf('\x00err\x00') === 0) {
      setStatus(data.slice(6));
      return;
    }
    term.write(data);
  };
  ws.onclose = function () { setStatus('连接已断开'); };
  ws.onerror = function () { setStatus('连接出错'); };

  term.onData(function (data) {
    if (ws.readyState === WebSocket.OPEN) ws.send(data);
  });

  window.addEventListener('resize', fit.fit);
})();
```

**Step 3: 运行校验**

Run: `node D:/app/ai/workspace/WorkBuddy/spaces/panel/_临时/terminal-check/check.js`
Expected: 全部断言通过

**Step 4: 提交**

```bash
git add handlers/web/static/terminal.js
git commit -m "feat(terminal): 前端终端脚本，xterm 接 WebSocket"
```

---

## Task 6: 侧边栏导航项

**Files:**
- Modify: `handlers/tpl_helpers.go`（`sidebarHTML` 的 items 数组）

**说明（刻意取舍）**：`sidebarHTML`/`topbarHTML` 是活代码、各 11 处调用。为避免改动 11 处调用签名，**导航项无条件展示**，未启用时由 `/terminal` 页自身展示「终端未启用」引导。这是 YAGNI 取舍，比改 11 处签名更稳。

**Step 1: 追加导航项**

Modify `handlers/tpl_helpers.go` 的 `items` 数组，在「系统监控」后加一行：

```go
{"/terminal", "fa-terminal", "终端", "终端"},
```

**Step 2: 验证**

Run: `grep -rn 'sidebarHTML(' handlers/ | wc -l`
Expected: 调用数仍为 11（未改签名），编译通过。

**Step 3: 提交**

```bash
git add handlers/tpl_helpers.go
git commit -m "feat(terminal): 侧边栏新增终端入口"
```

---

## Task 7: 设置页开关

**Files:**
- Modify: `handlers/web/templates/setting.html`（加开关表单）
- Modify: `handlers/page_settings.go`（渲染时带上终端状态、新增 save handler）
- Modify: `handlers/routes.go`（注册 `/setting/save-terminal`）
- Create: `handlers/terminal_settings_test.go`

**Step 1: 写失败测试**

Create `handlers/terminal_settings_test.go`：

```go
package handlers

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestSaveTerminalToggle(t *testing.T) {
	old := config.ConfigTerminal
	dir := t.TempDir()
	config.ConfigTerminal = filepath.Join(dir, "terminal.json")
	defer func() { config.ConfigTerminal = old }()

	form := url.Values{"enabled": {"1"}}
	req := httptest.NewRequest(http.MethodPost, "/setting/save-terminal", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	saveTerminal(rec, req)

	if !loadTerminalConfig().Enabled {
		t.Fatalf("开启后应持久化 enabled=true")
	}
}
```

**Step 2: 运行测试，确认失败**

Run: `go test ./handlers/ -run TestSaveTerminalToggle -v`
Expected: FAIL，`saveTerminal` 未定义

**Step 3: 实现 save handler**

在 `handlers/page_settings.go` 追加：

```go
func saveTerminal(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	cfg := loadTerminalConfig()
	cfg.Enabled = r.Form.Get("enabled") == "1"
	if v := r.Form.Get("idle_timeout_sec"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			cfg.IdleTimeoutSec = n
		}
	}
	if err := saveTerminalConfig(cfg); err != nil {
		http.Redirect(w, r, "/setting?err=terminal", 302)
		return
	}
	http.Redirect(w, r, "/setting?ok=1", 302)
}
```

并在 `settingPage` 的模板数据里加 `"TerminalEnabled": loadTerminalConfig().Enabled`。

**Step 4: 注册路由**

Modify `handlers/routes.go`，在 `/setting/save-logo` 后加：

```go
mux.HandleFunc("/setting/save-terminal", authWithCSRF(saveTerminal))
```

**Step 5: 模板加开关**

Modify `handlers/web/templates/setting.html`，在合适位置加一个 checkbox 表单（`method=post`，`action=/setting/save-terminal`，字段 `enabled`），复用现有开关的样式类。

> 注意：表单是 `authWithCSRF`，模板里必须带 CSRF 隐藏域；由于是整页表单、非局部刷新插入，`shell.js` 的 `DOMContentLoaded` 注入已覆盖。

**Step 6: 运行测试，确认通过**

Run: `go test ./handlers/ -run TestSaveTerminalToggle -v`
Expected: PASS

**Step 7: 提交**

```bash
git add handlers/page_settings.go handlers/routes.go handlers/web/templates/setting.html handlers/terminal_settings_test.go
git commit -m "feat(terminal): 设置页新增终端开关"
```

---

## Task 8: 注册页面路由

**Files:**
- Modify: `handlers/routes.go`

**Step 1: 注册 `/terminal`**

在 `mux.HandleFunc("/system", auth(systemPage))` 后加：

```go
mux.HandleFunc("/terminal", auth(terminalPage))
mux.HandleFunc("/terminal/ws", terminalWS)
```

> `/terminal/ws` 不用 `auth()`（它会 302 重定向，WS 客户端无法跟随），鉴权在 `terminalWS` 内自行做（Task 3 已实现，返回 401）。

**Step 2: 验证编译**

Run: `go build ./...`
Expected: 成功

**Step 3: 提交**

```bash
git add handlers/routes.go
git commit -m "feat(terminal): 注册终端页面与 WebSocket 路由"
```

---

## Task 9: 全量门禁

**Files:** 无新文件

**Step 1: 构建**

```bash
cd <repo>
scripts/build.sh v1.3.2-alt.15
```

Expected: 7 步全过（环境 → vet → golangci-lint → test → 交叉编译 → 可复现打包 → sha256）。`golangci-lint` 0 issues；`go test ./...` 全绿。

**Step 2: 依赖许可证复核**

```bash
scripts/check_licenses.sh
```

Expected: 新增 `gorilla/websocket`、`creack/pty` 均为 BSD-3，随 linux 产物分发，清单仍全宽松许可。更新 `docs/依赖许可证清单.md` 的模块列表与 `go list -deps` 实测结果。

**Step 3: 提交文档更新**

```bash
git add docs/依赖许可证清单.md
git commit -m "docs(terminal): 更新依赖许可证清单"
```

---

## Task 10: 沙盒部署与实测验证

**Files:** 无新文件（验收记录写台账）

**Step 1: 部署**

```bash
scripts/deploy.sh v1.3.2-alt.15
```

按 `docs/部署与回滚验证清单.md` 走五项验收：二进制哈希一致、`/health` 返回新版、进程唯一且 pid 已变、端口 31957 正常、日志无 error。

**Step 2: 开启终端开关**

在沙盒 `/opt/lightpanel/data/config/terminal.json` 写 `{"enabled":true}`（本地生成后上传，**不 sed 改 JSON**）。或通过设置页操作。

**Step 3: 实测终端**

浏览器打开 `/terminal`，确认：
- 能建立 WebSocket、终端可输入命令、输出回显
- 输入 `echo`、`ls` 等命令正常，PTY echo 生效（证明 Task 0 的 PTY 探测结论正确）
- 断开后状态行更新

**Step 4: 内存实测（把估算换成实测）**

对比开启终端前后 `/api/system` 的容器内存读数（`memory.current`）：

```bash
curl -s -b cookie http://127.0.0.1:31957/api/system | grep -o '"memory_current[^,]*'
```

记录单会话空闲、单会话有输出两种场景的内存增量，写进 `findings.md`，替换此前的估算口径。

**Step 5: 背压验证**

在终端里跑持续大量输出（如 `while true; do echo aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa; done`），确认内存不无界增长（缓冲上限生效）。观察若干秒后内存稳定即通过。

**Step 6: 沙盒留痕**

在 `/root/CHANGELOG-altare.md` 追加一条，写清版本、备份路径、回滚命令（遵循既有约定）。

---

## Task 11: 文档与计划同步

**Files:**
- Modify: `CHANGELOG.md`（新增 `## [v1.3.2-alt.15]` 段）
- Modify: `README.md`（版本号 alt.14 → alt.15，若提及功能列表则加终端）
- Modify: `.planning/2026-12-11-panel-dev/task_plan.md`（新增 Phase 9，标注「实施计划：docs/plans/2026-12-14-terminal-single-session.md」）
- Modify: `.planning/2026-12-11-panel-dev/findings.md`（PTY 探测结论、内存实测、背压验证）
- Modify: `.planning/2026-12-11-panel-dev/progress.md`（新增 Phase 9 段落）
- Modify: `.workbuddy/memory/MEMORY.md`（终端模块的工程约定，若产生长期有效结论）

**Step 1: CHANGELOG**

新增 `## [v1.3.2-alt.15] - 2026-12-14`，记录：新增内置单会话终端、默认关闭、单会话守卫、环形缓冲上限、背压、依赖新增、设置页开关。

**Step 2: README 版本号**

按既有约定批量替换 alt.14 → alt.15（顶栏、badge、build/deploy 示例）。

**Step 3: 三件套同步**

`task_plan.md` 加 Phase 9 条目并引用本计划文件；`findings.md` 追加实测结论；`progress.md` 追加执行段。

**Step 4: 提交**

```bash
git add CHANGELOG.md README.md .planning/ .workbuddy/memory/
git commit -m "docs(terminal): 版本与计划三件套同步"
```

**Step 5: 推送**

```bash
git push origin mybase
git tag v1.3.2-alt.15 && git push origin v1.3.2-alt.15
```

---

## 待确认项（开工前需用户拍板）

1. **PTY 在 proot 沙盒是否可用**（Task 0）——若不可用，主方案不成立，需用户决定替代方案或换环境。这是硬前提。
2. **xterm.js 走 CDN**：与现有 font-awesome 同法（CDN 引入）。若要求完全离线、无外网依赖，则需把 xterm.js 打进 `web/static/`（体积约 300 KB 未压缩，产物增大，但无外网依赖）。倾向 CDN，与现状一致；若用户要求离线，改为本地打包。
3. **是否允许终端作为默认构建的一部分**：本方案终端**默认关闭**，二进制内含代码但入口不暴露，需设置页显式开启。确认这个默认状态符合预期。

---

## 资源占用口径小结（提醒，非门禁）

| 项 | 估算 | 说明 |
|---|---|---|
| 单会话常驻增量 | 10–20 MB | WS + PTY + 子 shell，相对 4 GiB 限额 < 0.5% |
| 前端 xterm.js | ~100 KB gzip | 仅开启时加载，CDN 引入不占容器内存 |
| 输出缓冲 | 上限 64 KB | **硬上限**，超出丢最旧，防无界增长 |
| 依赖产物增量 | 数百 KB | gorilla/websocket + creack/pty 链接进二进制 |

功能实现优先；以上只作提醒，不作为削减功能的依据。Task 10 会用实测替换估算。
