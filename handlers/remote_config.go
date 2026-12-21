package handlers

// 节点互联 + 远程执行（C3，alt.33）。
//
// 现实前提：当前只有一台 Altare 面板，"多机任务分发"没有第二个节点可用。
// 所以本模块按"能力就位、默认关闭"实现——把接口与鉴权先做对，等真有第二台机器
// 时不必再改代码；同时把两个风险面拆成两个独立开关，避免"开了节点列表就顺手能执行命令"。
//
// 三个开关/凭据，缺一不可，各自管一件事：
//   remote.json.enabled      —— 允许本面板探活/派发到其他节点（出站）
//   remote.json.accept_exec  —— 允许其他节点在本面板执行命令（入站）
//   LIGHTPANEL_REMOTE_TOKEN  —— 节点间共享令牌（环境变量，绝不落盘、绝不进任务环境）
//
// 为什么令牌走环境变量而不是界面输入：
// 面板的 data/ 目录有定时备份（一次 119 MB），写进配置文件等于把跨机凭据
// 复制进每一份备份包；而 secrets.json 的解密又依赖另一个环境变量。
// 节点令牌的作用域只有一个接口，放在环境变量里最简单，也最容易轮换。
//
// 出站 URL 受 remoteClient() 的既有策略约束：只允许公共网络的 HTTP/HTTPS，
// 拒绝私网/回环/100.64.0.0/10。这条与"内网互联"天然冲突，是有意保留的：
// 面板已通过公网隧道对外，出站同样不得被用作打内网的跳板。

import (
	"crypto/subtle"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"lightpanel/config"
	"lightpanel/models"
)

const (
	// remoteTokenEnv 是节点间共享令牌。与主密钥同一条纪律：不落盘、不进命令行。
	remoteTokenEnv = "LIGHTPANEL_REMOTE_TOKEN"

	remoteMaxNodes     = 20             // 节点总数上限
	remoteMaxNameLen   = 40             // 节点显示名上限
	remoteMaxURLLen    = 512            // 节点 URL 上限
	remoteExecCmdMax   = 8192           // 单次远程命令长度上限
	remoteExecMaxOut   = 64 * 1024      // 输出封顶（与 cron 日志同一量级）
	remoteExecMaxConc  = 3              // 同时在跑的远程执行数，防把面板 CPU 打满
	remoteAuditKeep    = 100            // 审计记录保留条数
	remoteProbeTimeout = 10 * time.Second
	remoteFailWindow   = time.Minute    // 令牌失败的统计窗口
	remoteFailLimit    = 10             // 窗口内超过这个次数就拒绝（防爆破）
	remoteDefaultSec   = 30             // 未指定超时时的默认秒数
	remoteMaxSec       = 600            // 超时硬上限：远程执行不该变成常驻任务
)

// remoteConfigPath / remoteAuditPath 都用函数而不是 config 包常量：
// 测试需要把它们指到 t.TempDir()，常量会被测试进程改坏。
func remoteConfigPath() string { return config.ConfigDir + "/remote.json" }
func remoteAuditPath() string  { return config.ConfigDir + "/remote_audit.json" }
func remoteNodesPath() string  { return config.ConfigDir + "/remote_nodes.json" }

// loadRemoteConfig 读开关；文件缺失即默认（两项都关）。
func loadRemoteConfig() models.RemoteConfig {
	var cfg models.RemoteConfig
	_ = LoadJSON(remoteConfigPath(), &cfg)
	return cfg
}

func saveRemoteConfig(cfg models.RemoteConfig) error {
	return WriteJSON(remoteConfigPath(), cfg)
}

// remoteToken 读取节点令牌。短于 16 字节直接判定不可用：
// 一个 4 位数的"令牌"面对公网探测等于没有，宁可拒绝启用。
func remoteToken() (string, error) {
	raw := os.Getenv(remoteTokenEnv)
	if raw == "" {
		return "", errors.New("未配置 " + remoteTokenEnv + "，节点互联与远程执行不可用")
	}
	if len(raw) < 16 {
		return "", errors.New(remoteTokenEnv + " 长度不足 16 字节，请生成足够随机的令牌")
	}
	return raw, nil
}

