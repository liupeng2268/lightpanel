> **本地自维护分支 v1.3.2-alt.14**（基于上游 `v1.3.2` = `4135bab`）：开工前先读 [AGENTS.md](AGENTS.md) 与 [docs/项目规范.md](docs/项目规范.md)。版本变更见 [CHANGELOG.md](CHANGELOG.md)，历史加固说明见 [HARDENING.md](HARDENING.md)，界面重构说明见 [REFACTOR.md](REFACTOR.md)。**构建只走 `scripts/build.sh <ver>`，部署只走 `scripts/deploy.sh`**；本地改动未提交上游，下方"上游原版"命令不会取得本分支的改动。

<p align="center">
  <h1 align="center">🚀 朱雀面板 LightPanel</h1>
  <p align="center">一个极简的 Linux 服务器自部署二进制项目管理面板 | 单二进制 · 零依赖 · 无Docker</p>
  <p align="center">
    <img src="https://img.shields.io/badge/version-v1.3.2--alt.14-blue.svg" alt="Version">
    <img src="https://img.shields.io/badge/Go-1.25+-00ADD8.svg?logo=go" alt="Go">
    <img src="https://img.shields.io/badge/License-unspecified-lightgrey.svg" alt="License: 未声明">
    <img src="https://img.shields.io/badge/Platform-Linux%2FARM%2FOpenWrt-00ADD8.svg?logo=linux" alt="Platform">
  </p>
</p>

---

## ✨ 项目简介
朱雀面板（LightPanel）是一款**专为轻量Linux设备设计**的极致轻量服务器管理面板，核心定位是「单二进制、零依赖、无Docker」，让软路由、旧手机、ARM开发板、小服务器等无法运行Docker的设备，也能拥有现代化的自托管项目管理体验。

无需Docker、无需systemd、无需数据库，**一个二进制文件即可运行整个面板**，真正做到开箱即用，资源占用仅10MB级。

### 本分支（mybase）的目标

本 fork 不追上游功能，目标只有三条，均已在 Altare 受限沙盒实测：

1. **在受限沙盒里可用**：平台托管容器不提供 Docker、systemd 与 root 特权，也不允许常驻代理。面板必须在这种形态下正常启动、被守护、可远程运维。
2. **换平台不改代码**：cgroup 挂载分三类形态（独立 namespace / 宿主目录直通 / 完全不挂），探测层需全部覆盖；读不到就明确显示 `—`，绝不用宿主机数字冒充容器数字。
3. **指标可判读**：容器视图按 cgroup 口径采集，主机视图按 `/proc` + `statfs` 采集，同屏对照、口径不混用。

---

## 💡 为什么做这个面板？
很多路由器、软路由（OpenWrt）、旧手机、ARM开发板等轻量设备，受限于硬件/系统，无法运行Docker，传统的容器化管理方案（1Panel、宝塔等）完全无法使用。

LightPanel 朱雀面板彻底解决这个痛点：
- 纯Go语言编译，单二进制文件，全架构支持（x86_64/arm64/armv7等）
- 无需任何依赖，无需Docker、无需systemd、无需数据库
- 内置现代化应用商店，支持二进制项目一键下载、部署、管理
- 完美适配OpenWrt、旧手机（Termux）、ARM设备等所有Linux环境

---

## ✨ 特性

