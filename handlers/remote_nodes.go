package handlers

// 节点登记表（C3 出站侧）。
//
// 节点令牌是跨机凭据，落盘方式与通知渠道配置完全一致：AES-256-GCM，
// AAD 绑定 "node:"+ID —— 把 A 节点的密文挪到 B 节点名下必然解密失败。
// 列表接口只回「已配置/未配置」，绝不回明文也不回密文长度之外的信息。

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"

	"lightpanel/models"
)

var (
	remoteNodesMu  sync.Mutex
	remoteNodesCache *[]models.RemoteNode // nil = 尚未从磁盘加载
	remoteNodesData  []models.RemoteNode
)

// remoteNodeToken 解密节点令牌。密钥缺失时 fail-closed：
// 宁可报"密钥不可用"，也不把密文当明文发出去。
func remoteNodeToken(n models.RemoteNode) (string, error) {
	if n.TokenEnc == "" {
		return "", errors.New("该节点未配置令牌")
	}
	key, err := secretKey()
	if err != nil {
		return "", err
	}
	plain, err := decryptSecret(key, "node:"+n.ID, n.TokenEnc)
	if err != nil {
		return "", fmt.Errorf("节点令牌解密失败（密钥已变更或数据损坏）: %w", err)
	}
	return plain, nil
}

func encryptRemoteNodeToken(id, plain string) (string, error) {
	key, err := secretKey()
	if err != nil {
		return "", err
	}
	return encryptSecret(key, "node:"+id, plain)
}

// validateRemoteNodeURL 校验节点地址。
// 这里刻意沿用 remoteClient() 那套「只允许公共网络」的判断：
// 否则登记一个 http://192.168.1.1 就能借面板探测内网，那是 SSRF。
// 代价是内网直连不可用——需要互联时走公网隧道，与面板自身的暴露方式一致。
func validateRemoteNodeURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > remoteMaxURLLen {
		return fmt.Errorf("节点地址必须为 1-%d 个字符", remoteMaxURLLen)
	}
	u, err := url.Parse(raw)
	if err != nil {
		return errors.New("节点地址无法解析")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("节点地址只支持 http/https")
	}
	if u.User != nil {
		return errors.New("节点地址不得包含用户名")
	}
	if u.Hostname() == "" {
		return errors.New("节点地址缺少主机名")
	}
	if isPrivateIP(u.Hostname()) {
		return errors.New("节点地址必须是公共网络地址（内网/回环被拒绝，避免把面板当作内网跳板）")
	}
	// 登记时只允许 scheme://host 或 scheme://host/，不带路径：
	// 调用路径由代码拼（/api/remote/...），带路径会让一个节点指向别人的接口。
	if p := strings.Trim(u.Path, "/"); p != "" {
		return errors.New("节点地址只填协议与主机名，不要带路径")
	}
	if ip := net.ParseIP(u.Hostname()); ip != nil && ip.IsUnspecified() {
		return errors.New("节点地址无效")
	}
	return nil
}

// newRemoteNodeID 生成 8 位十六进制 ID（与 cron 任务同风格）。
func newRemoteNodeID() string {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "00000000"
	}
	return hex.EncodeToString(b[:])
}

func loadRemoteNodesLocked() []models.RemoteNode {
	if remoteNodesCache != nil {
		return remoteNodesData
	}
	var store models.RemoteNodeStore
	if err := LoadJSON(remoteNodesPath(), &store); err != nil {
		store = models.RemoteNodeStore{}
	}
	remoteNodesData = store.Nodes
	if remoteNodesData == nil {
		remoteNodesData = []models.RemoteNode{}
	}
	remoteNodesCache = &remoteNodesData
	return remoteNodesData
}

func saveRemoteNodesLocked() error {
	sort.Slice(remoteNodesData, func(i, j int) bool { return remoteNodesData[i].Name < remoteNodesData[j].Name })
	if err := WriteJSON(remoteNodesPath(), models.RemoteNodeStore{Nodes: remoteNodesData}); err != nil {
		return err
	}
	cache := remoteNodesData
	remoteNodesCache = &cache
	return nil
}

// findRemoteNodeLocked 按 ID 查节点；调用方持锁。
func findRemoteNodeLocked(id string) *models.RemoteNode {
	nodes := loadRemoteNodesLocked()
	for i := range nodes {
		if nodes[i].ID == id {
			return &nodes[i]
		}
	}
	return nil
}

// resetRemoteNodesCache 仅用于测试：强制下次从磁盘读。
func resetRemoteNodesCache() {
	remoteNodesMu.Lock()
	defer remoteNodesMu.Unlock()
	remoteNodesCache = nil
	remoteNodesData = nil
}

// remoteNodeView 是下发给前端的节点：**不含明文令牌，也不含密文**。
// 令牌状态只用 token_ready 表达。
type remoteNodeView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	URL         string `json:"url"`
	TokenReady  bool   `json:"token_ready"`
	CreatedText string `json:"created_text"`
	ProbeText   string `json:"probe_text"`
	ProbeOK     bool   `json:"probe_ok"`
	Version     string `json:"version,omitempty"`
}

