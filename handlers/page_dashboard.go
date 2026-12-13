package handlers

import (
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

func autoStartApps() {
	appOpMu.Lock()
	defer appOpMu.Unlock()
	apps, err := loadAppsStrict()
	if err != nil {
		return
	}
	for name, app := range apps {
		if app.AutoStart {
			if launchApp(name, &app) {
				log.Printf("[auto-start] 已启动: %s", name)
			}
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

func systemPage(w http.ResponseWriter, r *http.Request) {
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

	cpuVal := getCpuPercent()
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

	_ = htmlRender.ExecuteTemplate(w, "system", map[string]any{
		"Cpu":     cpuVal,
		"Mem":     memVal,
		"Disk":    diskVal,
		"ProcNum": len(list),
		"Procs":   list,
		"Ctr":     containerViewFromStats(ctrStats),
		"Sidebar": template.HTML(sidebarHTML("/system")),
		"Topbar":  template.HTML(topbarHTML("系统监控")),
	})
}
