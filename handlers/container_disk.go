package handlers

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v3/disk"

	"lightpanel/config"
)

// 容器磁盘：cgroup v2 没有「磁盘空间」控制器（io.max 限的是带宽，不是容量），
// statfs("/") 在沙盒里常报的是宿主 overlay 容量（Altare 实测 3.5 TB / 已用 1.1 TB），
// 平台分配的 15 GB 配额由宿主侧统计，容器内核层面读不到。
//
// 因此磁盘数据分三档，按可靠性递减：
//  1. 启动方注入配额（LIGHTPANEL_DISK_QUOTA_MB）—— 最可靠，配合面板数据目录用量展示；
//  2. statfs 且文件系统是独立数据卷（ext4/xfs/btrfs…）—— 可信，按整盘口径展示；
//  3. 其余（overlay / tmpfs / fuse，或未注入）—— 只报面板数据目录占用，明确标注口径。
//
// 绝不把宿主 overlay 的总量当作容器配额，那比不显示更误导。见规范 F3「文档与实现一致」。

// diskQuotaEnv 是平台磁盘配额的注入变量，单位 MiB。
const diskQuotaEnv = "LIGHTPANEL_DISK_QUOTA_MB"

func diskQuotaBytes() uint64 {
	raw := strings.TrimSpace(os.Getenv(diskQuotaEnv))
	if raw == "" {
		return 0
	}
	mebibytes, err := strconv.ParseUint(raw, 10, 64)
	if err != nil || mebibytes == 0 {
		return 0
	}
	return mebibytes * 1024 * 1024
}

// diskUsageProbe 包一层 gopsutil，便于测试替换成固定数值。
// 真实实现跨平台可用（Windows / Linux / macOS 都能编译）。
var diskUsageProbe = func(path string) (total, used uint64, fstype string, ok bool) {
	stat, err := disk.Usage(path)
	if err != nil || stat == nil || stat.Total == 0 {
		return 0, 0, "", false
	}
	return stat.Total, stat.Used, stat.Fstype, true
}

// diskFSTrusted 判断该文件系统上的 statfs 数字是否代表「本容器可用空间」。
//
// overlay / aufs / tmpfs / ramfs 这类是宿主机聚合视图或内存盘，报出的总量与本容器
// 配额无关；fuse 系（含各类对象存储挂载）通常是远端服务，配额另算。
// 文件系统类型为空说明取不到，按不可信处理——宁可少显示，也不显示假数字。
func diskFSTrusted(fstype string) bool {
	switch strings.ToLower(strings.TrimSpace(fstype)) {
	case "", "overlay", "overlayfs", "aufs", "tmpfs", "ramfs", "rootfs", "squashfs":
		return false
	}
	return !strings.HasPrefix(strings.ToLower(strings.TrimSpace(fstype)), "fuse")
}

// 数据目录规模在数百 MB 量级，遍历一次约十几毫秒；但面板每 5 秒轮询一次，
// 仍需缓存，避免频繁触发目录扫描。
const dataDirUsageTTL = 60 * time.Second

var dataDirUsageCache struct {
	mu    sync.Mutex
	at    time.Time
	bytes int64
}

func dataDirUsageBytes() int64 {
	root := config.DataDir
	cache := &dataDirUsageCache
	cache.mu.Lock()
	defer cache.mu.Unlock()
	if !cache.at.IsZero() && time.Since(cache.at) < dataDirUsageTTL {
		return cache.bytes
	}
	cache.at, cache.bytes = time.Now(), walkDirSize(root)
	return cache.bytes
}

// walkDirSize 只累加普通文件大小；权限不足、符号链接等一律跳过，不中断统计。
func walkDirSize(root string) int64 {
	if root == "" {
		return 0
	}
	var total int64
	_ = filepath.WalkDir(root, func(_ string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return nil
		}
		info, statErr := entry.Info()
		if statErr != nil {
			return nil
		}
		total += info.Size()
		return nil
	})
	return total
}

// diskPercentUnknown 表示磁盘占比无法计算：既没有注入配额，statfs 又不可信。
// 用 -1 而不是 0，避免界面把「不知道」显示成「0%」——后者会被读成「几乎没占用」。
const diskPercentUnknown = -1.0

// diskView 是模板与接口共用的磁盘字段派生。
//
// 返回的 noteText 与内存卡的「已用 / 限额」同构，占用率则由 percent 单独给出，
// 使磁盘卡与内存、CPU 卡的视觉结构完全一致（大字百分比 + 小字用量对照）。
// percent 为 diskPercentUnknown 时表示无法计算，调用方应显示占位符而非 0。
func diskView(quotaBytes uint64, dataBytes int64) (noteText string, percent float64) {
	if quotaBytes > 0 {
		percent = roundPercent(float64(dataBytes) / float64(quotaBytes) * 100)
		if percent > 100 {
			percent = 100
		}
		noteText = fmt.Sprintf("面板数据 %s / %s", formatSize(dataBytes), formatSize(int64(quotaBytes)))
		return noteText, percent
	}

	// 未注入配额：只有独立数据卷的 statfs 才可信，否则退回「只报自身占用」。
	if total, used, fstype, ok := diskUsageProbe(config.DataDir); ok && diskFSTrusted(fstype) {
		percent = roundPercent(float64(used) / float64(total) * 100)
		if percent > 100 {
			percent = 100
		}
		noteText = fmt.Sprintf("整盘已用 %s / %s", formatSize(int64(used)), formatSize(int64(total)))
		return noteText, percent
	}

	noteText = fmt.Sprintf("面板数据 %s · 配额未提供（可注入 %s）", formatSize(dataBytes), diskQuotaEnv)
	return noteText, diskPercentUnknown
}
