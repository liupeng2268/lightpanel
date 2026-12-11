# 变更记录

版本格式遵循 `docs/项目规范.md` 条款 C2：`v<上游基线>-alt.<N>`。每个版本段与 git tag 一一对应（F4）。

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
