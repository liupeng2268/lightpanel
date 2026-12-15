package handlers

import (
	"testing"
	"time"
)

func TestParseCronSchedule(t *testing.T) {
	cases := []struct {
		expr string
		ok   bool
	}{
		{"* * * * *", true},
		{"*/5 * * * *", true},
		{"0 3 * * *", true},
		{"30 4 1,15 * 1-5", true},
		{"0-30/10 * * * *", true},
		{"59 23 31 12 6", true},
		{"60 * * * *", false},  // 分钟越界
		{"0 24 * * *", false},  // 小时越界
		{"0 3 * * 7", false},   // 周越界（0-6）
		{"0 3 * *", false},     // 只有 4 段
		{"0 3 * * * *", false}, // 6 段
		{"*/0 * * * *", false}, // 步长为 0
		{"a * * * *", false},   // 非数值
		{"1-9-3 * * * *", false},
	}
	for _, c := range cases {
		_, err := parseCronSchedule(c.expr)
		if (err == nil) != c.ok {
			t.Errorf("parseCronSchedule(%q) err=%v，期望 ok=%v", c.expr, err, c.ok)
		}
	}
}

func TestNextCronRunCommon(t *testing.T) {
	// 沙盒/CI 可能是任意时区，用 UTC 构造基准再校验相对关系。
	base := time.Date(2026, 12, 15, 10, 30, 0, 0, time.UTC) // 周二
	cases := []struct {
		expr    string
		waitMin int // 期望的下一次触发距基准的分钟数
	}{
		{"* * * * *", 1},
		{"*/5 * * * *", 5},
		{"0 * * * *", 30},
		{"0 3 * * *", 16*60 + 30}, // 次日 03:00
		{"30 4 * * 1-5", 18 * 60}, // 次日（周三）04:30
		{"0 0 29 2 *", 0},         // 单独用例处理
	}
	for _, c := range cases {
		next, err := nextCronRun(c.expr, base)
		if err != nil {
			t.Errorf("nextCronRun(%q) 出错: %v", c.expr, err)
			continue
		}
		if c.waitMin == 0 {
			continue
		}
		got := next.Sub(base).Minutes()
		if got != float64(c.waitMin) {
			t.Errorf("nextCronRun(%q) 距基准 %v 分钟，期望 %d", c.expr, got, c.waitMin)
		}
	}
}

func TestNextCronRunFeb29(t *testing.T) {
	// 2 月 29 日这类低频表达式必须能被找到，且不能陷入死循环。
	base := time.Date(2027, 3, 1, 0, 0, 0, 0, time.UTC)
	next, err := nextCronRun("0 0 29 2 *", base)
	if err != nil {
		t.Fatalf("2 月 29 日表达式应可计算: %v", err)
	}
	if want := time.Date(2028, 2, 29, 0, 0, 0, 0, time.UTC); !next.Equal(want) {
		t.Errorf("下一次 2 月 29 日 = %v，期望 %v", next, want)
	}
}

func TestNextCronRunRejectsInvalid(t *testing.T) {
	if _, err := nextCronRun("bad", time.Now()); err == nil {
		t.Fatal("非法表达式应报错")
	}
}

func TestDescribeSchedule(t *testing.T) {
	cases := []struct {
		expr, want string
	}{
		{"* * * * *", "每分钟"},
		{"0 * * * *", "每小时整点"},
		{"*/5 * * * *", "每 5 分钟"},
		{"0 3 * * *", "每天 03:00"},
		{"0 3 * * 1", "每周一 03:00"},
		{"0 3 * * 0", "每周日 03:00"},
		{"0 3 1 * *", "每月 1 日 03:00"},
		{"30 4 1,15 * 1-5", "30 4 1,15 * 1-5（服务器本地时间）"},
	}
	for _, c := range cases {
		if got := describeSchedule(c.expr); got != c.want {
			t.Errorf("describeSchedule(%q) = %q，期望 %q", c.expr, got, c.want)
		}
	}
}

func TestFormatDuration(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{1500 * time.Millisecond, "1 秒"},
		{90 * time.Second, "1 分 30 秒"},
	}
	for _, c := range cases {
		if got := formatDuration(c.d); got != c.want {
			t.Errorf("formatDuration(%v) = %q，期望 %q", c.d, got, c.want)
		}
	}
}
