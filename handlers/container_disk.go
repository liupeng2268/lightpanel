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

	"lightpanel/config"
)

// 容器磁盘：cgroup v2 没有「磁盘空间」控制器（io.max 限的是带宽，不是容量），
// statfs("/") 在沙盒里报的是宿主 overlay 容量（实测 3.5 TB / 已用 1.1 TB），
// 平台分配的 15 GB 配额由宿主侧统计，容器内核层面读不到。
// 因此配额只能由启动方通过环境变量注入；用量退而统计面板数据目录的真实占用，
// 并如实标注「不含宿主侧其它文件」。见规范 F3「文档与实现一致」。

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

// diskView 是模板与接口共用的磁盘字段派生。
func diskView(quotaBytes uint64, dataBytes int64) (valueText, noteText string, percent int) {
	if quotaBytes > 0 {
		percent = int(float64(dataBytes) / float64(quotaBytes) * 100)
		if percent > 100 {
			percent = 100
		}
		valueText = formatSize(int64(quotaBytes))
		noteText = fmt.Sprintf("面板数据 %s · 总量由平台宿主侧统计", formatSize(dataBytes))
		return valueText, noteText, percent
	}
	valueText = "未提供"
	noteText = fmt.Sprintf("面板数据 %s · 未注入 %s", formatSize(dataBytes), diskQuotaEnv)
	return valueText, noteText, 0
}
