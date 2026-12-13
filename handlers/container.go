package handlers

import (
	"encoding/json"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

// cgroup 根目录的定位、可信度校验与注入读取见 container_probe.go。
// 这里只负责把读到的数据算成面板要展示的口径。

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
	MemUsedPercent float64 `json:"mem_used_percent"`
	// 内存构成：memory.current 是「匿名内存 + 页缓存 + 内核对象」之和。
	// 只报总量会被读成「进程吃了 301 MB」，实际进程只占 anon，
	// file 是内核替文件留的缓存、内存吃紧时自动回收，不是泄漏。
	MemAnonBytes   uint64 `json:"mem_anon_bytes"`
	MemFileBytes   uint64 `json:"mem_file_bytes"`
	MemKernelBytes uint64 `json:"mem_kernel_bytes"`
	// MemSplitNote 是派生好的「进程 / 缓存 / 内核」三段文案，前端轮询直接赋值。
	MemSplitNote string `json:"mem_split_note"`
	CPULimitCores  float64 `json:"cpu_limit_cores"`
	CPUUsedPercent float64 `json:"cpu_used_percent"`
	PidsLimit      int64   `json:"pids_limit"`
	PidsCurrent    int64   `json:"pids_current"`
	SwapLimitBytes uint64  `json:"swap_limit_bytes"`
	SwapUsedBytes  uint64  `json:"swap_used_bytes"`
	SwapPeakBytes  uint64  `json:"swap_peak_bytes"`
	DiskQuotaBytes uint64  `json:"disk_quota_bytes"`
	DiskDataBytes  int64   `json:"disk_data_bytes"`
	// 内存压力与换页受害程度（见 container_pressure.go）。
	// 目标环境是受限沙盒，Swap 无上限、占比算不出来，这两项才是有效观测点。
	// PSI 缺失时 PressureSomePercent 为 pressureUnknown，界面显示占位符。
	PressureSomePercent float64 `json:"pressure_some_percent"`
	PressureFullPercent float64 `json:"pressure_full_percent"`
	OOMKillCount        int64   `json:"oom_kill_count"`
	RefaultAnonCount    uint64  `json:"workingset_refault_anon"`
	// LimitSource 标明限额来源：env（启动方注入）/ cgroup（内核探测）/ 空（未取得）。
	// 探测不可信或读不到时一律回落注入，面板据此在界面上标注口径。
	LimitSource string `json:"limit_source"`
	// 以下三项是派生好的展示文案，供前端 5 秒轮询直接赋值。
	// 放在接口里是为了让「磁盘三档降级」的文案只有 Go 一处实现，避免 JS 与模板各写一份后漂移。
	SourceNote string `json:"source_note"`
	// DiskUsedPercent 为磁盘占比，口径随降级档位变化（注入配额 / 整盘 / 面板数据）。
	// -1 表示无法计算：既无注入配额，statfs 也不可信，界面显示占位符而不是 0%。
	DiskUsedPercent float64 `json:"disk_used_percent"`
	DiskNoteText    string  `json:"disk_note_text"`
}

// containerCPUPercent 存 math.Float64bits：两位小数需要保留采样值的小数部分。
var containerCPUPercent atomic.Uint64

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
				containerCPUPercent.Store(math.Float64bits(roundPercent(percent)))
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
	dir := pickCgroupDir()
	if raw, err := os.ReadFile(filepath.Join(dir, "cpu.max")); err == nil {
		if cores, ok := parseCPUMax(string(raw)); ok {
			return cores
		}
	}
	quota, okQuota := readCgroupUint(cgroupV1File([]string{"cpu,cpuacct", "cpu"}, "cpu.cfs_quota_us"))
	period, okPeriod := readCgroupUint(cgroupV1File([]string{"cpu,cpuacct", "cpu"}, "cpu.cfs_period_us"))
	if okQuota && okPeriod && period > 0 {
		return float64(quota) / float64(period)
	}
	return 0
}

