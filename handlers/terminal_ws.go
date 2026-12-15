package handlers

import (
	"net/http"
	"strconv"
	"sync"

	"github.com/gorilla/websocket"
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

// terminalMaxSessions 是同时在线的终端会话上限。
// 每条会话 = 一个 PTY + 一个 shell 进程（实测 bash 约 3~8 MB RSS），
// 上限用于防止无节制开会话吃满容器内存；不是单会话锁。
const terminalMaxSessions = 5

// terminalSessionRegistry 管理所有活跃终端会话。
// key 用 *websocket.Conn：一条 WS 连接对应一个独立 PTY/shell。
// 用 map 而非切片，释放是 O(1)，且不会因会话退出顺序产生空洞。
var terminalSessions = struct {
	sync.Mutex
	conns map[*websocket.Conn]struct{}
}{conns: make(map[*websocket.Conn]struct{})}

// reserveSessionSlot 尝试占用一个会话槽位，成功时返回占位 key。
// 满员返回 nil，调用方应回 409。占位与计数在同一把锁内，杜绝并发超卖。
func reserveSessionSlot() *websocket.Conn {
	terminalSessions.Lock()
	defer terminalSessions.Unlock()
	if len(terminalSessions.conns) >= terminalMaxSessions {
		return nil
	}
	placeholder := new(websocket.Conn)
	terminalSessions.conns[placeholder] = struct{}{}
	return placeholder
}

// commitSessionSlot 把占位 key 换成升级后的真实 conn。
func commitSessionSlot(placeholder, conn *websocket.Conn) {
	terminalSessions.Lock()
	defer terminalSessions.Unlock()
	delete(terminalSessions.conns, placeholder)
	terminalSessions.conns[conn] = struct{}{}
}

// releaseSessionSlot 释放指定 conn 的槽位，只删自己那一条，不影响其它会话。
func releaseSessionSlot(conn *websocket.Conn) {
	terminalSessions.Lock()
	defer terminalSessions.Unlock()
	delete(terminalSessions.conns, conn)
}

// sessionSlotCount 返回当前在册会话数（含尚未升级完成的占位）。
func sessionSlotCount() int {
	terminalSessions.Lock()
	defer terminalSessions.Unlock()
	return len(terminalSessions.conns)
}

// terminalWS 处理 WebSocket 升级：先校验登录态与开关，再检查会话上限。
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
	cfg := loadTerminalConfig()
	if !cfg.Enabled {
		http.Error(w, "终端未启用", http.StatusForbidden)
		return
	}

	// 先占位再升级：占位可避免并发多条连接同时通过上限检查；
	// Upgrade 失败时清掉占位。
	placeholder := reserveSessionSlot()
	if placeholder == nil {
		http.Error(w, "终端会话已满（最多 "+strconv.Itoa(terminalMaxSessions)+" 个），请关闭其他终端页后重试", http.StatusConflict)
		return
	}

	conn, err := terminalUpgrader.Upgrade(w, r, nil)
	if err != nil {
		releaseSessionSlot(placeholder)
		return // Upgrade 已写响应
	}
	commitSessionSlot(placeholder, conn)

	// defer 释放：无论 run() 正常返回还是 panic，槽位都必须归还。
	// 每条连接只删自己的 key，不影响其它会话（这是多会话与旧单会话的关键区别）。
	defer func() {
		releaseSessionSlot(conn)
		_ = conn.Close()
	}()

	// 前端在 fit() 量好真实尺寸后把 rows/cols 放进 query 建连，
	// 让 shell 首次打印提示符就按正确宽度排版（详见 terminal_session.go run 的注释）。
	// 解析失败/缺失时交给 resolveWinsize 回退到 24x80。
	rows, _ := strconv.Atoi(r.URL.Query().Get("rows"))
	cols, _ := strconv.Atoi(r.URL.Query().Get("cols"))

	session := newTerminalSession(conn, cfg, rows, cols)
	session.run()
}
