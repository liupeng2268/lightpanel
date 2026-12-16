package handlers

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
	_ "time/tzdata" // 内嵌 IANA 时区库：受限沙盒镜像普遍没有 /usr/share/zoneinfo

	"lightpanel/config"
)

// 定时任务时区（alt.24）。
//
// 为什么需要独立时区：受限沙盒的系统时区通常是 UTC，而 cron 表达式按"服务器本地时间"
// 解释，于是 `0 3 * * *` 会在北京时间 11:00 触发 —— 用户看到卡片上写着"每天 03:00"、
// 等到第二天 03:00 却没有日志，只会判定成"没执行"。把时区从"隐式跟随系统"改成
// "显式可见、可切换"，比在文档里写一句"按服务器时间"更可靠。
//
// 取值来源只有一处：config/cron_settings.json（{ "timezone": "Asia/Shanghai" }）。
// 空字符串表示跟随服务器本地时区（默认，与 crontab 语义一致）。
// 不读环境变量，避免"部署时注入、watchdog 重启后丢失"的两套真相。
type cronSettings struct {
	TimeZone string `json:"timezone"`
}

// cronZoneInfo 是下发给前端的时区描述，前端只负责展示，不再自己推算偏移。
type cronZoneInfo struct {
	TimeZone   string `json:"timezone"`    // 配置的 IANA 名称，空 = 跟随服务器
	Label      string `json:"label"`       // 如 "Asia/Shanghai（UTC+08:00）"
	Abbr       string `json:"abbr"`        // 当前生效的时区缩写，如 "CST"
	OffsetSec  int    `json:"offset_sec"`  // 当前偏移秒数（含夏令时）
	FollowHost bool   `json:"follow_host"` // 是否跟随服务器本地时区
}

type cronZoneOption struct {
	Name  string `json:"name"`
	Label string `json:"label"`
}

var (
	cronSetMu   sync.Mutex
	cronSetData *cronSettings
	cronSetLoc  *time.Location
)

// cronZoneCandidates 是页面上可选的常用时区（不是白名单，任意 IANA 名称都能通过 API 设置）。
var cronZoneCandidates = []struct{ Name, Title string }{
	{"Asia/Shanghai", "北京 / 上海"},
	{"Asia/Singapore", "新加坡"},
	{"Asia/Tokyo", "东京"},
	{"UTC", "协调世界时"},
	{"Europe/London", "伦敦"},
	{"America/New_York", "纽约"},
	{"Australia/Sydney", "悉尼"},
}

func loadCronSettingsLocked() cronSettings {
	if cronSetData != nil {
		return *cronSetData
	}
	var s cronSettings
	_ = LoadJSON(config.ConfigCronSet, &s)
	s.TimeZone = strings.TrimSpace(s.TimeZone)
	cronSetData = &s
	cronSetLoc = resolveCronLocation(s.TimeZone)
	return s
}

func cronSettingsGet() cronSettings {
	cronSetMu.Lock()
	defer cronSetMu.Unlock()
	return loadCronSettingsLocked()
}

// resolveCronLocation 把配置项解析成 *time.Location；空或非法一律回落到服务器本地时区。
func resolveCronLocation(zone string) *time.Location {
	zone = strings.TrimSpace(zone)
	if zone == "" {
		return time.Local
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		log.Printf("[cron] 时区 %q 无法加载，回落到服务器本地时区: %v", zone, err)
		return time.Local
	}
	return loc
}

// cronSettingsSet 校验并保存时区（空 = 跟随服务器）。保存成功才更新内存缓存。
func cronSettingsSet(zone string) error {
	zone = strings.TrimSpace(zone)
	if zone != "" {
		if _, err := time.LoadLocation(zone); err != nil {
			return fmt.Errorf("无法识别的时区 %q（应为 IANA 名称，如 Asia/Shanghai）", zone)
		}
	}
	if err := WriteJSON(config.ConfigCronSet, cronSettings{TimeZone: zone}); err != nil {
		return err
	}
	cronSetMu.Lock()
	cronSetData = &cronSettings{TimeZone: zone}
	cronSetLoc = resolveCronLocation(zone)
	cronSetMu.Unlock()
	return nil
}

// cronLocation 返回 cron 表达式当前生效的时区。
func cronLocation() *time.Location {
	cronSetMu.Lock()
	defer cronSetMu.Unlock()
	loadCronSettingsLocked()
	return cronSetLoc
}

// cronNow 是定时任务模块唯一的"现在"：所有表达式计算与日志时间都走它。
func cronNow() time.Time { return time.Now().In(cronLocation()) }

// offsetLabel 把偏移秒数格式化成 "+08:00" / "-05:30"。
func offsetLabel(sec int) string {
	sign := "+"
	if sec < 0 {
		sign = "-"
		sec = -sec
	}
	return fmt.Sprintf("%s%02d:%02d", sign, sec/3600, (sec%3600)/60)
}

// cronZoneInfoNow 生成当前时区描述（含夏令时后的实际偏移）。
func cronZoneInfoNow() cronZoneInfo {
	s := cronSettingsGet()
	loc := cronLocation()
	now := time.Now().In(loc)
	abbr, off := now.Zone()
	info := cronZoneInfo{TimeZone: s.TimeZone, Abbr: abbr, OffsetSec: off, FollowHost: s.TimeZone == ""}
	if info.FollowHost {
		info.Label = fmt.Sprintf("服务器本地 %s（UTC%s）", abbr, offsetLabel(off))
	} else {
		info.Label = fmt.Sprintf("%s（UTC%s）", s.TimeZone, offsetLabel(off))
	}
	return info
}

// cronZoneOptions 给前端的时区下拉框，标签里带实际偏移，避免用户猜。
func cronZoneOptions() []cronZoneOption {
	out := make([]cronZoneOption, 0, len(cronZoneCandidates))
	now := time.Now()
	for _, c := range cronZoneCandidates {
		loc, err := time.LoadLocation(c.Name)
		if err != nil {
			continue
		}
		_, off := now.In(loc).Zone()
		out = append(out, cronZoneOption{
			Name:  c.Name,
			Label: fmt.Sprintf("%s · UTC%s", c.Title, offsetLabel(off)),
		})
	}
	return out
}

// cronFormatTime 按当前时区格式化时刻；零值返回 "—"。
func cronFormatTime(unix int64, layout string) string {
	if unix <= 0 {
		return "—"
	}
	return time.Unix(unix, 0).In(cronLocation()).Format(layout)
}