func containerCPUUsec() (uint64, bool) {
	dir := pickCgroupDir()
	path := firstExisting(filepath.Join(dir, "cpu.stat"), cgroupV1File([]string{"cpu,cpuacct", "cpuacct"}, "cpuacct.usage"))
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

// collectContainerStats 读取 cgroup 限额与用量，并叠加注入兜底。
//
// 非容器环境返回 Detected=false，调用方应回退到宿主机指标，而不是显示 0。
// 判定不只看内存：不少平台限 CPU 不限内存（memory.max 为 "max"），
// 只认内存会让配额、上限明明读得到、整块容器视图却不显示。
func collectContainerStats() ContainerStats {
	stats := ContainerStats{
		CPUUsedPercent: math.Float64frombits(containerCPUPercent.Load()),
		// 压力占比先置为未知：hostLeak 或读不到 PSI 时保持该值，界面渲染占位符。
		PressureSomePercent: pressureUnknown,
		PressureFullPercent: pressureUnknown,
	}
	hostname, _ := os.Hostname()
	stats.ID = shortID(hostname)
	stats.OS = readOSName()

	dir := pickCgroupDir()
	hostMem := hostMemTotalBytes()

	memLimit, memLimitOK := readCgroupUint(firstExisting(
		filepath.Join(dir, "memory.max"),
		cgroupV1File([]string{"memory"}, "memory.limit_in_bytes"),
	))
	// hostLeak：读到了宿主自身 cgroup（限额≈宿主内存总量）。此时限额、用量、
	// swap、pids 全是宿主口径，一律丢弃，交给注入通道兜底，绝不显示假数字。
	hostLeak := memLimitOK && memLimit > 0 && memLimit < cgroupUnlimited && limitMatchesHostMemory(memLimit, hostMem)

	if memLimitOK && memLimit > 0 && memLimit < cgroupUnlimited && !hostLeak {
		stats.MemLimitBytes = memLimit
		stats.LimitSource = "cgroup"
	}
	if !hostLeak {
		if used, ok := readCgroupUint(firstExisting(
			filepath.Join(dir, "memory.current"),
			cgroupV1File([]string{"memory"}, "memory.usage_in_bytes"),
		)); ok {
			stats.MemUsedBytes = used
		}
		if peak, ok := readCgroupUint(firstExisting(
			filepath.Join(dir, "memory.peak"),
			cgroupV1File([]string{"memory"}, "memory.max_usage_in_bytes"),
		)); ok {
			stats.MemPeakBytes = peak
		}
		// 构成必须与 memory.current 同源同目录：hostLeak 时读到的会是宿主内存构成。
		if raw, err := os.ReadFile(filepath.Join(dir, "memory.stat")); err == nil {
			if breakdown := parseMemoryBreakdown(string(raw)); breakdown.ok {
				stats.MemAnonBytes = breakdown.anon
				stats.MemFileBytes = breakdown.file
				stats.MemKernelBytes = breakdown.kernel
				stats.MemSplitNote = memSplitNote(breakdown)
			}
		}
		if limit, ok := readCgroupUint(firstExisting(
			filepath.Join(dir, "pids.max"),
			cgroupV1File([]string{"pids"}, "pids.max"),
		)); ok && limit < cgroupUnlimited {
			stats.PidsLimit = int64(limit)
		}
		if current, ok := readCgroupUint(firstExisting(
			filepath.Join(dir, "pids.current"),
			cgroupV1File([]string{"pids"}, "pids.current"),
		)); ok {
			stats.PidsCurrent = int64(current)
		}
		if limit, ok := readCgroupUint(filepath.Join(dir, "memory.swap.max")); ok && limit < cgroupUnlimited {
			stats.SwapLimitBytes = limit
		}
		if used, ok := readCgroupUint(filepath.Join(dir, "memory.swap.current")); ok {
			stats.SwapUsedBytes = used
		}
		if peak, ok := readCgroupUint(filepath.Join(dir, "memory.swap.peak")); ok {
			stats.SwapPeakBytes = peak
		}
		// 压力信号同样走可信度校验后的目录：hostLeak 时读到的是宿主数据，必须一并丢弃。
		pressure := collectMemoryPressure(dir)
		stats.PressureSomePercent = pressure.somePercent
		stats.PressureFullPercent = pressure.fullPercent
		stats.OOMKillCount = pressure.oomKills
		stats.RefaultAnonCount = pressure.refaultAnon
	}

	stats.CPULimitCores = containerCPULimitCores()

	// 注入优先。这是对「无法用 Docker 的受限沙盒」唯一可靠的兜底：
	// 每个平台 cgroup 形态都不同，内核探测必然有盲区（见 container_probe.go 文件头）。
	if injected := readEnvUint64(memLimitEnv); injected > 0 {
		stats.MemLimitBytes = injected
		stats.LimitSource = "env"
		if hostLeak {
			stats.MemUsedBytes, stats.MemPeakBytes = 0, 0
		}
	}
	if injected := readEnvFloat(cpuCoresEnv); injected > 0 {
		stats.CPULimitCores = injected
		if stats.LimitSource == "" {
			stats.LimitSource = "env"
		}
	}

	if stats.MemLimitBytes > 0 {
		percent := float64(stats.MemUsedBytes) / float64(stats.MemLimitBytes) * 100
		if percent > 100 {
			percent = 100
		}
		stats.MemUsedPercent = roundPercent(percent)
	}

	stats.Detected = stats.MemLimitBytes > 0 ||
		(stats.CPULimitCores > 0 && stats.CPULimitCores < float64(visibleCPUCount())*0.9) ||
		stats.LimitSource == "env"

	// 磁盘不受 cgroup 管，配额靠启动方注入，用量只统计面板数据目录（口径见 container_disk.go）。
	stats.DiskQuotaBytes = diskQuotaBytes()
	stats.DiskDataBytes = dataDirUsageBytes()
	stats.DiskNoteText, stats.DiskUsedPercent = diskView(stats.DiskQuotaBytes, stats.DiskDataBytes)
	if stats.LimitSource == "env" {
		stats.SourceNote = "限额由启动参数注入"
	}
	return stats
}

// containerView 是模板用的派生视图：模板只做展示，格式化在此完成。
// 字段与 JSON 字段分开命名（PidsUsed / PidsLimitText），避免模板误区用「92 / 512」这类拼接串。
type containerView struct {
	Detected        bool
	ID              string
	OS              string
	MemPercent      float64
	CPUPercent      float64
	MemUsedText     string
	MemLimitText    string
	MemPeakText     string
	// MemSplitNote 说明「进程 / 缓存 / 内核」的构成；为空表示 cgroup 未提供 memory.stat。
	MemSplitNote string
	CPUCoresText    string
	PidsUsed        int64
	PidsLimitText   string
	SwapUsedText    string
	SwapLimitText   string
	SwapPeakText    string
	DiskNoteText    string
	DiskUsedPercent float64
	// PressurePercent 为 PSI some avg10 百分比（两位小数），pressureUnknown(-1) 表示不可用。
	PressurePercent  float64
	PressureNoteText string
	// SourceNote 标注限额来源，仅在来自启动参数注入时非空——
	// 探测值不标注，避免界面上多一行无信息量的说明。
	SourceNote string
}

func buildContainerView() containerView {
	return containerViewFromStats(collectContainerStats())
}

// containerViewFromStats 从已采集的统计构造视图：拆出来是为了让模板渲染逻辑可测，
// 也避免采集（含磁盘 WalkDir）在同一个请求里跑两遍。
func containerViewFromStats(stats ContainerStats) containerView {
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
	view.MemSplitNote = stats.MemSplitNote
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
	view.SwapPeakText = formatSize(int64(stats.SwapPeakBytes))
	view.PressurePercent = stats.PressureSomePercent
	view.PressureNoteText = pressureNote(stats)
	view.DiskNoteText = stats.DiskNoteText
	view.DiskUsedPercent = stats.DiskUsedPercent
	view.SourceNote = stats.SourceNote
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

// memoryBreakdown 是 cgroup v2 memory.stat 的三段构成。
// 判读要点：anon 才是进程真正占用的内存，file 是可回收的页缓存，
// kernel 是内核对象（含 slab）。面板只报 memory.current 时，
// 用户会把「301 MB」全部算到进程头上，因此需要把这三段分开说。
type memoryBreakdown struct {
	anon, file, kernel uint64
	ok                 bool
}

// parseMemoryBreakdown 解析 memory.stat 的 anon / file / kernel 三项。
// 任一缺失即判为不可用：只显示部分构成（甚至显示 0）比不显示更误导。
func parseMemoryBreakdown(text string) memoryBreakdown {
	anon, okAnon := parseKeyValueCount(text, "anon")
	file, okFile := parseKeyValueCount(text, "file")
	kernel, okKernel := parseKeyValueCount(text, "kernel")
	if !okAnon || !okFile || !okKernel {
		return memoryBreakdown{}
	}
	return memoryBreakdown{anon: anon, file: file, kernel: kernel, ok: true}
}

// memSplitNote 生成「进程 / 缓存 / 内核」文案。文案只在 Go 侧生成一次，
// 模板与 5 秒轮询共用同一串，避免两处各写一份措辞后漂移。
func memSplitNote(b memoryBreakdown) string {
	if !b.ok {
		return ""
	}
	return "进程 " + formatSize(int64(b.anon)) +
		" · 缓存 " + formatSize(int64(b.file)) +
		" · 内核 " + formatSize(int64(b.kernel))
}
