# 任务持久化套件优化 Implementation Plan（v3.34.0 升级 + 目录合并 + 协作缺口修补）

> **For Claude:** REQUIRED SUB-SKILL: Use superpowers:executing-plans to implement this plan task-by-task.
> 本计划由老板 2026-12-19 确认「按建议先更新调研文件，再做详细执行计划，然后审查计划」产出。**执行前须老板再次确认「开工」**，不自动启动。

**Goal:** 把 planning-with-files 从 v3.24.0 升级到已校验的 v3.34.0，把 plan-sync 快照从 `.plan-sync/` 合并进 `.planning/`（本工作区），并补上 executing-plans / SDD / verification-before-completion 三个技能与台账体系的协作缺口。

**Architecture:** 五阶段串行推进，**每阶段独立验收、可独立回滚**：0 备份与基线 → 1 PWF 升级（只动用户级技能目录）→ 2 目录合并（只动 panel 工作区）→ 3 套件协作缺口（只动 3 个技能的 SKILL.md）→ 4 技能备份与收尾。阶段 1 与阶段 2 故意分开，避免「升级失败」与「迁移失败」混在一起排查。

**Tech Stack:** Bash（Git Bash）+ Python 3（只用于字节级读写与 zip 打包，**保持原文件 CRLF 行尾**）；上游发行物 `planning-with-files-v3.34.0-skill.zip` + `SHA256SUMS.txt`；不涉及面板运行时代码，不需要 `scripts/build.sh` / `deploy.sh`。

**路径口径：**
- 技能安装根：`C:/Users/22680/.workbuddy/skills/`（用户级，改一次影响全部工作区，因此阶段 1 影响面最大）
- 本工作区：`D:/app/ai/workspace/WorkBuddy/spaces/panel/`
- 台账：`panel/.planning/2026-12-11-panel-dev/`（`task_plan.md` / `findings.md` / `progress.md`，由 `.planning/.active_plan` 指向）
- 快照（迁移后）：`panel/.planning/PLAN.md`；快照归档：`panel/.planning/archive/`（非隐藏，plan-sync 自己管理）
- PWF 计划目录归档：`panel/.planning/.archive/`（**隐藏，上游 `set-active-plan.sh:12` 硬编码 `ARCHIVE_ROOT="$PLAN_ROOT/.archive"`，必须保留给 PWF 用**）
- 技能备份：`D:/app/ai/workspace/技能备份/`（用户铁律 1：须含 `安装说明.txt`，命名 `<中文技能名>_技能备份_YYYY-MM-DD.zip`）
- 上游包与回滚备份（同盘 `_临时/`，铁律 11）：`panel/_临时/pwf/`（v3.34.0 zip 与解包）、`panel/_临时/plan-skill-backup-2026-12-19/`

---

## 阶段 0：备份与基线（任何写入前的必经步骤）

**Files:**
- Create: `panel/_临时/plan-skill-backup-2026-12-19/planning-with-files/`（完整副本）
- Create: `panel/_临时/plan-skill-backup-2026-12-19/plan-sync/`（完整副本）
- Create: `panel/_临时/plan-skill-backup-2026-12-19/panel-planning/`（`.planning` 完整副本，含 `.archive` 与子计划）
- Create: `panel/_临时/plan-skill-backup-2026-12-19/panel-plan-sync/`（`.plan-sync` 完整副本）
- Create: `panel/_临时/plan-skill-backup-2026-12-19/MANIFEST.txt`（基线清单）

**Step 1: 备份（只读复制，不删源文件）**

```bash
B="/d/app/ai/workspace/WorkBuddy/spaces/panel/_临时/plan-skill-backup-2026-12-19"
mkdir -p "$B"
cp -a "/c/Users/22680/.workbuddy/skills/planning-with-files" "$B/"
cp -a "/c/Users/22680/.workbuddy/skills/plan-sync" "$B/"
cp -a "/c/Users/22680/.workbuddy/skills/executing-plans" "$B/"
cp -a "/c/Users/22680/.workbuddy/skills/subagent-driven-development" "$B/"
cp -a "/c/Users/22680/.workbuddy/skills/verification-before-completion" "$B/"
cp -a "/d/app/ai/workspace/WorkBuddy/spaces/panel/.planning" "$B/panel-planning"
cp -a "/d/app/ai/workspace/WorkBuddy/spaces/panel/.plan-sync" "$B/panel-plan-sync"
cp -a "/d/app/ai/workspace/WorkBuddy/spaces/panel/.workbuddy/memory/MEMORY.md" "$B/panel-MEMORY.md"
```

**Step 2: 记录基线**

在 `MANIFEST.txt` 记录（**数值用实测命令输出，不手填**）：
- `planning-with-files/SKILL.md` 的 `version:` 行（应为 `3.24.0`）、行数与 sha256
- `plan-sync/SKILL.md` 的 `version:` 行（应为 `1.3`）、行数与 sha256
- `panel/.planning/PLAN.md` 行数/字节数（175 行 / 50,579 B）、`.plan-sync/PLAN.md`（63 行 / 4,543 B）
- 备份目录总文件数：`find "$B" -type f | wc -l`（写进 MANIFEST）
- 代码仓库状态：`git -C panel/lightpanel-custom status --short`（**预期为空**，若非空先停下与老板确认，避免把面板未提交改动与技能改动混在一张回滚单里）

**Step 3: 复核备份可读**

```bash
test -s "$B/planning-with-files/SKILL.md" && \
test -s "$B/panel-planning/PLAN.md" && \
test -s "$B/panel-plan-sync/PLAN.md" && \
test -s "$B/panel-planning/2026-12-11-panel-dev/task_plan.md" && echo BACKUP_OK
```

**Expected:** `BACKUP_OK`；任一缺失则停止，不得进入阶段 1。

**Step 4: 把上游包位置固定到本计划可复用的路径**

```bash
U="/d/app/ai/workspace/WorkBuddy/spaces/panel/_临时/pwf"
test -f "$U/v3340.zip" && test -f "$U/v3340/planning-with-files/SKILL.md" && echo UPSTREAM_READY
# 若 /tmp/pwf 已被清理则重新下载：
# curl -sL -o "$U/v3340.zip" https://github.com/OthmanAdi/planning-with-files/releases/download/v3.34.0/planning-with-files-v3.34.0-skill.zip
```

