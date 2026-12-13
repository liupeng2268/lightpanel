package handlers

import (
	"math"
	"testing"
)

// 内存压力是受限沙盒里替代 Swap 独立卡的观测点，因此重点覆盖两类风险：
// PSI 文件缺失或格式异常时必须落到「未知」而不是 0（0 会被读成「完全没压力」），
// 以及 avg10 取整的边界（0.4 与 0.5）。

func TestClampPercent(t *testing.T) {
	// 两位小数是展示精度而非准确度：0.4% 这类小值不再被取整成 0，
	// 但超过 100 仍要封顶，NaN 与 Inf 仍要视为不可用。
	cases := []struct {
		name  string
		value float64
		want  float64
	}{
		{"负值视为不可用", -0.01, pressureUnknown},
		{"零值有效", 0, 0},
		{"不足一个百分点保留小数", 0.4, 0.4},
		{"半百分点保留小数", 0.5, 0.5},
		{"超过两位小数四舍五入", 7.777, 7.78},
		{"接近满值", 99.9, 99.9},
		{"满值", 100, 100},
		{"超界封顶", 101.7, 100},
		{"NaN 视为不可用", math.NaN(), pressureUnknown},
		{"Inf 视为不可用", math.Inf(1), pressureUnknown},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := clampPercent(tc.value); got != tc.want {
				t.Fatalf("clampPercent(%v) = %v，期望 %v", tc.value, got, tc.want)
			}
		})
	}
}

func TestParsePressure(t *testing.T) {
	// 沙盒实测内容：停滞几乎为零，total 为累计微秒。
	sandbox := "some avg10=0.00 avg60=0.00 avg300=0.00 total=139527\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=134050\n"
	if some, full := parsePressure(sandbox); some != 0 || full != 0 {
		t.Fatalf("实测内容解析 = (%v, %v)，期望 (0, 0)", some, full)
	}

	// 有压力时 some 与 full 可能不同：full 全部任务停滞才计数，通常更小。
	loaded := "some avg10=12.40 avg60=8.00 avg300=3.10 total=900000\nfull avg10=4.60 avg60=2.00 avg300=0.80 total=300000\n"
	if some, full := parsePressure(loaded); some != 12.4 || full != 4.6 {
		t.Fatalf("有压力时解析 = (%v, %v)，期望 (12.4, 4.6)", some, full)
	}

	// 只有 some 行（部分内核不输出 full）：full 保持未知。
	if some, full := parsePressure("some avg10=7.00 avg60=0.00 avg300=0.00 total=1\n"); some != 7 || full != pressureUnknown {
		t.Fatalf("仅 some 行时 = (%v, %v)，期望 (7, -1)", some, full)
	}

	// 空内容、乱码、缺 avg10：一律未知，不能当成 0。
	for _, text := range []string{"", "   ", "garbage", "some total=100\n", "some avg10=abc\n"} {
		if some, full := parsePressure(text); some != pressureUnknown || full != pressureUnknown {
			t.Fatalf("parsePressure(%q) = (%v, %v)，期望均为未知", text, some, full)
		}
	}
}

func TestParseKeyValueCount(t *testing.T) {
	events := "low 0\nhigh 2\nmax 1\noom 0\noom_kill 3\noom_group_kill 1\n"
	if got, ok := parseKeyValueCount(events, "oom_kill"); !ok || got != 3 {
		t.Fatalf("oom_kill 解析 = (%d, %v)，期望 (3, true)", got, ok)
	}
	// 前缀相同的键不能误匹配：oom 与 oom_kill 是两条独立记录。
	if got, ok := parseKeyValueCount(events, "oom"); !ok || got != 0 {
		t.Fatalf("oom 解析 = (%d, %v)，期望 (0, true)", got, ok)
	}
	if _, ok := parseKeyValueCount(events, "not_there"); ok {
		t.Fatal("缺失的键应返回 false")
	}
	if _, ok := parseKeyValueCount("oom_kill abc\n", "oom_kill"); ok {
		t.Fatal("非数值应返回 false")
	}
	if _, ok := parseKeyValueCount("", "oom_kill"); ok {
		t.Fatal("空内容应返回 false")
	}
}

