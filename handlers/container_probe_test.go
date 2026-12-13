package handlers

import (
	"os"
	"path/filepath"
	"testing"
)

// 这些用例覆盖「无法使用 Docker 的受限沙盒」在 cgroup 上的三种形态（见 container_probe.go 文件头）：
//
//	A 类：独立 cgroup namespace（Altare 实测），relpath 为 "/"；
//	B 类：宿主目录直通，relpath 非 "/"，必须拼子路径；
//	C 类：完全不挂 cgroup，应干净降级；
//	另加 B 的变种（读到宿主自身 cgroup，限额≈宿主内存）与注入兜底。

func writeProbeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// fakeProc 构造假 /proc（self/cgroup、可选 mountinfo、meminfo），返回其根路径。
func fakeProc(t *testing.T, selfCgroup string, extra map[string]string) string {
	t.Helper()
	root := t.TempDir()
	writeProbeFile(t, filepath.Join(root, "self", "cgroup"), selfCgroup)
	for name, content := range extra {
		writeProbeFile(t, filepath.Join(root, name), content)
	}
	return root
}

func TestParseSelfCgroup(t *testing.T) {
	t.Run("v2 根", func(t *testing.T) {
		got := parseSelfCgroup("0::/\n")
		if got.v2 != "" {
			t.Fatalf("根路径应归一为空串，得到 %q", got.v2)
		}
	})
	t.Run("v2 子路径", func(t *testing.T) {
		got := parseSelfCgroup("0::/docker/abc123\n")
		if got.v2 != "/docker/abc123" {
			t.Fatalf("v2 子路径 = %q", got.v2)
		}
	})
	t.Run("v1 多控制器", func(t *testing.T) {
		got := parseSelfCgroup("5:memory:/docker/abc\n4:cpu,cpuacct:/docker/abc\n3:pids:/docker/abc\n")
		if got.v1["memory"] != "/docker/abc" || got.v1["cpu"] != "/docker/abc" || got.v1["pids"] != "/docker/abc" {
			t.Fatalf("v1 控制器解析错误: %+v", got.v1)
		}
	})
	t.Run("混合模式优先 v2", func(t *testing.T) {
		got := parseSelfCgroup("0::/system.slice/panel.service\n5:memory:/legacy\n")
		if got.v2 != "/system.slice/panel.service" {
			t.Fatalf("混合模式应取 v2，得到 %q", got.v2)
		}
	})
	t.Run("空内容", func(t *testing.T) {
		got := parseSelfCgroup("")
		if got.v2 != "" || len(got.v1) != 0 {
			t.Fatalf("空内容不应解析出任何路径: %+v", got)
		}
	})
}

func TestParseCgroup2Mount(t *testing.T) {
	line := "36 35 0:32 / /sys/fs/cgroup rw,nosuid,nodev,noexec,relatime - cgroup2 cgroup2 rw,nsdelegate\n"
	mount, ok := parseCgroup2Mount(line)
	if !ok || mount.Point != "/sys/fs/cgroup" || mount.Root != "/" {
		t.Fatalf("cgroup2 挂载解析错误: %+v ok=%v", mount, ok)
	}
	if _, ok := parseCgroup2Mount("36 35 0:30 / / rw - ext4 /dev/sda1 rw\n"); ok {
		t.Fatal("非 cgroup2 不应被识别")
	}
	if _, ok := parseCgroup2Mount(""); ok {
		t.Fatal("空内容不应被识别")
	}
}

func TestRelativeToMountRoot(t *testing.T) {
	cases := []struct{ mountRoot, rel, want string }{
		{"/", "/docker/abc", "/docker/abc"},
		{"/docker/abc", "/docker/abc/sub", "/sub"},
		{"/docker/abc", "/docker/abc", ""},
		{"", "/docker/abc", "/docker/abc"},
	}
	for _, tc := range cases {
		if got := relativeToMountRoot(tc.mountRoot, tc.rel); got != tc.want {
			t.Fatalf("relativeToMountRoot(%q,%q) = %q，期望 %q", tc.mountRoot, tc.rel, got, tc.want)
		}
	}
}

