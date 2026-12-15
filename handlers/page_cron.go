package handlers

import (
	"html/template"
	"net/http"
)

// cronPage 渲染定时任务页。首屏用服务端渲染（可分享、可截图），
// 之后由 cron.js 每 5 秒拉 /api/cron 局部刷新。
func cronPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = htmlRender.ExecuteTemplate(w, "cron", map[string]any{
		"Tasks":   taskViews(loadCronTasks()),
		"Total":   len(loadCronTasks()),
		"Sidebar": template.HTML(sidebarHTML("/cron")),
		"Topbar":  template.HTML(topbarHTML("定时任务")),
	})
}
