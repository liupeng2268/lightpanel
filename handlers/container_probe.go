package handlers

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

// 探测层负责回答两个问题：**cgroup 在哪**、**读到的值可不可信**。
// 计算与展示分别在 container.go / container_disk.go 里完成。
//
// 目标环境是一类「无法使用 Docker」的受限沙盒（proot、共享内核、平台只给配额）。
// 这类平台在 cgroup 上至少有三种形态，代码必须都能正确落位：
//
//	A. 独立 cgroup namespace：/proc/self/cgroup 为 "0::/"，/sys/fs/cgroup 即容器视角。
//	   Altare 实测属此类（挂载参数含 nsdelegate，memory.max=4.4 GiB 而宿主 187.8 GiB）。
//	B. 未开 namespace，宿主目录直通：/proc/self/cgroup 为 "0::/<子路径>"。
//	   直接把子路径拼上才是本容器，否则读到的是宿主根 cgroup。
//	   B 的变种更危险：路径看似在子 cgroup，但 memory.max 恰等于宿主内存总量
//	   （读到宿主自身 cgroup），此时显示的「限额」是假的，比不显示更糟。
//	C. 完全不挂 cgroup（大量白牌共享沙盒、纯用户态沙盒）：全部读不到，
//	   应干净降级为「非容器」，而不是显示 0。
//
// 三种形态之外还有兜底通道：平台行为千差万别，内核探测必然有盲区，
// 因此内存/CPU/磁盘三项限额都支持由启动方显式注入，注入值优先于探测值。

const (
	defaultProcRoot   = "/proc"
	defaultCgroupRoot = "/sys/fs/cgroup"
)

const (
	procRootEnv   = "LIGHTPANEL_PROC_ROOT"
	cgroupRootEnv = "LIGHTPANEL_CGROUP_ROOT"

	// 限额注入：用于探测不到、或探测值不可信的平台（见文件头 C 类与 B 变种）。
	memLimitEnv = "LIGHTPANEL_MEM_LIMIT_MB"
	cpuCoresEnv = "LIGHTPANEL_CPU_CORES"
)

// cgroupRootDir 返回 cgroup 挂载根，可被 LIGHTPANEL_CGROUP_ROOT 覆盖。
func cgroupRootDir() string {
	if custom := strings.TrimRight(os.Getenv(cgroupRootEnv), "/"); custom != "" {
		return custom
	}
	return defaultCgroupRoot
}

// procRootDir 返回 /proc 根，可被 LIGHTPANEL_PROC_ROOT 覆盖。
// 覆盖只为两件事：Windows 开发机上跑端到端测试；极少数平台把 /proc 挂到非标准位置。
func procRootDir() string {
	if custom := strings.TrimRight(os.Getenv(procRootEnv), "/"); custom != "" {
		return custom
	}
	return defaultProcRoot
}

// cgroupRootOverridden 表示调用方显式接管了 cgroup 根。
// 此时若没有再提供假 /proc，则完全跳过 /proc 解析——保证测试确定性，
// 也避免「在 Linux 上跑测试时读到真实 /proc 的相对路径」污染构造的布局。
func cgroupRootOverridden() bool {
	return strings.TrimSpace(os.Getenv(cgroupRootEnv)) != ""
}

func readTextFile(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(raw)
}

// normalizeCgroupPath 把 cgroup 路径统一成「带前导斜杠，根为空串」的形式，
// 便于直接参与 filepath.Join 拼接。
func normalizeCgroupPath(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || value == "/" {
		return ""
	}
	return "/" + strings.Trim(value, "/")
}

// selfCgroup 是 /proc/self/cgroup 的解析结果。
// v2 是统合层级（"0::/path"）；v1 按控制器名分行（"5:memory:/path"）。
// 混合模式下两者同时存在，优先 v2。
type selfCgroup struct {
	v2 string
	v1 map[string]string
}

func parseSelfCgroup(text string) selfCgroup {
	result := selfCgroup{v1: make(map[string]string)}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, ":", 3)
		if len(parts) != 3 {
			continue
		}
		if parts[0] == "0" && parts[1] == "" {
			result.v2 = normalizeCgroupPath(parts[2])
			continue
		}
		for _, controller := range strings.Split(parts[1], ",") {
			controller = strings.TrimSpace(controller)
			if controller != "" {
				result.v1[controller] = normalizeCgroupPath(parts[2])
			}
		}
	}
	return result
}

func currentSelfCgroup() selfCgroup {
	return parseSelfCgroup(readTextFile(filepath.Join(procRootDir(), "self", "cgroup")))
}

// cgroupMount 描述 /proc/self/mountinfo 里的一条 cgroup2 挂载。
// Root 是「挂载点在宿主侧对应的目录」，容器内 bind 时可能被截断，
// 此时需要先把它从相对路径里剥掉再拼接。
type cgroupMount struct {
	Point string
	Root  string
}

// parseCgroup2Mount 从 mountinfo 中取第一条 cgroup2 挂载。
// 行格式：36 35 98:0 /mnt1 /mnt2 rw - cgroup2 cgroup2 rw
// 位置：fields[3]=挂载根，fields[4]=挂载点，分隔符 "-" 之后是文件系统类型。
func parseCgroup2Mount(text string) (cgroupMount, bool) {
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		separator := -1
		for index := 5; index < len(fields); index++ {
			if fields[index] == "-" {
				separator = index
				break
			}
		}
		if separator < 0 || separator+1 >= len(fields) || fields[separator+1] != "cgroup2" {
			continue
		}
		return cgroupMount{Point: fields[4], Root: fields[3]}, true
	}
	return cgroupMount{}, false
}