**Expected:** `UPSTREAM_READY`。若需重下，必须重新核对 sha256 = `f1f082e82863d3aebd5e3deaf9a5c89e01e0ab6d1e8801b0817341b83f2a34ca`。

**验收：** 备份目录存在且关键文件非空；MANIFEST 记录了所有基线值；上游包校验值与上游发布一致；备份全部在 D 盘同工作区 `_临时/`。
**回滚：** 本阶段无改动，无需回滚。

---

## 阶段 1：PWF v3.24.0 → v3.34.0（只动用户级技能目录）

**Files:**
- Replace: `C:/Users/22680/.workbuddy/skills/planning-with-files/SKILL.md`（以 v3.34.0 为底，重放 2 处本地定制）
- Replace: `C:/Users/22680/.workbuddy/skills/planning-with-files/scripts/*`（v3.34.0 包为准）
- Replace: `C:/Users/22680/.workbuddy/skills/planning-with-files/templates/*`（v3.34.0 包为准）
- Replace: `C:/Users/22680/.workbuddy/skills/planning-with-files/examples.md`、`reference.md`
- Create: `C:/Users/22680/.workbuddy/skills/planning-with-files/verification.md`、`plan-inventory.md`、`evals/planning-with-files.eval.yaml`
- Delete（**须老板逐项确认，用户铁律 4**）: `C:/Users/22680/.workbuddy/skills/planning-with-files/scripts/verify-shell-line-endings.mjs`（v3.34.0 已移除，本地 0 引用）

**Step 1: 先做静态差异核对（只读，不产生改动）**

```bash
L="/c/Users/22680/.workbuddy/skills/planning-with-files"
U="/d/app/ai/workspace/WorkBuddy/spaces/panel/_临时/pwf/v3340/planning-with-files"
diff -rq "$L" "$U" | sort > /tmp/pwf-diff.txt; cat /tmp/pwf-diff.txt
```

**Expected:** 差异应限于——`SKILL.md`、`scripts/` 内同名脚本、`examples.md`/`reference.md`、本地多出的 `verify-shell-line-endings.mjs`、上游多出的 `verify-plan.py`/`verification.md`/`plan-inventory.md`/`evals/`/`templates/task_plan_autonomous.md`。**若出现本计划未列出的文件，先停下记录，不得继续。**

**Step 2: 复制包内全部内容到技能目录（覆盖同名文件，不删目录）**

```bash
cp -a "$U/." "$L/"
```

> 用 `cp -a` 覆盖而不是「先删目录再铺」，可以保留本地独有文件；这也决定了 Step 3 只需处理一个待删文件。

**Step 3: 处理 v3.34.0 已移除的本地文件**

列出后逐项确认：
- `scripts/verify-shell-line-endings.mjs`（v3.24.0 时代上游用于校验脚本行尾，v3.34.0 已无；本地无引用）
- 确认后删除；若老板选择保留，保留即可（无副作用，只是多一个未使用文件）。

**Step 4: 重放本地定制 ①——description 中文前缀**

v3.34.0 的 `SKILL.md` 第 3 行是英文 description。改为「中文前缀 + 原英文串」，前缀**逐字沿用** v3.24.0 本地备份中的这一段：

```
【一句话】task_plan/findings/progress 三件套当工作记忆，中断后可恢复。【文件式持久规划技能】把复杂任务拆成阶段，用磁盘上的 task_plan.md（任务计划）、findings.md（调研发现）、progress.md（进度日志）三个文件作为"工作记忆"；上下文被压缩或会话中断后，重读这些文件即可恢复任务状态，不会"失忆"。适用于多步骤、需调研或预计超过 5 次工具调用的任务。
```

用 Python 字节级替换：`old = b'description: "Persistent file-based planning'` 定位行首，新值 = `description: "<中文前缀>` + 原英文 description 正文（含 `Use for research or work needing 5+ tool calls."`）。**只动这一行，不动 frontmatter 其余部分。**

**Step 5: 重放本地定制 ②——「与 plan-sync 的衔接」章节**

在 v3.34.0 `SKILL.md` 末尾（125 行版，最后一节 `## Optional modes and tools` 之后）追加新版章节。**注意：这是新写的内容，不是照抄 v3.24.0 那 18 行**——路径要改成阶段 2 的目标布局，避免刚升级完就又过期：

```markdown
## 与 plan-sync 的衔接（本地扩展，非上游）

本技能的三件套是**过程台账**；跨会话的**状态快照**由 `plan-sync` 维护在 `{工作区}/.planning/PLAN.md`（旧工作区可能仍在 `.plan-sync/PLAN.md`，由 plan-sync 的探测顺序兼容）。两者分工固定：

| 角色 | 文件 | 写什么 | 何时写 |
|---|---|---|---|
| 过程台账 | 选定的 `task_plan.md` / `findings.md` / `progress.md` | 阶段与任务状态 / 查明的事实 / 流水与验证证据 | 干活过程中：阶段收尾追加、查明即记、完成即勾选 |
| 状态快照 | `.planning/PLAN.md`（≤300 行 / 30 KB） | 目标、最近 3 个里程碑、进行中、下一步、关键决定、当前文件、风险 | 里程碑、不可逆动作、交接前 |
| 快照历史归档 | `.planning/archive/`（plan-sync 管理） | 快照移出的历史原文 | 快照超限时；只追加、不探测 |
| 计划目录归档 | `.planning/.archive/`（本技能脚本 `--archive` 管理，路径硬编码） | 整个计划目录（含三件套与 sidecar） | 仅用户明确批准归档某个计划时 |

规则：

1. **先写台账，再写快照**；快照不复制 findings 正文，只引用 P 编号/日期。
2. **读序**：会话开始先读 `.planning/PLAN.md` 前 80 行，再读本技能 `task_plan.md` 的 Current Phase；需要事实翻 findings，需要证据翻 progress。
3. **冲突**：事实（哈希/版本/大小/PID/状态）以台账 + git 为准；快照是派生视图，发现不一致就改快照。「下一步」若快照更新更晚，可只信快照；无法判定时并列标注，不静默择一。
4. **归档核对**：plan-sync 把历史移入 `.planning/archive/` 前，必须核对三件套是否有对应记录；缺失项不得从快照删除（留在快照或标注「仅存于归档」），冲突项写入归档索引。只认这三个文件名，不做"同构文件"猜测。
5. 本机没有 `.planning/PLAN.md` 时，三件套独立工作，不受影响。
```

