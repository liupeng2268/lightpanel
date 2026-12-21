package handlers

// 远程执行（C3）：入站被别的节点调用 + 出站派发到别的节点。
//
// 入站鉴权不用会话（auth / authWithCSRF）：那是浏览器登录态，机器对机器没有浏览器，
// 会话 Cookie 也不该发给另一台机器。入站只认 LIGHTPANEL_REMOTE_TOKEN，
// 且必须走 X-Remote-Token 请求头——不放 URL 查询参数（查询串会进访问日志与代理日志）。
// 这与 /terminal/ws 不包 auth() 是同一个道理：包装层的行为与该协议不匹配。
//
// 命令执行复用 shellCommand：bash -c + 独立进程组，超时杀整组（与 cron 同一套纪律）。
// 不新建第二套执行路径——两套执行路径意味着两套超时/杀进程逻辑，迟早不一致。
//
// 环境构造必须同时剥掉主密钥与节点令牌：子进程默认继承面板全部环境变量，
// 不剥的话一条远程命令就能把两把钥匙读走。

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"lightpanel/config"
	"lightpanel/models"
)

const remoteTokenHeader = "X-Remote-Token"

// remoteLimitedWriter 封顶远程输出。与 cronLimitedWriter 同职责但独立类型：
// 两者的处置方式不同（cron 落盘日志，远程执行直接回调用方并审计），
// 合并成一个类型会让两边的截断标记语义混在一起。
type remoteLimitedWriter struct {
	buf     *bytes.Buffer
	stopped bool
}

func (w *remoteLimitedWriter) Write(p []byte) (int, error) {
	if w.stopped {
		return len(p), nil
	}
	remain := remoteExecMaxOut - w.buf.Len()
	if remain <= 0 {
		w.stopped = true
		return len(p), nil
	}
	if len(p) > remain {
		w.buf.Write(p[:remain])
		w.stopped = true
		return len(p), nil
	}
	return w.buf.Write(p)
}

// remoteTaskEnv 构造远程命令的环境：剥掉主密钥与节点令牌，再注入密钥变量。
func remoteTaskEnv() ([]string, error) {
	secrets, secretErr := secretEnvForTask()
	env := make([]string, 0, len(os.Environ())+len(secrets))
	for _, kv := range os.Environ() {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if name == secretKeyEnv || name == remoteTokenEnv {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, secrets...)
	return env, secretErr
}

// redactRemoteCommand 把命令文本里出现的凭据替换掉再进审计。
// 审计文件在 data/ 里，而 data/ 每天打包备份——审计里有明文凭据等于备份里有。
func redactRemoteCommand(command string) string {
	if out, err := remoteToken(); err == nil && out != "" {
		command = strings.ReplaceAll(command, out, secretRedactMask)
	}
	return redactSecrets(command, secretValues())
}

var remoteAuditMu sync.Mutex

// remoteAuditAppend 追加一条审计并裁剪到 remoteAuditKeep 条。
// 写失败不阻断执行结果返回，但必须记 log：静默丢失审计等于没有审计。
func remoteAuditAppend(a models.RemoteAudit) {
	remoteAuditMu.Lock()
	defer remoteAuditMu.Unlock()
	var logs []models.RemoteAudit
	if err := LoadJSON(remoteAuditPath(), &logs); err != nil {
		logs = nil
	}
	logs = append(logs, a)
	if len(logs) > remoteAuditKeep {
		logs = logs[len(logs)-remoteAuditKeep:]
	}
	if err := WriteJSON(remoteAuditPath(), logs); err != nil {
		log.Printf("[remote] 写审计失败: %v", err)
	}
}

// runRemoteCommand 执行一次远程命令并返回结果（含耗时毫秒）。
// 耗时在这里量而不是在调用方量：命令真正跑多久，只有这一处知道。
func runRemoteCommand(command string, seconds int) (string, int, string, bool, int64) {
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(seconds)*time.Second)
	defer cancel()

	var buf remoteLimitedWriter
	buf.buf = &bytes.Buffer{}
	cmd := shellCommand(ctx, command)
	env, secretErr := remoteTaskEnv()
	cmd.Env = env
	cmd.Dir = config.DataDir
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	duration := time.Since(start).Milliseconds()

	exit := 0
	status := "成功"
	if err != nil {
		status = "失败"
		if ee, ok := err.(*exec.ExitError); ok {
			exit = ee.ExitCode()
		} else {
			exit = -1
			// 命令本身起不来（解释器缺失等）时把原因回给调用方，
			// 否则只得到一个 -1，排查只能靠猜。
			fmt.Fprintf(buf.buf, "\n[执行] %v\n", err)
		}
	}
	if secretErr != nil {
		fmt.Fprintf(buf.buf, "\n[密钥] 变量注入失败，本次未注入任何密钥变量：%v\n", secretErr)
	}

	output := redactSecrets(buf.buf.String(), secretValues())
	if buf.stopped {
		output += "\n…输出已达上限（" + strconv.Itoa(remoteExecMaxOut) + " 字节），已截断"
	}
	return output, exit, status, buf.stopped, duration
}