// relativeToMountRoot 把挂载根从 cgroup 相对路径上剥掉。
// 例：mountRoot=/docker/abc、rel=/docker/abc/sub → /sub。
func relativeToMountRoot(mountRoot, rel string) string {
	mountRoot = normalizeCgroupPath(mountRoot)
	if mountRoot == "" || rel == "" {
		return rel
	}
	if rel == mountRoot {
		return ""
	}
	if strings.HasPrefix(rel, mountRoot+"/") {
		return strings.TrimPrefix(rel, mountRoot)
	}
	return rel
}

// looksLikeCgroupDir 判断目录下是否有 cgroup 的特征文件。
// 只有存在特征文件才认为路径落位正确，避免把空目录当成 cgroup。
func looksLikeCgroupDir(dir string) bool {
	for _, name := range []string{"cgroup.controllers", "memory.max", "memory.current", "cpu.max", "memory.limit_in_bytes"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

// pickCgroupDir 返回「本进程所属 cgroup 的目录」。
//
// 解析顺序：mountinfo 给出的挂载点 + 相对路径 → 挂载根 + 相对路径 → 挂载根。
// 之所以要三段回退：B 类平台的相对路径可能是宿主绝对路径，
// 拼上后在容器内并不存在，此时本进程实际就在 mount 根。
func pickCgroupDir() string {
	root := cgroupRootDir()

	// 显式接管 root 且没有假 /proc：完全跳过解析（测试与手工覆盖语义）。
	if cgroupRootOverridden() && strings.TrimSpace(os.Getenv(procRootEnv)) == "" {
		return root
	}

	self := currentSelfCgroup()

	if !cgroupRootOverridden() {
		if mount, ok := parseCgroup2Mount(readTextFile(filepath.Join(procRootDir(), "self", "mountinfo"))); ok && mount.Point != "" {
			candidate := filepath.Join(mount.Point, relativeToMountRoot(mount.Root, self.v2))
			if looksLikeCgroupDir(candidate) {
				return candidate
			}
		}
	}

	if self.v2 != "" {
		candidate := filepath.Join(root, self.v2)
		if looksLikeCgroupDir(candidate) {
			return candidate
		}
	}
	return root
}

// cgroupV1File 在 cgroup v1 的按控制器目录里找一个文件。
// 控制器目录名可能合并（cpu,cpuacct），因此按别名依次尝试。
// 返回空串表示都不存在，调用方按「读不到」处理。
func cgroupV1File(controllerAliases []string, name string) string {
	root := cgroupRootDir()
	self := currentSelfCgroup()
	paths := make([]string, 0, len(controllerAliases))
	for _, controller := range controllerAliases {
		rel := ""
		if !(cgroupRootOverridden() && strings.TrimSpace(os.Getenv(procRootEnv)) == "") {
			rel = self.v1[controller]
		}
		paths = append(paths, filepath.Join(root, controller, rel, name))
	}
	return firstExisting(paths...)
}

// hostMemTotalBytes 读 /proc/meminfo 的 MemTotal。
// 在容器里这个值反映宿主内存（除非平台做了隔离），正是我们判断可信度的基准。
func hostMemTotalBytes() uint64 {
	for _, line := range strings.Split(readTextFile(filepath.Join(procRootDir(), "meminfo")), "\n") {
		if !strings.HasPrefix(line, "MemTotal:") {
			continue
		}
		fields := strings.Fields(strings.TrimPrefix(line, "MemTotal:"))
		if len(fields) == 0 {
			return 0
		}
		kilobytes, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			return 0
		}
		return kilobytes * 1024
	}
	return 0
}

// limitMatchesHostMemory 判断 cgroup 限额是否「实质等于宿主内存总量」，
// 用于拦下读到了宿主自身 cgroup 的情况（B 类变种）。
//
// 容差 10%：既能覆盖宿主内存被内核/固件预留的偏差，又不会把「按 95% 宿主内存
// 设限额」这种几乎无约束的极端配置误当成真实配额——那种配置即使误判也无实质损失。
func limitMatchesHostMemory(limit, hostTotal uint64) bool {
	if limit == 0 || hostTotal == 0 {
		return false
	}
	difference := limit - hostTotal
	if limit < hostTotal {
		difference = hostTotal - limit
	}
	return difference*10 <= hostTotal
}

// visibleCPUCount 返回内核可见的 CPU 数，用作判断「CPU 是否真被限额」的基准。
// 不用 GOMAXPROCS：Go 1.25 起它可能已按 cgroup 限额下调，会把 1.26 核抹成 1，
// 反而失去「配额远小于宿主」这一判据。
func visibleCPUCount() int {
	if count := runtime.NumCPU(); count > 0 {
		return count
	}
	return 1
}

// readEnvUint64 读取以 MiB 为单位的注入值并换算成字节。
func readEnvUint64(key string) uint64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return 0
	}
	value, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || value == 0 {
		return 0
	}
	return value * 1024 * 1024
}

// readEnvFloat 读取浮点注入值（如 CPU 核数 1.26）。
func readEnvFloat(key string) float64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return 0
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil || value <= 0 {
		return 0
	}
	return value
}
