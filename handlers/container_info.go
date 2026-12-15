package handlers

import (
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	"lightpanel/config"
)

// containerInfo 是「当前实例是谁」的静态身份信息，只采集容器视角、不碰宿主数据。
//
// 为什么不照搬 1Panel 的系统信息卡：面板跑在受限容器里，hostname 与环境、/etc/hostname
// 内容、/etc/os-release 与 uname 内核可能互相矛盾（实测沙盒 hostname=容器ID、
// /etc/hostname=sandbox、os-release=Ubuntu 26.04 而内核是 deb13）。
// 照搬会拼出一张自相矛盾的假身份卡。因此这里只放容器里语义明确、能读准的字段：
//   - 容器 ID（hostname 命令值，与容器身份一致）
//   - 镜像系统（os-release，标注是镜像声明而非宿主）
//   - 内核/架构（容器共享宿主内核，但这就是容器实际运行的内核，注明即可）
//   - 容器 IP（本容器网络接口地址，不是宿主地址）
//   - cgroup 版本（决定限额能力）
//
// 容器启动时间/运行时间一律不采集：proot 沙盒下 /proc/uptime 与 PID 1 starttime
// 都是宿主的（实测 12.6 天，而容器当天重启过），显示出来就是假数字。
// 卡片里的「运行时长」取的是**面板进程自身**的已运行时间（panelStartedAt），
// 与宿主/容器启动时间无关，口径在卡片说明行写明。
type containerInfo struct {
	ID           string
	ImageOS      string
	Kernel       string
	Arch         string
	Address      string
	CgroupVer    string
	Detected     bool
	MemLimit     string
	CPUCores     string
	PidsLimit    string
	SourceNote   string
	PanelVersion string
	PanelUptime  string
}

// panelStartedAt 记录面板进程启动时刻（包初始化时取），用于计算「面板运行时长」。
// 不能读 /proc/uptime：受限容器里那是宿主已运行时间，与面板进程无关。
var panelStartedAt = time.Now()

// formatPanelUptime 把时长格式化为「N天M时 / N时M分 / N分 / N秒」，与首页运行时间文案同风格。
func formatPanelUptime(d time.Duration) string {
	sec := int64(d / time.Second)
	if sec < 0 {
		sec = 0
	}
	switch {
	case sec >= 86400:
		return fmt.Sprintf("%d天%d时", sec/86400, (sec%86400)/3600)
	case sec >= 3600:
		return fmt.Sprintf("%d时%d分", sec/3600, (sec%3600)/60)
	case sec >= 60:
		return fmt.Sprintf("%d分", sec/60)
	default:
		return fmt.Sprintf("%d秒", sec)
	}
}

// buildContainerInfo 从已采集的 containerView 组装身份卡；view 传入是为了复用同一次
// 采集结果（避免为一张静态卡再跑一遍 cgroup 磁盘遍历）。
func buildContainerInfo(view containerView) containerInfo {
	info := containerInfo{
		ID:           view.ID,
		ImageOS:      view.OS,
		Kernel:       readProcFirstLine("/proc/sys/kernel/osrelease"),
		Arch:         readProcFirstLine("/proc/sys/kernel/arch"),
		Address:      firstContainerIP(),
		CgroupVer:    detectCgroupVersion(),
		Detected:     view.Detected,
		MemLimit:     view.MemLimitText,
		CPUCores:     view.CPUCoresText,
		PidsLimit:    view.PidsLimitText,
		SourceNote:   view.SourceNote,
		PanelVersion: config.Version,
		PanelUptime:  formatPanelUptime(time.Since(panelStartedAt)),
	}
	if info.PanelVersion == "" {
		info.PanelVersion = "—"
	}
	if info.ID == "" {
		info.ID = "—"
	}
	if info.ImageOS == "" {
		info.ImageOS = "—"
	}
	if info.Kernel == "" {
		info.Kernel = "—"
	}
	if info.Arch == "" {
		info.Arch = "—"
	}
	if info.Address == "" {
		info.Address = "—"
	}
	if info.CgroupVer == "" {
		info.CgroupVer = "—"
	}
	return info
}

// readProcFirstLine 读文件首行并去掉首尾空白；读不到返回空串。
func readProcFirstLine(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0])
}

// firstContainerIP 返回第一个非回环、非 link-local 的 IPv4 地址。
// 用 Go 标准库读接口，不依赖沙盒里未必存在的 ip/ifconfig 命令。
func firstContainerIP() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipNet.IP.To4()
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() {
				continue
			}
			return ip.String()
		}
	}
	return ""
}

// detectCgroupVersion 探测 cgroup 版本：v2 文件系统类型为 cgroup2fs，v1 为 tmpfs/cgroup。
// 读不到返回空串，由调用方渲染成「—」。
func detectCgroupVersion() string {
	b, err := os.ReadFile("/proc/filesystems")
	if err == nil && strings.Contains(string(b), "cgroup2") {
		// 还需确认确实挂载了 cgroup2，仅内核支持不算。
		if _, statErr := os.Stat("/sys/fs/cgroup/cgroup.controllers"); statErr == nil {
			return "v2"
		}
	}
	if _, statErr := os.Stat("/sys/fs/cgroup/memory/memory.limit_in_bytes"); statErr == nil {
		return "v1"
	}
	return ""
}