func TestLimitMatchesHostMemory(t *testing.T) {
	host := uint64(32 << 30)
	cases := []struct {
		name  string
		limit uint64
		want  bool
	}{
		{"等于宿主", host, true},
		{"宿主 95%", host * 95 / 100, true},
		{"容器 4.4G 对宿主 32G", 4724461568, false},
		{"零值", 0, false},
		{"宿主未知", host, false},
	}
	for _, tc := range cases {
		actualHost := host
		if tc.name == "宿主未知" {
			actualHost = 0
		}
		if got := limitMatchesHostMemory(tc.limit, actualHost); got != tc.want {
			t.Fatalf("%s: limitMatchesHostMemory(%d,%d) = %v，期望 %v", tc.name, tc.limit, actualHost, got, tc.want)
		}
	}
}

// B 类：/proc/self/cgroup 给出子路径，真实数据在 root/<子路径> 下。
func TestPickCgroupDirFollowsSubPath(t *testing.T) {
	cgroupRoot := t.TempDir()
	procRoot := fakeProc(t, "0::/docker/abc123\n", nil)
	writeProbeFile(t, filepath.Join(cgroupRoot, "docker", "abc123", "memory.max"), "1073741824\n")

	t.Setenv(cgroupRootEnv, cgroupRoot)
	t.Setenv(procRootEnv, procRoot)

	if got, want := pickCgroupDir(), filepath.Join(cgroupRoot, "docker", "abc123"); got != want {
		t.Fatalf("pickCgroupDir = %q，期望 %q", got, want)
	}
}

func TestCollectStatsReadsSubCgroup(t *testing.T) {
	cgroupRoot := t.TempDir()
	procRoot := fakeProc(t, "0::/docker/abc123\n", map[string]string{"meminfo": "MemTotal:       33554432 kB\n"})
	sub := filepath.Join(cgroupRoot, "docker", "abc123")
	writeProbeFile(t, filepath.Join(sub, "memory.max"), "4294967296\n")
	writeProbeFile(t, filepath.Join(sub, "memory.current"), "1073741824\n")
	writeProbeFile(t, filepath.Join(sub, "cpu.max"), "50000 100000\n")
	writeProbeFile(t, filepath.Join(sub, "pids.max"), "256\n")
	writeProbeFile(t, filepath.Join(sub, "pids.current"), "12\n")

	t.Setenv(cgroupRootEnv, cgroupRoot)
	t.Setenv(procRootEnv, procRoot)
	t.Setenv(memLimitEnv, "")
	t.Setenv(cpuCoresEnv, "")

	stats := collectContainerStats()
	if !stats.Detected {
		t.Fatal("应识别为容器")
	}
	if stats.MemLimitBytes != 4294967296 || stats.MemUsedPercent != 25 {
		t.Fatalf("B 类子路径内存解析错误: %+v", stats)
	}
	if stats.CPULimitCores != 0.5 || stats.PidsLimit != 256 || stats.PidsCurrent != 12 {
		t.Fatalf("B 类 CPU/PIDs 解析错误: %+v", stats)
	}
	if stats.LimitSource != "cgroup" {
		t.Fatalf("限额应来自 cgroup 探测，得到 %q", stats.LimitSource)
	}
}

// B 变种：路径看似在子 cgroup，但 memory.max 等于宿主内存总量（读到宿主自身 cgroup）。
// 此时限额与用量都是假的，必须整体丢弃，宁可整块视图不显示。
func TestCollectStatsRejectsHostCgroup(t *testing.T) {
	hostTotal := uint64(32 << 30)
	cgroupRoot := t.TempDir()
	procRoot := fakeProc(t, "0::/docker/leaky\n", map[string]string{"meminfo": "MemTotal:       33554432 kB\n"})
	sub := filepath.Join(cgroupRoot, "docker", "leaky")
	writeProbeFile(t, filepath.Join(sub, "memory.max"), "34359738368\n") // 32 GiB = 宿主总量
	writeProbeFile(t, filepath.Join(sub, "memory.current"), "17179869184\n")

	t.Setenv(cgroupRootEnv, cgroupRoot)
	t.Setenv(procRootEnv, procRoot)
	t.Setenv(memLimitEnv, "")
	t.Setenv(cpuCoresEnv, "")

	stats := collectContainerStats()
	if stats.LimitSource == "cgroup" {
		t.Fatal("限额等于宿主内存总量时应判定为不可信，不得采纳")
	}
	if stats.MemLimitBytes != 0 {
		t.Fatalf("不可信限额应为 0，得到 %d", stats.MemLimitBytes)
	}
	if stats.MemUsedBytes != 0 || stats.MemPeakBytes != 0 {
		t.Fatalf("限额不可信时用量同为宿主口径，应清零: %+v", stats)
	}
	if stats.Detected {
		t.Fatal("仅内存限额且不可信时不应判定为容器")
	}
	_ = hostTotal
}