| 模块 | 说明 |
|------|------|
| 🚀 **零依赖部署** | 单二进制文件，无需 Docker / systemd / 数据库 |
| 🏪 **二进制应用商店** | 支持多源 JSON 拉取，一键下载部署，自动检测启动命令 |
| 📥 **下载管理** | 异步下载、暂停/继续、断点续传、实时进度 |
| 🛡️ **进程守护** | 启停/重启/删除、开机自启、崩溃自动重启（最多 3 次/5 分钟） |
| 📝 **日志管理** | 自动轮转、按错误关键词过滤、一键清空 |
| 📊 **主机监控** | CPU/内存/磁盘/实时进程列表、进程管理 |
| 📦 **容器视图** | 按 cgroup 采集容器自身限额与用量（内存/CPU/PIDs）、磁盘配额注入、PSI 内存压力 |
| 🔍 **启动失败检测** | 自动分析日志，提示缺失依赖 |
| ✏️ **编辑应用** | 修改路径、命令、工作目录、网页地址、重命名 |
| 📜 **脚本分析** | 分析安装脚本，提取依赖包、端口号、环境变量 |
| 🎨 **主题切换** | 深色/浅色模式即时切换，支持系统偏好，侧栏折叠记忆 |
| 🖼️ **自定义 Logo** | 侧栏页头支持自定义图片 |
| 🖼️ **自定义 page** | 个性化定制页面 |
| 🖼️ **自定义 背景** | 支持自定义背景图片 |
| 🔒 **安全加固** | 登录限流、CSRF Token、命令白名单、SSRF 防护 |
| 💾 **备份还原** | 完整数据备份/恢复，支持 exclude 目录 |

## 📦 容器资源视图的口径

容器内 `/proc/meminfo`、`/proc/stat` 与 `statfs` 读到的是**宿主机**数据，不是容器自身。面板因此分两块展示，口径不混用：

| 指标 | 主机视图 | 容器视图 |
|---|---|---|
| 内存 | `/proc/meminfo` 的 used / total | cgroup `memory.current / memory.max` |
| CPU | `/proc/stat` 两次采样差分（1s） | `cpu.stat` 差分 ÷ `cpu.max` 配额（2s） |
| 进程 | 系统进程数 | `pids.current / pids.max` |
| 磁盘 | `statfs` 整盘 | 注入配额（`LIGHTPANEL_DISK_QUOTA_MB`）+ 面板数据目录占用 |
| 压力 | — | `memory.pressure` 的 `some avg10`，附 `full` 与 `oom_kill` |

- cgroup v2 没有磁盘空间控制器，容器内 `statfs` 指向宿主 overlay / tmpfs 聚合视图，因此磁盘**配额**必须由部署侧注入，容器内只统计 `/opt/lightpanel/data` 的用量。
- 容器内存卡除占比外还列出构成（`memory.stat` 的 `anon` / `file` / `kernel`）：`anon` 才是进程占用，`file` 是可按需回收的页缓存，`memory.current` 的绝对值不等于进程吃了这么多。
- 进程表的内存列用 RSS 绝对值 + 占容器限额比例，并按内存降序；归属于 `面板` / `应用` / `系统` 三类，避免把平台进程算到面板头上。
- 占比无法计算时显示 `—` 而不是 `0%`——0% 会被读成"几乎没占用"。
- 内核未提供 PSI（< 4.20 或未启用 `CONFIG_PSI`）时，内存压力显示 `—` 并注明原因。
- 判定"读到宿主自身 cgroup"的依据：`memory.max` 与 `MemTotal` 相差 ≤10%，此时限额 / 用量 / PIDs 整体丢弃。
- 百分比精确到两位小数。**这是展示精度，不是测量准确度**：内存与磁盘是瞬时比值，CPU 是差分采样，准确度仍在 ±1% 量级。
- 限额注入通道：`LIGHTPANEL_MEM_LIMIT_MB`、`LIGHTPANEL_CPU_CORES`、`LIGHTPANEL_DISK_QUOTA_MB`，优先于 cgroup 探测。

## 🎯 面板展示
![首页](png/首页.jpeg)
![商店](png/商店.jpeg)
![监控](png/监控.jpeg)

## 🎯 适用场景

适用于管理单二进制或脚本类自部署项目，如：

