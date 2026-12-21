package handlers

import (
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"lightpanel/config"
)

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-XSS-Protection", "1; mode=block")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		next.ServeHTTP(w, r)
	})
}

func SetupRoutes() {
	mux := http.NewServeMux()

	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"status":"ok","version":"` + config.Version + `"}`))
	})

	mux.HandleFunc("/login", loginPage)
	mux.HandleFunc("/login/auth", requirePOST(loginHandler))
	mux.HandleFunc("/logout", logoutHandler)
	mux.HandleFunc("/", auth(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		indexPage(w, r)
	}))
	mux.Handle("/static/", staticHandler())
	mux.HandleFunc("/api/overview", auth(apiOverview))
	mux.HandleFunc("/api/container", auth(apiContainer))
	mux.HandleFunc("/api/system", auth(apiSystem))
	mux.HandleFunc("/system", auth(systemPage))
	// /terminal/ws 不包 auth()：auth 对未登录 302，WS 客户端无法跟随；
	// terminalWS 内部自行鉴权并返回 401。
	mux.HandleFunc("/terminal", auth(terminalPage))
	mux.HandleFunc("/terminal/ws", terminalWS)
	mux.HandleFunc("/store", auth(storePage))
	mux.HandleFunc("/source", auth(sourcePage))
	mux.HandleFunc("/source/add", authWithCSRF(addSource))
	mux.HandleFunc("/source/del/", authWithCSRF(delSource))
	mux.HandleFunc("/source/edit/", authWithCSRF(editSource))
	mux.HandleFunc("/source/test/", authWithCSRF(testSource))
	mux.HandleFunc("/downloads", auth(downloadPage))
	mux.HandleFunc("/dl/api", auth(apiDownloads))
	mux.HandleFunc("/dl/action/", authWithCSRF(apiDownloadAction))
	mux.HandleFunc("/setting", auth(settingPage))
	mux.HandleFunc("/setting/save-account", authWithCSRF(saveAccount))
	mux.HandleFunc("/setting/save-bg", authWithCSRF(saveBg))
	mux.HandleFunc("/setting/save-logo", authWithCSRF(saveLogo))
	mux.HandleFunc("/setting/save-bark", authWithCSRF(saveBark))
	mux.HandleFunc("/setting/save-terminal", authWithCSRF(saveTerminal))
	mux.HandleFunc("/setting/save-remote", authWithCSRF(saveRemote))
	mux.HandleFunc("/setting/backup", authWithCSRF(backupData))
	mux.HandleFunc("/setting/restore", authWithCSRF(restoreData))
	mux.HandleFunc("/setting/upload-page", authWithCSRF(uploadPage))
	mux.HandleFunc("/page/", auth(serveCustomPage))
	mux.HandleFunc("/page/del/", authWithCSRF(deletePage))
	mux.HandleFunc("/create", authWithCSRF(createApp))
	mux.HandleFunc("/create/manual", authWithCSRF(createManualApp))
	mux.HandleFunc("/create/progress/", auth(apiCreateProgress))
	mux.HandleFunc("/start/", authWithCSRF(startApp))
	mux.HandleFunc("/stop/", authWithCSRF(stopApp))
	mux.HandleFunc("/restart/", authWithCSRF(restartApp))
	mux.HandleFunc("/edit/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			auth(editAppHandler)(w, r)
		} else {
			authWithCSRF(editAppHandler)(w, r)
		}
	})
	mux.HandleFunc("/detect/", authWithCSRF(detectApp))
	mux.HandleFunc("/toggle-auto/", authWithCSRF(toggleAutoStart))
	mux.HandleFunc("/log/", auth(logPage))
	mux.HandleFunc("/log/clear/", authWithCSRF(clearLog))
	mux.HandleFunc("/delete/", authWithCSRF(deleteApp))
	mux.HandleFunc("/install/", authWithCSRF(startStoreInstall))
	mux.HandleFunc("/install/params/", auth(storeParamsPage))
	mux.HandleFunc("/install/confirm/", authWithCSRF(confirmInstallWithParams))
	mux.HandleFunc("/kill/", authWithCSRF(killSystemProc))
	mux.HandleFunc("/analyze", auth(scriptAnalyzePage))
	mux.HandleFunc("/api/analyze", auth(analyzeScriptHandler))
	mux.HandleFunc("/api/updates", auth(apiCheckUpdates))
	// 定时任务（alt.23）：页面 + JSON API；写操作走 authWithCSRF。
	mux.HandleFunc("/cron", auth(cronPage))
	mux.HandleFunc("/api/cron", auth(apiCronList))
	mux.HandleFunc("/api/cron/preview", auth(apiCronPreview))
	mux.HandleFunc("/api/cron/create", authWithCSRF(apiCronCreate))
	mux.HandleFunc("/api/cron/update", authWithCSRF(apiCronUpdate))
	mux.HandleFunc("/api/cron/toggle", authWithCSRF(apiCronToggle))
	mux.HandleFunc("/api/cron/run", authWithCSRF(apiCronRun))
	mux.HandleFunc("/api/cron/timezone", authWithCSRF(apiCronSetTimezone))
	mux.HandleFunc("/api/cron/delete", authWithCSRF(apiCronDelete))
	mux.HandleFunc("/api/cron/logs/", auth(apiCronLogs))
	mux.HandleFunc("/api/cron/logs/clear/", authWithCSRF(apiCronClearLogs))
	// 密钥管理（T3）：页面 + JSON API。写操作走 authWithCSRF；
	// 列表接口用 auth（GET），但**永不返回明文或密文**，只返回名称与健康状态。
	mux.HandleFunc("/secrets", auth(secretsPage))
	mux.HandleFunc("/notify", auth(notifyPage))
	mux.HandleFunc("/scripts", auth(scriptsPage))
	mux.HandleFunc("/api/scripts", auth(apiScriptsList))
	mux.HandleFunc("/api/scripts/save", authWithCSRF(apiScriptSave))
	mux.HandleFunc("/api/scripts/delete", authWithCSRF(apiScriptDelete))
	mux.HandleFunc("/api/scripts/upload", authWithCSRF(apiScriptUpload))
	mux.HandleFunc("/api/scripts/download", auth(apiScriptDownload))
	mux.HandleFunc("/api/secrets", auth(apiSecretsList))
	mux.HandleFunc("/api/secrets/save", authWithCSRF(apiSecretSave))
	mux.HandleFunc("/api/secrets/delete", authWithCSRF(apiSecretDelete))
	mux.HandleFunc("/api/notify/channels", auth(apiNotifyChannels))
	mux.HandleFunc("/api/notify/test", authWithCSRF(apiNotifyTest))
	mux.HandleFunc("/api/notify/delete", authWithCSRF(apiNotifyDelete))
	// 节点互联 + 远程执行（C3，alt.33）：默认关闭，配置 remote.json + 环境变量令牌。
	// 面板侧管理接口走 auth/authWithCSRF（浏览器登录态）。
	mux.HandleFunc("/remote", auth(remotePage))
	mux.HandleFunc("/api/remote/nodes", auth(apiRemoteNodes))
	mux.HandleFunc("/api/remote/node/add", authWithCSRF(apiRemoteNodeAdd))
	mux.HandleFunc("/api/remote/node/delete", authWithCSRF(apiRemoteNodeDel))
	mux.HandleFunc("/api/remote/probe", authWithCSRF(apiRemoteProbe))
	mux.HandleFunc("/api/remote/dispatch", authWithCSRF(apiRemoteDispatch))
	mux.HandleFunc("/api/remote/audit", auth(apiRemoteAudit))
	// 机器对机器两条：不包 auth()——那是浏览器会话，跨机不该带 Cookie，
	// 且 auth 对未登录 302 而机器调用方不会跟随。鉴权在 handler 内做（403/401/429）。
	mux.HandleFunc("/api/remote/status", remoteStatusForPeer)
	mux.HandleFunc("/api/remote/exec", remoteExecInbound)

	http.Handle("/", mux)
}

func ListenAndServe() error {
	go func() {
		time.Sleep(500 * time.Millisecond)
		autoStartApps()
		// 定时任务调度器：进程内 tick，受限沙盒无 crond/systemd（alt.23）。
		startCronScheduler()
	}()

	srv := &http.Server{
		Addr:              net.JoinHostPort(config.Host, config.Port),
		Handler:           securityHeaders(http.DefaultServeMux),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		<-quit
		// 先停受管子进程再关 Web 服务：否则面板退出后子进程成为孤儿，
		// 且下一次 autoStartApps 会重复拉起。见 Phase 4 / 规范 E1。
		StopAllManagedApps()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		// 关闭超时只影响「能否等完在途请求」，进程即将退出，记录后继续。
		if err := srv.Shutdown(ctx); err != nil {
			log.Printf("关闭 Web 服务超时或出错: %v", err)
		}
	}()

	return srv.ListenAndServe()
}
