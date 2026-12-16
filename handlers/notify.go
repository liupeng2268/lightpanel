package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"lightpanel/config"
)

type BarkConfig struct {
	Enabled bool   `json:"enabled"`
	Device  string `json:"device"`
	Group   string `json:"group"`
}

func loadBarkConfig() BarkConfig {
	var cfg BarkConfig
	_ = LoadJSON(config.ConfigDir+"/bark.json", &cfg)
	return cfg
}

func sendBark(title, body string) {
	cfg := loadBarkConfig()
	if !cfg.Enabled || cfg.Device == "" {
		return
	}

	deviceKey := cfg.Device
	if !strings.HasPrefix(deviceKey, "http") {
		deviceKey = "https://api.day.app/" + deviceKey
	}

	payload := map[string]any{
		"title": title,
		"body":  body,
		"group": cfg.Group,
	}
	if cfg.Group == "" {
		delete(payload, "group")
	}

	data, _ := json.Marshal(payload)
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Post(deviceKey, "application/json", bytes.NewReader(data))
	if err != nil {
		return
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
}

// notifyViaChannels 优先走渠道系统（用户配置的渠道），
// 一个启用渠道都没有时回退旧 Bark（迁移失败或未迁移的兜底，保证不静默丢通知）。
func notifyViaChannels(title, body string) {
	notifyMu.Lock()
	loadNotifyLocked()
	enabled := 0
	for _, c := range notifyCfg.Channels {
		if c.Enabled {
			enabled++
		}
	}
	notifyMu.Unlock()
	if enabled > 0 {
		for _, c := range enabledChannelsSnapshot() {
			_ = sendViaChannel(c.ID, title, body)
		}
		return
	}
	sendBark(title, body)
}

func enabledChannelsSnapshot() []notifyChannel {
	notifyMu.Lock()
	defer notifyMu.Unlock()
	loadNotifyLocked()
	out := []notifyChannel{}
	for _, c := range notifyCfg.Channels {
		if c.Enabled {
			out = append(out, c)
		}
	}
	return out
}

func notifyAppCrash(name string, crashCount int) {
	notifyViaChannels(
		fmt.Sprintf("⚠️ 应用崩溃: %s", name),
		fmt.Sprintf("第 %d 次崩溃（最多 %d 次自动重启）", crashCount, maxCrashRestarts),
	)
}

func notifyAppStopped(name string) {
	notifyViaChannels("🛑 应用已停止", fmt.Sprintf("应用 %s 已停止运行", name))
}