// ---- 入站：被别的节点调用 ----

// remoteExecInbound POST /api/remote/exec
// 未启用 / 令牌不对 / 并发满 → 403 / 401 / 409；成功与失败都留审计。
func remoteExecInbound(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if !remoteAuthAllowed() {
		remoteAuditAppend(models.RemoteAudit{
			At: time.Now().Unix(), Dir: "inbound", Source: clientIPForRemote(r),
			Command: "(拒绝)", Status: "令牌尝试过于频繁", Exit: -1,
		})
		writeRemoteJSON(w, http.StatusTooManyRequests, map[string]any{
			"ok": false, "error": "令牌校验失败过于频繁，已临时拒绝",
		})
		return
	}
	if err := remoteInboundReady(); err != nil {
		writeRemoteJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	if !checkRemoteToken(strings.TrimSpace(r.Header.Get(remoteTokenHeader))) {
		remoteAuthFailed()
		remoteAuditAppend(models.RemoteAudit{
			At: time.Now().Unix(), Dir: "inbound", Source: clientIPForRemote(r),
			Command: "(令牌不匹配)", Status: "拒绝", Exit: -1,
		})
		writeRemoteJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "节点令牌不匹配"})
		return
	}
	remoteAuthSucceeded()

	r.Body = http.MaxBytesReader(w, r.Body, remoteExecCmdMax+4096)
	body, err := io.ReadAll(io.LimitReader(r.Body, remoteExecCmdMax+4096))
	if err != nil {
		writeRemoteJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "读取请求体失败"})
		return
	}
	var req struct {
		Command string `json:"command"`
		Seconds int    `json:"seconds"`
		Source  string `json:"source"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeRemoteJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求体不是合法 JSON"})
		return
	}
	command := strings.TrimSpace(req.Command)
	if command == "" {
		writeRemoteJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "command 不能为空"})
		return
	}
	if len(command) > remoteExecCmdMax {
		writeRemoteJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": fmt.Sprintf("命令超过 %d 字节", remoteExecCmdMax)})
		return
	}
	seconds := remoteExecSeconds(strconv.Itoa(req.Seconds))
	if !claimRemoteExec() {
		writeRemoteJSON(w, http.StatusConflict, map[string]any{
			"ok": false, "error": "远程执行并发已满（最多 " + strconv.Itoa(remoteExecMaxConc) + " 个），请稍后重试",
		})
		return
	}

	source := strings.TrimSpace(req.Source)
	if source == "" {
		source = clientIPForRemote(r)
	}
	log.Printf("[remote] 入站执行 来自 %s 超时 %ds：%s", source, seconds, redactRemoteCommand(command))

	output, exit, status, truncated, duration := runRemoteCommand(command, seconds)
	releaseRemoteExec()

	remoteAuditAppend(models.RemoteAudit{
		At: time.Now().Unix(), Dir: "inbound", Source: source,
		Command: redactRemoteCommand(command), Status: status, Exit: exit,
		DurMs: duration, Trunc: truncated,
	})
	RunHook("remote_done", "inbound", strconv.Itoa(exit))

	writeRemoteJSON(w, http.StatusOK, map[string]any{
		"ok": status == "成功", "status": status, "exit": exit,
		"output": output, "truncated": truncated, "seconds": seconds,
	})
}

func writeRemoteJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

// clientIPForRemote 复用 getClientIP（它已处理 LIGHTPANEL_TRUST_PROXY）。
// 单独包一层是为了在审计里给出稳定的来源字段名。
func clientIPForRemote(r *http.Request) string {
	ip := getClientIP(r)
	if ip == "" {
		return "unknown"
	}
	return ip
}

// remoteStatusForPeer GET /api/remote/status
// 给对端探活用：只回面板版本与开关状态，不回账号、不回密钥、不回资源明细。
func remoteStatusForPeer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", "GET")
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if !remoteAuthAllowed() {
		writeRemoteJSON(w, http.StatusTooManyRequests, map[string]any{"ok": false, "error": "令牌校验失败过于频繁"})
		return
	}
	cfg := loadRemoteConfig()
	if !cfg.Enabled {
		writeRemoteJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "该面板未启用节点互联"})
		return
	}
	if !checkRemoteToken(strings.TrimSpace(r.Header.Get(remoteTokenHeader))) {
		remoteAuthFailed()
		writeRemoteJSON(w, http.StatusUnauthorized, map[string]any{"ok": false, "error": "节点令牌不匹配"})
		return
	}
	remoteAuthSucceeded()
	writeRemoteJSON(w, http.StatusOK, map[string]any{
		"ok": true, "version": config.Version, "accept_exec": cfg.AcceptExec,
	})
}

// ---- 出站：探活与派发 ----

// remoteHTTPClient 是出站 HTTP 客户端的可替换缝隙。
// 生产固定为 remoteClient()（公共 IP 校验、不继承环境代理）。测试把它换成普通客户端，
// 才能用 httptest 服务器验证「派发成功」这条路径——否则测试只能覆盖拒绝路径，
// 真正的出站逻辑（请求头、超时、响应解析）没有回归保护。
// 替换只影响测试：生产代码从不写这个变量。
var remoteHTTPClient = remoteClient

// remoteProbe 探一个节点：GET <node>/api/remote/status，带该节点令牌。
// 走 remoteClient() —— 公共 IP 校验、10s 超时、不继承环境代理，与下载/通知同一条出网通道。
func remoteProbe(n models.RemoteNode) (bool, string, string) {
	token, err := remoteNodeToken(n)
	if err != nil {
		return false, err.Error(), ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, n.URL+"/api/remote/status", nil)
	if err != nil {
		return false, "请求构造失败: " + err.Error(), ""
	}
	req.Header.Set(remoteTokenHeader, token)
	resp, err := remoteHTTPClient(remoteProbeTimeout).Do(req)
	if err != nil {
		return false, shortenRemoteErr(err), ""
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode != http.StatusOK {
		return false, "HTTP " + strconv.Itoa(resp.StatusCode) + " " + strings.TrimSpace(string(body)), ""
	}
	var out struct {
		OK      *bool  `json:"ok"`
		Version string `json:"version"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.OK == nil {
		return false, "响应不是预期的 JSON", ""
	}
	if !*out.OK {
		return false, "对端拒绝（响应 ok=false）", out.Version
	}
	return true, "在线", out.Version
}