**Step 6: 验收（全部只读）**

```bash
grep -m1 'version:' "$L/SKILL.md"          # 期望 3.34.0
grep -c '与 plan-sync 的衔接' "$L/SKILL.md"  # 期望 1
grep -c '【一句话】' "$L/SKILL.md"           # 期望 1
test -f "$L/scripts/verify-plan.py" && echo NEW_SCRIPT_OK
test -f "$L/templates/task_plan_autonomous.md" && echo NEW_TEMPLATE_OK
find "$L/scripts" -name '*.sh' -print0 | xargs -0 -n1 bash -n && echo SH_SYNTAX_OK
# 面板计划格式校验（应与升级前一致）
sh "$L/scripts/check-complete.sh" --validate \
  "/d/app/ai/workspace/WorkBuddy/spaces/panel/.planning/2026-12-11-panel-dev/task_plan.md"
# 期望: Plan format valid (9 phases).
(cd "/d/app/ai/workspace/WorkBuddy/spaces/panel" && sh "$L/scripts/set-active-plan.sh" --list)
# 期望只列出 2026-12-11-panel-dev。
# 注意：set-active-plan.sh 不支持 --plan-root 参数（实测 v3.24.0 报 "list plans, verify the root, or set PLAN_ID in separate calls."），
# 计划根由 cwd 推导，或用环境变量 PWF_PLAN_ROOT 绑定绝对路径；不要在命令里加 --plan-root。
```

**Expected:** 版本号正确、两处定制各出现 1 次、新脚本/新模板存在、所有 `.sh` 语法通过、面板计划仍解析为 9 个阶段。

**验收：** 上述全部满足。
**回滚：** `rm -rf "$L" && cp -a "$B/planning-with-files" "$(dirname "$L")/"`（用阶段 0 备份整体还原；回滚前把现状另存一份供排查）。

**风险与已知影响（必须向老板交代，不算失败）：**
1. **本机 WorkBuddy 无 hooks 通道**（`~/.workbuddy/settings.json` 无 hooks 键、无 hooks 目录）→ v3.34.0 的 Stop 提醒、PreToolUse 注入**在本机不会自动触发**。升级的实际收益是命令行脚本（`check-complete.sh --validate`、`--archive`、未勾选项优先判据）与新文档，**不是**自动钩子。不要声称「升级后门禁会自动生效」。
2. **Altare 旧计划格式校验失败**：`spaces/Altare/.planning/2026-12-05-altare-article-audit/task_plan.md` 无 `**Status:**` 行，v3.34.0 `--validate` 报 `Plan format invalid`。本阶段**不改**该文件（另一项目的台账），仅记录为已知影响。
3. **阶段 6 状态矛盾**是升级前就存在的问题（Phase 6 标 complete 却有 3 个未勾选项），升级后脚本会持续报它，**这是预期行为**，在阶段 4 处理。

---

## 阶段 2：目录合并（只动 panel 工作区）

**Files:**
- Create: `panel/.planning/archive/`（plan-sync 快照归档新目录）
- Create: `panel/.planning/archive/PLAN-2026-12-19_legacy-detailed.md`（旧 50 KB 详版原文，逐字）
- Create: `panel/.planning/archive/PLAN-2026-12-18_pre-merge.md`（来自 `.plan-sync/archive/PLAN-2026-12-18.md` 原文）
- Replace: `panel/.planning/archive/INDEX.md`（合并两张索引）
- Replace: `panel/.planning/PLAN.md`（以 63 行快照为底 + 补标准表头 + 合并旧详版独有当前信息）
- Delete（**逐项确认**）: `panel/.plan-sync/PLAN.md`、`panel/.plan-sync/archive/`（**目录内文件先复制走再删，不整目录强删**）
- Modify: `panel/.workbuddy/memory/MEMORY.md`（第 3/5/77 行矛盾修正；这是用户明确要求的计划体系修正，写入前把改动行给老板看）

**Step 1: 建归档目录并保存旧详版（不删原文件）**

```bash
P="/d/app/ai/workspace/WorkBuddy/spaces/panel"
mkdir -p "$P/.planning/archive"
cp -a "$P/.planning/PLAN.md" "$P/.planning/archive/PLAN-2026-12-19_legacy-detailed.md"
cp -a "$P/.plan-sync/archive/PLAN-2026-12-18.md" "$P/.planning/archive/PLAN-2026-12-18_pre-merge.md"
```

**Step 2: 三件套核对（归档前的强制步骤）**

逐项核对旧详版中的内容是否已在三件套有记录：
- P9–P32 各条目 → `progress.md` 的交付链 / `findings.md` 的技术事实 / `task_plan.md` 的 Phase 1–14（**用 P 编号与关键词逐条 grep**，缺失项单独列出）
- 「关键决定与约定」节约 50 条工程约定 → 大部分在 `MEMORY.md`（用户级长期记忆）有对应；未覆盖项**留在归档**并在索引注明「仅存归档 + MEMORY.md」
- 「涉及文件（当前有效）」节中过期信息（如 `mybase = e8ae7f8`、dist 产物 alt.25）→ 不写入新快照，仅留归档
- 若发现**既不在三件套、也不在 MEMORY.md** 的实质性约定 → **不得静默丢弃**，把它补进新快照的「关键约定」或 `findings.md`

**Step 3: 合并归档索引**

新 `panel/.planning/archive/INDEX.md` 结构：

```markdown
# 快照归档索引

> 本目录（`.planning/archive/`）是 plan-sync 快照历史的冷存储。
> 注意区分：`.planning/.archive/`（隐藏）是 planning-with-files 脚本 `--archive` 的计划目录归档，用途不同，不参与快照探测。

| 时间 | 原因 | 归档条数 | 三件套核对 | 文件 |
|---|---|---|---|---|
| <原 .planning/.archive/INDEX.md 的 7 行，文件路径改指本目录对应新文件> |
| 2026-12-18 14:25 | 快照里程碑表超过「最近 3 个」约定 | 历史原文 1 批 | 已核对 task_plan.md（Phase 10-14）、findings.md、progress.md，均有对应记录；无冲突 | `PLAN-2026-12-18_pre-merge.md` |
| 2026-12-19 | 目录合并：旧详版（175 行 / 50,579 B，超 30 KB 上限）退出活快照 | P9–P32 全量 + 工程约定 | 核对结果：<Step 2 实测值，含缺失 N 项与去向> | `PLAN-2026-12-19_legacy-detailed.md` |
```

