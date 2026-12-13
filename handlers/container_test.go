package handlers

import (
	"bytes"
	"encoding/json"
	"html/template"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lightpanel/models"
)

// 这些用例对应规范 D2（新增 HTTP 路由必须有测试）与 F3（实现与文档一致）。
// 重点覆盖三类易错点：cgroup 的 "max" 语义、cpu.max 的 quota/period 换算、
// cgroup v1 与 v2 的 CPU 累计单位差异。

func TestParseCgroupUint(t *testing.T) {
	cases := []struct {
		name   string
		text   string
		want   uint64
		wantOK bool
	}{
		{"普通数值", "197009408\n", 197009408, true},
		{"带前导空格", "  4724461568 ", 4724461568, true},
		{"不限制标记 max", "max", 0, false},
		{"空文件", "", 0, false},
		{"仅空白", "  \n\t", 0, false},
		{"非法内容", "not-a-number", 0, false},
		{"零值有效", "0", 0, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseCgroupUint(tc.text)
			if got != tc.want || ok != tc.wantOK {
				t.Fatalf("parseCgroupUint(%q) = (%d, %v)，期望 (%d, %v)", tc.text, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestParseCPUMax(t *testing.T) {
	cases := []struct {
		name   string
		text   string
		want   float64
		wantOK bool
	}{
		{"实测沙盒配额 1.26 核", "126000 100000", 1.26, true},
		{"整两核", "200000 100000", 2, true},
		{"不限", "max 100000", 0, false},
		{"缺字段", "126000", 0, false},
		{"period 为 0", "126000 0", 0, false},
		{"空内容", "", 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseCPUMax(tc.text)
			if ok != tc.wantOK {
				t.Fatalf("parseCPUMax(%q) ok = %v，期望 %v", tc.text, ok, tc.wantOK)
			}
			if ok && got != tc.want {
				t.Fatalf("parseCPUMax(%q) = %v，期望 %v", tc.text, got, tc.want)
			}
		})
	}
}

func TestParseCPUStatUsec(t *testing.T) {
	v2Stat := "usage_usec 997131675\nuser_usec 800000000\nsystem_usec 197131675\nnr_periods 0\n"
	if got, ok := parseCPUStatUsec(v2Stat, false); !ok || got != 997131675 {
		t.Fatalf("v2 cpu.stat 解析 = (%d, %v)，期望 (997131675, true)", got, ok)
	}
	if _, ok := parseCPUStatUsec("nr_periods 10\n", false); ok {
		t.Fatal("缺少 usage_usec 时应返回 false")
	}
	// v1 的 cpuacct.usage 是纳秒单值，必须换算成微秒
	if got, ok := parseCPUStatUsec("2400000000", true); !ok || got != 2400000 {
		t.Fatalf("v1 cpuacct.usage 解析 = (%d, %v)，期望 (2400000, true)", got, ok)
	}
	if _, ok := parseCPUStatUsec("max", true); ok {
		t.Fatal("v1 不限值应返回 false")
	}
}

func TestCollectContainerStats(t *testing.T) {
	stats := collectContainerStats()
	if stats.Detected && stats.MemLimitBytes == 0 {
		t.Fatal("Detected 为真时 MemLimitBytes 不应为 0")
	}
	if stats.MemUsedPercent < 0 || stats.MemUsedPercent > 100 {
		t.Fatalf("内存占比越界: %.2f", stats.MemUsedPercent)
	}
	if stats.CPUUsedPercent < 0 || stats.CPUUsedPercent > 100 {
		t.Fatalf("CPU 占比越界: %.2f", stats.CPUUsedPercent)
	}
	if stats.Detected && stats.MemUsedBytes > stats.MemLimitBytes {
		t.Fatalf("已用内存 %d 超过限额 %d", stats.MemUsedBytes, stats.MemLimitBytes)
	}
}

func TestBuildContainerView(t *testing.T) {
	view := buildContainerView()
	if view.MemLimitText == "" || view.CPUCoresText == "" || view.PidsLimitText == "" || view.SwapLimitText == "" {
		t.Fatalf("派生文案存在空值: %+v", view)
	}
	if view.Detected && view.MemLimitText == "不限" {
		t.Fatal("检测为容器时内存限额不应显示为不限")
	}
	if view.Detected && view.PidsLimitText == "不限" {
		t.Fatal("检测为容器时 PIDs 上限不应显示为不限")
	}
}

func TestAPIContainer(t *testing.T) {
	recorder := httptest.NewRecorder()
	apiContainer(recorder, httptest.NewRequest("GET", "/api/container", nil))

	if recorder.Code != 200 {
		t.Fatalf("状态码 = %d，期望 200", recorder.Code)
	}
	if got := recorder.Header().Get("Content-Type"); got != "application/json" {
		t.Fatalf("Content-Type = %q，期望 application/json", got)
	}
	if got := recorder.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q，期望 no-store", got)
	}
	var payload ContainerStats
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("响应不是合法 JSON: %v", err)
	}
	if payload.ID == "" {
		t.Fatal("容器 ID（主机名）不应为空")
	}
}

func TestAPIContainerRejectsNonGET(t *testing.T) {
	recorder := httptest.NewRecorder()
	apiContainer(recorder, httptest.NewRequest("POST", "/api/container", nil))
	if recorder.Code != 405 {
		t.Fatalf("状态码 = %d，期望 405", recorder.Code)
	}
}

func TestShortID(t *testing.T) {
	if got := shortID("0eb730dd-5bd1-4402-a16a-a0d8bfd493c7"); got != "0eb730dd-5bd" {
		t.Fatalf("长 ID 截断 = %q，期望 0eb730dd-5bd", got)
	}
	if got := shortID("short"); got != "short" {
		t.Fatalf("短 ID 不应截断，得到 %q", got)
	}
}

func writeCgroupFile(t *testing.T, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// 用实测沙盒数值构造 cgroup v2 文件布局，验证解析链路端到端正确，
// 而不是只验证单个解析函数。
func TestCollectContainerStatsFromCgroupV2(t *testing.T) {
	root := t.TempDir()
	writeCgroupFile(t, root, "memory.max", "4724461568\n")
	writeCgroupFile(t, root, "memory.current", "197009408\n")
	writeCgroupFile(t, root, "memory.peak", "861016064\n")
	writeCgroupFile(t, root, "cpu.max", "126000 100000\n")
	writeCgroupFile(t, root, "pids.max", "512\n")
	writeCgroupFile(t, root, "pids.current", "92\n")
	writeCgroupFile(t, root, "memory.swap.max", "max\n")
	writeCgroupFile(t, root, "memory.swap.current", "14450688\n")
	writeCgroupFile(t, root, "memory.swap.peak", "17432576\n")
	// 以下三项为实测值：PSI 停滞几乎为零、无 OOM、匿名页重读 579 次。
	writeCgroupFile(t, root, "memory.pressure", "some avg10=0.00 avg60=0.00 avg300=0.00 total=139527\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=134050\n")
	writeCgroupFile(t, root, "memory.events", "low 0\nhigh 0\nmax 0\noom 0\noom_kill 0\noom_group_kill 0\n")
	writeCgroupFile(t, root, "memory.stat", "anon 55300096\nfile 223608832\nworkingset_refault_anon 579\npgmajfault 7322\n")
	t.Setenv(cgroupRootEnv, root)
	// 隔断真实 /proc：在 Linux 上跑测试时会读到真实 meminfo，
	// 若宿主内存恰好接近 4.4 GiB，会被可信度校验判成「读到宿主 cgroup」。
	t.Setenv(procRootEnv, fakeProc(t, "0::/\n", map[string]string{"meminfo": "MemTotal:       1073741824 kB\n"}))

	stats := collectContainerStats()
	if !stats.Detected {
		t.Fatal("应识别为容器")
	}
	if stats.MemLimitBytes != 4724461568 || stats.MemUsedBytes != 197009408 || stats.MemPeakBytes != 861016064 {
		t.Fatalf("内存字段解析错误: %+v", stats)
	}
	if stats.MemUsedPercent != 4.17 {
		t.Fatalf("内存占比 = %.2f，期望 4.17（197009408 B / 4724461568 B）", stats.MemUsedPercent)
	}
	if stats.CPULimitCores != 1.26 {
		t.Fatalf("CPU 配额 = %v，期望 1.26", stats.CPULimitCores)
	}
	if stats.PidsLimit != 512 || stats.PidsCurrent != 92 {
		t.Fatalf("PIDs 解析错误: %d / %d", stats.PidsCurrent, stats.PidsLimit)
	}
	if stats.SwapLimitBytes != 0 || stats.SwapUsedBytes != 14450688 {
		t.Fatalf("Swap 解析错误: 已用 %d 上限 %d（max 应判为不限 0）", stats.SwapUsedBytes, stats.SwapLimitBytes)
	}
	if stats.SwapPeakBytes != 17432576 {
		t.Fatalf("Swap 峰值 = %d，期望 17432576", stats.SwapPeakBytes)
	}
	// 压力信号：沙盒实测停滞为零、无 OOM、匿名页重读 579 次。
	if stats.PressureSomePercent != 0 || stats.PressureFullPercent != 0 {
		t.Fatalf("PSI 解析错误: some=%.2f full=%.2f，期望均为 0", stats.PressureSomePercent, stats.PressureFullPercent)
	}
	if stats.OOMKillCount != 0 {
		t.Fatalf("OOM 次数 = %d，期望 0", stats.OOMKillCount)
	}
	if stats.RefaultAnonCount != 579 {
		t.Fatalf("匿名页重读次数 = %d，期望 579", stats.RefaultAnonCount)
	}
}

// cgroup v1 路径与 v2 不同，且 v1 用 8 EiB 魔数表示不限，两者都必须正确退化。
func TestCollectContainerStatsFromCgroupV1(t *testing.T) {
	root := t.TempDir()
	writeCgroupFile(t, root, "memory/memory.limit_in_bytes", "2147483648\n")
	writeCgroupFile(t, root, "memory/memory.usage_in_bytes", "536870912\n")
	writeCgroupFile(t, root, "memory/memory.max_usage_in_bytes", "1073741824\n")
	writeCgroupFile(t, root, "cpu/cpu.cfs_quota_us", "50000\n")
	writeCgroupFile(t, root, "cpu/cpu.cfs_period_us", "100000\n")
	writeCgroupFile(t, root, "pids/pids.max", "256\n")
	writeCgroupFile(t, root, "pids/pids.current", "10\n")
	t.Setenv(cgroupRootEnv, root)
	t.Setenv(procRootEnv, fakeProc(t, "0::/\n", map[string]string{"meminfo": "MemTotal:       1073741824 kB\n"}))

	stats := collectContainerStats()
	if !stats.Detected || stats.MemLimitBytes != 2147483648 || stats.MemUsedPercent != 25 {
		t.Fatalf("v1 内存解析错误: %+v", stats)
	}
	if stats.CPULimitCores != 0.5 {
		t.Fatalf("v1 CPU 配额 = %v，期望 0.5", stats.CPULimitCores)
	}
	if stats.PidsLimit != 256 || stats.PidsCurrent != 10 {
		t.Fatalf("v1 PIDs 解析错误: %d / %d", stats.PidsCurrent, stats.PidsLimit)
	}
}

func TestCollectContainerStatsUnlimitedIsNotContainer(t *testing.T) {
	root := t.TempDir()
	writeCgroupFile(t, root, "memory/memory.limit_in_bytes", "9223372036854771712\n")
	writeCgroupFile(t, root, "memory/memory.usage_in_bytes", "1024\n")
	t.Setenv("LIGHTPANEL_CGROUP_ROOT", root)

	stats := collectContainerStats()
	if stats.Detected {
		t.Fatal("v1 的 8 EiB 魔数是「不限」，不应判为容器限额")
	}
	if stats.MemLimitBytes != 0 {
		t.Fatalf("不限时应为 0，得到 %d", stats.MemLimitBytes)
	}
}

// Windows 开发机上 Detected 恒为 false，容器分支的模板永远不会被 TestAllTemplatesRender 渲染到，
// 因此用构造的视图单独覆盖一次，避免模板语法或字段名写错却测不出来。
func TestIndexTemplateRendersContainerScope(t *testing.T) {
	InitTemplates()
	view := containerView{
		Detected: true, ID: "0eb730dd-5bd", OS: "Ubuntu 26.04.1 LTS",
		MemPercent: 4.17, CPUPercent: 12.35,
		MemUsedText: "197.0 MB", MemLimitText: "4.4 GB", MemPeakText: "861.0 MB",
		CPUCoresText: "1.26", PidsUsed: 92, PidsLimitText: "512",
		SwapUsedText: "14.4 MB", SwapLimitText: "不限", SwapPeakText: "16.6 MB",
		DiskNoteText: "面板数据 345.2 MB / 15.0 GB", DiskUsedPercent: 2.25,
		PressurePercent: 0, PressureNoteText: "full 0.00% · OOM 0 次",
	}
	data := map[string]any{
		"Apps": map[string]models.Project{}, "Cpu": 1.0, "Mem": 2.0, "Disk": 3.0, "ProcNum": 4,
		"Ctr": view, "Uptime": "9天14时", "Sidebar": template.HTML(""), "Topbar": template.HTML(""),
		"BgUrl": "", "FirstLogin": false, "FailInfo": (*FailInfo)(nil), "CreateErr": "",
	}
	var index bytes.Buffer
	if err := htmlRender.ExecuteTemplate(&index, "index", data); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`data-scope="container"`, `data-ctr-metric="mem_used_percent"`, `data-ctr-metric="disk_used_percent"`, `data-ctr-text="cores"`, "1.26", "512", "Ubuntu 26.04.1 LTS", "15.0 GB", `data-scope-panel="container" style="display:none`} {
		if !strings.Contains(index.String(), want) {
			t.Fatalf("首页容器视图缺少 %q", want)
		}
	}

	var system bytes.Buffer
	if err := htmlRender.ExecuteTemplate(&system, "system", data); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"容器视图", "内存·占限额", "配额 1.26 核", "上限 512", "磁盘·占配额", "15.0 GB", "内存压力", "full 0.00% · OOM 0 次"} {
		if !strings.Contains(system.String(), want) {
			t.Fatalf("系统监控页容器视图缺少 %q", want)
		}
	}
	// Swap 不再独立成卡（受限沙盒里无上限、占比算不出来），数值降级到说明行。
	if !strings.Contains(system.String(), "Swap 14.4 MB / 不限（峰值 16.6 MB）") {
		t.Fatal("Swap 数值应并入说明行，且带峰值")
	}

	// 占比不可计算时（无配额且 statfs 不可信）必须显示占位符，不能渲染成 0%——
	// 后者会被读成「几乎没占用」，是比不显示更误导的结论。
	data["Ctr"] = containerView{
		Detected: true, ID: view.ID, MemPercent: 4.17, CPUPercent: 12.35,
		MemUsedText: "197.0 MB", MemLimitText: "4.4 GB", CPUCoresText: "1.26",
		PidsUsed: 92, PidsLimitText: "512", SwapUsedText: "14.4 MB", SwapLimitText: "不限",
		DiskNoteText: "面板数据 345.2 MB · 配额未提供", DiskUsedPercent: diskPercentUnknown,
	}
	var unknown bytes.Buffer
	if err := htmlRender.ExecuteTemplate(&unknown, "index", data); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(unknown.String(), `data-ctr-metric="disk_used_percent">—</span>`) {
		t.Fatalf("占比未知时磁盘卡应显示占位符，实际渲染：%s", diskCardFragment(unknown.String()))
	}

	// PSI 缺失（内核 < 4.20 或未启用 CONFIG_PSI）时同样不能落成 0%——
	// 0% 会被读成「完全没压力」，与磁盘卡的取舍一致。
	data["Ctr"] = containerView{
		Detected: true, ID: view.ID, MemPercent: 4.17, CPUPercent: 12.35,
		MemUsedText: "197.0 MB", MemLimitText: "4.4 GB", CPUCoresText: "1.26",
		PidsUsed: 92, PidsLimitText: "512", SwapUsedText: "14.4 MB", SwapLimitText: "不限",
		DiskNoteText: "面板数据 345.2 MB / 15.0 GB", DiskUsedPercent: 2.25,
		PressurePercent: pressureUnknown, PressureNoteText: "内核未提供 PSI",
	}
	var noPSI bytes.Buffer
	if err := htmlRender.ExecuteTemplate(&noPSI, "system", data); err != nil {
		t.Fatal(err)
	}
	// 压力卡现在带 data-ctr-metric 锚点供 5 秒局部刷新写入，占位符落在 span 内。
	if !strings.Contains(noPSI.String(), `data-ctr-metric="pressure_some_percent">—</span>`) {
		t.Fatal("PSI 缺失时压力卡应显示占位符而不是 0%")
	}
	if strings.Contains(noPSI.String(), `data-ctr-metric="pressure_some_percent">0.00`) {
		t.Fatal("PSI 缺失时不得渲染成 0.00%，会被读成完全没压力")
	}
	if !strings.Contains(noPSI.String(), "内核未提供 PSI") {
		t.Fatal("PSI 缺失时应说明原因，而不是留空让读者以为没有压力")
	}
}

// diskCardFragment 截出磁盘卡附近的片段，供断言失败时定位，避免打印整页 HTML。
func diskCardFragment(rendered string) string {
	const mark = `data-ctr-metric="disk_used_percent"`
	at := strings.Index(rendered, mark)
	if at < 0 {
		return "（未渲染出磁盘占比节点）"
	}
	end := at + 160
	if end > len(rendered) {
		end = len(rendered)
	}
	return rendered[at:end]
}