// 只限 CPU、不限内存（memory.max 为 max）是常见配置，容器视图不能因此整体消失。
func TestCollectStatsCPUOnlyStillDetected(t *testing.T) {
	cgroupRoot := t.TempDir()
	procRoot := fakeProc(t, "0::/\n", map[string]string{"meminfo": "MemTotal:       33554432 kB\n"})
	writeProbeFile(t, filepath.Join(cgroupRoot, "memory.max"), "max\n")
	writeProbeFile(t, filepath.Join(cgroupRoot, "cpu.max"), "50000 100000\n")

	t.Setenv(cgroupRootEnv, cgroupRoot)
	t.Setenv(procRootEnv, procRoot)
	t.Setenv(memLimitEnv, "")
	t.Setenv(cpuCoresEnv, "")

	stats := collectContainerStats()
	if !stats.Detected {
		t.Fatal("只限 CPU 时应识别为容器，否则 CPU 配额与 PIDs 上限读了也白读")
	}
	if stats.CPULimitCores != 0.5 {
		t.Fatalf("CPU 配额 = %v，期望 0.5", stats.CPULimitCores)
	}
	if stats.MemLimitBytes != 0 {
		t.Fatalf("memory.max 为 max 时不应虚构内存限额，得到 %d", stats.MemLimitBytes)
	}
}

// C 类：完全不挂 cgroup。注入限额必须能独立撑起容器视图。
func TestCollectStatsFallsBackToInjection(t *testing.T) {
	cgroupRoot := t.TempDir()
	procRoot := fakeProc(t, "0::/\n", nil)

	t.Setenv(cgroupRootEnv, cgroupRoot)
	t.Setenv(procRootEnv, procRoot)
	t.Setenv(memLimitEnv, "4096")
	t.Setenv(cpuCoresEnv, "2")

	stats := collectContainerStats()
	if !stats.Detected {
		t.Fatal("注入限额后应识别为容器视图可用")
	}
	if stats.MemLimitBytes != 4096*1024*1024 {
		t.Fatalf("注入内存限额 = %d，期望 4 GiB", stats.MemLimitBytes)
	}
	if stats.CPULimitCores != 2 {
		t.Fatalf("注入 CPU 配额 = %v，期望 2", stats.CPULimitCores)
	}
	if stats.LimitSource != "env" {
		t.Fatalf("限额来源应为 env，得到 %q", stats.LimitSource)
	}
	if stats.SourceNote == "" {
		t.Fatal("注入场景应在界面标注来源")
	}
}

// 真机（systemd 用户会话）也在子 cgroup 里，但没有限额文件——不能误判成容器。
func TestCollectStatsBareHostHasNoContainerView(t *testing.T) {
	cgroupRoot := t.TempDir()
	procRoot := fakeProc(t, "0::/user.slice/user-1000.slice/session-1.scope\n", map[string]string{
		"meminfo": "MemTotal:       33554432 kB\n",
	})

	t.Setenv(cgroupRootEnv, cgroupRoot)
	t.Setenv(procRootEnv, procRoot)
	t.Setenv(memLimitEnv, "")
	t.Setenv(cpuCoresEnv, "")

	stats := collectContainerStats()
	if stats.Detected {
		t.Fatalf("无任何限额文件的真机不应显示容器视图: %+v", stats)
	}
	if stats.LimitSource != "" {
		t.Fatalf("真机不应有限额来源，得到 %q", stats.LimitSource)
	}
}

func TestDiskFSTrusted(t *testing.T) {
	trusted := []string{"ext4", "xfs", "btrfs", "NTFS", "apfs"}
	untrusted := []string{"", "overlay", "overlayfs", "aufs", "tmpfs", "ramfs", "squashfs", "fuse.s3fs", "FUSE.sshfs"}
	for _, fstype := range trusted {
		if !diskFSTrusted(fstype) {
			t.Fatalf("%s 应判为可信", fstype)
		}
	}
	for _, fstype := range untrusted {
		if diskFSTrusted(fstype) {
			t.Fatalf("%q 应判为不可信", fstype)
		}
	}
}