同时把原 `.planning/.archive/` 里的 7 个 `PLAN-2026-12-1x*_pre-rewrite.md` 与 `PLAN-2026-12.md` **复制**到 `.planning/archive/`（保持原文件名），使快照历史集中在一处；原 `.planning/.archive/` 内文件**不删**（它是 PWF 的归档根，阶段 2 不动它的用途，只清空快照残留须老板确认）。

**Step 4: 重写活快照 `.planning/PLAN.md`**

以 `.plan-sync/PLAN.md`（63 行）为底，做三处修改：
1. **补标准表头**（plan-sync 模板要求，现 `.plan-sync` 版缺）：
   ```
   # 任务计划：LightPanel 自维护面板开发
   schema: plan-sync/1.4
   更新时间：<实际写入时间>
   宿主注册：已注册：WorkBuddy；未注册：ZCode / 灵犀
   布局约定：快照与三件套同在 `.planning/`（用户 2026-12-11 决定，2026-12-19 完成迁移）
   归档：`.planning/archive/`（历史原文，不参与探测；索引 `INDEX.md`）
   三件套：`.planning/2026-12-11-panel-dev/`
   ```
2. **合并旧详版中仍然有效、快照里没有的当前信息**：P32 条目（本计划对应的任务）、「明确不做」清单、候选区 C2/C3、风险区中仍成立项（磁盘配额、隧道配额、LICENSE、备份命名口径等）。**逐条判断时效，不整段搬运**（否则会再次突破 30 KB）。
3. **修正过期事实**：旧快照里 `HEAD = fa1e31f` 与 alt.32 部署不符（应为 `76fc91b`），`CHANGELOG.md（到 alt.28）` 应为 alt.32——以 `git -C panel/lightpanel-custom log -1` 实测值为准。
4. 快照规模验收：`wc -l` ≤ 300、`wc -c` ≤ 30,720。

**Step 5: 退役 `.plan-sync/`（逐项确认，禁止 `rm -rf`）**

```bash
# 先确认目录内容已全部有副本
find "$P/.plan-sync" -type f
# 期望只剩：PLAN.md、archive/PLAN-2026-12-18.md、archive/INDEX.md（均已复制/合并）
```

把这三个文件**移动**到 `panel/_临时/plan-skill-backup-2026-12-19/retired-plan-sync/`（移走即退役，保留可恢复），然后删除空目录。**若 `find` 列出额外文件，停止并逐项处理。**

**Step 6: 修正 MEMORY.md 矛盾**

- 第 3 行「不再有 `.plan-sync/`」→ 保持，但现在才真正成立
- 第 5 行指针「历史见 `.planning/.archive/`」→ 改为「历史见 `.planning/archive/`」（快照历史新位置）
- 第 77 行「② 状态快照 `.plan-sync/PLAN.md`」→ 改为 `.planning/PLAN.md`，并把「历史进 archive」写为 `.planning/archive/`

**Step 7: 验收**

```bash
test ! -e "$P/.plan-sync" && echo RETIRED_OK
test -s "$P/.planning/PLAN.md" && head -8 "$P/.planning/PLAN.md"
wc -lc "$P/.planning/PLAN.md"          # ≤300 行 / ≤30720 B
test -d "$P/.planning/archive" && test -f "$P/.planning/archive/INDEX.md" && echo ARCHIVE_OK
# 关键：PWF 枚举不受根级快照影响（已在 mock 环境实测，此处对工作区复测）
L="/c/Users/22680/.workbuddy/skills/planning-with-files"
(cd "$P" && sh "$L/scripts/set-active-plan.sh" --list && sh "$L/scripts/resolve-plan-dir.sh")
# 期望：只列 2026-12-11-panel-dev；解析到该目录
grep -n 'plan-sync' "$P/.workbuddy/memory/MEMORY.md"   # 期望：无残留路径引用
```

**验收：** 全部满足，且老板确认新快照内容可读、无信息丢失。
**回滚：** 用阶段 0 的 `panel-planning/`、`panel-plan-sync/`、`panel-MEMORY.md` 三份备份还原（先备份现状再覆盖）。

---

## 阶段 3：plan-sync 路径迁移 + 三个技能的协作缺口

> 拆成 3A（plan-sync）与 3B（executing-plans / SDD / verification-before-completion）。两者都只改 Markdown，无脚本改动。

### 3A：plan-sync SKILL.md 路径迁移（v1.3 → v1.4）

**Files:**
- Modify: `C:/Users/22680/.workbuddy/skills/plan-sync/SKILL.md`（全文 161 行中 17 处 `.plan-sync` 引用）

**Step 1: 路径替换（保持兼容，不做全局盲替换）**

按下表逐处改（用 Python 精确替换并逐条 `assert` 命中，避免误改 `description` 里作为历史说明的引用）：

| 位置 | 现状 | 改为 |
|---|---|---|
| L5 description | 探测/写入 `.plan-sync/PLAN.md`、归档 `.plan-sync/archive/` | `.planning/PLAN.md`、`.planning/archive/` |
| L16 v1.3 说明 | 历史原文移入 `.plan-sync/archive/` | 改为 v1.4 变更记录（见 Step 3） |
| L23 主动探测 | `.plan-sync/PLAN.md` | `.planning/PLAN.md` |
| L32–34 文件约定表 | `{工作区}/.plan-sync/...` | `{工作区}/.planning/...` |
| L51 写入规则 | 正文只写 `.plan-sync/PLAN.md` | `.planning/PLAN.md` |
| L53 指针压缩模板 | `当前任务计划见 .plan-sync/PLAN.md（历史见 .plan-sync/archive/）` | 同句换路径 |
| L57–63 探测顺序 | 第 1 级 `.plan-sync/PLAN.md`；第 5 级查 `.plan-sync/archive/` | 见 Step 2 |
| L67 迁移提示 | 建议迁移到 `.plan-sync/PLAN.md` | 建议迁移到 `.planning/PLAN.md` |
| L85 原子写入 | `.plan-sync/.PLAN.md.tmp` | `.planning/.PLAN.md.tmp` |
| L95 模板归档行 | `<.plan-sync/archive/PLAN-YYYY-MM.md...>` | 换路径 |
| L136 联动表 | `.plan-sync/PLAN.md` | `.planning/PLAN.md` |
| L149 跨宿主共用 | 固定 `.plan-sync/PLAN.md` | 换路径 |
| L153 工作区根 | 不要在下级子目录创建第二个 `.plan-sync` | 第二个 `.planning` |
| L161 变更记录 | v1.3 条目 | 追加 v1.4 条目，保留 v1.3 原文 |

