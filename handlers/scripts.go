package handlers

// T4 在线脚本编辑 + 文件管理。
// 安全边界（本模块的核心）：
//   1. 脚本区是 data/scripts/ 单一扁平目录，不做子树浏览——
//      "任意路径文件浏览器"会把面板变成读系统文件的跳板，这里明确不做。
//   2. 文件名先校验字符集（无 / \ .. 空格控制符、长度上限），
//      再 Join，最后做 Clean+前缀核验（belt & braces）。
//   3. 单文件 1MB、脚本区总量 64MB 上限（配额友好）；上传走临时文件+改名。
//   4. 与 T1 的打通方式是"选择脚本 → 命令字段自动填成 bash/python3 绝对路径"，
//      执行模型不变（命令仍是 shell 命令），所见即所得。

import (
	"encoding/json"
	"fmt"
	"html/template"
	"io"
	"net/http"
	"lightpanel/config"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	scriptsMaxFileLen   = 128              // 文件名长度上限
	scriptsMaxFileBytes = 1024 * 1024      // 单文件 1MB
	scriptsMaxTotal     = 64 * 1024 * 1024 // 脚本区总量 64MB
	scriptsMaxUpload    = 10 << 20         // multipart 表单上限（与 uploadPage 同口径）
)

func scriptsDir() string { return config.DataDir + "/scripts" }

// validateScriptName 校验脚本文件名：拒绝路径分隔符、`..`、空格与控制符。
// 允许字母/数字/下划线/连字符/点/中文——脚本名通常是英文或中文短语。
func validateScriptName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > scriptsMaxFileLen {
		return fmt.Errorf("文件名必须为 1-%d 个字符", scriptsMaxFileLen)
	}
	if strings.ContainsAny(name, `/\:*?"<>|`) || strings.Contains(name, "..") {
		return fmt.Errorf("文件名不能包含路径分隔符或特殊字符")
	}
	if strings.ContainsAny(name, " \t\r\n") {
		return fmt.Errorf("文件名不能包含空格")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("文件名包含控制字符")
		}
	}
	if name == "." || name == ".." {
		return fmt.Errorf("无效的文件名")
	}
	return nil
}

// safeScriptPath 校验名并返回脚本区内的绝对路径；越界返回错误。
func safeScriptPath(name string) (string, error) {
	if err := validateScriptName(name); err != nil {
		return "", err
	}
	dir := scriptsDir()
	p := filepath.Join(dir, name)
	// 前缀核验（name 已无分隔符，这层是双保险）：
	// Clean 后的路径必须仍在脚本目录之内。
	cleanDir := filepath.Clean(dir)
	cleanP := filepath.Clean(p)
	if cleanP != cleanDir && !strings.HasPrefix(cleanP, cleanDir+string(os.PathSeparator)) {
		return "", fmt.Errorf("路径越界")
	}
	return p, nil
}

// scriptInfo 是文件树条目（前端列表用）。
type scriptInfo struct {
	Name    string `json:"name"`
	Size    int64  `json:"size"`
	Updated int64  `json:"updated"` // unix 秒
	Lang    string `json:"lang"`    // 由扩展名推断的语言名
	// Command 是选中该脚本后自动填进任务命令字段的运行命令（绝对路径）。
	// 由后端渲染，前端直接复制——路径拼接规则只在一处维护。
	Command string `json:"command"`
}

// renderScriptCommand 把脚本名渲染成可直接放进任务命令的运行命令。
// .sh → bash，.py → python3，其余按可执行文件处理（shebang）。
func renderScriptCommand(name string) string {
	p := filepath.Join(scriptsDir(), name)
	switch strings.ToLower(filepath.Ext(name)) {
	case ".sh", ".bash":
		return "bash " + p
	case ".py":
		return "python3 " + p
	}
	return p
}

func scriptLangOf(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".sh", ".bash":
		return "shell"
	case ".py":
		return "python"
	case ".js":
		return "javascript"
	case ".ts":
		return "typescript"
	case ".sql":
		return "sql"
	}
	return "text"
}

