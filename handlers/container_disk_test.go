package handlers

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiskQuotaBytesFromEnv(t *testing.T) {
	cases := map[string]uint64{
		"":       0,
		"15360":  15 * 1024 * 1024 * 1024,
		"0":      0,
		"abc":    0,
		"-1":     0,
		" 512\n": 512 * 1024 * 1024,
	}
	for raw, want := range cases {
		t.Setenv(diskQuotaEnv, raw)
		if got := diskQuotaBytes(); got != want {
			t.Fatalf("LIGHTPANEL_DISK_QUOTA_MB=%q → %d，期望 %d", raw, got, want)
		}
	}
}

// stubDiskUsageProbe 替换 statfs 探针，避免测试依赖真实文件系统类型
// （Windows 上是 NTFS、CI 上可能是 tmpfs，都会让断言不稳定）。
func stubDiskUsageProbe(fstype string, total, used uint64, ok bool) func() {
	previous := diskUsageProbe
	diskUsageProbe = func(string) (uint64, uint64, string, bool) { return total, used, fstype, ok }
	return func() { diskUsageProbe = previous }
}

func TestDiskViewWithoutQuota(t *testing.T) {
	defer stubDiskUsageProbe("", 0, 0, false)()

	note, percent := diskView(0, 345*1024*1024)
	if percent != diskPercentUnknown {
		t.Fatalf("无配额且 statfs 不可信时占比应为未知（%d），得到 %d", diskPercentUnknown, percent)
	}
	if !strings.Contains(note, diskQuotaEnv) {
		t.Fatalf("无配额时应提示注入变量，得到 %q", note)
	}
}

// 未注入配额但文件系统是独立数据卷时，statfs 可信，应降级为整盘口径而不是「未提供」。
func TestDiskViewFallsBackToStatfsOnDedicatedVolume(t *testing.T) {
	total, used := uint64(50<<30), uint64(12<<30)
	defer stubDiskUsageProbe("ext4", total, used, true)()

	note, percent := diskView(0, 0)
	if percent != 24 {
		t.Fatalf("整盘使用率 = %d，期望 24", percent)
	}
	if !strings.Contains(note, "整盘已用 12.0 GB / 50.0 GB") {
		t.Fatalf("应给出与内存卡同构的「已用 / 总量」对照，得到 %q", note)
	}
}

// 沙盒里 statfs 报的是宿主 overlay（Altare 实测 3.5 TB），绝不能当容器配额展示。
func TestDiskViewIgnoresHostOverlayStatfs(t *testing.T) {
	for _, fstype := range []string{"overlay", "overlayfs", "aufs", "tmpfs", "fuse.s3fs"} {
		t.Run(fstype, func(t *testing.T) {
			defer stubDiskUsageProbe(fstype, 3500<<30, 1100<<30, true)()
			_, percent := diskView(0, 100<<20)
			if percent != diskPercentUnknown {
				t.Fatalf("%s 上的 statfs 属宿主聚合视图，占比应为未知，得到 %d", fstype, percent)
			}
		})
	}
}

func TestDiskViewWithQuotaClampsPercent(t *testing.T) {
	quota := uint64(15 * 1024 * 1024 * 1024)
	note, percent := diskView(quota, int64(quota)+1024)
	if percent != 100 {
		t.Fatalf("超额应封顶 100，得到 %d", percent)
	}
	// 大字是百分比，15.0 GB 只出现在小字说明里，与内存、CPU 卡同构。
	if !strings.Contains(note, "面板数据") || !strings.Contains(note, "/ 15.0 GB") {
		t.Fatalf("说明行应为「面板数据 X / 15.0 GB」，得到 %q", note)
	}
}

// 占用率必须严格落在 0~100，界面的 meter 宽度直接取该值。
func TestDiskPercentWithinRange(t *testing.T) {
	quota := uint64(15 * 1024 * 1024 * 1024)
	for _, data := range []int64{0, 1 << 20, int64(quota / 2), int64(quota)} {
		_, percent := diskView(quota, data)
		if percent < 0 || percent > 100 {
			t.Fatalf("data=%d 时占比 %d 越界", data, percent)
		}
	}
}

func TestWalkDirSizeSkipsMissingRoot(t *testing.T) {
	if got := walkDirSize(filepath.Join(t.TempDir(), "not-exist")); got != 0 {
		t.Fatalf("目录不存在应返回 0，得到 %d", got)
	}
}

func TestDataDirUsageCountsRegularFiles(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "apps", "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "config.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "apps", "demo", "bin"), []byte(strings.Repeat("x", 1000)), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := walkDirSize(root); got != 1002 {
		t.Fatalf("目录占用 = %d，期望 1002", got)
	}
}

// 嵌入资源没有 ModTime，必须自带 ETag 并强制回源校验，
// 否则新旧脚本会混用（HTML 已含容器标签而 apps.js 仍是旧版，点了没反应）。
func TestStaticHandlerSendsETagAndRevalidates(t *testing.T) {
	request := func(ifNoneMatch string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/static/apps.js", nil)
		if ifNoneMatch != "" {
			r.Header.Set("If-None-Match", ifNoneMatch)
		}
		w := httptest.NewRecorder()
		staticHandler().ServeHTTP(w, r)
		return w
	}

	first := request("")
	if first.Code != 200 || first.Body.Len() == 0 {
		t.Fatalf("首次请求应返回内容，得到 %d", first.Code)
	}
	if got := first.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q，期望 no-cache", got)
	}
	etag := first.Header().Get("ETag")
	if len(etag) < 4 || !strings.HasPrefix(etag, `"`) {
		t.Fatalf("ETag 缺失或格式错误: %q", etag)
	}

	if again := request(etag); again.Code != 304 || again.Body.Len() != 0 {
		t.Fatalf("带相同 ETag 应 304，得到 %d / %d 字节", again.Code, again.Body.Len())
	}
	if changed := request(`"deadbeef"`); changed.Code != 200 {
		t.Fatalf("ETag 不匹配应重新下发，得到 %d", changed.Code)
	}
}
