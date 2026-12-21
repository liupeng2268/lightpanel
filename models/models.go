package models

import (
	"sync"
	"time"
)

type Project struct {
	Name       string `json:"-"`
	Path       string `json:"path"`
	Cmd        string `json:"cmd"`
	SetupCmd   string `json:"setup_cmd,omitempty"`
	WorkDir    string `json:"work_dir,omitempty"`
	PackageURL string `json:"package_url,omitempty"`
	SourceURL  string `json:"source_url,omitempty"`
	URL        string `json:"url,omitempty"`
	Port       int    `json:"port,omitempty"`
	AutoStart  bool   `json:"auto_start"`
	Status     string `json:"status"`
	PID        int    `json:"pid"`
	Created    string `json:"created"`
	Version    string `json:"version,omitempty"`
	Icon       string `json:"icon,omitempty"`
}

type StoreSource struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

type StoreApp struct {
	Name        string `json:"name"`
	Desc        string `json:"desc"`
	Icon        string `json:"icon"`
	URL         string `json:"url"`
	Cmd         string `json:"cmd"`
	SetupCmd    string `json:"setup_cmd,omitempty"`
	WorkDir     string `json:"work_dir,omitempty"`
	Author      string `json:"author"`
	Version     string `json:"version,omitempty"`
	AutoExtract bool   `json:"auto_extract,omitempty"`
	MakeExec    bool   `json:"make_exec,omitempty"`
	AskParams   bool   `json:"ask_params,omitempty"`
	ParamsHint  string `json:"params_hint,omitempty"`
	Port        int    `json:"port,omitempty"`
}

type StoreManifest struct {
	SchemaVersion int        `json:"schema_version"`
	SourceName    string     `json:"source_name"`
	Maintainer    string     `json:"maintainer,omitempty"`
	Apps          []StoreApp `json:"apps"`
}

type UserConfig struct {
	MustChangePassword bool   `json:"must_change_password,omitempty"`
	Username           string `json:"username"`
	Password           string `json:"password"`
}

type BgConfig struct {
	Type string `json:"type"`
	URL  string `json:"url"`
}

// ProcInfo 同时供模板渲染（/system 首屏）与 JSON 轮询（/api/system）使用，
// 故带 json 标签：前端按小写键名取值，避免出现 "RssBytes" 这类 Go 风格键。
type ProcInfo struct {
	PID  int32   `json:"pid"`
	Name string  `json:"name"`
	Cpu  float64 `json:"cpu"`
	// Mem 是占容器内存限额的百分比（容器视图口径），-1 表示算不出。
	// 之前用 gopsutil 的 MemoryPercent() 会拿宿主机 MemTotal 当分母，
	// 容器里最大进程也只显示 0.04%，等于没有信息量。
	Mem float64 `json:"mem_percent"`
	// RssBytes 是常驻内存绝对值，前端按限额换算比例时用它而不是 Mem。
	RssBytes uint64 `json:"rss_bytes"`
	// MemText 是「绝对值（占比）」的成品文案，由 Go 侧生成，前端只赋值。
	MemText string `json:"mem_text"`
	Owner   string `json:"owner"`
}

type DownloadTask struct {
	mu          sync.Mutex
	ID          string    `json:"id"`
	Name        string    `json:"name"`
	URL         string    `json:"url"`
	Size        int64     `json:"size"`
	Downloaded  int64     `json:"downloaded"`
	Status      string    `json:"status"`
	Progress    int       `json:"progress"`
	Cmd         string    `json:"cmd"`
	Version     string    `json:"version"`
	SetupCmd    string    `json:"setup_cmd"`
	WorkDir     string    `json:"work_dir"`
	Icon        string    `json:"icon"`
	Last        time.Time `json:"-"`
	AutoExtract bool      `json:"auto_extract"`
	MakeExec    bool      `json:"make_exec"`
	Port        int       `json:"port"`
	Message     string    `json:"message"`
}

func (t *DownloadTask) SetStatus(s string) {
	t.mu.Lock()
	t.Status = s
	t.Last = time.Now()
	t.mu.Unlock()
}

func (t *DownloadTask) GetStatus() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.Status
}

func (t *DownloadTask) IsDownloading() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.Status == "downloading"
}

func (t *DownloadTask) Snapshot() DownloadTask {
	t.mu.Lock()
	defer t.mu.Unlock()
	return DownloadTask{
		Message: t.Message, Version: t.Version, SetupCmd: t.SetupCmd, WorkDir: t.WorkDir, Icon: t.Icon, AutoExtract: t.AutoExtract, MakeExec: t.MakeExec, Port: t.Port,
		ID:         t.ID,
		Name:       t.Name,
		URL:        t.URL,
		Size:       t.Size,
		Downloaded: t.Downloaded,
		Status:     t.Status,
		Progress:   t.Progress,
		Cmd:        t.Cmd,
		Last:       t.Last,
	}
}

func (t *DownloadTask) UpdateProgress(downloaded int64, size int64, progress int) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.Downloaded = downloaded
	if size > 0 {
		t.Size = size
	}
	t.Progress = progress
	t.Last = time.Now()
}

func (t *DownloadTask) UpdateSize(size int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.Size = size
}

func (t *DownloadTask) GetSize() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.Size
}

func (t *DownloadTask) GetDownloaded() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.Downloaded
}

func (t *DownloadTask) GetProgress() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.Progress
}

type DownloadHistory struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	URL        string    `json:"url"`
	Cmd        string    `json:"cmd,omitempty"`
	Version    string    `json:"version,omitempty"`
	Status     string    `json:"status"`
	Size       int64     `json:"size"`
	Downloaded int64     `json:"downloaded"`
	Progress   int       `json:"progress"`
	Installed  bool      `json:"installed"`
	Timestamp  time.Time `json:"timestamp"`
}

