package handlers

// 进程表搜索/筛选的契约测试（加固项，alt.33）。
//
// 为什么需要它：筛选完全在前端做（隐藏行），后端测试覆盖不到；
// 而 id 一旦在模板与脚本之间对不上，表现是「输入框能用、过滤没反应」，
// 且**浏览器无任何报错**——和 alt.30 的 null 引用是同一类隐性故障。
// 这里把两侧的锚点与关键行为（切 hidden、不重建行）钉住。

import (
	"strings"
	"testing"
)

func TestProcFilterContract(t *testing.T) {
	html, err := webFiles.ReadFile("web/templates/system.html")
	if err != nil {
		t.Fatal(err)
	}
	js, err := webFiles.ReadFile("web/static/system.js")
	if err != nil {
		t.Fatal(err)
	}
	page, code := string(html), string(js)
	// 仓库受 .gitattributes 约束保持 CRLF，断言前统一成 LF：
	// 否则「换行符差异」会让契约测试变成环境相关的假失败。
	code = strings.ReplaceAll(code, "\r\n", "\n")
	page = strings.ReplaceAll(page, "\r\n", "\n")

	// 模板侧锚点：搜索框、归属筛选容器、计数、空态提示。
	for _, id := range []string{"procSearch", "procOwnerChips", "procFilterStat", "procEmpty", "procBody"} {
		if !strings.Contains(page, `id="`+id+`"`) {
			t.Errorf("system.html 缺少 #%s", id)
		}
	}
	// 脚本侧必须引用同一批 id（getElementById 用变量 $ 包装，直接查字符串）。
	for _, id := range []string{"procSearch", "procOwnerChips", "procFilterStat", "procEmpty", "procBody"} {
		if !strings.Contains(code, "'"+id+"'") && !strings.Contains(code, `"`+id+`"`) {
			t.Errorf("system.js 未引用 #%s（模板里有、脚本里没有 = 控件无反应）", id)
		}
	}

	// 归属筛选项必须与后端给的 Owner 文本严格一致，否则选中后永远匹配不到行。
	for _, owner := range []string{"面板", "应用", "系统"} {
		if !strings.Contains(page, `data-owner="`+owner+`"`) {
			t.Errorf("缺少归属筛选 %q（procOwner 的取值必须与 models.ProcInfo.Owner 一致）", owner)
		}
	}

	// 关键行为：过滤只能切 hidden，不能删行。
	// 删行会破坏增量复用（每次刷新重建整表）与滚动位置——这两条在 system.js 顶部有注释说明。
	if !strings.Contains(code, "tr.hidden = !visible") {
		t.Error("applyFilter 未通过 tr.hidden 隐藏行（改成删行会破坏增量更新与滚动位置）")
	}
	if strings.Contains(code, "tr.remove()\n   });\n  applyFilter") {
		t.Error("applyFilter 里不应移除节点")
	}
	// 刷新后必须重新应用过滤，否则 5 秒一轮的轮询会把筛选结果"洗掉"。
	if !strings.Contains(code, "if (wrap) wrap.scrollTop = top;\n  applyFilter();") {
		t.Error("renderProcs 结束时未调用 applyFilter：刷新会把筛选结果洗掉")
	}
}