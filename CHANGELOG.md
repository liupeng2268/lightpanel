# 变更记录

版本格式遵循 `docs/项目规范.md` 条款 C2：`v<上游基线>-alt.<N>`。每个版本段与 git tag 一一对应（F4）。

## [v1.3.2-alt.2] - 2026-12-11

**上游基线**：`v1.3.2` = `4135bab`

### 修复

- **进程认领从「单一标记」改为三态**（规范 D3）。原实现只看 `apps/<name>/pid.pid`：面板自己拉起的进程能认领，watchdog / `setsid` / systemd 拉起的进程没有该文件，一律判「已停止」→ `launchApp` 再起一份 → 抢端口失败、双进程，面板上的「停止/重启」按钮打不到真实服务。现改为：
  1. `pid.pid` 有效 → 直接认领；
  2. `pid.pid` 陈旧（进程已死或 PID 被复用）→ 删除标记，继续兜底；
  3. 无标记但进程存活 → 按「可执行文件名 + `--` 之后的判别参数」扫描进程表认领，成功后补写标记。多实例时用监听端口消歧；无法唯一确定则放弃认领。
- **认领失败且端口已被占用时拒绝重复拉起**（规范 E1）。`launchApp` 在写入启动日志后探测 `app.Port`，占用且无法认领则写明确的拒绝原因并返回失败；`/start/` 接口同时把「端口被 PID x 占用」回显给调用方，不再笼统报「启动失败」。
- **SIGTERM / SIGINT 时先停止受管子进程再关 Web 服务**。新增 `StopAllManagedApps()`：先递增 generation 阻止崩溃重启 goroutine 复活，再逐个 kill、清 `pid.pid`、落盘「已停止」。此前面板退出后子进程成为孤儿，下一次 `autoStartApps()` 会重复拉起。

### 测试

- 新增 `handlers/process_adoption_test.go`，覆盖 D3 三类边界、E1 端口保护、SIGTERM 关停与命令行签名解析，共 6 条用例
- 实测 `go vet ./...` 0 告警，`go test ./... -count=1` 全绿（22.996s）
- GitHub Actions 已启用；CI 在 linux/amd64 与 linux/arm64 两个 job 上均通过（vet + test + 构建验证）
- 首次 CI 在 arm64 上暴露 `TestCrashingAppStopsAfterThreeRetries` 超时：Linux 下 `kill(pid,0)` 对僵尸进程仍返回成功，刚退出未回收的进程被误认领，阻止了崩溃重试。修复 `isProcessAlive` 读取 `/proc/<pid>/stat`，状态为 `Z` 时判为死亡，重跑双架构通过

> 过程中修正一处测试自身的死锁：用例在外层持有 `appOpMu` 后又调用内部同样加锁的 `StopAllManagedApps()`。生产代码从信号 goroutine 调用，不持锁，无此问题。

### 部署验证（2026-12-12，Altare 沙盒）

- 守护权切换：`watchdog.sh` 移除 OpenList 直接启动行（原为 `setsid nohup ./openlist server`），`apps.json` 恢复 `auto_start=true`；面板成为 OpenList 唯一所有者（规范 E1）
- `scripts/deploy.sh` 修正：新增 `LIGHTPANEL_SSH_PROXY` 支持经 HTTP 代理连接；面板进程识别从绝对路径 `pgrep` 改为按 exe/cwd 定位——沙盒以 `./lightpanel` 相对路径启动，绝对路径模式匹配不到反而命中 SSH 命令自身，会导致替换后启动第二份。提交 `32eeb35`
- 实机验证：三态认领自动把 `pid.pid` 从陈旧 8622 更新为真实进程；`/restart/OpenList` 返回 `{"ok":true}` 且 PID 实际变化；kill 面板后 `StopAllManagedApps()` 停子进程、watchdog 拉起面板、`autoStartApps()` 恢复 OpenList，最终各 1 实例；公网 `/login` 与 `/ol/` 均 200

> 已知次要缺陷（待后续版本）：`autoStartApps()` 认领外部进程后未把 PID/状态写回 `apps.json`，磁盘状态滞后显示「已停止」，但 UI 实时重认领结果正确，不影响功能。

## [v1.3.2-alt.1] - 2026-12-11

**上游基线**：`v1.3.2` = `4135bab`（`upstream` 分支 `test`）

### 修复

- 应用卡片「更多」菜单被容器裁切 — `.app-grid` 的 `overflow:hidden` → `visible`（`handlers/web/static/panel.css`）
- 「更多」菜单被顶栏遮挡 — `.action-menu` 的 `z-index:20` → `35`（同上）

> 这两处此前是在已编译二进制上做等长字节替换（偏移 5276615 / 5278449）实现的，本次落为源码改动。按规范 B1，此后不得再用字节补丁。
>
> 人工验证：公网隧道取 `/static/panel.css?v=<时间戳>` 绕过 Cloudflare 4h 缓存，确认两条规则已变为 `overflow:visible` 与 `z-index:35`；登录页 200、`/ol/` 200。

### 工程

- 新增 `docs/项目规范.md` — A 上游同步 / B 补丁纪律 / C 版本与构建 / D 质量门禁 / E 部署与回滚 / F 文档同步，共 31 条（v2 增补 F6 后）
- 新增 `AGENTS.md` — 仓库入口约束卡：五条硬红线（B1/B3/C4/E1/E5）、改完必查项、常用命令、三个已知坑、许可证状态。完整条款仍以 `docs/项目规范.md` 为唯一来源（F6）
- 修正 `README.md` 两处失实标识（F6）：版本由 `v1.3.1-hardened` 改为 `v1.3.2-alt.1`；许可证 badge 由 `License-MIT` 改为 `License-unspecified`，末行 `[MIT License](LICENSE)` 死链改为「未声明」说明段。上游无 LICENSE，声称 MIT 属单方面替上游授权
- 新增 `scripts/build.sh` — 环境校验 → vet → test → 交叉编译 → 可复现打包 → sha256，强制 `v<基线>-alt.<N>` 格式，并校验版本已注入产物。实测同一版本连续两次构建 sha256 完全一致（`9e4aee59…`），满足规范 C6
- 新增 `scripts/deploy.sh` — 本地与远端双向 sha256 校验、自动备份、失败回滚；不修改任何 JSON 配置
- 新增 `.gitignore` — 排除 `data/`、`pid.pid`、`*.log`、`dist/`、产物包
- 新增 `.github/workflows/ci.yml` — push/PR 到 `mybase` 跑 vet + test + linux/amd64 + linux/arm64 构建验证
- 修改 `.github/workflows/release.yml` — 移除 `push tags` 自动触发改为纯手动；Go 版本由 `1.27.2` 改为跟随 `go.mod`（原值在 setup-go 中无对应版本，会导致 CI 失败）

### 已知问题（未修）

- `config/config.go` 的 `Version` 常量仍为 `v1.3.1-hardened`，与基线 `v1.3.2` 不符。构建注入已保证发布产物版本正确（C1），常量本身待清理
- 应用进程认领仅依赖 `pid.pid`（PID + 创建时间），非面板拉起的进程无法被认领，会被判「已停止」而重复拉起、抢占端口。见 Phase 4
- 仓库无 `LICENSE`（上游三分支均无）。自用不阻塞，公开分发前须向作者申请

## 上游同步

| 日期 | 上游 commit | 来源分支 | 说明 |
|---|---|---|---|
| 2026-12-11 | `4135bab` | `test` | 建立基线，tag `v1.3.2-base`，未额外 cherry-pick |
