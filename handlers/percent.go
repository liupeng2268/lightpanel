package handlers

import (
	"math"
	"strconv"
)

// 百分比展示精度：两位小数。
//
// 内存与磁盘的占比基数都是字节数，除法结果天然可分辨到 0.01%，两位小数是
// 真实可读的精度；CPU 占比来自 1~2 秒差分采样（gopsutil cpu.Percent / cgroup
// cpu.stat），两位小数只表示采样值本身，不代表准确度提高到 0.01 个百分点。
// 两者显示口径统一，含义差异由界面说明行承担。

// percentDecimals 是百分比统一保留的小数位数。
const percentDecimals = 2

// percentUnknownText 是「无法计算」时的占位符。
// 与 -1 哨兵配套：未知绝不渲染成 0，0 会被读成「几乎没有占用」。
const percentUnknownText = "—"

// roundPercent 把百分比收敛到展示精度（两位小数，四舍五入）。
//
// 不在计算出口收敛会让接口 JSON 出现 12.3456789012 这类尾数：模板走 %.2f、
// 前端走 toFixed(2)，界面一致而接口不一致，排查对不上号时容易误判成两处算法不同。
// 因此统一在产出侧收敛，接口返回的就是最终展示值。
// NaN / Inf 由调用方先行拦截（见 clampPercent），此处不做兜底，避免掩盖逻辑错误。
func roundPercent(value float64) float64 {
	return math.Round(value*100) / 100
}

// formatPercent 是模板与说明行的唯一百分比格式化入口：两位小数，负数视为未知。
func formatPercent(value float64) string {
	if math.IsNaN(value) || value < 0 {
		return percentUnknownText
	}
	if value > 100 {
		value = 100
	}
	return strconv.FormatFloat(value, 'f', percentDecimals, 64)
}

// percentWidth 供进度条使用：未知返回 0，避免 style="width:-1%" 这类无效值。
func percentWidth(value float64) string {
	if math.IsNaN(value) || value < 0 {
		return "0"
	}
	if value > 100 {
		value = 100
	}
	return strconv.FormatFloat(value, 'f', percentDecimals, 64)
}
