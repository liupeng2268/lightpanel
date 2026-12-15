package handlers

import (
	"html/template"
	"net/http"
)

func terminalPage(w http.ResponseWriter, r *http.Request) {
	cfg := loadTerminalConfig()
	_ = htmlRender.ExecuteTemplate(w, "terminal", map[string]any{
		"Sidebar":         template.HTML(sidebarHTML("/terminal")),
		"Topbar":          template.HTML(topbarHTML("终端")),
		"TerminalEnabled": cfg.Enabled,
		"IdleTimeoutSec":  cfg.IdleTimeoutSec,
		"MaxSessions":     terminalMaxSessions,
	})
}
