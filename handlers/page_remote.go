package handlers

// /remote 页面：节点互联与远程执行（C3）。
// 未启用时只显示引导（与 /terminal 未启用时同一处理方式）：
// 一个默认关闭的高风险能力，打开前不该让用户看到一堆不能用的表单。

import (
	"html/template"
	"net/http"

	"lightpanel/models"
)

func remotePage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	cfg := loadRemoteConfig()
	tokenErr := error(nil)
	if _, err := remoteToken(); err != nil {
		tokenErr = err
	}
	data := map[string]any{
		"Enabled":      cfg.Enabled,
		"AcceptExec":   cfg.AcceptExec,
		"TokenReady":   tokenErr == nil,
		"TokenEnv":     remoteTokenEnv,
		"MaxNodes":     remoteMaxNodes,
		"MaxConc":      remoteExecMaxConc,
		"MaxSeconds":   remoteMaxSec,
		"MaxOutput":    remoteExecMaxOut,
		"DefaultSec":   remoteDefaultSec,
		"Nodes":        remoteNodeViews(),
		"Sidebar":      template.HTML(sidebarHTML("/remote")),
		"Topbar":       template.HTML(topbarHTML("节点互联")),
	}
	if tokenErr != nil {
		data["TokenError"] = tokenErr.Error()
	}
	_ = htmlRender.ExecuteTemplate(w, "remote", data)
}

// saveRemote 持久化节点互联开关（系统设置页表单）。
// 两个复选框分开读：入站执行是更高风险的一档，不能被"开了节点列表"顺带打开。
func saveRemote(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	cfg := models.RemoteConfig{
		Enabled:    r.Form.Get("enabled") == "1",
		AcceptExec: r.Form.Get("accept_exec") == "1",
	}
	// 入站执行依赖 enabled：只勾 accept_exec 而不开 enabled 是无意义的组合，
	// 静默纠正并保存，比存下一个永远不会生效的配置更好排查。
	if cfg.AcceptExec && !cfg.Enabled {
		cfg.Enabled = true
	}
	if err := saveRemoteConfig(cfg); err != nil {
		http.Redirect(w, r, "/setting?err=remote", 302)
		return
	}
	http.Redirect(w, r, "/setting?ok=1", 302)
}