func TestCollectMemoryPressureFromFiles(t *testing.T) {
	root := t.TempDir()
	writeCgroupFile(t, root, "memory.pressure", "some avg10=2.60 avg60=1.00 avg300=0.20 total=5000\nfull avg10=1.20 avg60=0.40 avg300=0.10 total=2000\n")
	writeCgroupFile(t, root, "memory.events", "low 0\nhigh 0\nmax 0\noom 1\noom_kill 2\noom_group_kill 0\n")
	writeCgroupFile(t, root, "memory.stat", "anon 1024\nworkingset_refault_anon 88\npgmajfault 12\n")

	pressure := collectMemoryPressure(root)
	if pressure.somePercent != 2.6 || pressure.fullPercent != 1.2 {
		t.Fatalf("PSI 百分比 = (%v, %v)，期望 (2.6, 1.2)", pressure.somePercent, pressure.fullPercent)
	}
	if pressure.oomKills != 2 {
		t.Fatalf("OOM 次数 = %d，期望 2", pressure.oomKills)
	}
	if pressure.refaultAnon != 88 {
		t.Fatalf("匿名页重读 = %d，期望 88", pressure.refaultAnon)
	}

	// 空目录（C 类沙盒完全不挂 cgroup）：必须全部落到未知，而不是零值。
	empty := collectMemoryPressure(t.TempDir())
	if empty.somePercent != pressureUnknown || empty.fullPercent != pressureUnknown {
		t.Fatalf("缺失 PSI 时应为未知，得到 (%v, %v)", empty.somePercent, empty.fullPercent)
	}
	if empty.oomKills != 0 || empty.refaultAnon != 0 {
		t.Fatalf("缺失文件时计数应为 0，得到 %d / %d", empty.oomKills, empty.refaultAnon)
	}
}

func TestPressureNote(t *testing.T) {
	if got := pressureNote(ContainerStats{PressureSomePercent: pressureUnknown, PressureFullPercent: pressureUnknown}); got != "内核未提供 PSI" {
		t.Fatalf("PSI 缺失时说明 = %q，期望明确写出原因", got)
	}
	got := pressureNote(ContainerStats{PressureSomePercent: 12, PressureFullPercent: 4, OOMKillCount: 3})
	if got != "full 4.00% · OOM 3 次" {
		t.Fatalf("说明 = %q，期望 full 4.00%% · OOM 3 次", got)
	}
	// full 未知（部分内核只输出 some）时按 0 展示，不能显示 -1%。
	got = pressureNote(ContainerStats{PressureSomePercent: 5, PressureFullPercent: pressureUnknown})
	if got != "full 0.00% · OOM 0 次" {
		t.Fatalf("full 未知时说明 = %q", got)
	}
}

// 压力信号必须跟随可信度校验：读到宿主 cgroup 时整体丢弃，不能拿宿主数据充数。
func TestCollectMemoryPressureSkippedOnHostLeak(t *testing.T) {
	root := t.TempDir()
	// 限额恰好等于宿主内存总量 → 判为读到宿主自身 cgroup。
	// MemTotal 的单位是 kB：1048576 kB 即 1 GiB，与下面 memory.max 的 1 GiB 对应。
	writeCgroupFile(t, root, "memory.max", "1073741824\n")
	writeCgroupFile(t, root, "memory.current", "1024\n")
	writeCgroupFile(t, root, "memory.pressure", "some avg10=88.00 avg60=80.00 avg300=70.00 total=1\nfull avg10=80.00 avg60=70.00 avg300=60.00 total=1\n")
	writeCgroupFile(t, root, "memory.events", "oom_kill 99\n")
	t.Setenv(cgroupRootEnv, root)
	t.Setenv(procRootEnv, fakeProc(t, "0::/\n", map[string]string{"meminfo": "MemTotal:       1048576 kB\n"}))

	stats := collectContainerStats()
	if stats.PressureSomePercent != pressureUnknown {
		t.Fatalf("读到宿主 cgroup 时压力占比应为未知，得到 %v", stats.PressureSomePercent)
	}
	if stats.OOMKillCount != 0 {
		t.Fatalf("读到宿主 cgroup 时 OOM 次数应丢弃，得到 %d", stats.OOMKillCount)
	}
}