[AList](https://github.com/alist-org/alist) · [Memos](https://github.com/usememos/memos) · [哪吒探针](https://github.com/nezhahq/agent) · [frp](https://github.com/fatedier/frp) · [sing-box](https://github.com/SagerNet/sing-box) 等

## 📦 快速部署

### 自建包（本分支的正确做法）

本分支的所有改动都不在上游 release 里，必须自行构建：

```bash
git clone -b mybase https://github.com/liupeng2268/lightpanel.git
cd lightpanel

# 构建：vet → test → 交叉编译 → 可复现打包 → sha256（规范 C4/C5 的唯一产物出口）
bash scripts/build.sh v1.3.2-alt.14            # 默认 linux/amd64
bash scripts/build.sh v1.3.2-alt.14 linux arm64

# 部署：双向 sha256 + 自动备份 + 失败回滚 + /health 版本探活
bash scripts/deploy.sh <host> <port> dist/lightpanel-v1.3.2-alt.14-linux-amd64.tar.gz
```

> 不要手工 `go build` 发布：版本号只由 `-ldflags` 注入，手工编译会显示源码里的陈旧常量 `v1.3.1-hardened`（规范 C1）。

> 💬 如遇编译问题，请查看 [FAQ.md](FAQ.md)

### 上游原版（不含本分支改动）

仅用于取原始版本或对照：

```bash
curl -fL https://github.com/MyUI0/lightpanel/releases/latest/download/install.sh -o install.sh
bash install.sh
```

或手动：

```bash
# amd64/arm64   教程为 amd64 的
wget https://github.com/MyUI0/lightpanel/releases/latest/download/lightpanel-linux-amd64.tar.gz
tar -xzf lightpanel-linux-amd64.tar.gz
chmod +x lightpanel
./lightpanel
```

> 注意：树莓派请使用 arm64 版本。上述包**不含**本分支的容器视图、缓存指纹等改动。

默认访问 `http://127.0.0.1:31956`，初始账号 `admin`，随机初始密码见 `data/config/initial-password.txt`，首次登录必须修改。

> ⚠️ 端口被占用时用 `LIGHTPANEL_PORT` 覆盖。受管沙盒里 31956 常被反代占用，例如：`LIGHTPANEL_PORT=31957 ./lightpanel`。

> ⚠️ **首次登录后请立即修改密码！**

## 🛡️ 安全提醒

- ❌ **不建议将面板端口暴露到公网**，本项目安全性有限，建议通过内网访问或使用 Nginx/Caddy 反代 + HTTPS
- ✅ 如需公网访问，请务必配置反向代理、防火墙规则，并启用 HTTPS 并修改初始密码
- 🛡️ 命令白名单和 SSRF 防护可降低部分风险，但无法完全消除

## 📂 项目结构

```
main.go                 # 入口
config/config.go        # 配置常量（含 Version，发布时由 -ldflags 覆盖）
models/models.go        # 数据模型
handlers/
  auth.go               # 认证 + 登录限流 + CSRF + 会话管理
  routes.go             # 路由注册 + 安全中间件
  security.go           # 命令白名单 + 内网 IP 拦截
  utils.go              # JSON 读写 + 初始化
  templates.go          # 模板加载（embed.ParseFS）+ 静态资源 ETag + 模板函数
  page_dashboard.go     # 仪表盘 + 系统监控
  page_store.go         # 应用商店 + 源管理
  page_settings.go      # 设置 + 日志 + 进程管理
  page_edit.go          # 编辑应用
  overview.go           # /api/overview 数据组装
  percent.go            # 百分比格式化唯一出口（roundPercent / formatPercent / percentWidth）
  app.go                # 应用核心逻辑 + watchdog
  app_control.go        # 应用控制
  app_create.go         # 应用创建
  process_adoption.go   # 外部进程三态认领
  downloads.go          # 下载管理
  script_analyze.go     # 脚本分析
  detect.go             # 可执行文件检测
  extract.go            # 压缩包解压
  backup.go             # 备份还原
  notify.go             # Bark 推送
  hooks.go              # 钩子脚本
  container.go          # 容器限额与用量采集、计算（cgroup v2 / v1）
  container_probe.go    # cgroup 目录定位：独立 namespace / 宿主直通 / 完全不挂
  container_disk.go     # 磁盘配额与用量（三档降级）
  container_pressure.go # 内存压力（PSI + memory.events）
  web/
    templates/          # 页面模板（index / system / login …）
    static/             # panel.css、apps.js 等静态资源
docs/
  项目规范.md           # A~F 六域 31 条工程约束（最高约束）
  依赖许可证清单.md      # D5 落地：随产物分发的依赖与许可证义务
  部署与回滚验证清单.md   # E1~E5 落地：部署/回滚后的逐项验收
scripts/
  build.sh              # 唯一构建出口（vet + lint + test + 交叉编译 + 可复现打包）
  deploy.sh             # 唯一部署出口（双端 sha256 + 备份 + 失败回滚）
  check_licenses.sh     # 依赖许可证扫描（只读离线复算）
.golangci.yml           # lint 配置（基线 0 告警）
```

## 🎨 修改 UI

页面位于 `handlers/web/templates/`，样式与脚本位于 `handlers/web/static/`；通过 `go:embed` 内嵌，改完 `go build` 即可，无需前端构建工具。

> ⚠️ `handlers/tpl_*.go` 里的 `htmlXxx` 变量是上游重构残留的死代码，未注册也未引用，**改它们不生效**。

> ⚠️ 静态资源引用必须用 `{{asset "x.js"}}`（输出 `/static/x.js?v=<内容指纹>`）：嵌入文件没有 `ModTime`，静态服务不发 ETag / Last-Modified，CDN 与浏览器会长期复用旧脚本，表现为"页面是新版、脚本是旧版，新按钮点了没反应"。

## 🏪 商店源规则

欢迎制作自己的应用商店源！只需提供一个返回 JSON 数组的 HTTP 地址即可。

### JSON 字段说明

| 字段 | 必填 | 说明 |
|------|------|------|
| `name` | ✅ | 应用名称 |
| `desc` | ✅ | 应用描述 |
| `icon` | ❌ | 图标 URL |
| `url` | ✅ | 下载地址，支持 `{{arch}}` 和 `{{os}}` 占位符 |
| `cmd` | ❌ | 启动命令，支持 `{{arch}}` 和 `{{os}}` 占位符 |
| `port` | ❌ | 默认端口号 |
| `setup_cmd` | ❌ | 首次运行命令（仅执行一次） |
| `auto_extract` | ❌ | 自动解压压缩包 (true/false) |
| `make_exec` | ❌ | 自动设置可执行权限 (true/false) |
| `params` | ❌ | 允许用户输入的参数 |
| `author` | ❌ | 作者 |
| `version` | ❌ | 版本号 |
| `home_url` | ❌ | 官方主页 |

### 占位符说明

- `{{arch}}` - 自动替换为系统架构 (amd64, arm64, armv7)
- `{{os}}` - 自动替换为系统类型 (linux, darwin)
- `{{params}}` - 用户自定义参数（需商店启用参数功能）

### 示例

```json
[
  {
    "name": "baihu",
    "desc": "白虎面板 - 轻量级面板",
    "icon": "https://example.com/icon.png",
    "url": "https://example.com/baihu-linux-{{arch}}.tar.gz",
    "cmd": "./baihu-linux-{{arch}} server",
    "port": 8080,
    "auto_extract": true,
    "author": "author"
  }
]
```

然后在面板的"源管理"页面添加你的源地址即可。

### 商店源

- https://raw.githubusercontent.com/MyUI0/lightpanel-store/refs/heads/main/yuan/source.json

## ⚖️ 免责声明

1. 本项目为个人学习/工具用途，作者不对使用本项目造成的任何数据丢失、系统故障或安全事件负责。
2. 本项目由 AI 辅助编写，结合个人需求简单开发，代码可能存在未发现的边界情况，请自行测试后部署。
3. 请勿在生产环境中直接使用，建议先在测试环境验证。
4. 使用本项目即表示您同意自行承担所有风险。

## 📄 许可证

**未声明（No License Declared）**

上游 `MyUI0/lightpanel` 的 `main` / `test` / 各 tag 均**不含 LICENSE 文件**，本项目作为其自维护 fork，**未获明示授权进行再分发**。

- 本仓库仅供**自用部署**，不对外声明任何开源许可证（原文误标 `MIT`，已于 2026-12-11 更正，见 `CHANGELOG.md`）
- 如需公开或分发本仓库或其构建产物，请先向上游作者提 issue 请求补充 LICENSE
- 在获得明示授权之前，任何人不得将本仓库内容用于再分发
