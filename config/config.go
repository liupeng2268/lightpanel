package config

import (
	"os"
	"path/filepath"
)

var (
	Version = "v1.3.1-hardened"
	Host    = getEnv("LIGHTPANEL_HOST", "127.0.0.1")
	Port    = getEnv("LIGHTPANEL_PORT", "31956")

	DataDir   = getDataDir()
	ConfigDir = DataDir + "/config"
	AppsDir   = DataDir + "/apps"

	ConfigApps = ConfigDir + "/apps.json"
	ConfigSrc  = ConfigDir + "/sources.json"
	ConfigUsr  = ConfigDir + "/user.json"
	ConfigBg   = ConfigDir + "/bg.json"
	ConfigDl   = ConfigDir + "/downloads.json"
	ConfigSys        = ConfigDir + "/system.json"
	ConfigTerminal   = ConfigDir + "/terminal.json"
	ConfigCron       = ConfigDir + "/cron_tasks.json"
	ConfigCronSet    = ConfigDir + "/cron_settings.json"
	CronLogsDir      = ConfigDir + "/cron_logs"
	ConfigSecrets    = ConfigDir + "/secrets.json"

	MaxLogLen          = 102400
	MaxDownBytes       = 500 * 1024 * 1024
	MaxDownloadHistory = 10
)

type SystemInfo struct {
	Arch string `json:"arch"`
	OS   string `json:"os"`
}

func getDataDir() string {
	dir := os.Getenv("LIGHTPANEL_DATA_DIR")
	if dir == "" {
		dir = "./data"
	}
	// 统一绝对化：脚本命令等会拼 DataDir 的场景必须不依赖进程 cwd
	// （面板可能从任意目录被拉起，相对路径会让任务命令指向错误位置）。
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return dir
}

func getEnv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
