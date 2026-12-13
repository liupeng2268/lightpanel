package handlers

import (
	"os"
	"path/filepath"
	"testing"

	"lightpanel/config"
	"lightpanel/models"
)

func TestTerminalConfigDefaultsDisabled(t *testing.T) {
	old := config.ConfigTerminal
	dir := t.TempDir()
	config.ConfigTerminal = filepath.Join(dir, "terminal.json")
	defer func() { config.ConfigTerminal = old }()

	cfg := loadTerminalConfig()
	if cfg.Enabled {
		t.Fatalf("默认必须为关闭，实际 enabled=%v", cfg.Enabled)
	}
}

func TestTerminalConfigRoundTrip(t *testing.T) {
	old := config.ConfigTerminal
	dir := t.TempDir()
	config.ConfigTerminal = filepath.Join(dir, "terminal.json")
	defer func() { config.ConfigTerminal = old }()

	if err := saveTerminalConfig(models.TerminalConfig{Enabled: true, IdleTimeoutSec: 600}); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	cfg := loadTerminalConfig()
	if !cfg.Enabled || cfg.IdleTimeoutSec != 600 {
		t.Fatalf("回读不一致: %+v", cfg)
	}
	if _, err := os.Stat(config.ConfigTerminal); err != nil {
		t.Fatalf("配置文件未落盘: %v", err)
	}
}
