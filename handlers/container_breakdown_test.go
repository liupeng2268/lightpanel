package handlers

import "testing"

// memory.stat 的真实内容片段（Altare 沙盒实测，单位字节）。
const memoryStatSample = `anon 53379072
file 236490752
kernel 12840960
kernel_stack 1556480
sock 4096
shmem 36864
file_mapped 97116160
inactive_file 58830848
active_file 177635328
slab 8161960
pgfault 17916892
pgmajfault 7371
`

func TestParseMemoryBreakdown(t *testing.T) {
	cases := []struct {
		name       string
		text       string
		wantOK     bool
		wantAnon   uint64
		wantFile   uint64
		wantKernel uint64
	}{
		{"实测内容", memoryStatSample, true, 53379072, 236490752, 12840960},
		{"缺 kernel 视为不可用", "anon 1024\nfile 2048\n", false, 0, 0, 0},
		{"空内容视为不可用", "", false, 0, 0, 0},
		// anon_thp 是独立键，必须用精确匹配，否则会误把 anon_thp 当成 anon。
		{"前缀相同的键不得误配", "anon_thp 4096\nfile 2048\nkernel 1024\n", false, 0, 0, 0},
		{"零值仍是有效数据", "anon 0\nfile 0\nkernel 0\n", true, 0, 0, 0},
		{"多列行忽略", "anon 1024 extra\nfile 2048\nkernel 512\n", false, 0, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := parseMemoryBreakdown(tc.text)
			if got.ok != tc.wantOK {
				t.Fatalf("ok = %v，期望 %v", got.ok, tc.wantOK)
			}
			if !tc.wantOK {
				return
			}
			if got.anon != tc.wantAnon || got.file != tc.wantFile || got.kernel != tc.wantKernel {
				t.Fatalf("构成 = (%d, %d, %d)，期望 (%d, %d, %d)",
					got.anon, got.file, got.kernel, tc.wantAnon, tc.wantFile, tc.wantKernel)
			}
		})
	}
}

func TestMemSplitNote(t *testing.T) {
	// 文案里必须写明「缓存」，否则用户会把可回收的页缓存算成进程占用。
	got := memSplitNote(memoryBreakdown{anon: 1024 * 1024, file: 4 * 1024 * 1024, kernel: 512 * 1024, ok: true})
	want := "进程 1.0 MB · 缓存 4.0 MB · 内核 512.0 KB"
	if got != want {
		t.Fatalf("文案 = %q，期望 %q", got, want)
	}

	if got := memSplitNote(memoryBreakdown{}); got != "" {
		t.Fatalf("不可用时应为空串，得到 %q", got)
	}
}

func TestProcOwner(t *testing.T) {
	const self = int32(100)
	parent := map[int32]int32{
		100: 1,   // 面板自身
		200: 100, // 面板的直接子进程（托管应用）
		201: 200, // 应用派生的孙进程
		300: 1,   // 平台进程
		400: 400, // 自指，防止环导致死循环
	}
	cases := []struct {
		pid  int32
		want string
	}{
		{100, "面板"},
		{200, "应用"},
		{201, "应用"},
		{300, "系统"},
		{400, "系统"},
		{999, "系统"}, // 父进程已退出、不在快照里
	}
	for _, tc := range cases {
		if got := procOwner(tc.pid, self, parent); got != tc.want {
			t.Fatalf("procOwner(%d) = %q，期望 %q", tc.pid, got, tc.want)
		}
	}
}