// shortenRemoteErr 把 Go 的网络错误压成一行可读文本：审计与页面都不该出现多行堆栈。
func shortenRemoteErr(err error) string {
	msg := err.Error()
	if i := strings.Index(msg, ": "); i >= 0 {
		msg = msg[i+2:]
	}
	msg = strings.ReplaceAll(msg, "\n", " ")
	if len(msg) > 160 {
		msg = msg[:160] + "…"
	}
	return msg
}

// apiRemoteProbe POST 探活一个节点并回写结果。
func apiRemoteProbe(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := remoteOutboundReady(); err != nil {
		cronJSONError(w, err)
		return
	}
	_ = r.ParseForm()
	id := strings.TrimSpace(r.Form.Get("id"))
	remoteNodesMu.Lock()
	n := findRemoteNodeLocked(id)
	if n == nil {
		remoteNodesMu.Unlock()
		cronJSONError(w, errors.New("节点不存在"))
		return
	}
	node := *n
	remoteNodesMu.Unlock()

	ok, msg, version := remoteProbe(node)

	remoteNodesMu.Lock()
	if cur := findRemoteNodeLocked(id); cur != nil {
		cur.LastProbeAt = cronNow().Unix()
		cur.LastProbeOK = ok
		cur.LastProbeMsg = msg
		cur.LastVersion = version
	}
	err := saveRemoteNodesLocked()
	remoteNodesMu.Unlock()
	if err != nil {
		log.Printf("[remote] 回写探活结果失败: %v", err)
	}

	code := http.StatusOK
	if !ok {
		code = http.StatusBadGateway
	}
	writeRemoteJSON(w, code, map[string]any{"ok": ok, "message": msg, "version": version})
}

