package handlers

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"lightpanel/config"
)

func TestReadProcFirstLine(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "procfile")
	if err := os.WriteFile(p, []byte("  hello-world  \nsecond line\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if got := readProcFirstLine(p); got != "hello-world" {
		t.Fatalf("首行应去空白，实际 %q", got)
	}
	if got := readProcFirstLine(filepath.Join(dir, "missing")); got != "" {
		t.Fatalf("文件不存在应返回空串，实际 %q", got)
	}
}

func TestBuildContainerInfoUsesViewValues(t *testing.T) {
	// 限额文案来自同一份 view（复用采集结果），身份类字段读不到时回落「—」。
	view := containerView{
		Detected:      true,
		ID:            "abc123def456",
		OS:            "Ubuntu 26.04.1 LTS",
		MemLimitText:  "4.00 GiB",
		CPUCoresText:  "1.26",
		PidsLimitText: "4096",
	}
	info := buildContainerInfo(view)
	if info.ID != view.ID || info.ImageOS != view.OS {
		t.Fatalf("身份字段应取自 view，实际 ID=%q OS=%q", info.ID, info.ImageOS)
	}
	if info.MemLimit != "4.00 GiB" || info.CPUCores != "1.26" || info.PidsLimit != "4096" {
		t.Fatalf("限额文案应取自 view，实际 %+v", info)
	}
	if !info.Detected {
		t.Fatal("Detected 应透传")
	}
}

func TestBuildContainerInfoEmptyViewShowsDash(t *testing.T) {
	// 非容器环境或读不到时显示「—」，不能显示空串或假数字。
	info := buildContainerInfo(containerView{})
	if info.ID != "—" || info.ImageOS != "—" {
		t.Fatalf("空身份应显示「—」，实际 ID=%q OS=%q", info.ID, info.ImageOS)
	}
	if info.Kernel == "" || info.Arch == "" || info.Address == "" || info.CgroupVer == "" {
		t.Fatalf("各字段都应非空的占位符，实际 %+v", info)
	}
}

func TestFirstContainerIPSkipsLoopback(t *testing.T) {
	// 本机至少有回环口，函数不能把 127.0.0.1 当容器 IP 返回。
	ip := firstContainerIP()
	if ip == "127.0.0.1" || ip == "::1" {
		t.Fatalf("回环地址不应作为容器 IP，实际 %q", ip)
	}
	// 允许为空（无容器网络）或合法 IPv4。
	if ip != "" && len(ip) > 15 {
		t.Fatalf("返回值不像 IPv4：%q", ip)
	}
}

func TestFormatPanelUptime(t *testing.T) {
	// 分档边界：≥1天、≥1时、≥1分、秒级；负时长回落 0 秒，绝不出现负号。
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "0秒"},
		{59 * time.Second, "59秒"},
		{60 * time.Second, "1分"},
		{3599 * time.Second, "59分"},
		{3600 * time.Second, "1时0分"},
		{86399 * time.Second, "23时59分"},
		{86400 * time.Second, "1天0时"},
		{90061 * time.Second, "1天1时"},
		{-5 * time.Second, "0秒"},
	}
	for _, c := range cases {
		if got := formatPanelUptime(c.d); got != c.want {
			t.Errorf("formatPanelUptime(%s) = %q, 想要 %q", c.d, got, c.want)
		}
	}
}

func TestBuildContainerInfoCarriesPanelVersionAndUptime(t *testing.T) {
	// 面板版本取 ldflags 注入的 config.Version，运行时长取面板进程自身值，两者都不因容器形态而回退。
	info := buildContainerInfo(containerView{Detected: true})
	if info.PanelVersion != config.Version {
		t.Fatalf("面板版本应为注入的 config.Version=%q，实际 %q", config.Version, info.PanelVersion)
	}
	if info.PanelUptime == "" || info.PanelUptime == "—" {
		t.Fatalf("运行时长应有实际值，实际 %q", info.PanelUptime)
	}
}
