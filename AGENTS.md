# AGENTS.md — 开工前必读

> 本仓库是 **`MyUI0/lightpanel` 的自维护 fork**，默认分支 `mybase`。
> 完整约束见 [`docs/项目规范.md`](docs/项目规范.md)（A~F 六域 33 条），**本文件不替代它**，只是入口提示与红线清单。
> 本文件与 `docs/项目规范.md` 冲突时，以 `docs/项目规范.md` 为准；发现不一致请先修本文件。

---

## 一、动手前必须做的三件事

1. 读 `docs/项目规范.md`，确认本次改动涉及哪几条。
2. 读 `CHANGELOG.md` 顶部的「已知问题」，避免重复已记录的缺陷或踩已知坑。
3. 确认当前分支：小修直接提交 `mybase`；改动 ≥3 个文件或触及核心逻辑（进程管理、鉴权、路由）须开 `feature/` 或 `fix/` 分支。

---

## 二、五条硬红线（违反即视为缺陷，不是风格问题）

| 编号 | 红线 |
|---|---|
| **B1** | **禁止对二进制做等长字节补丁**（`dd` / 十六进制编辑器 / `printf` 定位写入）。所有改动必须落 Go 源码或 `handlers/web/static/` 下的静态资源源码 |
| **B3** | **禁止 `sed -i` 修改 JSON / YAML**。配置变更走代码路径，运维侧用 `jq` 生成新文件 + 校验 + 原子替换 |
| **C4** | 发布产物**只能**由 `scripts/build.sh <v1.3.2-alt.N>` 产出，禁止手工 `go build` 后分发 |
| **E1** | 应用托管权**单一所有者**：面板托管的应用，watchdog / systemd 不得直接启动其二进制，只能调面板 API |
| **E5** | 部署**只能**走 `scripts/deploy.sh`，禁止手工拼接 `scp` + `ssh` |

---

## 三、改完必须满足（否则不算完成）

- `go vet ./...` 0 告警、`go test ./...` 全绿
- `golangci-lint run` 0 告警（配置见 `.golangci.yml`，基线于 2026-12-13 修至 0；未装工具时 `build.sh` 会跳过，但 CI 会跑）
- 行为改动 = 源码 + 测试 + `CHANGELOG.md` 条目，同一次提交（B2）
- **新页面必须照抄现有页面的布局骨架与组件契约**（D8）：侧栏/顶栏 `{{.Sidebar}}/{{.Topbar}}` + `.main/.content`；抽屉用 `<dialog class="drawer">` + `showModal()/close()`（不是 `<aside>` + `.open`）；序号用 `strconv.Itoa`（不是字符算术）。`go test ./handlers/ -run TestPageContract` 自动检查所有独立页面，新增页面自动纳入
- 进程管理相关改动必须覆盖三类边界：进程活但无 `pid.pid`、`pid.pid` 在但进程已死、PID 被复用（D3）
- 新增第三方依赖须登记到 `docs/依赖许可证清单.md` 并跑 `scripts/check_licenses.sh` 复核（D5）
- 部署或**回滚**后按 `docs/部署与回滚验证清单.md` 逐项验收（E1~E5）
- 阶段收尾更新 `.planning/2026-12-11-panel-dev/` 三件套（F1）

---

## 四、常用命令

```bash
# 构建（唯一出口，含 vet + lint + test + 交叉编译 + 可复现打包 + sha256）
scripts/build.sh v1.3.2-alt.1

# 部署（双端 sha256 校验 + 自动备份 + 失败回滚）
scripts/deploy.sh <host> <port> dist/lightpanel-v1.3.2-alt.1-linux-amd64.tar.gz

# 依赖许可证体检（只读、离线）
scripts/check_licenses.sh
```

工具链：`../tools/go`（go1.25.0 便携版）；`GOPROXY=https://goproxy.cn,direct`；`GOSUMDB=off`。
lint 工具：`GOPROXY=https://goproxy.cn,direct GOBIN=<repo>/../tools/bin go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.1.6`

---

## 五、三个已知坑（会真的卡住你）

| 坑 | 表现 | 正确做法 |
|---|---|---|
| 解压 Go 用 `Expand-Archive` | 标准库只解出 38/75 个目录，报 `package X is not in std` | 用 `C:\Windows\System32\tar.exe -xf` |
| 全局 `export GOOS=linux` | `go test` 报 `%1 is not a valid Win32 application` | `GOOS` 只在 `go build` 那一行前置注入 |
| Cloudflare 缓存 `max-age=14400` | 改了 CSS 看不到变化，误判失败 | 验证加 `?v=<时间戳>`，或走 `127.0.0.1` |

---

## 六、许可证状态

上游 `MyUI0/lightpanel` 三个分支**均无 LICENSE 文件**。本仓库为**自用** fork，未获明示授权再分发。

- 禁止对外声明任何许可证（包括 MIT）
- 禁止公开发布本仓库的构建产物
- 如需公开或分发，先向上游作者提 issue 请求补充 LICENSE
- 依赖方的许可证义务（BSD-3 / Apache-2.0 / MPL-2.0 分布）见 `docs/依赖许可证清单.md`

---

## 七、上游同步

`upstream` = `MyUI0/lightpanel`，**只 fetch 不 push**。同步必须逐条 `cherry-pick`，禁止 `git merge upstream/*`（A2）；已推送历史禁止 `rebase` / `push --force`（A3）。