**Step 2: 探测顺序改为「新路径优先 + 旧路径兼容」**

```
1. `{工作区}/.planning/PLAN.md`
2. `{工作区}/.plan-sync/PLAN.md`（旧布局兼容级；命中即提示「建议迁移到 .planning/PLAN.md」，**不自动搬移、不删除旧文件**）
3. 当前宿主记忆目录下的 `PLAN.md`（兼容历史项目的老位置）
4. `.zcode/memory/PLAN.md` → `.workbuddy/memory/PLAN.md`（跨宿主老项目兜底）
5. 各宿主 `MEMORY.md` 的指针行（或灵犀 wiki 指针页）
6. 以上皆无 → 若 `.planning/archive/` 或 `.plan-sync/archive/` 有历史，告知「快照缺失，仅有归档」；否则「本工作区暂无已保存的计划」
```

**同时必须写清一条反漂移规则**：同一工作区若第 1、2 级**同时存在**，以第 1 级为准，并提示「存在两份活快照，需人工合并后退役旧文件」——这正是 panel 在 12-18 出现过的状态。

**Step 3: 版本与变更记录**

`version: "1.3"` → `version: "1.4"`；**`schema` 保持 `plan-sync/1.3` 不动**（文档结构未变、只改路径，升 schema 会要求所有旧快照走迁移，收益为零）。变更记录追加：

```
v1.4（2026-12-19）目录合并：快照默认位置迁到 `.planning/PLAN.md`，归档迁到 `.planning/archive/`，与 planning-with-files 三件套同目录；保留 `.plan-sync/PLAN.md` 为第 2 级兼容探测（不自动迁移）；新增「两级同时命中须人工合并」的反漂移规则；区分 `.planning/archive/`（快照历史）与 `.planning/.archive/`（PWF 计划目录归档，硬编码路径）。
```

**Step 4: 验收**

```bash
S="/c/Users/22680/.workbuddy/skills/plan-sync/SKILL.md"
grep -n '\.plan-sync' "$S"     # 期望：只剩兼容级、变更记录中的历史说明
grep -c '\.planning/PLAN.md' "$S"
grep -m1 'version:' "$S"       # 1.4
```

**回滚：** 用阶段 0 备份的 `plan-sync/SKILL.md` 覆盖回去。

### 3B：三个技能的协作缺口修补

**Files:**
- Modify: `C:/Users/22680/.workbuddy/skills/executing-plans/SKILL.md`（在 Step 2「Execute Batch」与 Step 3「Report」之间补一条）
- Modify: `C:/Users/22680/.workbuddy/skills/subagent-driven-development/SKILL.md`（在「The Process」流程与「Integration」节补一条）
- Modify: `C:/Users/22680/.workbuddy/skills/verification-before-completion/SKILL.md`（在「The Gate Function」补第 6 步 + 「Common Failures」表补一行）

**Step 1: executing-plans —— 批次收尾回写台账**

在 Step 3「Report」开头插入一段（不改变原有 5 步结构）：

```markdown
**Ledger write-back (when a `planning-with-files` plan is active):** after each batch, before saying "Ready for feedback":
1. Resolve the active plan dir (`sh <skill-dir>/scripts/resolve-plan-dir.sh` in the project root). If none exists, skip — do not create one.
2. In `task_plan.md`: tick the checklist items this batch actually finished; set the phase `**Status:**` to `in_progress` while any item is open. Never mark a phase `complete` with unchecked items.
3. Append to `progress.md`: batch scope, verification command + its real output, files changed, next action. Append only.
4. Append to `findings.md` only if the batch uncovered a fact or decision.
TodoWrite is in-context only; the ledger is the durable record. If you skip this, progress dies with the context.
```

**Step 2: SDD —— 子代理交付后回写台账**

在「The Process」流程图之后的文字段补：

```markdown
**Ledger write-back (when a `planning-with-files` plan is active):** after each task is marked complete in TodoWrite, the *controller* (not the subagent) writes the durable record: tick the item in `task_plan.md`, append task id / verdict / review outcome / changed files to `progress.md`, and record any discovered fact in `findings.md`. Subagents never edit the ledger (avoids concurrent writers). If no active plan dir resolves, skip.
```

同时在「Integration」节补一句：与 planning-with-files 共存时，`docs/plans/*.md` 仍是实施规格、三件套是执行态，**不要把计划步骤复制进 task_plan.md**。

**Step 3: verification-before-completion —— 证据时效**

在 Gate Function 的第 5 步后加第 6 步：

```
6. FRESHNESS: Is this evidence from the current change?
   - Evidence produced BEFORE the latest edit does not prove the edit works.
   - If the claim spans sessions, re-run the command now; do not cite yesterday's green run.
   - If the command cannot be re-run (external dependency), say "last verified at <time>, before <change>" instead of "verified".
```

「Common Failures」表加一行：

| Tests pass | A run after the last edit, in this session | A green run from an earlier session or before the edit |

**Step 4: 验收**

```bash
for s in executing-plans subagent-driven-development verification-before-completion; do
  echo "--- $s"; grep -n -i 'ledger\|write-back\|FRESHNESS\|freshness' "/c/Users/22680/.workbuddy/skills/$s/SKILL.md" | head -5
done
# 三份文件仍是合法 Markdown：标题层级未被打断、无重复标题
grep -c '^## ' /c/Users/22680/.workbuddy/skills/executing-plans/SKILL.md
```

**回滚：** 三份备份分别覆盖。

---

## 阶段 4：台账修正、备份打包与收尾

### 4A：修正 Phase 6 的状态矛盾（升级后脚本会持续报警的真实问题）

