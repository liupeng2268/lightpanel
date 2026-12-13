package handlers

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"sort"
	"strings"
	"sync"
	"time"
)

//go:embed web/templates/*.html web/static/*
var webFiles embed.FS

// staticHandler 提供嵌入的静态资源，并按内容哈希下发 ETag。
//
// 嵌入文件没有 ModTime，http.FileServer 因此既不发 Last-Modified 也不发 ETag，
// 浏览器与 CDN 就可能长期复用旧脚本：实测出现过「HTML 已是新版（多了容器标签）而
// apps.js 还是旧版（没有对应点击处理）」的情况，表现就是新按钮点了没反应。
// 这里强制 no-cache 回源校验，内容变了哈希就变，保证部署即生效。
func staticHandler() http.Handler {
	sub, _ := fs.Sub(webFiles, "web/static")
	return http.StripPrefix("/static/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean("/"+strings.TrimPrefix(r.URL.Path, "/")), "/")
		if name == "" || name == "." {
			http.NotFound(w, r)
			return
		}
		data, err := fs.ReadFile(sub, name)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		sum := sha256.Sum256(data)
		w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:8])+`"`)
		w.Header().Set("Cache-Control", "no-cache")
		http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(data))
	}))
}

var (
	assetVerOnce sync.Once
	assetVer     string
)

// staticAssetVersion 返回嵌入静态资源的内容指纹，供模板拼成 /static/x.js?v=<指纹>。
//
// 只发 ETag 还不够：沙盒面板挂在 Cloudflare 后面，边缘节点会长期复用旧脚本，
// 浏览器拿到的是 CF 缓存的 alt.3 版 apps.js，而 HTML 已是新版——表现就是点了新按钮没反应。
// 查询串参与 CDN 缓存键，指纹一变即视为新资源，能确定性绕开两层缓存。
func staticAssetVersion() string {
	assetVerOnce.Do(func() {
		sub, _ := fs.Sub(webFiles, "web/static")
		entries, err := fs.ReadDir(sub, ".")
		if err != nil {
			assetVer = "0"
			return
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			if !entry.IsDir() {
				names = append(names, entry.Name())
			}
		}
		sort.Strings(names)
		hash := sha256.New()
		for _, name := range names {
			data, readErr := fs.ReadFile(sub, name)
			if readErr != nil {
				continue
			}
			hash.Write([]byte(name))
			hash.Write(data)
		}
		assetVer = hex.EncodeToString(hash.Sum(nil))[:12]
	})
	return assetVer
}

// asset 给静态资源加上内容指纹查询串。
func asset(name string) string {
	return "/static/" + strings.TrimPrefix(name, "/") + "?v=" + staticAssetVersion()
}

var (
	htmlRender *template.Template
	renderOnce sync.Once
)

func InitTemplates() {
	renderOnce.Do(func() {
		funcMap := template.FuncMap{
			"tolower": strings.ToLower,
			"initial": func(s string) string {
				for _, r := range s {
					return strings.ToUpper(string(r))
				}
				return "L"
			},
			"escape":     template.HTMLEscapeString,
			"formatSize": formatSize,
			"formatTime": func(t time.Time) string { return t.Format("2006-01-02 15:04") },
			"getBgUrl":   getBgURL,
			"getLogoUrl": getLogoURL,
			"asset":      asset,
			// pct / pctWidth 是百分比两位小数的唯一格式化入口（见 percent.go）。
			"pct":      formatPercent,
			"pctWidth": percentWidth,
		}

		tmpl := template.Must(template.New("").Funcs(funcMap).ParseFS(webFiles, "web/templates/*.html"))

		htmlRender = tmpl
	})
}

func formatSize(b int64) string {
	if b <= 0 {
		return "0 B"
	}
	units := []string{"B", "KB", "MB", "GB", "TB"}
	value := float64(b)
	i := 0
	for value >= 1024 && i < len(units)-1 {
		value /= 1024
		i++
	}
	return fmt.Sprintf("%.1f %s", value, units[i])
}