func remoteNodeViews() []remoteNodeView {
	remoteNodesMu.Lock()
	nodes := append([]models.RemoteNode(nil), loadRemoteNodesLocked()...)
	remoteNodesMu.Unlock()

	out := make([]remoteNodeView, 0, len(nodes))
	for _, n := range nodes {
		v := remoteNodeView{
			ID: n.ID, Name: n.Name, URL: n.URL,
			TokenReady:  n.TokenEnc != "",
			CreatedText: cronFormatTime(n.CreatedAt, "01-02 15:04"),
			ProbeOK:     n.LastProbeOK,
			Version:     n.LastVersion,
		}
		switch {
		case n.LastProbeAt == 0:
			v.ProbeText = "未探活"
		case n.LastProbeOK:
			v.ProbeText = "在线 · " + cronFormatTime(n.LastProbeAt, "01-02 15:04")
		default:
			msg := n.LastProbeMsg
			if msg == "" {
				msg = "失败"
			}
			v.ProbeText = "不可达：" + msg + "（" + cronFormatTime(n.LastProbeAt, "01-02 15:04") + "）"
		}
		out = append(out, v)
	}
	return out
}

// remoteNodesJSON 供页面与列表接口共用，避免两处各写一份字段名。
func remoteNodesJSON() (map[string]any, error) {
	views := remoteNodeViews()
	cfg := loadRemoteConfig()
	tokenErr := error(nil)
	if _, err := remoteToken(); err != nil {
		tokenErr = err
	}
	reply := map[string]any{
		"nodes":        views,
		"total":        len(views),
		"max_nodes":    remoteMaxNodes,
		"enabled":      cfg.Enabled,
		"accept_exec":  cfg.AcceptExec,
		"token_ready":  tokenErr == nil,
		"max_conc":     remoteExecMaxConc,
		"max_seconds":  remoteMaxSec,
	}
	if tokenErr != nil {
		reply["token_error"] = tokenErr.Error()
	}
	return reply, nil
}

// apiRemoteNodes GET 节点列表。
func apiRemoteNodes(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	reply, err := remoteNodesJSON()
	if err != nil {
		cronJSONError(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(reply)
}

// apiRemoteNodeAdd POST 登记节点。令牌必填——没有令牌的节点无法调用需要鉴权的接口，
// 登记它只会得到一个永远探不通的条目。
func apiRemoteNodeAdd(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if err := remoteOutboundReady(); err != nil {
		cronJSONError(w, err)
		return
	}
	_ = r.ParseForm()
	name := strings.TrimSpace(r.Form.Get("name"))
	rawURL := strings.TrimSpace(r.Form.Get("url"))
	token := r.Form.Get("token")

	if err := validateRemoteNodeName(name); err != nil {
		cronJSONError(w, err)
		return
	}
	if err := validateRemoteNodeURL(rawURL); err != nil {
		cronJSONError(w, err)
		return
	}
	if len(token) < 16 {
		cronJSONError(w, errors.New("节点令牌至少 16 字节，且必须与对方 LIGHTPANEL_REMOTE_TOKEN 完全一致"))
		return
	}
	if len(token) > remoteMaxURLLen {
		cronJSONError(w, fmt.Errorf("节点令牌过长（上限 %d 字节）", remoteMaxURLLen))
		return
	}

	id := newRemoteNodeID()
	enc, err := encryptRemoteNodeToken(id, token)
	if err != nil {
		cronJSONError(w, err)
		return
	}

	remoteNodesMu.Lock()
	defer remoteNodesMu.Unlock()
	nodes := loadRemoteNodesLocked()
	if len(nodes) >= remoteMaxNodes {
		cronJSONError(w, fmt.Errorf("节点数量已达上限 %d", remoteMaxNodes))
		return
	}
	for _, n := range nodes {
		if n.Name == name {
			cronJSONError(w, fmt.Errorf("节点 %s 已存在", name))
			return
		}
	}
	remoteNodesData = append(nodes, models.RemoteNode{
		ID: id, Name: name, URL: strings.TrimRight(rawURL, "/"),
		TokenEnc: enc, CreatedAt: cronNow().Unix(),
	})
	if err := saveRemoteNodesLocked(); err != nil {
		cronJSONError(w, fmt.Errorf("保存失败: %v", err))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": id})
}

// apiRemoteNodeDel POST 删除节点。只删登记信息，不影响对方面板。
func apiRemoteNodeDel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	id := strings.TrimSpace(r.Form.Get("id"))
	if id == "" {
		cronJSONError(w, errors.New("缺少节点 ID"))
		return
	}
	remoteNodesMu.Lock()
	defer remoteNodesMu.Unlock()
	nodes := loadRemoteNodesLocked()
	kept := nodes[:0]
	found := false
	for _, n := range nodes {
		if n.ID == id {
			found = true
			continue
		}
		kept = append(kept, n)
	}
	if !found {
		cronJSONError(w, errors.New("节点不存在"))
		return
	}
	remoteNodesData = kept
	if err := saveRemoteNodesLocked(); err != nil {
		cronJSONError(w, fmt.Errorf("保存失败: %v", err))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}