**Files:**
- Modify: `panel/.planning/2026-12-11-panel-dev/task_plan.md`（Phase 6，第 68–77 行）

**现状：**
```
- [ ] 梳理缺失功能清单，与用户确认优先级
- [ ] 向作者开 issue 申请 LICENSE
- [ ] 制定上游安全修复的 cherry-pick 节奏
- **Status:** complete（...仅剩「向作者申请 LICENSE」依赖外部响应）
```

**改法（须老板确认采用哪一种）：**
- 方案甲（推荐）：三项保持 `[ ]`，`**Status:**` 改 `in_progress`，并在 Current Phase 说明「Phase 6 剩余 3 项长期事项，不阻塞后续 Phase」——如实反映，且让 `check-complete.sh` 的报警有意义。
- 方案乙：把三项移到独立的「长期事项」小节（不属于任何 Phase），Phase 6 保持 complete。**注意**：移动后须重跑 `--validate`，确认阶段计数仍正确、没有制造「无状态阶段」。

**同时发现（自审时核实）**：`task_plan.md` 的 Phase 10-14 写成 `## Phase 10-14：…` + 一张表，**不是 `### Phase N` + `**Status:**` 块** → `--validate` 显示 `9 phases`（只算 Phase 1–9）；Phase 10–14 从未被门禁统计、也经不起「未勾选」判据检查。处置（老板二选一）：
- 方案甲：把 10–14 转成 5 个标准 `### Phase 10: T1 定时任务` … `### Phase 14: C1 日志压缩` 块（含 Status: complete + `- [x]` 条目），`--validate` 应报 `14 phases`；
- 方案乙：不改，在 `task_plan.md` 与快照里注明「Phase 10–14 为汇总表、不在门禁统计范围」。
**推荐甲**（否则门禁永远看不见 12-16~18 的交付）。

**验收：** `check-complete.sh` 默认输出与 `--validate` 均与所选方案一致；`--list` 显示的阶段数与预期一致（选甲后为 14 phases）。

### 4B：台账引用与记忆更新

- `task_plan.md` 加一行实施计划引用：`实施计划：docs/plans/2026-12-19-plan-skill-suite-upgrade.md`（**不复制本计划步骤**，writing-plans 的明确约定）
- `progress.md` 追加本次执行的验收证据（脚本输出、文件计数、备份路径）
- `findings.md` 已在执行前写入调研结论，执行后补「实际结果与计划差异」
- `MEMORY.md` 的「计划体系自检」条目补充：快照已迁至 `.planning/PLAN.md`，归档分两个目录的分工
- 视需要 `MemoryUpdate` 一条**长期经验**（见「交付后记忆」节）

### 4C：技能备份打包（用户铁律 1）

**Files:**
- Create: `D:/app/ai/workspace/技能备份/文件式持久规划_技能备份_2026-12-19.zip`（planning-with-files v3.34.0 + 本地定制）
- Create: `D:/app/ai/workspace/技能备份/计划快照_技能备份_2026-12-19.zip`（plan-sync v1.4）
- Create: `D:/app/ai/workspace/技能备份/任务持久化套件协作补丁_技能备份_2026-12-19.zip`（executing-plans / SDD / verification-before-completion 三份修改后的 SKILL.md + 各自原文件备份说明）
- 每个 zip 内必须含 `安装说明.txt`：来源版本与上游 URL、sha256、本地定制点清单、安装路径、回滚方法、已知影响（本机无 hooks 通道、Altare 旧计划格式）。

用 Python `zipfile` 打包（保留中文名），压缩包内以技能目录名为顶层。**逐个打包、逐个校验**，不并行执行写入（用户铁律 4）。

```python
import zipfile, pathlib
# 校验：zipfile.ZipFile(...).testzip() is None；并列出 namelist() 确认含 安装说明.txt
```

### 4D：收尾验收清单（全部通过才算完成）

| # | 检查 | 期望 |
|---|---|---|
| 1 | PWF `version:` | 3.34.0；中文 description 与衔接章节各 1 处 |
| 2 | 全部 `.sh` `bash -n` | 无语法错误 |
| 3 | `check-complete.sh --validate` 面板台账 | 与 4A 所选方案一致 |
| 4 | `set-active-plan.sh --list` | 只列 `2026-12-11-panel-dev`，根级 PLAN.md 未被误判 |
| 5 | `.plan-sync/` | 不存在；文件均有备份 |
| 6 | `.planning/PLAN.md` | ≤300 行 / ≤30 KB，表头含 schema 1.4 |
| 7 | 两个归档目录 | `.planning/archive/`（快照 + INDEX）；`.planning/.archive/`（PWF 保留） |
| 8 | plan-sync | v1.4，探测顺序 6 级含兼容级与反漂移规则 |
| 9 | 三个技能 | 各有台账回写 / 时效条款，Markdown 结构完整 |
| 10 | MEMORY.md | 无 `.plan-sync/` 残留引用，无自相矛盾行 |
| 11 | 备份 | 3 个 zip 均含 `安装说明.txt`，`testzip()` 通过 |
| 12 | 面板代码 | `git -C lightpanel-custom status --short` 只有本计划文档一个新文件，无运行时代码改动，无需 build/deploy |

---

## 风险与不做的事

**风险（按影响排序）：**

| 风险 | 影响 | 缓解 |
|---|---|---|
| 用户级技能目录被覆盖，所有工作区受影响 | 高 | 阶段 0 完整备份 + 阶段 1 独立验收；失败整体回滚 |
| 合并时把旧详版中的有效约定弄丢 | 高 | 阶段 2 Step 2 逐条核对，缺失项不得静默删除；原文件进归档可回查 |
| 误删 `.plan-sync/` 或备份目录 | 高 | 禁止 `rm -rf`；逐文件列出 → 移动到备份目录 → 删空目录；每步老板确认 |
| 6 个老工作区快照探测不到 | 中 | 探测顺序保留 `.plan-sync/PLAN.md` 兼容级，本计划不迁移它们 |
| 误以为升级后门禁会自动生效 | 中 | 计划与备份说明里都写明「本机无 hooks 通道，收益是命令行脚本」 |
| Altare 旧计划被 `--validate` 判 invalid | 低 | 只读校验不阻塞；记录为已知影响，本计划不改该文件 |
| 快照再次膨胀超 30 KB | 低 | 阶段 2 Step 4 有规模验收；阶段 4D 第 6 项复查 |