// listScriptsLocked 列出脚本区文件（按名称排序）。调用方无需持锁（无共享状态）。
func listScripts() []scriptInfo {
	entries, err := os.ReadDir(scriptsDir())
	if err != nil {
		return []scriptInfo{}
	}
	out := make([]scriptInfo, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue // 脚本区扁平，不列子目录
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		out = append(out, scriptInfo{
			Name: e.Name(), Size: info.Size(), Updated: info.ModTime().Unix(),
			Lang: scriptLangOf(e.Name()), Command: renderScriptCommand(e.Name()),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// scriptsTotalBytes 统计脚本区总字节（配额检查用）。
func scriptsTotalBytes() int64 {
	var total int64
	entries, err := os.ReadDir(scriptsDir())
	if err != nil {
		return 0
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if info, err := e.Info(); err == nil {
			total += info.Size()
		}
	}
	return total
}

// ---------- API ----------

// apiScriptsList GET 列出脚本文件。
func apiScriptsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = os.MkdirAll(scriptsDir(), 0755)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"scripts":  listScripts(),
		"total":   scriptsTotalBytes(),
		"max_total": scriptsMaxTotal,
	})
}

// apiScriptSave POST 新建/覆盖脚本内容（编辑器保存）。
func apiScriptSave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	name := strings.TrimSpace(r.Form.Get("name"))
	content := r.Form.Get("content")
	if err := validateScriptName(name); err != nil {
		cronJSONError(w, err)
		return
	}
	if err := os.MkdirAll(scriptsDir(), 0755); err != nil {
		cronJSONError(w, fmt.Errorf("脚本目录不可用: %v", err))
		return
	}
	if len(content) > scriptsMaxFileBytes {
		cronJSONError(w, fmt.Errorf("脚本内容超过 %d 字节", scriptsMaxFileBytes))
		return
	}
	p, err := safeScriptPath(name)
	if err != nil {
		cronJSONError(w, err)
		return
	}
	if _, err := os.Stat(p); err != nil {
		// 新建：总量检查。
		if scriptsTotalBytes()+int64(len(content)) > scriptsMaxTotal {
			cronJSONError(w, fmt.Errorf("脚本区总量超过 %d 字节上限", scriptsMaxTotal))
			return
		}
	}
	// 覆盖已有文件时只检查单文件上限（总量不变）。
	if err := os.WriteFile(p, []byte(content), 0600); err != nil {
		cronJSONError(w, fmt.Errorf("保存失败: %v", err))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

// apiScriptDelete POST 删除脚本。
func apiScriptDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	name := strings.TrimSpace(r.Form.Get("name"))
	p, err := safeScriptPath(name)
	if err != nil {
		cronJSONError(w, err)
		return
	}
	if err := os.Remove(p); err != nil {
		cronJSONError(w, fmt.Errorf("删除失败（文件可能不存在）: %v", err))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

// apiScriptUpload POST 上传脚本文件（multipart）。
func apiScriptUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseMultipartForm(scriptsMaxUpload)
	file, header, err := r.FormFile("file")
	if err != nil {
		cronJSONError(w, fmt.Errorf("未收到文件"))
		return
	}
	defer file.Close()
	name := strings.TrimSpace(header.Filename)
	if err := validateScriptName(name); err != nil {
		cronJSONError(w, err)
		return
	}
	if header.Size > scriptsMaxFileBytes {
		cronJSONError(w, fmt.Errorf("文件超过 %d 字节上限", scriptsMaxFileBytes))
		return
	}
	if scriptsTotalBytes()+header.Size > scriptsMaxTotal {
		cronJSONError(w, fmt.Errorf("脚本区总量超过 %d 字节上限", scriptsMaxTotal))
		return
	}
	if err := os.MkdirAll(scriptsDir(), 0755); err != nil {
		cronJSONError(w, fmt.Errorf("脚本目录不可用: %v", err))
		return
	}
	p, err := safeScriptPath(name)
	if err != nil {
		cronJSONError(w, err)
		return
	}
	// 临时文件 + 改名（与 uploadPage 同模式：避免半截文件被当成完整文件）。
	tmp, err := os.CreateTemp(scriptsDir(), ".script-*")
	if err != nil {
		cronJSONError(w, fmt.Errorf("创建临时文件失败"))
		return
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if _, err := io.Copy(tmp, io.LimitReader(file, scriptsMaxFileBytes+1)); err != nil {
		tmp.Close()
		cronJSONError(w, fmt.Errorf("写入失败: %v", err))
		return
	}
	if err := tmp.Close(); err != nil {
		cronJSONError(w, fmt.Errorf("写入失败: %v", err))
		return
	}
	if info, _ := os.Stat(tmpName); info != nil && info.Size() > scriptsMaxFileBytes {
		cronJSONError(w, fmt.Errorf("文件超过 %d 字节上限", scriptsMaxFileBytes))
		return
	}
	if err := os.Rename(tmpName, p); err != nil {
		cronJSONError(w, fmt.Errorf("保存失败: %v", err))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

// apiScriptDownload GET 下载脚本文件（仅限脚本区内）。
func apiScriptDownload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	p, err := safeScriptPath(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	content, err := os.ReadFile(p)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s\"", name))
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(content)
}

// ---------- 页面 ----------

// scriptsPage 渲染 /scripts 脚本区页。
func scriptsPage(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	data := map[string]any{
		"Sidebar": template.HTML(sidebarHTML("/scripts")),
		"Topbar":  template.HTML(topbarHTML("脚本区")),
	}
	_ = htmlRender.ExecuteTemplate(w, "scripts", data)
}
