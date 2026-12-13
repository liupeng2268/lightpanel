package handlers

import (
	"lightpanel/config"
	"lightpanel/models"
)

const (
	terminalDefaultIdleSec  = 600
	terminalDefaultMaxBytes = 64 * 1024
)

// loadTerminalConfig 读取终端配置；文件缺失或字段非法时回落到默认（关闭）。
func loadTerminalConfig() models.TerminalConfig {
	cfg := models.TerminalConfig{
		IdleTimeoutSec: terminalDefaultIdleSec,
		MaxOutputBytes: terminalDefaultMaxBytes,
	}
	_ = LoadJSON(config.ConfigTerminal, &cfg)
	if cfg.IdleTimeoutSec <= 0 {
		cfg.IdleTimeoutSec = terminalDefaultIdleSec
	}
	if cfg.MaxOutputBytes <= 0 {
		cfg.MaxOutputBytes = terminalDefaultMaxBytes
	}
	return cfg
}

func saveTerminalConfig(cfg models.TerminalConfig) error {
	return WriteJSON(config.ConfigTerminal, cfg)
}