**明确不做：**
1. 不迁移其他 6 个工作区（7x手机相关 / Altare / InstaBoxCloudPC / MC / workbuddy悬浮窗 / 领积分插件）的 `.plan-sync/`。
2. 不改 Altare 的旧台账格式（另一项目，且停于 12-05）。
3. 不自研「mtime 新鲜度比对脚本」——**调研已证明上游 stale 检查不覆盖这个场景**，但它需要宿主 hooks 才有意义，本机没有；先靠「先写台账再写快照」的流程约束 + `check-complete.sh` 的未勾选项判据，不造用不上的轮子。
4. 不碰 `docs/plans/` 实施规格层、不碰面板运行时代码与构建/部署链路。
5. 不合并 `.planning/archive/` 与 `.planning/.archive/`（后者被上游脚本硬编码）。
6. 不开启 PWF gated/autonomous 模式（本机无 hooks 通道，开启无效）。

---

## 交付后记忆（执行完成时）

- 用 `MemoryUpdate` 提交一条**经验证的经验**：「panel 项目的计划快照已迁至 `.planning/PLAN.md`；`.planning/archive/` 是快照历史，`.planning/.archive/` 是 PWF 脚本归档根（硬编码）；本机 WorkBuddy 无 hooks 通道，PWF 的钩子类能力不生效，只有命令行脚本可用」——若已存在同类条目则提交更正。
- 项目日志 `.workbuddy/memory/2026-12-19.md` 追加执行结果与遗留项。

---

## 计划自审记录（2026-12-19，同一会话内做出）

### 修复的问题（已改进计划正文）

| # | 发现 | 原设计 | 改为 | 依据 |
|---|---|---|---|---|
| 1 | `set-active-plan.sh` **不支持 `--plan-root`** | Step 6 里写了 `--list --plan-root /tmp` 与在 panel 目录外直接调用 | 先 `cd` 到 panel 再调用；注明根由 cwd 推导，仅支持 `PWF_PLAN_ROOT` | 实测 v3.24.0 报 `list plans, verify the root, or set PLAN_ID in separate calls.` |
| 2 | 备份放 `AppData/Local/Temp`（C: 盘）不符用户铁律 11 同盘规则 | C: 盘临时目录 | `panel/_临时/plan-skill-backup-2026-12-19/` 与 `panel/_临时/pwf/` | 铁律 11：临时产物写工作区同盘 `<任务目录>/_临时/` |
| 3 | 想把 `schema: plan-sync/1.3` 一并升 1.4 | 升级会触发旧快照迁移 | **保持 1.3**；只升技能版本 v1.4 | 文档结构未变，升 schema 无收益有风险 |
| 4 | 原计划把 Phase 6 矛盾当「唯一」台帐问题 | 只处理 3 个未勾选项 | **加一条**：`Phase 10-14` 是表格式、`--validate` 只认 9 个 phase，**12-16~18 的交付从未进入门禁统计**；给甲/乙两案 | 实测：`### Phase` 标题数=9；`validate` 输出 9 phases；Phase 10-14 用的是 `##` + 表格 |

### 检查过、确认无问题（不改）

1. **路径合并不会误伤 PWF 枚举**：mock 实测 `.planning/PLAN.md`（根级文件）不进 `--list`、`resolve-plan-dir.sh` 仍解析到 `2026-12-11-panel-dev`。
2. **`.planning/.archive/` 不会被 `--list --archived` 当计划**：mock 实测 `.archive` 里有快照文件时 `--list --archived` 输出 `No archived plans found`；`--archive` 的目标是 `.archive/<plan-id>/`（目录），与快照 `.md` 文件不冲突。
3. **`.planning/archive/`（快照）与 `.planning/.archive/`（PWF 计划目录）职责不同**，不合并：上游 `ARCHIVE_ROOT` 硬编码在 `set-active-plan.sh:12`，无法配置。
4. **其他 6 个工作区不会断**：plan-sync 探测顺序第 2 级保留 `.plan-sync/PLAN.md`（兼容级）+ 提示迁移，不自动搬移。
5. **阶段 1 的文件差集已实测**：本地 ↔ v3.34.0 仅差 `verify-shell-line-endings.mjs`（本地）、`verify-plan.py`/`verification.md`/`plan-inventory.md`/`evals/`/`task_plan_autonomous.md`（上游）；SKILL.md 仅 2 处本地定制。
6. **不会碰运行态**：全部改动在 `~/.workbuddy/skills/`、`.planning/`、`.plan-sync/`、`.workbuddy/memory/MEMORY.md`、`docs/plans/`；`git status` 只有本计划文档一个新文件；无需 build/deploy。

### 自审的局限（必须说）

- 这是**作者自审**，不是独立审查：思维盲区与我写计划时同一套；若把这套变更给别人评审，最值得盯的点是「阶段 2 的三件套核对到底查了几条、漏了哪些」——那一节目前是「逐条 grep」的描述性要求，没有给脚本，执行时容易走过场。
- 审查用的都是**只读/mock 证据**（diff、validate、mock 目录），未在真实技能目录跑过替换；所以阶段 1/2 都配了「预期输出 + 停止条件 + 回滚」。
- 未验证：v3.34.0 的 `plan-doctor.sh` 在本机跑出来的完整诊断（只确认了 validate/list/resolve 三件）；执行时补跑并把输出记入 progress。

---

## 老板决策（2026-12-19 确认，三件均按推荐执行，已落地）

| # | 决策点 | 选定的方案 | 状态 |
|---|---|---|---|
| 1 | Phase 6 矛盾 | 甲：如实反映 → `Status: in_progress`，3 项未勾选保留并加注（2 项未做 + 1 项外部依赖 LICENSE），`Current Phase` 同步 | **已执行**（2026-12-19） |
| 2 | Phase 10-14 格式 | 甲：转 5 个标准 `### Phase` 块（各带 `**Status:** complete` + 勾项）；原表其余内容降为 `## 附：非版本变更工作与 UI 加固` | **已执行**（2026-12-19） |
| 3 | `verify-shell-line-endings.mjs` | 删（v3.34.0 已无、本地 0 引用，已备份） | **已执行**（2026-12-19） |

