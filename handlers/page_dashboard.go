package handlers

import (
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shirou/gopsutil/v3/cpu"
	"github.com/shirou/gopsutil/v3/disk"
	"github.com/shirou/gopsutil/v3/host"
	"github.com/shirou/gopsutil/v3/mem"
	"github.com/shirou/gopsutil/v3/process"

	"lightpanel/config"
	"lightpanel/models"
)

// cpuPercent 存 math.Float64bits：百分比要两位小数，int32 截断会丢精度。
var cpuPercent atomic.Uint64

func init() {
	go func() {
		for {
			val, err := cpu.Percent(time.Second, false)
			if err == nil && len(val) > 0 {
				cpuPercent.Store(math.Float64bits(val[0]))
			}
		}
	}()
}

func getCpuPercent() float64 { return roundPercent(math.Float64frombits(cpuPercent.Load())) }

// autoStartApps 在进程启动时拉起所有标记自启的应用。
//
// launchApp 有两种成功形态：真正拉起新进程（返回 true，PID 为新进程），
// 或仅认领到已在运行的外部进程（返回 false，但 checkAppStatus 已回填 PID）。
// 两者都会改写 app 的 PID/Cmd/Status，必须写回 apps.json —— 否则磁盘配置长期停在
// 「已停止 / pid=0」，只有 UI 因每次请求都实时重认领才显示正常，形成状态双写不一致。
func autoStartApps() {
	appOpMu.Lock()
	defer appOpMu.Unlock()
	apps, err := loadAppsStrict()
	if err != nil {
		return
	}
	dirty := false
	for name, app := range apps {
		if !app.AutoStart {
			continue
		}
		prevCmd := app.Cmd
		if launchApp(name, &app) {
			log.Printf("[auto-start] 已启动: %s", name)
		}
		// 回写条件：认领或拉起成功（PID>0），或自动探测出了启动命令。
		// 启动失败且无变化时不写，避免无意义地重写配置文件。
		if app.PID > 0 || app.Cmd != prevCmd {
			apps[name] = app
			dirty = true
		}
	}
	if dirty {
		if err := WriteJSON(config.ConfigApps, apps); err != nil {
			log.Printf("[auto-start] 回写应用状态失败: %v", err)
		}
	}
}

type FailInfo struct {
	Name  string
	Log   string
	Deps  []string
	Count int
}

var depPatterns = map[string][]string{
	"libssl":     {"libssl.so", "libcrypto.so"},
	"libcurl":    {"libcurl.so"},
	"libstdc++":  {"libstdc++.so", "GLIBCXX"},
	"glibc":      {"GLIBC_", "libc.so"},
	"node":       {"node: not found", "command not found: node"},
	"python":     {"python: not found", "python3: not found"},
	"java":       {"java: not found", "JAVA_HOME"},
	"npm":        {"npm: not found"},
	"docker":     {"docker: not found", "Cannot connect to Docker"},
	"permission": {"permission denied", "EACCES"},
}

func detectDeps(logContent string) []string {
	var deps []string
	for dep, patterns := range depPatterns {
		for _, p := range patterns {
			if strings.Contains(logContent, p) {
				deps = append(deps, dep)
				break
			}
		}
	}
	return deps
}

var failInfoCache struct {
	info *FailInfo
	ts   time.Time
	mu   sync.Mutex
}