// apiRemoteDispatch POST 把命令派发到某个节点执行。
// 只有当对端开了 accept_exec 才会成功；本侧要求 enabled + 令牌。
func apiRemoteDispatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := remoteOutboundReady(); err != nil {
		cronJSONError(w, err)
		return
	}
	_ = r.ParseForm()
	id := strings.TrimSpace(r.Form.Get("id"))
	command := strings.TrimSpace(r.Form.Get("command"))
	if command == "" {
		cronJSONError(w, errors.New("命令不能为空"))
		return
	}
	if len(command) > remoteExecCmdMax {
		cronJSONError(w, fmt.Errorf("命令超过 %d 字节", remoteExecCmdMax))
		return
	}
	// 与入站同一个解析函数：两条路径的超时上限必须一致，
	// 否则「本侧允许 600 秒、对端只夹到 30 秒」这种不对称只能靠读代码发现。
	seconds := remoteExecSeconds(r.Form.Get("seconds"))

	remoteNodesMu.Lock()
	n := findRemoteNodeLocked(id)
	if n == nil {
		remoteNodesMu.Unlock()
		cronJSONError(w, errors.New("节点不存在"))
		return
	}
	node := *n
	remoteNodesMu.Unlock()

	token, err := remoteNodeToken(node)
	if err != nil {
		cronJSONError(w, err)
		return
	}

	body, _ := json.Marshal(map[string]any{
		"command": command, "seconds": seconds,
		"source": "panel@" + config.Version,
	})
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(seconds+15)*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, node.URL+"/api/remote/exec", bytes.NewReader(body))
	if err != nil {
		cronJSONError(w, fmt.Errorf("请求构造失败: %v", err))
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(remoteTokenHeader, token)

	start := time.Now()
	resp, err := remoteHTTPClient(time.Duration(seconds+15) * time.Second).Do(req)
	if err != nil {
		remoteAuditAppend(models.RemoteAudit{
			At: time.Now().Unix(), Dir: "outbound", Source: "panel", Node: node.Name,
			Command: redactRemoteCommand(command), Status: "不可达", Exit: -1,
			DurMs: time.Since(start).Milliseconds(),
		})
		cronJSONError(w, fmt.Errorf("节点 %s 不可达：%s", node.Name, shortenRemoteErr(err)))
		return
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, remoteExecMaxOut+4096))
	var out struct {
		OK        *bool  `json:"ok"`
		Status    string `json:"status"`
		Exit      int    `json:"exit"`
		Output    string `json:"output"`
		Truncated bool   `json:"truncated"`
		Error     string `json:"error"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		remoteAuditAppend(models.RemoteAudit{
			At: time.Now().Unix(), Dir: "outbound", Source: "panel", Node: node.Name,
			Command: redactRemoteCommand(command), Status: "响应异常 HTTP " + strconv.Itoa(resp.StatusCode), Exit: -1,
			DurMs: time.Since(start).Milliseconds(),
		})
		cronJSONError(w, fmt.Errorf("节点 %s 返回的不是预期 JSON（HTTP %d）", node.Name, resp.StatusCode))
		return
	}
	if out.OK == nil {
		msg := out.Error
		if msg == "" {
			msg = "HTTP " + strconv.Itoa(resp.StatusCode)
		}
		remoteAuditAppend(models.RemoteAudit{
			At: time.Now().Unix(), Dir: "outbound", Source: "panel", Node: node.Name,
			Command: redactRemoteCommand(command), Status: "被拒绝: " + msg, Exit: -1,
			DurMs: time.Since(start).Milliseconds(),
		})
		cronJSONError(w, fmt.Errorf("节点 %s 拒绝执行：%s", node.Name, msg))
		return
	}

	status := out.Status
	if status == "" {
		status = "完成"
	}
	remoteAuditAppend(models.RemoteAudit{
		At: time.Now().Unix(), Dir: "outbound", Source: "panel", Node: node.Name,
		Command: redactRemoteCommand(command), Status: status, Exit: out.Exit,
		DurMs: time.Since(start).Milliseconds(), Trunc: out.Truncated,
	})
	RunHook("remote_done", "outbound", strconv.Itoa(out.Exit))

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok": *out.OK, "status": status, "exit": out.Exit,
		"output": out.Output, "truncated": out.Truncated, "node": node.Name,
	})
}

// apiRemoteAudit GET 最近审计（页面用）。命令已是脱敏版本。
func apiRemoteAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	remoteAuditMu.Lock()
	defer remoteAuditMu.Unlock()
	var logs []models.RemoteAudit
	if err := LoadJSON(remoteAuditPath(), &logs); err != nil {
		logs = nil
	}
	out := make([]map[string]any, 0, len(logs))
	for i := len(logs) - 1; i >= 0; i-- {
		a := logs[i]
		out = append(out, map[string]any{
			"at": a.At, "at_text": cronFormatTime(a.At, "01-02 15:04:05"),
			"dir": a.Dir, "source": a.Source, "node": a.Node,
			"command": a.Command, "status": a.Status, "exit": a.Exit,
			"dur_ms": a.DurMs, "trunc": a.Trunc,
		})
	}
	writeRemoteJSON(w, http.StatusOK, map[string]any{"logs": out, "total": len(out), "keep": remoteAuditKeep})
}