**验证**：v3.34.0 `check-complete.sh --validate` → `Plan format valid (14 phases)`；默认 → `13/14 phases complete` + `1 phase(s) still in progress`（Phase 6 如实 in_progress），「complete 但有未勾选项」告警消失。备份在 `panel/_临时/ledger-fix-2026-12-19/`。
**备注**：以上三件属计划阶段 1 的清理项 / 阶段 4 的台账修正，**阶段 1（PWF 升级）、阶段 2（目录合并）、阶段 3（套件补丁）尚未执行**，等老板发令。


---

## 执行结果（2026-12-19，老板「开工」后）

阶段 0-4 全部执行完成；4A 已在开工前执行。关键结果见 `progress.md`「Session: 2026-12-19（P32 执行）」与 `.planning/PLAN.md`。4D 12 项验收全过：PWF 3.34.0 + 2 处定制 / `bash -n` 12/12 / `--validate` 14 phases / `--list` 仅 2026-12-11-panel-dev / `.plan-sync` 不存在 / 快照 87 行 7.4KB / 两个归档目录并存 / plan-sync 1.4 / 三技能补丁齐 / MEMORY 无残留路径 / 3 个备份 zip 含安装说明 / 面板代码零改动。

---

## 返工记录（2026-12-19 23:40，老板纠正阶段 4C）

**问题**：4C 把备份散成 3 个 zip（文件式持久规划 / 计划快照 / 任务持久化套件协作补丁）。老板要求：**整套一个包，更新时一整套更新**，不接受「散开后自己去找哪些更了哪些没更」。

**根因两条**：
1. 4C 的 Create 清单按「本次改动的技能」列，而不是按「套件成员全集」——这从需求理解上就错了：备份的单位是套件，不是 diff。
2. 没有先读 `skill-packager` 技能。它的纪律第 6 条写明「N 个技能一起备份/迁移时用 `pack_suite.py`，不要另写打包脚本」；本次手写 zipfile 逐个打包，等于绕过凭据排除与三阶段密钥闸门，还让规则出现第二份实现。

**修正做法**：
- 项目侧只留一份清单 `panel/_临时/suite-pack-2026-12-19/套件清单.json`（14 技能全集 + compare_dirs 三宿主 + install_dirs + rollback + 7 条 cautions + versions）与 `套件变更说明.md`
- 用官方 `skill-packager/scripts/pack_suite.py` 打包：先 `--dry-run`（14 技能 / 56 文件 / 排除 0），再正式打
- 产物 `D:/app/ai/workspace/技能备份/任务持久化套件_技能备份_2026-12-19.zip`：59 条目 / 297,791 B / SHA-256 `8992d1eba9a07fb4abceb4e2e7c444e1d0bd764e3ff5c39c7ae34bf71cad519f`

**验收（全部通过）**：CRC `testzip()`=None；56 个技能文件与源目录 SHA-256 逐个相等（差异 0）；逐技能文件数之和 56 = 总数、技能数 14（勾稽）；三阶段密钥自检阻断 0 / 警告 0 + 成品独立 `--scan` 亦 0；包内三个元文件齐备；与 v1.3 整包比对 **9 个技能目录哈希完全相同、5 个变化**（PWF 3.24.0→3.34.0 含新增 5 删除 1、plan-sync 1.3→1.4、executing-plans、SDD、verification）；文件数 52 → 56。

**三宿主实测**：WorkBuddy 14/14 = 本包；ZCode 与 WPS 灵犀各 9 一致 / 5 落后（正是本次改动的 5 个），已写入包内「宿主对照」表。

**待老板决定（未擅自执行）**：① 删除散开的 3 个旧 zip（破坏性操作）② 把整包 `skills/` 同步到 ZCode 与灵犀。

**计划体系同步**：`task_plan.md` 新增 Phase 15（in_progress，剩 2 项待决策）；`findings.md` 记差异表与定稿证据；`progress.md` 记返工流水；`.planning/PLAN.md` 更新备份口径（90 行 / 8,038 B，仍在 300 行 / 30 KB 内）。`check-complete.sh --validate` → `Plan format valid (15 phases)`。面板代码零改动。

---

## 收尾记录（2026-12-19 23:50，四宿主同步 + 散包退役）

老板指令：「散开的 3 个旧 zip 也清理。ZCode、trae 与 WPS 灵犀这些一并同步。」

**同步**：Trae 技能根 = `C:/Users/22680/.trae-cn/skills`（`AppData/Roaming/Trae CN/User/` 下无 skills）。同步前先整份备份 `_临时/suite-sync-2026-12-19/pre-sync-backup/`（三宿主 42 个技能目录 / 156 文件，逐文件哈希校验差异 0）；再覆盖三宿主各 5 个落后技能（executing-plans / plan-sync / planning-with-files / subagent-driven-development / verification-before-completion）；再删三宿主残留的 `scripts/verify-shell-line-endings.mjs`（删前确认已备份、三宿主全目录引用 0）。终验：主源 / 三宿主 / zip 三方逐文件比对 → 四宿主各 14/14 技能、56 文件、异常 0（`FINAL_ALL_MATCH`）。

**散包清理**：先确认 3 个旧包的技能文件 100% 被整包覆盖（36/36、1/1、3/3）；回收站两条通道被本机安全策略拦截（`Add-Type` 与 COM 均被拒），按纪律改同盘移动到 `_临时/retired-skill-zips-2026-12-19/`（附 README-退役说明.md + manifest.json，移动前后 sha256 一致，可随时取回）。`技能备份/` 下 12-19 只剩整包一个。

**整包重打**：清单加 Trae 到 compare_dirs / install_dirs、versions 清空、cautions 8 条；技能内容未变（56 文件哈希同前），只更新元文件。新包 298,359 B / 59 条目 / SHA-256 `178abb8c81c89327565d1b14e4de220c4fc1ac971c532441a5d492ef73576c39`；包内宿主对照输出「主源与三处 14 个技能逐字节一致」。

**台账**：task_plan Phase 15 → complete（5 项全勾）；findings 记同步前三宿主同构状态与终验；progress 记本条流水；`.planning/PLAN.md` 91 行 / 8,364 B；`--validate` → 15 phases；默认输出 `14/15 complete + 1 in progress`（Phase 6 如实保留）。面板代码零改动。