func (t *DownloadTask) SetMessage(message string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.Message = message
}

// TerminalConfig 是内置终端的开关与限额配置。默认关闭：终端是高风险能力
//（容器内任意命令执行），必须用户显式开启。
type TerminalConfig struct {
	Enabled        bool `json:"enabled"`
	IdleTimeoutSec int  `json:"idle_timeout_sec"`
	MaxOutputBytes int  `json:"max_output_bytes"`
}

// CronTask 是定时任务的定义。调度在面板进程内完成（不依赖 crond/systemd：
// 受限沙盒 proot 下没有这些守护），任务表落盘以便重启后恢复。
type CronTask struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Schedule   string `json:"schedule"` // 标准 5 段 cron：分 时 日 月 周
	Command    string `json:"command"`
	TimeoutSec int    `json:"timeout_sec"`
	Enabled    bool   `json:"enabled"`
	CreatedAt  int64  `json:"created_at"`
	UpdatedAt  int64  `json:"updated_at"`

	// 以下为最近一次执行结果，由调度器维护；NextRunAt 为下次触发时刻（unix 秒）。
	LastRunAt  int64  `json:"last_run_at,omitempty"`
	LastStatus string `json:"last_status,omitempty"` // 成功 / 失败 / 运行中
	LastExit   int    `json:"last_exit,omitempty"`
	LastDurSec int64  `json:"last_dur_sec,omitempty"`
	NextRunAt  int64  `json:"next_run_at,omitempty"`

	// 通知规则（T2）：NotifyOn 0=从不 1=失败时 2=成功时 3=都通知；默认 0（从不打扰）。
	// FailNotify=连续失败 N 次才告警（1=首次失败即告警）；ConsecFails 由调度器维护。
	// LastNotifiedAt 用于冷却（同任务同渠道 notifyCooldown 秒内不重复发送）。
	NotifyOn       int   `json:"notify_on,omitempty"`
	FailNotify     int   `json:"fail_notify,omitempty"`
	ConsecFails    int   `json:"consec_fails,omitempty"`
	LastNotifiedAt int64 `json:"last_notified_at,omitempty"`
}

// CronRun 是单次执行的日志摘要，供页面展示与日志抽屉。
type CronRun struct {
	TaskID    string `json:"task_id"`
	TaskName  string `json:"task_name"`
	StartedAt int64  `json:"started_at"`
	Duration  int64  `json:"duration_sec"`
	ExitCode  int    `json:"exit_code"`
	Status    string `json:"status"`
	Output    string `json:"output"`
	Truncated bool   `json:"truncated"`
}

// SecretEntry 是一条加密保存的键值（T3 密钥管理）。
// Cipher 是 base64(nonce||AES-256-GCM 密文)，AAD 绑定 Name——
// 把 A 的密文挪到 B 名下必然解密失败。**结构体里没有明文字段**，
// 明文只在执行瞬间存在于内存中。
type SecretEntry struct {
	Name      string `json:"name"`
	Cipher    string `json:"cipher"`
	UpdatedAt int64  `json:"updated_at"`
}

// SecretStore 是密钥表落盘结构。KeyFingerprint 是加密时所用主密钥的指纹，
// 用来识别"换过密钥"——指纹不符时全部密文都解不开，必须明确报错而非静默注入空值。
type SecretStore struct {
	KeyFingerprint string        `json:"key_fingerprint"`
	Items          []SecretEntry `json:"items"`
}

// RemoteConfig 是「节点互联 + 远程执行」（C3）的开关。默认全关：
// 这两个开关分别对应两个不同风险面，必须分开——
//   Enabled    允许本面板主动探活/派发到别的节点（出站）；
//   AcceptExec 允许别的节点在本面板执行命令（入站，等于对外开放命令执行）。
// 入站还额外要求环境变量 LIGHTPANEL_REMOTE_TOKEN 存在，两者缺一不生效。
type RemoteConfig struct {
	Enabled    bool `json:"enabled"`
	AcceptExec bool `json:"accept_exec"`
}

// RemoteNode 是登记的一个远端面板。TokenEnc 用 T3 的 AES-256-GCM 加密落盘
// （AAD 绑定 "node:"+ID），明文只在调用那一瞬间存在于内存——与通知渠道同一条边界。
// Last* 字段是探活结果，由探活接口维护，不作为可信状态展示。
type RemoteNode struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	URL       string `json:"url"`
	TokenEnc  string `json:"token_enc,omitempty"`
	CreatedAt int64  `json:"created_at"`

	LastProbeAt  int64  `json:"last_probe_at,omitempty"`
	LastProbeOK  bool   `json:"last_probe_ok,omitempty"`
	LastProbeMsg string `json:"last_probe_msg,omitempty"`
	LastVersion  string `json:"last_version,omitempty"`
}

// RemoteNodeStore 是节点登记表。
type RemoteNodeStore struct {
	Nodes []RemoteNode `json:"nodes"`
}

// RemoteAudit 是一次远程执行的审计记录（入站与出站共用同一结构）。
// Command 存的是脱敏后的命令文本：命令里可能带凭据，审计文件不是明文仓库。
type RemoteAudit struct {
	At      int64  `json:"at"`
	Dir     string `json:"dir"` // inbound = 被别的节点调用；outbound = 本面板派发
	Source  string `json:"source"`
	Node    string `json:"node,omitempty"`
	Command string `json:"command"`
	Status  string `json:"status"`
	Exit    int    `json:"exit"`
	DurMs   int64  `json:"dur_ms"`
	Trunc   bool   `json:"trunc"`
}
