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
