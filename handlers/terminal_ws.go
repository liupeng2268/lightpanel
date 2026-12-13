package handlers

import (
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"lightpanel/models"
)

var terminalUpgrader = websocket.Upgrader{
	ReadBufferSize:  1024,
	WriteBufferSize: 1024,
	// 同源面板内使用；WS 握手是 GET，不适用 CSRF 头，鉴权依赖
	// lp_session cookie（SameSite=Strict）。不放开跨域场景下的子协议，
	// CheckOrigin 放行由 cookie 鉴权兜底。Strict 阻止跨站请求携带 cookie，
	// 因而跨站 WS 握手拿不到会话 cookie，天然阻断 CSWSH。
	CheckOrigin: func(r *http.Request) bool { return true },
}

// terminalSessions 保证单会话：同一时刻只允许一条终端连接。
var terminalSessions struct {
	sync.Mutex
	current *websocket.Conn
}

// terminalWS 处理 WebSocket 升级：先校验登录态与开关，再守卫单会话。
// 注意不能包 auth() 中间件——它对未登录是 302 重定向，WS 客户端无法跟随，
// 所以鉴权在这里自己做并返回 401。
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
	// 先占位再升级：占位可避免并发两条都通过守卫；Upgrade 失败时清掉占位。
	terminalSessions.current = &websocket.Conn{} // 占位标记
	terminalSessions.Unlock()

	conn, err := terminalUpgrader.Upgrade(w, r, nil)
	if err != nil {
		terminalSessions.Lock()
		terminalSessions.current = nil
		terminalSessions.Unlock()
		return // Upgrade 已写响应
	}
	terminalSessions.Lock()
	terminalSessions.current = conn
	terminalSessions.Unlock()

	// defer 释放：无论 run() 正常返回还是 panic，槽位都必须归还
	defer func() {
		terminalSessions.Lock()
		if terminalSessions.current == conn {
			terminalSessions.current = nil
		}
		terminalSessions.Unlock()
		_ = conn.Close()
	}()

	session := newTerminalSession(conn, loadTerminalConfig())
	session.run()
}

// terminalSession 在 Task 4 实现 PTY 会话；这里是占位桩，保证本任务可编译。
// 桩行为：等待首条消息或读超时后立即结束，不启动 PTY、不留任何副作用。
// Task 4 将整体替换本桩。
type terminalSession struct {
	conn *websocket.Conn
}

func newTerminalSession(conn *websocket.Conn, cfg models.TerminalConfig) *terminalSession {
	_ = cfg // Task 4 使用：空闲超时与输出限额
	return &terminalSession{conn: conn}
}

func (s *terminalSession) run() {
	_ = s.conn.SetReadDeadline(time.Now().Add(30 * time.Second))
	_, _, _ = s.conn.ReadMessage() // 等首条消息或超时即结束（占位）
}