func getFailInfo(apps map[string]models.Project) *FailInfo {
	failInfoCache.mu.Lock()
	defer failInfoCache.mu.Unlock()

	if time.Since(failInfoCache.ts) < 30*time.Second && failInfoCache.info != nil {
		return failInfoCache.info
	}

	var firstFail *FailInfo
	count := 0
	for name, app := range apps {
		if !app.AutoStart {
			continue
		}
		pidFile := filepath.Join(app.Path, "pid.pid")
		if _, e := os.Stat(pidFile); os.IsNotExist(e) {
			logFile := filepath.Join(app.Path, "run.log")
			if b, err := os.ReadFile(logFile); err == nil {
				content := string(b)
				lines := strings.Split(content, "\n")
				if len(lines) > 50 {
					lines = lines[len(lines)-50:]
				}
				recentLog := strings.Join(lines, "\n")

				hasError := false
				for _, kw := range []string{"error", "fail", "fatal", "panic", "exception", "crash", "cannot", "not found", "no such", "refused", "denied", "missing"} {
					if strings.Contains(strings.ToLower(recentLog), kw) {
						hasError = true
						break
					}
				}
				if hasError {
					count++
					if firstFail == nil {
						firstFail = &FailInfo{
							Name: name,
							Log:  recentLog,
							Deps: detectDeps(recentLog),
						}
					}
				}
			}
		}
	}
	if firstFail != nil {
		firstFail.Count = count
	}

	failInfoCache.info = firstFail
	failInfoCache.ts = time.Now()

	return firstFail
}

func indexPage(w http.ResponseWriter, r *http.Request) {
	apps := make(map[string]models.Project)
	_ = LoadJSON(config.ConfigApps, &apps)

	list := map[string]models.Project{}
	for name, app := range apps {
		app.Name = name
		checkAppStatus(&app)
		list[name] = app
	}

	cpuVal := getCpuPercent()
	memInfo, _ := mem.VirtualMemory()
	diskInfo, _ := disk.Usage(config.DataDir)
	procs, _ := process.Processes()
	uptime, _ := host.Uptime()

	var uptimeStr string
	if uptime > 86400 {
		uptimeStr = fmt.Sprintf("%d天%d时", uptime/86400, (uptime%86400)/3600)
	} else if uptime > 3600 {
		uptimeStr = fmt.Sprintf("%d时%d分", uptime/3600, (uptime%3600)/60)
	} else if uptime > 60 {
		uptimeStr = fmt.Sprintf("%d分", uptime/60)
	} else {
		uptimeStr = fmt.Sprintf("%d秒", uptime)
	}

	var bgConfig models.BgConfig
	_ = LoadJSON(config.ConfigBg, &bgConfig)

	memVal := 0.0
	if memInfo != nil {
		memVal = roundPercent(memInfo.UsedPercent)
	}
	diskVal := 0.0
	if diskInfo != nil {
		diskVal = roundPercent(diskInfo.UsedPercent)
	}

	createErr := ""
	if r.URL.Query().Get("err") == "download" {
		createErr = r.URL.Query().Get("msg")
	}

	_ = htmlRender.ExecuteTemplate(w, "index", map[string]any{
		"Apps":       list,
		"Cpu":        cpuVal,
		"Mem":        memVal,
		"Disk":       diskVal,
		"ProcNum":    len(procs),
		"Uptime":     uptimeStr,
		"Ctr":        buildContainerView(),
		"BgUrl":      bgConfig.URL,
		"Sidebar":    template.HTML(sidebarHTML("/")),
		"Topbar":     template.HTML(topbarHTML("应用管理")),
		"FailInfo":   getFailInfo(list),
		"CreateErr":  createErr,
		"FirstLogin": isFirstLogin(r),
	})
}

// procOwner 标注进程归属：面板自身 / 面板托管的子进程（应用）/ 其余（系统）。
// 内存归因必须能分清「面板自己的」与「平台或托管应用的」，
// 否则用户会把别的进程的内存算到面板头上。
func procOwner(pid, self int32, parent map[int32]int32) string {
	if pid == self {
		return "面板"
	}
	cur := pid
	for depth := 0; depth < 16; depth++ {
		pp, ok := parent[cur]
		if !ok || pp <= 0 || pp == cur {
			break
		}
		if pp == self {
			return "应用"
		}
		cur = pp
	}
	return "系统"
}

// systemSnapshot 是一次采集的系统快照。模板首屏与 JSON 轮询共用同一次采集：
// 两个入口各自采集会让磁盘统计与全进程遍历（含每进程 CPUPercent/MemoryInfo）跑两遍。
type systemSnapshot struct {
	Cpu     float64
	Mem     float64
	Disk    float64
	ProcNum int
	Procs   []models.ProcInfo
	Ctr     ContainerStats
}