// remoteTokenReady 给设置页用的布尔状态：不返回令牌本身。
func remoteTokenReady() bool {
	_, err := remoteToken()
	return err == nil
}

// remoteInboundReady 是入站执行的完整前置：开关 + 令牌。
// 返回错误时 HTTP 层给 403，文案直接可读。
func remoteInboundReady() error {
	cfg := loadRemoteConfig()
	if !cfg.Enabled {
		return errors.New("节点互联未启用（系统设置 → 节点互联）")
	}
	if !cfg.AcceptExec {
		return errors.New("本面板未开启「接受远程执行」")
	}
	if _, err := remoteToken(); err != nil {
		return err
	}
	return nil
}

// remoteOutboundReady 是出站的完整前置：只需 enabled + 令牌（探活本身也要令牌）。
func remoteOutboundReady() error {
	cfg := loadRemoteConfig()
	if !cfg.Enabled {
		return errors.New("节点互联未启用（系统设置 → 节点互联）")
	}
	if _, err := remoteToken(); err != nil {
		return err
	}
	return nil
}

var (
	remoteAuthMu   sync.Mutex
	remoteFailAt   []time.Time
	remoteExecBusy int
)

// remoteAuthAllowed 是令牌校验前的节流：同一窗口内失败超过 remoteFailLimit 次
// 就暂时拒绝，避免公网入口被逐次尝试。成功一次即清零——正常节点不会被自己绊住。
func remoteAuthAllowed() bool {
	remoteAuthMu.Lock()
	defer remoteAuthMu.Unlock()
	cutoff := time.Now().Add(-remoteFailWindow)
	kept := remoteFailAt[:0]
	for _, at := range remoteFailAt {
		if at.After(cutoff) {
			kept = append(kept, at)
		}
	}
	remoteFailAt = kept
	return len(remoteFailAt) < remoteFailLimit
}

func remoteAuthFailed() {
	remoteAuthMu.Lock()
	defer remoteAuthMu.Unlock()
	remoteFailAt = append(remoteFailAt, time.Now())
}

func remoteAuthSucceeded() {
	remoteAuthMu.Lock()
	defer remoteAuthMu.Unlock()
	remoteFailAt = nil
}

// resetRemoteAuthState 仅用于测试：清掉节流计数与并发占位。
func resetRemoteAuthState() {
	remoteAuthMu.Lock()
	defer remoteAuthMu.Unlock()
	remoteFailAt = nil
	remoteExecBusy = 0
}

// claimRemoteExec / releaseRemoteExec 限制同时在跑的远程执行数量。
// 远程执行复用 shellCommand（超时杀整组），但若无并发上限，
// 一条 `yes` 之类的命令就能把容器 CPU 配额吃满，面板自己也受影响。
func claimRemoteExec() bool {
	remoteAuthMu.Lock()
	defer remoteAuthMu.Unlock()
	if remoteExecBusy >= remoteExecMaxConc {
		return false
	}
	remoteExecBusy++
	return true
}

func releaseRemoteExec() {
	remoteAuthMu.Lock()
	defer remoteAuthMu.Unlock()
	if remoteExecBusy > 0 {
		remoteExecBusy--
	}
}

// checkRemoteToken 用常量时间比较校验节点令牌。
// 非常量时间比较会让"第几个字符开始不对"变成可测的时序差异。
func checkRemoteToken(got string) bool {
	want, err := remoteToken()
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(want), []byte(got)) == 1
}

// remoteExecSeconds 解析调用方给的超时：缺失给默认，越界夹到硬上限。
func remoteExecSeconds(raw string) int {
	v, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || v <= 0 {
		return remoteDefaultSec
	}
	if v > remoteMaxSec {
		return remoteMaxSec
	}
	return v
}

// validateRemoteNodeName 校验节点显示名。允许中文，禁止控制字符——
// 名字会进审计日志与页面，控制字符会让日志行断裂。
func validateRemoteNodeName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" || len([]rune(name)) > remoteMaxNameLen {
		return errors.New("节点名必须为 1-" + strconv.Itoa(remoteMaxNameLen) + " 个字符")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return errors.New("节点名包含控制字符")
		}
	}
	return nil
}
