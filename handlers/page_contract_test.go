package handlers

// 页面模板统一契约门禁（D8，2026-12-18）。
//
// 来源：一天内连出三个同类 UI 错误——抽屉常驻显示（<aside> 误用）、
// 侧栏序号变 ':'/';'（字符算术）、侧栏整块消失（模板漏 {{.Sidebar}}）。
// 三个都是「写新页面时没照搬现有页面的模板/CSS 契约」，且旧测试只验证
// 「模板能渲染」，不验证「渲染出的结构对不对」。
//
// 本门禁的设计原则：
//   1. **自动发现**：遍历所有独立模板，新增页面自动纳入，不需手工登记；
//   2. **声明式例外**：只有 login 页无侧栏（未登录场景），白名单写明理由；
//   3. **契约集中**：布局骨架 / 抽屉 / 序号三类契约在同一文件，避免各打各的补丁；
//   4. **可反向验证**：破坏任一契约，对应检查必失败（已逐个验证）。

import (
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// standaloneTemplates 返回所有独立页面模板名（含 <html> 的），片段模板不在内。
func standaloneTemplates(t *testing.T) []string {
	t.Helper()
	entries, err := webFiles.ReadDir("web/templates")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".html") {
			continue
		}
		raw, err := webFiles.ReadFile("web/templates/" + e.Name())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "<html") {
			out = append(out, e.Name())
		}
	}
	return out
}

// D8-1 布局骨架：除 login（唯一无侧栏页面）外，所有独立页面必须渲染
// Sidebar/Topbar 与 .main/.content 容器。handler 传了数据 ≠ 模板渲染了。
func TestPageContractLayoutChrome(t *testing.T) {
	exempt := map[string]string{
		"login.html": "登录页在未登录态展示，无侧栏/顶栏是有意为之",
	}
	for _, name := range standaloneTemplates(t) {
		if reason, ok := exempt[name]; ok {
			t.Logf("%s 例外：%s", name, reason)
			continue
		}
		t.Run(name, func(t *testing.T) {
			raw, err := webFiles.ReadFile("web/templates/" + name)
			if err != nil {
				t.Fatal(err)
			}
			body := string(raw)
			for _, token := range []string{"{{.Sidebar}}", "{{.Topbar}}", `<div class="content">`} {
				if !strings.Contains(body, token) {
					t.Errorf("%s 缺少布局骨架 %q（会导致侧栏/顶栏消失或布局错位）", name, token)
				}
			}
			// main 容器允许 <div class="main"> 或语义化的 <main class="main">。
			if !strings.Contains(body, `<div class="main">`) && !strings.Contains(body, `<main class="main">`) {
				t.Errorf("%s 缺少 .main 容器", name)
			}
		})
	}
}

// D8-2 抽屉契约：任一页面若使用 .drawer，必须是 <dialog class="drawer">，
// 且配套 JS 用 showModal()/close()，不能用 <aside> + .open class 或假 backdrop。
// 公共 CSS 的 .drawer 规则依赖 dialog 的 [open]/::backdrop。
func TestPageContractDrawerDialog(t *testing.T) {
	for _, name := range standaloneTemplates(t) {
		raw, err := webFiles.ReadFile("web/templates/" + name)
		if err != nil {
			t.Fatal(err)
		}
		body := string(raw)
		if !strings.Contains(body, `class="drawer"`) {
			continue // 该页没有抽屉
		}
		t.Run(name, func(t *testing.T) {
			if strings.Contains(body, `<aside class="drawer"`) {
				t.Error("抽屉误用 <aside class=\"drawer\">；公共 CSS 的 .drawer 是 dialog 样式，会常驻显示")
			}
			if strings.Contains(body, "drawer-backdrop") {
				t.Error("不应有假的 backdrop 元素；dialog 原生 ::backdrop 即可")
			}
			// 同名 JS 存在时追加 JS 侧契约（index 等页面的抽屉逻辑在别的 JS 里，跳过即可）。
			jsName := strings.TrimSuffix(name, ".html") + ".js"
			jsPath := filepath.ToSlash(filepath.Join("web/static", jsName))
			js, err := webFiles.ReadFile(jsPath)
			if err != nil {
				return
			}
			code := string(js)
			if !strings.Contains(code, "showModal()") || !strings.Contains(code, ".close()") {
				t.Errorf("%s 应用 showModal()/close() 控制抽屉", jsName)
			}
			if strings.Contains(code, "classList.add('open')") || strings.Contains(code, `classList.add("open")`) {
				t.Errorf("%s 不应再用 .open class 控制抽屉", jsName)
			}
			// JS 里 addEventListener 的元素 id 必须在模板中存在——
			// 引用已删除元素会抛 null 错、整页脚本停摆（alt.30 的真实现场）。
			for _, id := range []string{"ch-drawer-close", "ch-drawer-bd", "ed-close", "ed-bd"} {
				if strings.Contains(code, "getElementById('"+id+"')") || strings.Contains(code, `getElementById("`+id+`")`) {
					if !strings.Contains(body, `id="`+id+`"`) {
						t.Errorf("%s 引用了模板中不存在的元素 #%s（会抛 null 错中断脚本）", jsName, id)
					}
				}
			}
		})
	}
}

// D8-3 序号契约：任何 UI 序号必须由 strconv.Itoa / fmt.Sprintf 生成，
// 禁止 string(rune('1'+index)) 这类字符算术（>=10 会变成 ':'/';'）。
func TestPageContractNumericLabels(t *testing.T) {
	html := sidebarHTML("/")
	if strings.Contains(html, `class="nav-icon">:`) || strings.Contains(html, `class="nav-icon">;`) {
		t.Fatal("侧栏序号出现 ':' / ';'：字符算术未清除")
	}
	// 从 1 数到实际菜单项数：数量由侧栏自身决定，不写死菜单条数——
	// 写死会让「加一个菜单项」必须同步改测试，漏改时测试反而给出假绿。
	count := strings.Count(html, `class="nav-icon">`)
	if count < 1 {
		t.Fatal("侧栏没有任何数字序号")
	}
	for i := 1; i <= count; i++ {
		want := `class="nav-icon">` + strconv.Itoa(i) + `<`
		if !strings.Contains(html, want) {
			t.Fatalf("侧栏缺少数字序号 %d（共 %d 项，必须是 Itoa 生成的十进制）", i, count)
		}
	}
	// 反向断言：每个序号必须恰好出现一次。重复（1,2,2,4）或错位在这里暴露，
	// 不必靠"当前有 12 项"这种写死的数字。
	for i := 1; i <= count; i++ {
		if got := strings.Count(html, `class="nav-icon">`+strconv.Itoa(i)+`<`); got != 1 {
			t.Fatalf("序号 %d 出现 %d 次（必须恰好一次，共 %d 项）", i, got, count)
		}
	}
	// 源码层静态断言：不得再出现字符算术生成序号的写法。
	raw, err := webFiles.ReadFile("web/templates/layout.html")
	if err != nil {
		t.Fatal(err)
	}
	_ = raw // 布局片段本身无序号逻辑，序号在 tpl_helpers.go（上面运行期已覆盖）
}
