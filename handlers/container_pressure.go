package handlers

import (
	"math"
	"path/filepath"
	"strconv"
	"strings"
)

// 内存压力与换页受害程度。
//
// 在「无法用 Docker」的受限沙盒里，把 Swap 独立成卡价值很低：平台通常不给容器
// 设 swap 上限（memory.swap.max 为 max），占比无从计算；换页介质可能是 zram
// （压缩后仍驻内存，微秒级）而不是磁盘（毫秒级），同一串数字含义完全不同。
// 真正能回答「这个容器卡不卡、会不会被杀」的是下面三项：
//
//	memory.pressure  some/full avg10        停滞时间占比（%，需内核 4.20+ 且 CONFIG_PSI）
//	memory.events    oom_kill               容器被 OOM Killer 干掉的累计次数
//	memory.stat      workingset_refault_anon 匿名页换出后被重新读回的次数
//
// 三者都是 cgroup v2 标准文件，不需要平台配合，换到任何同类沙盒都成立。
// 读取失败一律视为「未知」，由调用方渲染占位符，绝不填 0 冒充「无压力」——
// 0% 会被读成「完全没压力」，比不显示更误导（同 container_disk.go 的取舍）。

// pressureUnknown 表示压力占比不可计算（PSI 缺失或数值非法）。
// 与 diskPercentUnknown 同为「不可计算」哨兵，语义各自独立、不互相借用。
// 用 -1.0 而非 0：0% 会被读成「完全没有压力」，比不显示更误导。
const pressureUnknown = -1.0

// memoryPressure 是一次内存压力采样的结果。
type memoryPressure struct {
	somePercent float64 // -1 表示不可用
	fullPercent float64 // -1 表示不可用
	oomKills    int64   // memory.events 的 oom_kill
	refaultAnon uint64  // memory.stat 的 workingset_refault_anon
}

// clampPercent 把 PSI 的 avg10（0-100 的浮点百分比）收敛到两位小数。
// 负值与 NaN 视为不可用：NaN 参与四舍五入没有意义，必须先拦掉。
func clampPercent(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
		return pressureUnknown
	}
	if value > 100 {
		return 100
	}
	return roundPercent(value)
}

// parsePressure 解析 memory.pressure 的 some / full 两行，取 avg10。
//
// 行格式：some avg10=0.00 avg60=0.00 avg300=0.00 total=139527
// avg10 是「最近 10 秒内因内存停滞的时间占比」，与相邻卡片的百分比语义一致；
// total 是累计微秒，缺起点时无法判读，因此不使用。
func parsePressure(text string) (somePercent, fullPercent float64) {
	somePercent, fullPercent = pressureUnknown, pressureUnknown
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		var target *float64
		switch fields[0] {
		case "some":
			target = &somePercent
		case "full":
			target = &fullPercent
		default:
			continue
		}
		for _, field := range fields[1:] {
			if !strings.HasPrefix(field, "avg10=") {
				continue
			}
			if value, err := strconv.ParseFloat(strings.TrimPrefix(field, "avg10="), 64); err == nil {
				*target = clampPercent(value)
			}
			break
		}
	}
	return somePercent, fullPercent
}

// parseKeyValueCount 从「key value」逐行格式里取某个计数值。
// memory.events 与 memory.stat 都是这个格式，故共用一份解析。
func parseKeyValueCount(text, key string) (uint64, bool) {
	for _, line := range strings.Split(text, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[0] != key {
			continue
		}
		value, err := strconv.ParseUint(fields[1], 10, 64)
		if err != nil {
			return 0, false
		}
		return value, true
	}
	return 0, false
}

// collectMemoryPressure 读取 PSI、OOM 计数与匿名页重读次数。
// dir 必须是已通过可信度校验的 cgroup 目录，否则读到的是宿主数据。
func collectMemoryPressure(dir string) memoryPressure {
	result := memoryPressure{somePercent: pressureUnknown, fullPercent: pressureUnknown}
	result.somePercent, result.fullPercent = parsePressure(readTextFile(filepath.Join(dir, "memory.pressure")))
	if count, ok := parseKeyValueCount(readTextFile(filepath.Join(dir, "memory.events")), "oom_kill"); ok {
		result.oomKills = int64(count)
	}
	if count, ok := parseKeyValueCount(readTextFile(filepath.Join(dir, "memory.stat")), "workingset_refault_anon"); ok {
		result.refaultAnon = count
	}
	return result
}

// pressureNote 生成压力卡的说明行。
// PSI 不可用时明确写出原因，而不是留空让读者误以为「没有压力」。
func pressureNote(stats ContainerStats) string {
	if stats.PressureSomePercent == pressureUnknown {
		return "内核未提供 PSI"
	}
	full := 0.0
	if stats.PressureFullPercent > 0 {
		full = stats.PressureFullPercent
	}
	return "full " + formatPercent(full) + "% · OOM " + strconv.FormatInt(stats.OOMKillCount, 10) + " 次"
}