func collectSystemSnapshot() systemSnapshot {
	// 内存列的口径：常驻内存绝对值 + 占容器限额的比例。
	// 必须用 cgroup 限额当分母，用宿主机 MemTotal 算出来的是 0.0x%，没有判读价值。
	ctrStats := collectContainerStats()

	ps, _ := process.Processes()
	parent := make(map[int32]int32, len(ps))
	for _, p := range ps {
		if ppid, err := p.Ppid(); err == nil {
			parent[p.Pid] = ppid
		}
	}
	self := int32(os.Getpid())
	var list []models.ProcInfo
	pidSet := make(map[int32]bool, len(ps))
	for _, p := range ps {
		if pidSet[p.Pid] {
			continue
		}
		pidSet[p.Pid] = true
		n, _ := p.Name()
		cpuVal, _ := p.CPUPercent()
		rss := uint64(0)
		if info, err := p.MemoryInfo(); err == nil && info != nil {
			rss = info.RSS
		}
		memPercent := -1.0
		if ctrStats.MemLimitBytes > 0 {
			memPercent = roundPercent(float64(rss) / float64(ctrStats.MemLimitBytes) * 100)
		}
		memText := formatSize(int64(rss))
		if memPercent >= 0 {
			memText += "（" + formatPercent(memPercent) + "%）"
		}
		list = append(list, models.ProcInfo{
			PID:      p.Pid,
			Name:     n,
			Cpu:      cpuVal,
			RssBytes: rss,
			Mem:      memPercent,
			MemText:  memText,
			Owner:    procOwner(p.Pid, self, parent),
		})
	}
	// 按 RSS 降序：回答「谁在占内存」时先看最大的，而不是按 PID 乱序扫。
	sort.Slice(list, func(i, j int) bool {
		if list[i].RssBytes == list[j].RssBytes {
			return list[i].PID < list[j].PID
		}
		return list[i].RssBytes > list[j].RssBytes
	})

	memInfo, _ := mem.VirtualMemory()
	diskInfo, _ := disk.Usage(config.DataDir)
	memVal := 0.0
	if memInfo != nil {
		memVal = roundPercent(memInfo.UsedPercent)
	}
	diskVal := 0.0
	if diskInfo != nil {
		diskVal = roundPercent(diskInfo.UsedPercent)
	}
	return systemSnapshot{
		Cpu:     getCpuPercent(),
		Mem:     memVal,
		Disk:    diskVal,
		ProcNum: len(list),
		Procs:   list,
		Ctr:     ctrStats,
	}
}

func systemPage(w http.ResponseWriter, r *http.Request) {
	snap := collectSystemSnapshot()
	ctrView := containerViewFromStats(snap.Ctr)
	_ = htmlRender.ExecuteTemplate(w, "system", map[string]any{
		"Cpu":     snap.Cpu,
		"Mem":     snap.Mem,
		"Disk":    snap.Disk,
		"ProcNum": snap.ProcNum,
		"Procs":   snap.Procs,
		"Ctr":     ctrView,
		// 容器身份卡是静态信息（页面加载时算一次），复用同一次采集的 ctrView，
		// 不进 /api/system 的 5 秒轮询；字段全部是容器视角，不混入宿主数据。
		"CtrInfo": buildContainerInfo(ctrView),
		"Sidebar": template.HTML(sidebarHTML("/system")),
		"Topbar":  template.HTML(topbarHTML("系统监控")),
	})
}

// apiSystem 供系统监控页做 5 秒局部刷新：只回 JSON，不重发整页 HTML。
// 之前该页用 location.reload() 整页重载，代价是滚动位置丢失、无法选中文本、
// 且每次都要重跑一遍模板渲染与全进程遍历。
func apiSystem(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	snap := collectSystemSnapshot()
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"cpu":        snap.Cpu,
		"mem":        snap.Mem,
		"disk":       snap.Disk,
		"processes":  snap.ProcNum,
		"procs":      snap.Procs,
		"container":  snap.Ctr,
		"updated_at": time.Now().Unix(),
	})
}
