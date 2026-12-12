package handlers

import (
	"encoding/json"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// cgroup 根目录：v2 为统一层级，v1 各控制器分散在子目录，读取时按 v2 → v1 回退。
const cgroupRoot = "/sys/fs/cgroup"

// cgroupRootDir 允许用 LIGHTPANEL_CGROUP_ROOT 覆盖根目录。
// 仅为可测试性存在：Windows 开发机没有 cgroup，测试可指向临时目录构造真实文件布局。
func cgroupRootDir() string {
	if custom := os.Getenv("LIGHTPANEL_CGROUP_ROOT"); custom != "" {
		return strings.TrimRight(custom, "/")
	}
	return cgroupRoot
}

// cgroupUnlimited 是 cgroup v1 表示「不限制」的魔数（接近 int64 上限）。
// 超过该阈值一律视为不限，避免把 8 EiB 当成真实配额显示。
const cgroupUnlimited = uint64(1) << 60

// ContainerStats 是当前进程所在容器的真实资源视图。
//
// 面板原有指标读 /proc/meminfo 与 /proc/stat：在容器里这两处报告的是**宿主机**
// 数据（实测沙盒 /proc/meminfo 为 187.8 GiB，而 cgroup 限额只有 4.4 GiB），
// 因此另开一路从 cgroup 读取本容器的限额与用量。见规范 F3「文档与实现一致」。
type ContainerStats struct {
	Detected       bool    `json:"detected"`
	ID             string  `json:"id"`
	OS             string  `json:"os"`
	MemLimitBytes  uint64  `json:"mem_limit_bytes"`
	MemUsedBytes   uint64  `json:"mem_used_bytes"`
	MemPeakBytes   uint64  `json:"mem_peak_bytes"`
	MemUsedPercent int     `json:"mem_used_percent"`
	CPULimitCores  float64 `json:"cpu_limit_cores"`
	CPUUsedPercent int     `json:"cpu_used_percent"`
	PidsLimit      int64   `json:"pids_limit"`
	PidsCurrent    int64   `json:"pids_current"`
	SwapLimitBytes uint64  `json:"swap_limit_bytes"`
	SwapUsedBytes  uint64  `json:"swap_used_bytes"`
	DiskQuotaBytes uint64  `json:"disk_quota_bytes"`
	DiskDataBytes  int64   `json:"disk_data_bytes"`
}

var containerCPUPercent atomic.Int32

// startContainerCPUSampler 用 cgroup 的 CPU 累计时间做差分，估算本容器占用。
//
// 分母必须是 cgroup 配额而非宿主机核数：沙盒实测 /proc/stat 有 32 个 cpu 行、
// 而 cpu.max 只给 1.26 核，若沿用宿主机分母，容器打满时面板只会显示约 4%。
func startContainerCPUSampler() {
	go func() {
		previous, previousOK := containerCPUUsec()
		previousAt := time.Now()
		for {
			time.Sleep(2 * time.Second)
			current, currentOK := containerCPUUsec()
			now := time.Now()
			elapsed := now.Sub(previousAt).Microseconds()
			cores := containerCPULimitCores()
			if previousOK && currentOK && current >= previous && elapsed > 0 && cores > 0 {
				percent := float64(current-previous) / float64(elapsed) / cores * 100
				if percent < 0 {
					percent = 0
				}
				if percent > 100 {
					percent = 100
				}
				containerCPUPercent.Store(int32(percent))
			}
			previous, previousOK, previousAt = current, currentOK, now
		}
	}()
}

func init() { startContainerCPUSampler() }

func firstExisting(paths ...string) string {
	for _, path := range paths {
		if path == "" {
			continue
		}
		if _, err := os.Stat(path); err == nil {
			return path
		}
	}
	return ""
}

// parseCgroupUint 解析 cgroup 计数文件的内容。
// cgroup 用 "max" 表示不限制，此时 ok=false，调用方据此区分「不限」与「0」。
func parseCgroupUint(text string) (uint64, bool) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || trimmed == "max" {
		return 0, false
	}
	value, err := strconv.ParseUint(trimmed, 10, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

func readCgroupUint(path string) (uint64, bool) {
	if path == "" {
		return 0, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	return parseCgroupUint(string(raw))
}

// parseCPUMax 解析 cgroup v2 的 cpu.max（"<quota> <period>"，quota 可为 max）。
func parseCPUMax(text string) (float64, bool) {
	fields := strings.Fields(text)
	if len(fields) != 2 || fields[0] == "max" {
		return 0, false
	}
	quota, errQuota := strconv.ParseFloat(fields[0], 64)
	period, errPeriod := strconv.ParseFloat(fields[1], 64)
	if errQuota != nil || errPeriod != nil || period <= 0 {
		return 0, false
	}
	return quota / period, true
}

// parseCPUStatUsec 解析 CPU 累计用量并统一成微秒。
// v2 取 cpu.stat 里的 usage_usec；v1 取 cpuacct.usage（纳秒单值）。
func parseCPUStatUsec(text string, nanosecond bool) (uint64, bool) {
	if nanosecond {
		value, ok := parseCgroupUint(text)
		if !ok {
			return 0, false
		}
		return value / 1000, true
	}
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "usage_usec ") {
			continue
		}
		value, ok := parseCgroupUint(strings.TrimPrefix(line, "usage_usec "))
		if ok {
			return value, true
		}
	}
	return 0, false
}

func containerCPULimitCores() float64 {
	if raw, err := os.ReadFile(cgroupRootDir() + "/cpu.max"); err == nil {
		if cores, ok := parseCPUMax(string(raw)); ok {
			return cores
		}
	}
	quota, okQuota := readCgroupUint(cgroupRootDir() + "/cpu/cpu.cfs_quota_us")
	period, okPeriod := readCgroupUint(cgroupRootDir() + "/cpu/cpu.cfs_period_us")
	if okQuota && okPeriod && period > 0 {
		return float64(quota) / float64(period)
	}
	return 0
}

func containerCPUUsec() (uint64, bool) {
	root := cgroupRootDir()
	path := firstExisting(root+"/cpu.stat", root+"/cpuacct/cpuacct.usage")
	if path == "" {
		return 0, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	return parseCPUStatUsec(string(raw), strings.HasSuffix(path, "cpuacct.usage"))
}

func readOSName() string {
	raw, err := os.ReadFile("/etc/os-release")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(line, "PRETTY_NAME=") {
			return strings.Trim(strings.TrimPrefix(line, "PRETTY_NAME="), `"'`)
		}
	}
	return ""
}

func shortID(id string) string {
	if len(id) > 16 {
		return id[:12]
	}
	return id
}

// collectContainerStats 读取 cgroup 限额与用量。非容器环境（无 cgroup 限额）
// 返回 Detected=false，调用方应回退到宿主机指标，而不是显示 0。
func collectContainerStats() ContainerStats {
	stats := ContainerStats{CPUUsedPercent: int(containerCPUPercent.Load())}
	hostname, _ := os.Hostname()
	stats.ID = shortID(hostname)
	stats.OS = readOSName()

	if limit, ok := readCgroupUint(firstExisting(cgroupRootDir()+"/memory.max", cgroupRootDir()+"/memory/memory.limit_in_bytes")); ok && limit > 0 && limit < cgroupUnlimited {
		stats.MemLimitBytes = limit
	}
	if used, ok := readCgroupUint(firstExisting(cgroupRootDir()+"/memory.current", cgroupRootDir()+"/memory/memory.usage_in_bytes")); ok {
		stats.MemUsedBytes = used
	}
	if peak, ok := readCgroupUint(firstExisting(cgroupRootDir()+"/memory.peak", cgroupRootDir()+"/memory/memory.max_usage_in_bytes")); ok {
		stats.MemPeakBytes = peak
	}
	if stats.MemLimitBytes > 0 {
		percent := int(float64(stats.MemUsedBytes) / float64(stats.MemLimitBytes) * 100)
		if percent > 100 {
			percent = 100
		}
		stats.MemUsedPercent = percent
	}

	stats.CPULimitCores = containerCPULimitCores()

	if limit, ok := readCgroupUint(firstExisting(cgroupRootDir()+"/pids.max", cgroupRootDir()+"/pids/pids.max")); ok {
		stats.PidsLimit = int64(limit)
	}
	if current, ok := readCgroupUint(firstExisting(cgroupRootDir()+"/pids.current", cgroupRootDir()+"/pids/pids.current")); ok {
		stats.PidsCurrent = int64(current)
	}
	if limit, ok := readCgroupUint(cgroupRootDir() + "/memory.swap.max"); ok && limit < cgroupUnlimited {
		stats.SwapLimitBytes = limit
	}
	if used, ok := readCgroupUint(cgroupRootDir() + "/memory.swap.current"); ok {
		stats.SwapUsedBytes = used
	}

	stats.Detected = stats.MemLimitBytes > 0
	// 磁盘不受 cgroup 管，配额靠启动方注入，用量只统计面板数据目录（口径见 container_disk.go）。
	stats.DiskQuotaBytes = diskQuotaBytes()
	stats.DiskDataBytes = dataDirUsageBytes()
	return stats
}

// containerView 是模板用的派生视图：模板只做展示，格式化在此完成。
// 字段与 JSON 字段分开命名（PidsUsed / PidsLimitText），避免模板误区用「92 / 512」这类拼接串。
type containerView struct {
	Detected      bool
	ID            string
	OS            string
	MemPercent    int
	CPUPercent    int
	MemUsedText   string
	MemLimitText  string
	MemPeakText   string
	CPUCoresText  string
	PidsUsed      int64
	PidsLimitText string
	SwapUsedText  string
	SwapLimitText string
	DiskValueText string
	DiskNoteText  string
	DiskPercent   int
}

func buildContainerView() containerView {
	stats := collectContainerStats()
	view := containerView{
		Detected:   stats.Detected,
		ID:         stats.ID,
		OS:         stats.OS,
		MemPercent: stats.MemUsedPercent,
		CPUPercent: stats.CPUUsedPercent,
		PidsUsed:   stats.PidsCurrent,
	}
	view.MemUsedText = formatSize(int64(stats.MemUsedBytes))
	view.MemPeakText = formatSize(int64(stats.MemPeakBytes))
	view.MemLimitText = "不限"
	if stats.MemLimitBytes > 0 {
		view.MemLimitText = formatSize(int64(stats.MemLimitBytes))
	}
	view.CPUCoresText = "不限"
	if stats.CPULimitCores > 0 {
		view.CPUCoresText = strconv.FormatFloat(stats.CPULimitCores, 'f', 2, 64)
	}
	view.PidsLimitText = "不限"
	if stats.PidsLimit > 0 {
		view.PidsLimitText = strconv.FormatInt(stats.PidsLimit, 10)
	}
	view.SwapUsedText = formatSize(int64(stats.SwapUsedBytes))
	view.SwapLimitText = "不限"
	if stats.SwapLimitBytes > 0 {
		view.SwapLimitText = formatSize(int64(stats.SwapLimitBytes))
	}
	view.DiskValueText, view.DiskNoteText, view.DiskPercent = diskView(stats.DiskQuotaBytes, stats.DiskDataBytes)
	return view
}

func apiContainer(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(collectContainerStats())
}
