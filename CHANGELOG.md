# 变更记录

版本格式遵循 `docs/项目规范.md` 条款 C2：`v<上游基线>-alt.<N>`。

## [v1.3.2-alt.33] - 2026-12-21

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **节点互联 + 远程执行（C3，默认关闭）**：新增 `/remote` 页与侧栏入口「节点互联」，把两台面板之间的互联拆成**两个独立开关 + 一份共享令牌**：`remote.json` 的 `enabled`（本面板可登记/探活/派发到别的节点）与 `accept_exec`（允许别的节点在本面板执行命令），令牌只从环境变量 `LIGHTPANEL_REMOTE_TOKEN` 读取（≥16 字节，不落盘、不进任务环境）。只开开关不注入令牌等于没开——开关不是凭据。
- **入站执行 `/api/remote/exec` 的四道闸**：① 请求头 `X-Remote-Token` 常量时间比较（不放在 URL 查询串，避免进访问日志/代理日志）；② 同一分钟窗口内失败 10 次即临时 429（防爆破）；③ 并发上限 3（远程执行复用 `shellCommand`，无并发限制时一条 `yes` 就能把容器 CPU 配额吃满）；④ 命令长度 8 KB、超时硬上限 600 秒、输出 64 KB 封顶。执行环境同时剥离 `LIGHTPANEL_SECRET_KEY` 与 `LIGHTPANEL_REMOTE_TOKEN`——不剥的话一条远程命令就能把两把钥匙读走（`TestRemoteTaskEnvStripsBothKeys` 守着这条）。
- **出站探活/派发走既有安全出网通道**：探活 `GET <node>/api/remote/status`、派发 `POST <node>/api/remote/exec`，统一用 `remoteClient()`（公共 IP 校验、不继承环境代理、拒 HTTPS 降级重定向）。因此**内网/回环节点地址在登记时就被拒绝**——否则登记一个 `http://192.168.1.1` 等于把面板变成内网探测跳板。互联需要走公网隧道，与面板自身的暴露方式一致。
- **审计**：入站/出站各记一条（时间、方向、来源、节点名、命令、状态、退出码、耗时、是否截断），保留 100 条落 `remote_audit.json`；命令写盘前用令牌值与密钥值双重脱敏——审计目录在 `data/` 里，而 `data/` 每天打包备份，审计带明文凭据等于备份带明文凭据。
- **节点令牌 AES-256-GCM 加密落盘**（AAD 绑定 `node:<ID>`），列表与页面只回「已配置/未配置」；密钥不可用时 fail-closed 报错，不降级成明文。
- **加固：系统监控进程表搜索/筛选**：`/system` 进程列表新增搜索框（名称或 PID）与归属筛选（全部/面板/应用/系统）+ 命中计数 + 空态提示。实现只切 `tr.hidden`，**不删行**——删行会让 5 秒轮询的增量复用失配，滚动位置与选中文本都会丢；筛选状态在每轮刷新后重新应用，否则轮询会把筛选结果洗掉。
- **加固：`gopsutil` 保留而非移除**（评估结论，理由入 `docs/依赖许可证清单.md`）：它承担本机 Windows 开发/测试路径（`process_windows.go`、`page_dashboard.go`、`process_adoption.go`），彻底移除需同时自写 Linux `/proc` 与 Windows 工具链两套采集，CI 双架构与本地测试都要重验，收益（少 4 个随产物分发的模块）不抵回归风险。收窄动作：`bash scripts/check_licenses.sh linux/amd64 linux/arm64` 复算确认随 Linux 产物分发的仍是 6 个模块（`gopsutil/v3`、`go-sysconf`、`numcpus`、`x/sys`、`gorilla/websocket`、`creack/pty`），本次未新增第三方依赖，许可证义务不变。
- 测试：`remote_test.go`（18 例，含默认关闭、短令牌拒绝、私网地址拒绝、令牌加密落盘、列表不泄漏、入站 403/401/429/400/405、执行与审计、环境剥离、脱敏、超时夹取、并发上限、出站探活/派发/不可达、页面启用前后渲染）+ `system_filter_test.go`（3 类契约：模板与脚本 id 对齐、归属取值与 `ProcInfo.Owner` 一致、过滤只用 hidden 且刷新后重新应用）。
- **D8 门禁同步**：`TestPageContractNumericLabels` 改为「按侧栏自身菜单数取序号，并断言每个序号恰好出现一次」，不再写死 11 项——写死会让新增菜单项必须手工改测试，漏改时测试反而给假绿（本次正好是 12 项）。

## [v1.3.2-alt.27] - 2026-12-17

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **多渠道通知 + 条件告警（T2）**：新增 `/notify` 渠道管理页与侧栏入口。渠道注册表（钉钉 / 企业微信 / Telegram / Bark 四种，adapter 模式，新增渠道只加一个 adapter）：配置里的 webhook/token 用 T3 的 AES-256-GCM 加密落盘（`notify_channels.json`），列表接口只回「已配置/未配置」不回明文；出网统一走 `remoteClient()`（公共 IP 校验，10s 超时，不继承环境代理——沙盒实测四域名直连可达，Server酱不可达故未做）。
- **任务级告警规则**（人性化默认"从不打扰"）：任务卡片与编辑抽屉新增「执行失败时通知」下拉（从不/失败时/成功时/都通知）与「连续失败几次才通知」（1=首次失败即告警，>1 防抖动）；同任务同渠道 10 分钟冷却防轰炸；成功清零连续失败计数。发送失败不静默：写进发送记录（保留 50 条）面板可见，并按渠道给出可读原因。
- **每渠道「发送测试」按钮**：配置完立即收到一条测试消息，验证渠道可用性，不用等一次真实失败。
- **Bark 迁移**：启动时自动把旧 `bark.json` 迁移为渠道（幂等），崩溃/停止通知改走渠道系统，无启用渠道时回退旧 Bark（不静默丢通知）。
- **人性化细节**：渠道配置项按类型动态渲染（钉钉/企微 webhook、TG token+chat_id、Bark device+group，各自带获取提示）；渠道卡片显示启用/配置齐全状态徽标；`key_ready=false` 时页面显示黄色横幅（渠道配置加密依赖主密钥）。
- **修复既有测试的环境脆弱性**：`TestReviewRename*` 用 `Cmd="echo ready"`，`adoptByCommand` 按可执行名扫真实进程表，Windows 本机有 arg 含 `echo` 的进程时被误认领为"运行中"（303 err=running），单跑必失败（alt.26 同样失败，CI/Linux 不受影响）。改为独特命令名 `lp-test-app-cmd`。
- 测试 `notify_channels_test.go`（8 例）：配置加密落盘、列表不回明文、类型白名单、规则判断、阈值、冷却与计数重置、Bark 迁移幂等、发送测试接口；并对冷却与阈值两条核心逻辑做反向验证（破坏后测试必失败）。全量测试 34.7s 过，lint 0 issues。

## [v1.3.2-alt.28] - 2026-12-17

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **在线脚本编辑 + 文件管理（T4）**：新增 `/scripts` 脚本区页与侧栏入口。脚本区是 `data/scripts/` 单一扁平目录（**不做任意路径文件浏览器**——那会把面板变成读系统文件的跳板）：在线新建/编辑（轻量编辑器：Tab 缩进、Ctrl+S 保存、字符/行数统计）、上传已有文件、下载、删除；列表显示语言徽标（按扩展名）与更新时间。
- **与 T1 打通**：定时任务抽屉新增「从脚本区选择」，选中后命令字段自动填成 `bash /data/scripts/xxx.sh`（.py 填 `python3`），运行命令由后端渲染（路径拼接规则单一来源）；任务卡片对来自脚本区的命令显示脚本徽标。
- **安全边界**：文件名白名单字符（拒 `/ \ ..` 空格控制符与 `\/:*?"<>|`）、Join 后 Clean+前缀双保险、单文件 1MB、脚本区总量 64MB、上传走临时文件+改名、下载仅限脚本区内（穿越返回 404）。上传/保存前检查总量，配额友好。
- 测试 `scripts_test.go`（7 例）：路径穿越全变体拒绝、越界核验、保存往返与命令渲染、单文件/总量上限、删除、下载隔离、multipart 上传；文件名校验做反向验证（破坏后测试必失败）。

## [v1.3.2-alt.29] - 2026-12-17

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **执行日志压缩存储（C1）**：cron 日志从「同一份内容写两遍」（.log 明文 + meta.json 的 Output 字段）改为**单一压缩存储**——正文 gzip 后只落 `.log.gz`，meta.json 只存元数据（磁盘占用约降 85%）。读取接口透明解压，API 响应结构不变。
- **清理双闸**：每任务份数闸（30 次）之外新增**总量字节闸**（全部任务日志 32MB 上限，调度器每 60 秒检查，超限按最旧任务目录删）；旧明文 `.log` 见到即压缩迁移（自愈不丢数据）；孤儿 .log 残留清理。
- **升级零丢失**：读取兼容三种形态（新 .gz / 旧明文 .log / 旧 meta 自带 Output），部署后旧日志照常可读。
- 测试 `cron_logs_test.go`（5 例）：压缩存储与解压读取、份数闸、字节闸、旧 .log 迁移、旧 meta 回退；gzip 写入与字节闸做反向验证。修两个既有测试的日期脆性（时区测试硬编码 12-17 当天必挂 → 动态取下一个 03:00）与 C1 适配（密钥日志测试改走读取接口）。
- 零新增依赖（compress/gzip 标准库）。

## [v1.3.2-alt.30] - 2026-12-18

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **修通知渠道页/脚本区页的抽屉显示 bug**：两个页面误用 `<aside class="drawer">` + `.open` class 控制抽屉，而公共 CSS 的 `.drawer` 是 `<dialog>` 样式（依赖 `[open]` 与原生 `::backdrop`）——结果「新建渠道/脚本编辑」表单一进页面就常驻显示，且 JS 引用了不存在的 backdrop 元素抛错导致整个页面脚本停止（列表与发送记录都无法渲染）。按 cron 页正确样板改为 `<dialog class="drawer">` + `showModal()/close()`，用 `data-close-drawer` 公共委托关闭。
- 新增回归测试 `TestDrawerPagesUseDialogContract`：断言三个抽屉页（notify/scripts/cron）模板用 `<dialog>`、JS 用 `showModal()/close()`、无假 backdrop、无 `.open` class；反向验证（改回 aside）测试必失败。

## [v1.3.2-alt.31] - 2026-12-18

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **修侧栏序号显示异常**：序号用 `string(rune('1'+index))` 生成，菜单加到 11 项后，第 10/11 项变成 `:`/`;`（截图里像两个点）。改用 `strconv.Itoa(index+1)`，两位数正常显示。
- 新增回归测试 `TestSidebarNumbersStayNumeric`：断言 1-11 全部为数字且无 `:`/`;`；反向验证有效。

## [v1.3.2-alt.32] - 2026-12-18

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **修通知渠道/脚本区页面侧栏消失**：两个页面的模板初版漏了 `{{.Sidebar}}`/`{{.Topbar}}` 与 `.main`/`.content` 布局包裹（handler 传了数据但模板没渲染），整页没有侧栏。补齐布局骨架。
- 新增回归测试 `TestStandalonePagesIncludeLayoutChrome`：断言四个独立页面模板都含侧栏/顶栏/布局容器；反向验证有效。

每个版本段与 git tag 一一对应（F4）。

## [v1.3.2-alt.26] - 2026-12-16

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **Secrets / 环境变量管理（T3，Baihu 能力内化第三项）**：把任务脚本里的凭据从「硬编码进命令」改成「加密落盘、执行时注入环境变量」，避免凭据同时出现在 cron 任务表、执行日志与进程命令行中。
  - `handlers/secrets.go`：AES-256-GCM 加密，每项独立 nonce，**AAD 绑定变量名**（把 A 的密文挪到 B 名下必然解密失败）。主密钥只从环境变量 `LIGHTPANEL_SECRET_KEY` 读取，面板自己从不写盘；任意长度口令经 SHA-256 规范化为 32 字节（否则用户填一句 passphrase 就撞上 `invalid key size`）。落盘为 `data/config/secrets.json`，复用 `WriteJSON` 的临时文件 + `0600` + 原子 rename。
  - **Fail-closed**：未配置主密钥时拒绝写入新变量，也拒绝把密文当明文注入；**不提供明文降级**。换过密钥时（用 `secrets.json` 里存的密钥指纹比对）逐项标记不可用，且注入直接报错，绝不静默返回空环境冒充成功。
  - 变量名校验：限 `[A-Za-z_][A-Za-z0-9_]{0,63}`；拒绝 `PATH`/`LD_PRELOAD`/`BASH_ENV` 等会改变解释器行为的名字，以及 `LIGHTPANEL_` 前缀（防任务篡改面板自身配置）。
  - **注入范围仅定时任务**：`executeCronTask` 用 `buildTaskEnv` 构造环境，**先剥离 `LIGHTPANEL_SECRET_KEY` 再追加密文变量**。这条是安全边界而非优化：`shellCommand` 用 `exec.CommandContext` 且未设 `cmd.Env`，子进程默认继承面板全部环境，不剥离就等于把所有密钥的「钥匙」交给任务。
  - **日志脱敏**：任务输出在落盘前对已知密钥值打码，且**在 buf 上一次完成、再分别写 `.log` 与 `.meta.json`**，避免两处副本出现「一处打码、一处明文」。值短于 6 字节不打码（否则日志变马赛克，且短值不构成有效凭据）。
  - 注入失败不阻断任务，但会在输出里留明确原因，避免任务以莫名的「变量未设置」失败。
  - `/secrets` 页 + 侧栏入口：列表只显示名称与「可解密」状态，**永不返回明文或密文**；新建/编辑抽屉（编辑留空=保持原值）；8 秒局部刷新 + 新鲜度指示（>12s 转红）+ bfcache 恢复即时刷新。
  - `scripts/deploy.sh`：启动与回滚都继承/注入 `LIGHTPANEL_SECRET_KEY`，并在旧进程没带时回读宿主密钥文件 `/root/.lp_secret_key`。密钥只进环境变量，绝不进命令行参数。
  - 测试 `secrets_test.go`（23 例）：加解密往返、nonce 每次随机、AAD 绑定名、换钥匙/错钥匙解不开、密钥缺失/过短拒绝、任意长度规范化、派生确定性、变量名白名单与保留字、环境剥离主密钥、脱敏、空值原样返回、落盘无明文、接口无明文、编辑留空保原值、改名重加密、无密钥拒绝保存、换密钥检测、删除、空态无密钥环境、端到端（任务真拿到变量 + 日志打码 + 主密钥不泄漏）、页面渲染/空态/非 GET、无密钥时列表结构化原因。**并对三条核心安全逻辑做了反向验证**（破坏后测试必须失败，已确认）。
  - 补齐既有测试清单：`TestAllTemplatesRender` 加 `cron`/`secrets`，`TestStaticAssetsEmbedded` 加全部静态资源（此前这些新页面/资源不在覆盖清单内）。
  - 零新增第三方依赖（AES/GCM/SHA-256 全用标准库）。

## [v1.3.2-alt.25] - 2026-12-16

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **修 `apiCronUpdate` 会把任务写空**（alt.23 遗留缺陷，沙盒现场复现）：`validateCronTask` 当时只返回 `TimeoutSec`，编辑接口又用 `*t = base` 整体赋值，于是「编辑一次」就把名称、表达式、命令、启用状态、运行历史全部清成零值——任务表面还在，实际已失效。改为校验函数带回全部字段，编辑只覆盖四个可编辑字段（名称/表达式/命令/超时），`Enabled`/`LastRunAt`/`LastStatus`/`LastExit`/`LastDurSec`/`CreatedAt` 原样保留；停用任务编辑后 `NextRunAt` 保持 0，启用任务按新表达式重算。
- 新增 `ensureCronLoadedLocked`：任务表未加载时先读盘，避免「接口先于调度器被调用」把磁盘上已有任务当空表覆盖（create/update/toggle/run/delete/timezone 六个入口统一）。
- 测试：`cron_update_test.go`（校验字段带回、编辑保留运行态、编辑不存在任务报错、停用编辑不重算、未加载时不覆盖已有任务）；顺带修掉 `TestCronDeleteRemovesTaskAndLogs` 的竞态——`LastStatus` 先写、执行槽（`cronRunning`）由 `defer` 后释放，只等状态会撞上「任务正在执行中，无法删除」，必须连执行槽一起等。

## [v1.3.2-alt.24] - 2026-12-16

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **定时任务时区：显式可见、可切换**（`handlers/cron_zone.go` + `config/cron_settings.json`）：沙盒系统时区是 UTC，`0 3 * * *` 实际在**北京时间 11:00** 触发，而界面只写「每天 03:00」——用户等到 03:00 没有日志，只会判定「根本没执行」。现改为：页面右上角显示生效时区（如 `Asia/Shanghai（UTC+08:00）`），点击可切换（跟随服务器 / 北京·上海 / 新加坡 / 东京 / UTC / 伦敦 / 纽约 / 悉尼，也接受任意 IANA 名称）；切换后按新时区重算所有启用任务的 `NextRunAt`，已错过的时刻不补跑。内嵌 `time/tzdata`，受限镜像没有 `/usr/share/zoneinfo` 也能解析。
- **失败在卡片上看得见**：红色徽标「上次失败 · 退出码 N」、卡片边框转红，配合「最近失败」筛选计数；不再只躺在日志抽屉里。
- **页面自证新鲜度**：右上角「更新于 HH:MM:SS」，超过 12 秒没有成功刷新就变红提示「数据已 N 秒未更新，正在重试…」；轮询请求加 8 秒超时（`AbortController`），避免一次挂起的请求把 `busy` 锁死；补 `pageshow`（bfcache 恢复）与 `focus` 刷新，杜绝「页面停在昨天的状态继续展示」。
- 服务器时区与浏览器时区不同时，卡片灰字补一份本地时间（`（本地 11:00）`），表达式预览同样带本地时间。
- 测试：`cron_zone_test.go`（偏移格式化、跟随服务器、切时区影响下次运行、非法时区拒绝、视图按时区渲染、`next_run_passed` 标记、切换接口落盘+重算+不动停用任务、预览返回时间戳、候选时区可解析）。

### 说明

- **为什么是面板级时区而不是任务级**：cron 的语义本来就是「同一套时钟」，逐任务配时区只会让「为什么这个任务和那个任务不一样」成为新的困惑；面板级一处生效、一处展示，排查成本最低。
- **为什么不用环境变量注入**：部署注入的变量在 watchdog 拉起时会丢，形成两套真相；配置落盘与 watchdog 无关。

## [v1.3.2-alt.23] - 2026-12-16

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **定时任务（Cron）模块上线**（T1，Baihu 能力内化第一项）：
  - `handlers/cron.go`：完整调度模块——标准 5 段 cron 表达式解析（`*`/`a-b`/`a-b/n`/`*/n`/`a,b,c`）、`nextCronRun` 下次触发计算（8 年搜索上限，覆盖 2 月 29 日）、`describeSchedule` 中文说明（每分钟/每小时整点/每 N 分钟/每天/每周/每月，具体模式先于通用判断）；任务表落盘 `config/cron_tasks.json`，重启后 `recoverCronTasks` 重算 `NextRunAt`，**停机期间错过的任务不补跑**（避免重启雪崩）；执行复用 `shellCommand`（bash -c + 独立进程组，超时杀整组）；日志落盘 `config/cron_logs/<id>/`（`.log` + `.meta.json` 两份），单份 64KB 封顶、每任务保留 30 份，保护容器磁盘配额；同任务串行（`claimCronTask` 占槽，手动与调度互斥，执行中禁止改/删）；`RunHook("cron_done")` 为通知告警（T2）留接口。
  - `handlers/page_cron.go` + `handlers/web/templates/cron.html` + `handlers/web/static/cron.js`：`/cron` 页——卡片式任务列表（名称/计划中文说明/启用态/下次/最近/超时/命令）、筛选（全部/已启用/已停用/最近失败）、新建/编辑抽屉（cron 预设按钮 + 输入即预览「下次运行」）、日志抽屉（最近 30 次、点击看输出、清空日志）、5 秒局部刷新（事件委托，重建不丢状态）。
  - `handlers/routes.go`：注册 `/cron` 与 9 条 API（写操作走 `authWithCSRF`）；`handlers/tpl_helpers.go`：侧栏加「定时任务」入口。
  - `config/config.go`：`ConfigCron`、`CronLogsDir` 两个路径常量；`models/models.go`：`CronTask`/`CronRun`。
  - 测试：`cron_next_test.go`（表达式解析 13 例、nextRun 常用/2 月 29 日/非法、describeSchedule 8 例、formatDuration）、`cron_handler_test.go`（创建校验、真跑 echo 落盘、重叠拒绝、停用不跑/启用触发、重启恢复重算、删除连带清日志）、`cron_page_test.go`（页面渲染/空态/预览 API/未知任务 404）。**过程中修掉两个真缺陷**：`saveCronTasks` 在持锁时被调用自死锁（拆出 `saveCronTasksLocked`）；`apiCronRun` 占槽与解锁顺序颠倒导致死锁。
  - 部署后人工验证（B4）：沙盒实际建任务 → 手动运行 → 日志抽屉显示输出 → 等调度到点自动触发 → 重启面板后任务仍在且 `NextRunAt` 重算。

### 说明

- **为什么进程内调度**：受限沙盒（proot）没有 crond/systemd，外部守护方案不可用；面板进程退出即停，任务表落盘保证重启恢复。
- **为什么不补跑**：面板停机期间到点的任务若补跑，可能重启瞬间并发雪崩（几十个任务同时触发）；直接跳到下一周期更符合「定时」语义。
- **与常驻应用的边界**：定时任务是「一次性命令」实体，应用是「常驻进程」实体，两者分开管理，互不影响。

## [v1.3.2-alt.22] - 2026-12-15

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **容器信息卡补充「面板版本」「运行时长」**（老板要求）：
  - `handlers/container_info.go`：`containerInfo` 新增 `PanelVersion`（取 `-ldflags` 注入的 `config.Version`，不用源码里的陈旧占位常量）与 `PanelUptime`；新增 `panelStartedAt`（包初始化时刻）与 `formatPanelUptime()`（`N天M时 / N时M分 / N分 / N秒`，与首页运行时间同风格）；版本为空时回落「—」。
  - `handlers/web/templates/system.html`：字段网格改 `minmax(160px,1fr)` 以 5 列 × 2 行容纳 10 个字段；脚注改为说明「运行时长」为面板进程自身已运行时长（受限沙盒读不到容器启动时间）。
  - `handlers/container_info_test.go`：新增 2 个测试（分档边界 9 例含负值回落 0 秒；版本取 `config.Version` 且运行时长非空）。

### 说明

- **运行时长不用 `/proc/uptime`**：受限容器里那是宿主已运行时间（实测 12.6 天，而容器当天重启过），与面板进程无关。改为记录面板进程启动时刻再取差值，口径在卡片脚注写明。

## [v1.3.2-alt.21] - 2026-12-15

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **系统监控页新增容器信息卡**（老板问「1Panel 的系统信息卡能做吗，放哪个页面」）：
  - `handlers/container_info.go`：新增 `containerInfo` 与 `buildContainerInfo()`，只采集容器视角字段——容器 ID、镜像系统（标注"镜像层声明"）、内核/架构、容器 IP、`cgroup` 版本；限额文案复用同一次采集的 `containerView`（内存限额 / CPU 配额 / PID 上限），不重复跑 cgroup 采集。读不到的字段回落「—」。
  - `handlers/page_dashboard.go`：`systemPage` 传入 `CtrInfo`，卡片是静态的，不进 `/api/system` 的 5 秒轮询。
  - `handlers/web/templates/system.html`：进程列表上方加卡片，标注"仅容器视角·不含宿主信息"，并说明内核共享与启动时间不显示的原因。
  - `handlers/container_info_test.go`：4 个测试（首行读取、字段复用 view、空值回落、跳过回环 IP）。

### 说明

- **不照搬 1Panel 的系统信息卡**：1Panel 读的是宿主机身份，我们跑在受限容器里，同样字段实测自相矛盾——`hostname`=容器 ID `7074910351f2`、`/etc/hostname`=`sandbox`、`/etc/os-release`=Ubuntu 26.04.1 而 `uname -r`=deb13 内核。照搬会拼出一张「Ubuntu 跑 Debian 内核」的假卡。
- **启动时间 / 运行时间刻意不采集**：proot 沙盒下 `/proc/uptime`（12.6 天）与 PID 1 `starttime` 都是宿主的，而容器当天才重启过，读出来就是假数字。按项目"不显示假数字"口径直接省略，并在卡片注明原因。
- **放系统监控页而非首页**：首页是"应用管理"且已有两排资源卡；`/system` 本身回答"这台机器怎么样"且已有主机/容器视图来源标注，身份卡延续同一口径、垫在进程列表上方不挤占主指标。

## [v1.3.2-alt.20] - 2026-12-15

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **终端改为多会话**（用户反馈「电脑端下面总是已断开，刷新也不管用，偶尔能连上」）：
  - `handlers/terminal_ws.go`：全局单槽 `current *websocket.Conn` 改为会话注册表 `map[*websocket.Conn]struct{}`，一条 WS 连接对应一个独立 PTY + shell；并发上限 `terminalMaxSessions = 5`，满员返回 409 并带明确文案；抽出 `reserveSessionSlot`/`commitSessionSlot`/`releaseSessionSlot`/`sessionSlotCount` 四个纯函数供测试。保留「先占位再 Upgrade」防并发超卖，释放只删自己那一条 key。
  - `handlers/page_terminal.go` + `handlers/web/templates/terminal.html`：状态行由「单会话」改为「最多 {{.MaxSessions}} 个会话」。
  - `handlers/web/templates/setting.html`：开关说明由「单会话」改为「最多 5 个并发会话」。
  - `handlers/web/static/terminal.js`：`onclose`/`onerror` 文案点明会话上限与网络两种可能（WS 握手失败时浏览器拿不到 409 状态码，无法区分），不再只写「已断开」。

### 说明

- **根因是单会话守卫让多设备互相挤占**：alt.15 的终端是全局单会话，第二个连接直接 409。手机与电脑同时用终端时，谁占着槽另一个就只能反复「已断开」，刷新无用——只有对方释放后才连得上，表现为「偶尔能连上」。1Panel 的做法是每连接独立会话，本版对齐该模型。
- **上限取值**：每条会话 = 一个 PTY + 一个 bash（实测约 3~8 MB RSS），5 个远低于容器内存限额；上限是防无节制开会话吃满内存，不是单会话锁。
- **测试**：新增 5 个纯内存测试——占满上限、释放后回收容量、释放只删自己、重复释放幂等、40 路并发抢位恰好成功 5 个（防超卖）。原 `TestTerminalWSRejectsNoSession`（401）保留。
- **证据**：故障时刻隧道日志显示 `47×207`（电脑）与 `33×40`（手机）交替出现 101/409，确认互相挤占。

## [v1.3.2-alt.19] - 2026-12-15

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **修终端黑框底部多一行 / 下圆角被盖**（用户反馈「黑窗口最下面是不是多了一行，没有上面圆润」）：
  - `handlers/web/static/panel.css`：`.terminal-host` 的 `padding: 0.5rem` 改为 `padding: 0`，内边距移到 `.terminal-host .xterm { padding: 0.5rem }`；host 增 `overflow: hidden`；`.xterm-viewport` 背景改透明；高度补 `100dvh` 逐级回落。
  - `handlers/web/static/terminal.js`：构造 Terminal 时设 `theme.background = '#1a1b26'`（与 host 底色一致），消除画布纯黑与外框的色差带。

### 说明

- **根因是 FitAddon 的量法与我们的 padding 位置冲突**：`getComputedStyle(host).height` 在 `box-sizing: border-box` 下返回**含 padding** 的边框盒高度，而 FitAddon 只扣 `.xterm` 自身的 padding（不扣 parent 的）。host 带 16px 上下 padding 时可用高度被高估 16px → 多算 1 行 → 画布溢出 1 行盖住底部 padding 与下圆角。顶部不受影响，所以只有底边显得不圆润。
- **修复验证**：本地用同一组 CSS + xterm 5.3.0 / fit 0.8.0 做前后对比页截图，修复前 `rows=21`、修复后 `rows=20`，及底部色带与圆角差异肉眼可见。
- **不改行为**：只是测量口径与配色统一，PTY 尺寸协议（alt.18 的 `?rows=&cols=`）不变。

## [v1.3.2-alt.18] - 2026-12-15

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **根治终端提示符显示两遍**（用户反馈「手机浏览器刷新后终端开头显示两遍」）：
  - 前端 `handlers/web/static/terminal.js`：把建 WebSocket 的时机从「脚本立即执行」挪到「fonts.ready（带 1.5s 超时兜底）之后，先 fit 量出真实 rows/cols」，并把尺寸放进建连 query（`?rows=&cols=`）。`sendResize()` 增加「尺寸未变不发」去重。
  - 后端 `handlers/terminal_session.go`：新增 `resolveWinsize()` 纯函数（合法则原样，缺失/越界回退 24×80）；`newTerminalSession` 接收 rows/cols；`pty.Start()` + 硬编码 `Setsize(30,100)` 改为 `pty.StartWithSize()`，让 shell 第一次 `tcgetwinsize` 就拿到真实尺寸。
  - 后端 `handlers/terminal_ws.go`：从 URL query 读 rows/cols。
  - 测试：新增 `TestResolveWinsize`（合法/缺失/负数/越界/边界 8 例）；新增 Linux 专属 `TestStartWithSizeGivesShellRealWinsize`（24×80 / 40×46 / 50×200 三例，断言 shell 内首次 `stty size` 等于请求尺寸），交叉编译后在沙盒执行已全绿。

### 说明

- **alt.17 的 30×100 是 workaround，也是本次问题的成因**：它让 bash 按「假的 100 列」建立「PS1 占 1 行」认知；前端连上后 resize 到手机真实列数（约 40 列）触发 SIGWINCH，readline 按旧认知只清 1 行，而窄屏上 PS1（36 位 UUID 主机名 + 完整路径）实际折成 2–3 行 → 上一遍残留。桌面宽屏 PS1 一行放得下，所以被掩盖。
- **为什么这次是通用解**：不依赖 shell 类型、PS1 长度、容器形态；只要求「首次打印提示符时列数正确」。换任意受限容器、长路径、窄屏都不复发。此前考虑的「缩短 PS1 / 改 `.bashrc`」属于改运行环境，换容器即失效，已放弃。
- **去重后 resize 仍可用**：旋屏、地址栏收放、软键盘弹出仍会 fit 并同步；内核 `TIOCSWINSZ` 仅在尺寸真变化时发 SIGWINCH，同尺寸重发为 no-op，前后端双重去重避免无意义重绘。
- **回退值改 24×80**（VT100 标准），不再用更宽的 30×100：宁可早折行，也不要让 shell 建立虚假宽列数认知。

## [v1.3.2-alt.17] - 2026-12-14

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **修终端首屏光标列错位**（用户反馈「刷新后首行光标在井号前面」）：
  - 后端 `handlers/terminal_session.go`：`pty.Start()` 之后立即 `pty.Setsize(30×100)`，让 shell 从启动起就有可用列数，而不是等前端 resize。
  - 前端 `handlers/web/static/terminal.js`：抽出 `refit()`，`document.fonts.ready` 后再 fit 一次并重发 resize；`window.resize` 也走 `refit()`。

### 说明

- **字节流本身是干净的**：抓真实 PTY 输出，PS1 末尾为 `...amd64# `（`#` + 空格），全程无 `ESC[K` 清行、无列定位序列；新旧 PS1 对照结论一致。所以不是「终端输出错位」。
- **根因在渲染侧列宽不一致**，两处叠加：① proot 沙盒 PTY 初始尺寸为 `rows 0 cols 0`，bash 在这个尺寸下启动时 readline 行宽计算失去意义，首屏提示符的光标列不可靠；② 前端 `term.open()` 后立刻 `fit.fit()`，若 WebFont 尚未测量完成，字符宽度按回退字体估算，cols 偏大 → PTY 与 xterm 的列数不一致。
- **实测（沙盒，故意不发 resize）**：首屏提示符 89 字符、单行无折行；`stty size` 返回 `30 100`，证明后端默认尺寸先于 bash 排版生效。
- 前端另加字体就绪后的 refit，属于 xterm.js 的既有最佳实践（字体宽度影响 cols 计算）。

## [v1.3.2-alt.16] - 2026-12-14

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **终端补复制粘贴交互**（`handlers/web/static/terminal.js`）：此前只依赖 xterm 默认行为——`Ctrl+Shift+C/V` 能复制粘贴但没人知道，而 `Ctrl+C` 是 SIGINT，用户体感就是"终端不能复制"。
  - `Ctrl+C` 有选区 → 复制并吞掉事件（不发中断）；无选区 → 保持原语义发 `\x03`
  - `Ctrl+V` → 读剪贴板并经 `term.paste()` 写入（保留 bracketed-paste 保护，多行不会逐行立即执行）
  - 右键 → 有选区复制、无选区粘贴；**触屏设备不接管**（长按通常是选词，抢 contextmenu 会让系统菜单消失）
  - `navigator.clipboard` 仅在安全上下文可用，非 https / 非 localhost 时回落到 `execCommand('copy')`
- **沙盒 `.bashrc` 增彩色输出**（配置改动，不在二进制内）：`ls`/`ll`/`la`/`l`/`grep`/`egrep`/`fgrep` 颜色别名 + 彩色提示符（绿用户名、蓝路径），整体包在 `[ -n "$PS1" ]` 里，非交互场景（watchdog、脚本、非 tty）不生效，避免影响自动化解析。

### 说明

- **"语法高亮"在终端里不是可选项而是配置项**：终端显示 PTY 原始字节流，颜色由程序自己用 ANSI 转义序列控制，面板无法"给终端加高亮"。实测沙盒原本是纯黑白（`TERM=xterm-256color` 已设但 `.bashrc` 无颜色别名、提示符走非彩色分支）。本次按最小代价方案落地 ANSI 彩色；若需"输入行实时高亮"（fish 风格）必须装 zsh + `zsh-syntax-highlighting`，属改运行环境，本次未做。
- **端到端实测**（沙盒）：`ls --color=auto /` 经 WS 回包 472 字节、含 30 个 `ESC[` 序列、目录蓝色 `ESC[01;34m` 与提示符绿色 `ESC[01;32m` 均到达前端；bracketed paste 已由 bash 开启（`ESC[?2004h`）。
- **`.bashrc` 改动可回滚**：备份 `/root/.bashrc.bak-20261214-030957`，追加段自带结束标记，删除即恢复。首段的 `ALTARE_WATCHDOG_HOOK` 未动。
- **静态资源指纹自动失效**：`terminal.js` 内容变化后 `{{asset}}` 指纹由 `497b129cabec` 变为 `7f09434c6a5d`，Cloudflare 与浏览器不会复用旧脚本。

## [v1.3.2-alt.15] - 2026-12-14

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **新增内置单会话终端**（类似 1Panel 的终端功能）：浏览器内操作容器 shell，无需 SSH。四层构成：
  - `handlers/terminal_config.go` + `models.TerminalConfig`：开关配置（`data/config/terminal.json`），**默认关闭**——终端是容器内任意命令执行能力，必须用户显式开启。字段：`enabled` / `idle_timeout_sec`（默认 600）/ `max_output_bytes`（默认 64 KB）。
  - `handlers/page_terminal.go` + `terminal.html`：终端页面。未启用时展示引导卡片；启用时挂载 xterm.js（CDN 引入，与 login.html 的 font-awesome 同法）。
  - `handlers/terminal_ws.go`：`GET /terminal/ws` WebSocket 端点。鉴权链：未登录 401（**不包 `auth()` 中间件**——它对未登录是 302，WS 客户端无法跟随重定向）→ 首登未改密 403 → 未启用 403 → **单会话守卫 409**（同一时刻只允许一条终端连接，占位-升级-释放全程持锁，`defer` 归还槽位防 panic 占死）。cookie 为 SameSite=Strict，跨站 WS 握手拿不到会话 cookie，天然阻断 CSWSH。
  - `handlers/terminal_session.go`：PTY 会话。`creack/pty` 分配伪终端、`TERM=xterm-256color`、双向同步泵（PTY 读一块 → 同步写 WS，**阻塞写即背压**，不造无界队列——一条刷屏命令吃满容器内存是本功能唯一可能的失控点）；WS 每轮读前重置空闲超时；JSON 控制消息 `{"type":"resize","rows":N,"cols":N}` 走 `TIOCSWINSZ`（proot 沙盒初始窗口 0x0，前端 onopen 后必须先发一次 resize）；WS 读帧上限 4096 字节（gorilla 会整帧读入内存，不设上限是 OOM 向量）；PTY 输出走 BinaryMessage（避免 gorilla 按文本校验把非法 UTF-8 替换成 U+FFFD）。
  - 设置页新增「内置终端」开关卡片；侧边栏新增「终端」入口。
- **依赖新增**：`gorilla/websocket` v1.5.3、`creack/pty` v1.1.24，均 BSD-3-Clause，已更新 `docs/依赖许可证清单.md`（随 linux 产物分发的模块 4 → 6）。

### 说明

- **目标环境 PTY 可用性先行验证**：proot 转译层对 PTY 透传（`/dev/ptmx` 可开、`script -qec` 端到端跑通、双 PTY 并发分配成功），主方案才成立。这是本功能的硬前提。
- **为什么不做商店外挂**：终端要复用面板的登录态、进程归属与生命周期；做成商店模块等于人为制造面板进程 ↔ 终端模块进程的协调层，而默认关闭的开关已提供「不污染核心」的隔离性。
- **沙盒实测（alt.15 部署后）**：端到端 WS 会话（登录 → 握手 101 → resize → 命令回显）✅；单会话守卫（持有期间第二条 409，释放后可重入）✅；面板 RSS 增量 **1.8 MB**（14,072 → 15,888 kB，远低于 10–20 MB 估算）；客户端停读 8 秒的刷屏洪泛下 RSS 纹丝不动（背压生效），恢复读取后会话仍存活。
- **环形缓冲保留但不在热路径**：定长丢最旧的 `ringBuffer` 有单元测试，供后续「WS 写失败保留最近输出」使用；当前背压由同步写阻塞保证，缓冲不参与常态路径。

## [v1.3.2-alt.14] - 2026-12-13

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **系统监控页改为局部刷新**：`system.html` 原先用 `setInterval(function(){if(!document.hidden)location.reload()},5000)` 每 5 秒整页重载。后果是滚动位置被重置（进程列表 30+ 行时翻到一半被弹回顶部）、选中文本被清空、浏览器查找结果丢失，且每次都要重发整页 HTML 并重跑模板渲染。
  - 新增 `GET /api/system`：返回主机 4 指标 + 容器 `ContainerStats` + 进程列表 JSON。抽出 `collectSystemSnapshot()` 供模板首屏与接口共用，同一请求只采集一次（磁盘统计与全进程遍历不重复跑）。
  - 新增 `handlers/web/static/system.js`：5 秒轮询，**按 PID 增量更新表格**——复用首屏已渲染的行，新增的补建、退出的移除，仅当 PID 顺序变化时才把节点收进 `DocumentFragment` 重排；保存并恢复 `.proc-wrap` 的 `scrollTop`；接口失败只改状态文案，不清空表格。
  - `refreshContainer` / `fixed` / `formatBytes` / `injectCSRF` 提到 `shell.js`（`LP.*`），首页与系统监控页共用一套赋值逻辑。此前这些只存在于 `apps.js`，而系统监控页不加载它——复制一份的话，`mem_split_note`、`disk_note_text` 这类字段名迟早在两处漂移。
  - `models.ProcInfo` 补 JSON 标签（`pid`/`name`/`cpu`/`mem_percent`/`rss_bytes`/`mem_text`/`owner`）。此前它只供模板用，无 JSON 消费方；不加标签会下发 `"RssBytes"` 这类 Go 风格键名，前端静默取到 `undefined`。

### 说明

- **CSRF 必须重新注入**：进程表的「关闭」是 POST 表单，token 由 `shell.js` 在 `DOMContentLoaded` 时统一注入一次。局部刷新新建的行若不再注入，点「关闭」会被 CSRF 校验拒绝，且不报明显错误——只是没反应。故新增 `LP.injectCSRF(root)`，重建后对新行再跑一次。
- **首屏不立即轮询**：页面刚渲染完再取一次拿到的几乎是同一份数据；且 CPU 列是差分采样，间隔太短算不出有效值。首次刷新延迟到 5 秒后。
- **进程遍历是这一页的主要成本**：实测沙盒（34 进程）`/api/system` 为 135–208 ms / 5.5 KB，`/api/overview`（不含进程表）只要 13–20 ms；Windows 开发机 387 进程时升到约 4 秒（gopsutil 在 Windows 上每进程要开关句柄，Linux 走 `/proc` 读文件）。这个成本在改造前就存在——原来表现为「页面加载慢」，而非新增开销。沙盒 145 ms 对 5 秒轮询余量充足。
- **请求体积同步下降**：同一页整页 HTML 为 22.9 KB，接口 JSON 5.5 KB。

## [v1.3.2-alt.13] - 2026-12-13

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **引入 golangci-lint 并把基线修至零告警**：新增 `.golangci.yml`，启用 errcheck / govet / ineffassign / staticcheck / unused / bodyclose / misspell / unconvert；关闭纯风格类（`ST1000` 包注释、`ST1003` 命名大小写、`ST1013` 数字状态码）——本仓库大量代码继承自上游，强制改写状态码字面量只会制造无意义 diff。接入 `scripts/build.sh`（第 3/7 步，未装工具则跳过）与 CI（`golangci-lint-action@v8`，仅 amd64 跑一次）。
  - errcheck 排除的是「返回值无法处置」而非「不想处理」：`Close`、写 HTTP 响应体的 `json.Encode`、`Remove/RemoveAll` 清理步骤失败不中断主流程；`os.WriteFile` / `os.MkdirAll` 等有实际后果的调用保留检查。
  - 修掉生产代码 3 处真问题：`extractZip` 的 `defer r.Close()` 改为显式赋值丢弃（`zip.ReadCloser` 未被 `(io.Closer).Close` 规则匹配）；`page_settings.go` 的 `f.Seek` 失败改为按「读不到」处理（位置不对会把文件头当尾部日志展示，比空内容更误导）；`routes.go` 的 `srv.Shutdown` 失败改为记日志。
- **删除 10 处死代码**：`detect.go` 的 `commonBinPaths` / `analyzeScript` / `detectNewExecutable` / `formatDetectedSize`（全盘扫描 `/usr/bin`、`/root`、`/home` 的旧检测路径，已被限定应用目录的 `combinedDetect` 取代——在容器里那些目录是宿主挂载视图，既慢又泄漏路径）；`downloads.go` 的 `testURL` / `isSafeBinary` / `getDownloadTask`；`process_unix.go` 与 `process_windows.go` 各自的 `killByPid` / `processBelongsToApp`（两平台都定义、都无调用点，是 `managedIdentityMatches` 的冗余包装）；`auth.go` 的 `markPasswordChanged`。
- **新增两份规范落文档**：`docs/依赖许可证清单.md`（对应 D5，含实测的「随产物分发模块」矩阵）+ `scripts/check_licenses.sh`（只读离线复算，防止清单腐化）；`docs/部署与回滚验证清单.md`（对应 E1~E5，补齐 `rollback()` 只拷文件不校验的缺口）。

### 说明

- **为什么 `markPasswordChanged` 算死代码而不是缺陷**：它看起来像「首登改密后没清标记」，但 `saveAccount` 结尾调用 `logoutHandler` 清会话，改密后 `MustChangePassword=false` 且密码不再是默认值 → 下次登录 `isDefaultPassword=false` → 首登横幅自然消失。该函数是早期设计的残留，功能已被重新登录覆盖。
- **删除死代码不减小二进制**：alt.12 已实测删 105 KB 源码常量后产物反增 1,107 B（Go 链接器本就剔除不可达符号）。删它的价值在可读性与 `unused` 基线，不在体积。
- **lint 基线为何不设 `--new-from-rev` 增量豁免**：增量豁免会让存量慢慢腐坏，且掩盖「哪些是老债」。当前既已修到 0，全量跑成本可接受（约 15 秒）。

## [v1.3.2-alt.12] - 2026-12-13

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **修复自启状态不回写**：`autoStartApps()` 拉起或认领应用后只改内存里的副本，从不写回 `apps.json`。后果是磁盘配置长期停在 `status="已停止" / pid=0`，而界面因为每次请求都重新认领才显示「运行中」——同一份状态两个真相。
  - 最典型的触发路径是**只认领不拉起**：外部进程（watchdog / setsid 拉起）已存活，`launchApp` 走 `checkAppStatus` 认领成功、回填 PID，却返回 `false`，旧代码连日志都不打，配置更不会动。
  - 回写条件取「认领或拉起成功（`PID > 0`）」或「自动探测出启动命令（`Cmd` 变化）」，两者都不成立时不写盘，避免无意义重写与 mtime 抖动。写法与同文件崩溃重启协程一致（该路径原本就有回写）。
- **删除失效模板常量**：`handlers/tpl_*.go` 中 13 个 `htmlXxx` 字符串常量（`htmlApps`、`htmlIndex`、`htmlSystem`、`htmlStore` 等，共 8 个文件约 105 KB）在 `tpl_` 之外引用数为 0，实际渲染走 `embed.ParseFS("web/templates/*.html")`。保留 `tpl_helpers.go`——其中的 `sidebarHTML` / `topbarHTML` 被 11 处真实 handler 调用。

### 说明

- **为什么现在删**：这批常量与真实模板同名同用途但不生效，README 里曾据此写出「改 UI 只需改 `templates.go`」的错误指引（已在 `bf6b605` 修正）。留着会持续制造同类误判，删除后 `handlers/` 只剩一条模板路径。
- **`Status` / `PID` 会写进配置是有意的**：重启时 `checkAppStatus` 会重新判定并覆盖，不会因为读到旧的 `运行中` 就跳过检查。

### 验证

- `go vet ./...` 干净；`go test ./...` 全通过（`handlers` 29.2s）。
- 新增 `handlers/autostart_test.go` 4 例：认领后写回 PID 与 `pid.pid`、`AutoStart=false` 不被认领且配置字节不变、启动失败不重写配置、多应用只回写变化项。
- **反向验证**：临时回退 `autoStartApps` 为旧实现，两个写回用例立即失败并报 `apps.json 未回写认领到的 PID：want 32496, got 0`；恢复后通过，确认用例不是空转。
- 删除死代码后 `go build ./...` / `go vet ./...` / `go test ./...` 全部通过，证明无隐藏引用。

## [v1.3.2-alt.11] - 2026-12-13

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **容器内存显示构成**：`memory.current` 是「匿名内存 + 页缓存 + 内核对象」之和，只报总量会被读成"进程吃了 301 MB"。新增 `memory.stat` 采集（`anon` / `file` / `kernel`），在内存卡下补一行「进程 50.9 MB · 缓存 225.5 MB · 内核 12.2 MB」。
  - `ContainerStats` 新增 `mem_anon_bytes`、`mem_file_bytes`、`mem_kernel_bytes`，以及派生文案 `mem_split_note`（沿用磁盘说明行的做法：文案只在 Go 生成一次，模板与 5 秒轮询共用）。
  - 新增 `parseMemoryBreakdown`：三项任一缺失即判为不可用，不显示半截构成——`anon_thp` 与 `anon` 前缀相同，必须精确匹配键名，否则会把透明大页当成匿名内存。
  - `buildContainerView` 拆出 `containerViewFromStats`：同一请求内采集只跑一次（含磁盘 `WalkDir`），渲染逻辑可单独测试。
- **进程表内存列改口径**：原用 gopsutil 的 `MemoryPercent()`，分母是 `/proc/meminfo` 的 `MemTotal`——容器里那是宿主机总量（沙盒 187.8 GiB），最大的 `openlist`（73.6 MiB）也只显示 `0.04%`。改为 RSS 绝对值 + 占**容器限额**比例：`73.6 MB（1.67%）`；无容器限额时只显示绝对值，不退回宿主分母。
- **进程表按内存降序**：回答"谁在占内存"时先看最大的。此前按 gopsutil 返回顺序，找内存大户要自己扫。
- **进程归属列**：`procOwner` 沿 `Ppid` 向上追溯，标注 `面板`（自身进程）/ `应用`（面板的子进程树）/ `系统`（平台与其它）；向上追溯设 16 层上限并拦自指，避免父子关系异常时死循环。

### 说明

- **占比分母的选择是有意的**：容器视图所有内存占比都以 `memory.max` 为分母，与主机视图的 `MemTotal` 分开。两者混用会得出"都只占 0.0x%"这类没有判读价值的数字（alt.10 之前 CPU 也有同类问题）。
- **页缓存不是泄漏**：`file` 段由内核按需回收，容器压内存时先掉这部分；判断是否真的吃紧看 `memory.pressure` 与 `memory.events.oom_kill`，不是看 `memory.current` 的绝对值。
- **RSS 之和大于 anon 不是矛盾**：RSS 把已映射的文件页算进各自进程，同一份缓存会被多个进程重复计数。

### 验证

- `go vet ./...` 干净；`go test ./...` 全通过，新增 `container_breakdown_test.go` 9 例（构成解析 6 例含 `anon_thp` 误配与多列行、文案格式、归属判定 6 例含自指环）。
- 本机假 cgroup fixture 渲染核对：`mem_split_note = 进程 50.9 MB · 缓存 225.5 MB · 内核 12.2 MB`，进程表按 RSS 降序且带归属列。
- 沙盒部署 `v1.3.2-alt.11`，`/health` 版本校验通过。

## [v1.3.2-alt.10] - 2026-12-13

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **容器卡片顺序与主机视图对齐**：`/` 容器块改为 CPU → 内存 → 磁盘 → PIDs，`/system` 容器块改为 CPU → 内存 → 磁盘 → PIDs → 内存压力。此前容器块与上方主机块的读法顺序不一致（内存在前、CPU 在后），跨块对照要重新定位。
- **百分比精确到两位小数**：主机与容器的 CPU / 内存 / 磁盘 / 内存压力占比全部由 `int` 截断改为 `float64`，在计算出口统一 `roundPercent` 到 0.01。
  - 新增 `handlers/percent.go`：`roundPercent`（四舍五入到两位小数，拦 `NaN`/`Inf`）、`formatPercent`（固定两位小数字符串）、`percentWidth`（进度条宽度，越界收敛到 0–100）。
  - `templates.go` 注册 `pct`、`pctWidth` 两个模板函数，模板里不再出现裸的整数格式化。
  - `cpuPercent` / `containerCPUPercent` 由 `atomic.Int32` 改 `atomic.Uint64` 存 `math.Float64bits`，避免原子变量丢小数。
  - 计数型字段（`pids_current`、`processes`、`oom_kill_count`）保持整数，前端按 key 后缀 `_percent` 判断是否补两位小数——否则「92 个」会显示成「92.00 个」。
- **布局配套**：`.stat-value` 加 `font-variant-numeric: tabular-nums` 与 `white-space: nowrap`（小数位跳动时数字不横向抖）；新增 `.stat-grid` / `.stat-grid-5` 栅格，≤900px 回落两列。`100.00%` 比 `100%` 宽近一倍，5 列在窄屏必然挤压，用栅格回落而不是缩字号。
- **接口字段类型变更**：`mem_used_percent`、`cpu_used_percent`、`disk_used_percent`、`pressure_some_percent`、`pressure_full_percent`，以及 `/api/overview` 顶层的 `cpu`、`mem`、`disk` 由整数改浮点（JSON 中可能出现 `4.17`）。做整数比较的调用方需同步。

### 说明

- **两位小数是展示精度，不是测量准确度**。内存（`memory.current / memory.max`，字节相除）与磁盘（配额比值）的 0.01% 基本可信；CPU 是 `/proc/stat` 差分采样（主机 1s、容器 2s），采样点之间的尖峰已被平均掉，准确度仍是 ±1% 量级。原先的 `int()` 截断是把 `4.17%` 说成 `4%`，属于人为引入误差；现在如实呈现，但不构成精度承诺。

### 文档

- **`README.md` 与实现对齐**（规范 F6）：README 仍是"上游视角 + `v1.3.2-alt.1`"，本次定点修订 6 处。
  - 顶栏版本与 version badge 由 `v1.3.1-hardened` / `alt.1` 统一为 `v1.3.2-alt.10`——此前 badge、顶栏、CHANGELOG 三处互不一致。
  - 新增「本分支（mybase）的目标」：受限沙盒可用、换平台不改代码、指标可判读三条；原文的上游设备定位保留不删。
  - 特性表把「系统监控」拆为「主机监控」与「容器视图」，补上 cgroup 限额、磁盘配额注入、PSI 压力。
  - 新增「容器资源视图的口径」：主机/容器两列对照表，说明容器内 `/proc` 与 `statfs` 是宿主数据、磁盘配额为何要注入、占比不可计算为何显示 `—`、两位小数是展示精度而非准确度。
  - 部署段改以自建包为主路径（`scripts/build.sh` → `scripts/deploy.sh`），上游 release 命令降为「上游原版」子块并标注"不含本分支改动"；编译段改为 clone `mybase` + 只走 `build.sh`，并说明手工 `go build` 会显示陈旧版本常量。
  - 项目结构补 `container*.go`、`percent.go`、`overview.go`、`process_adoption.go`、`web/templates|static`；**删掉「`templates.go` 改 UI 只需改此文件」的错误指引**（真实模板走 `embed.ParseFS`，`tpl_*.go` 的 `htmlXxx` 是死代码，照它改会"改完没效果"），并补充 `{{asset}}` 指纹的强制约定与端口 `LIGHTPANEL_PORT` 覆盖说明。
- **`scripts/build.sh` 增加 README 版本一致性校验**（规范 F6 的唯一门禁）：构建时比对 README 的 version badge 与传入 `<ver>`，不一致**只告警不阻断**——文档滞后不应拦住打包，但必须有人看见。代价是 README 需与版本同步更新，收益是根除 alt.1 → alt.10 这类静默漂移。
- **不新增版本号**：仅文档与构建脚本改动，`README.md` 与 `scripts/build.sh` 都不在 `go:embed` 范围（只嵌 `handlers/web/templates` 与 `static`），因此重建 `v1.3.2-alt.10` 产物 sha256 仍为 `3eb216b7…e68bf`（可复现性同时得证），沙盒无需重新部署。

### 验证

- `go vet ./...` 干净；`go test ./...` 全通过（`clampPercent`、`diskView` 断言改为两位小数精度，新增 `Inf` 不可用、`7.777 → 7.78` 舍入、`4.17%` 内存占比、`full 4.00%` 说明行断言）
- 沙盒 `v1.3.2-alt.10`：`/api/overview` → `mem_used_percent=4.17`、容器卡顺序 CPU→内存→磁盘→PIDs，页面渲染 `4.17`、`96.00`、`67.80`、`3.37`
- 本机假 cgroup 实例（`LIGHTPANEL_CGROUP_ROOT`/`LIGHTPANEL_PROC_ROOT` 指向 fixture）复核：容器 4 卡与主机 4 卡同名同序，`PIDs=92` 未被补零

## [v1.3.2-alt.9] - 2026-12-13

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **Swap 独立卡改为「内存压力」卡**（`/system` 容器块第 4 张）。理由是实测数据：受限沙盒里 `memory.swap.max` 为 `max`（平台不限），占比无从计算，只能看绝对值；且宿主用 zram 压缩换页（优先级 100，已用 64 GB），换出成本是微秒级而非磁盘毫秒级，「有 swap 用量」不构成风险信号。真正能回答「卡不卡、会不会被杀」的是下面三项。
  - `memory.pressure` 的 `some avg10` 作大字百分比（与相邻卡片同为「百分比大字 + 小字对照」），`full avg10` 与 `memory.events` 的 `oom_kill` 进说明行。
  - PSI 缺失（内核 < 4.20 或未启用 `CONFIG_PSI`）时返回 `pressureUnknown`（-1），界面渲染 `—` 并注明「内核未提供 PSI」，不落成 0%——0% 会被读成「完全没压力」。
  - 新增 `handlers/container_pressure.go`：`parsePressure`、`parseKeyValueCount`、`collectMemoryPressure`、`pressureNote`；压力读取走可信度校验后的目录，`hostLeak` 时与限额一并丢弃。
- **Swap 数值降级并入说明行**：`Swap 12.5 MB / 不限（峰值 16.6 MB）`，新增读取 `memory.swap.peak`。首页 `/` 的容器视图本就是 4 卡栅格（`repeat(4)`），Swap 一直只在说明行，本次补上峰值。
- **新增接口字段**：`swap_peak_bytes`、`pressure_some_percent`、`pressure_full_percent`、`oom_kill_count`、`workingset_refault_anon`。
- **测试**：新增 `handlers/container_pressure_test.go` 共 7 组用例（含 `avg10` 取整边界 0.4/0.5、NaN、`oom` 与 `oom_kill` 前缀不误匹配、hostLeak 丢弃压力信号、空目录降级）；`container_test.go` 的 v2 布局补 PSI/events/stat 假文件并断言，模板断言覆盖「内存压力」与 PSI 缺失占位符。

## [v1.3.2-alt.8] - 2026-12-13

**上游基线**：`v1.3.2` = `4135bab`

### 变更

- **磁盘卡改为与内存、CPU 卡同构**：大字显示占用百分比（`data-ctr-metric="disk_used_percent"`，带进度条），平台配额（如 `15.0 GB`）移到小字说明行，格式统一为「已用量 / 上限」——原先大字是配额总量、没有百分比参照，与相邻三张卡的读法不一致。
  - 首页卡片标题由「磁盘配额」改为「磁盘占用」，`/system` 由「磁盘配额」改为「磁盘·占配额」（与「内存·占限额」「CPU·占配额」同族）。
  - 说明行口径随三档降级变化：注入配额 → `面板数据 220.0 MB / 15.0 GB`；独立数据卷 statfs → `整盘已用 12.0 GB / 50.0 GB`；两者都不可得 → `面板数据 220.0 MB · 配额未提供`。
- **`diskView` 返回签名简化**：`(valueText, noteText, percent)` → `(noteText, percent)`，去掉与百分比重复的「总量大字」字段；占用率不可计算时返回 `diskPercentUnknown`（-1）。
- **接口字段调整**：`/api/overview` 的 `container` 去掉 `disk_value_text`、`disk_percent`，改为 `disk_used_percent`（与 `mem_used_percent`、`cpu_used_percent` 命名对齐）与 `disk_note_text`。
- **前端轮询跳过负值**：`data-ctr-metric` / `data-ctr-meter` 只接受 `>= 0` 的数值，-1 视为「未知」，避免把「无法计算」写成「0%」。

### 修复

- **占比未知时不再渲染成 0%**：无配额且 statfs 不可信时，磁盘卡显示 `—` 占位符。显示 0% 会被读成「几乎没占用」，比不显示更误导。
- **磁盘卡进场时的宽度**：`data-ctr-meter` 取代专用属性 `data-ctr-disk-meter`，复用同一套进度条更新逻辑，少一处特例分支。

### 验证

- `go vet ./handlers/` 干净，`go test -count=1 ./handlers/` 全通过（`TestDiskView*` 改断言为「百分比 + 已用/上限」，新增 `TestDiskPercentWithinRange`、占比未知时的占位符渲染断言）
- 沙盒 `v1.3.2-alt.8`：`/api/container` → `disk_used_percent=1`、`disk_note_text="面板数据 220.0 MB / 15.0 GB"`；浏览器实测首页与 `/system` 磁盘卡与内存、CPU 卡视觉结构一致

## [v1.3.2-alt.7] - 2026-12-13

**上游基线**：`v1.3.2` = `4135bab`

### 新增

- **`handlers/container_probe.go`**：把「cgroup 在哪、读到的值可不可信」从采集逻辑中拆出，作为独立探测层。目标是让面板换到**任何不使用 Docker 的受限沙盒**（proot / 共享内核 / 平台只给配额）都不必再改代码，覆盖三类形态：
  - **A 类**：独立 cgroup namespace，`/proc/self/cgroup` 为 `0::/`，`/sys/fs/cgroup` 即容器视角（Altare 实测属此类，挂载参数含 `nsdelegate`）；
  - **B 类**：未开 namespace，`/proc/self/cgroup` 为 `0::/<子路径>`，按 mountinfo 挂载点 + 相对路径拼出真实目录，避免读到宿主根 cgroup；
  - **C 类**：完全不挂 cgroup，干净降级为「非容器」，不显示 0 也不显示假数字。
- **限额可信度校验**：若 cgroup 内存限额与 `/proc/meminfo` 的 `MemTotal` 相差在 10% 以内，判定为「读到了宿主自身 cgroup」（B 类变种），限额、用量、Swap、PIDs 一并丢弃。此前这种情况会静默显示一个错误的总量，比不显示更误导。
- **`LIGHTPANEL_MEM_LIMIT_MB` / `LIGHTPANEL_CPU_CORES`**：内存限额与 CPU 配额的注入变量，与既有的 `LIGHTPANEL_DISK_QUOTA_MB` 对称。注入值优先于探测值——平台行为千差万别，内核探测必然有盲区，这是唯一可靠的兜底通道。注入时界面标注「限额由启动参数注入」。
- **`LIGHTPANEL_PROC_ROOT`**：`/proc` 根目录覆盖，仅用于在 Windows 上构造假 `/proc` 做端到端测试，以及在极少数把 `/proc` 挂到非标准位置的平台上使用。
- **磁盘三档降级**（`handlers/container_disk.go`）：注入配额 → statfs 且文件系统为独立数据卷（ext4/xfs/btrfs…）→ 只报面板数据目录占用。`overlay` / `aufs` / `tmpfs` / `ramfs` / `squashfs` / `fuse*` 一律视为宿主聚合视图，拒绝把其总量当作容器配额。
- **接口下发派生文案**：`/api/overview` 的 `container` 新增 `limit_source`、`source_note`、`disk_value_text`、`disk_note_text`、`disk_percent`，前端 5 秒轮询直接赋值。磁盘三档降级的措辞只在 Go 侧实现一处，避免模板与 JS 各写一份后漂移。

### 修复

- **只限 CPU 不限内存时容器视图整体消失**：`Detected` 原本只看 `memory.max > 0`，而「限 CPU 不限内存」在受限沙盒里很常见（`memory.max` 为 `max`），此时 CPU 配额与 PIDs 上限明明读得到，界面却什么都不显示。改为「内存限额 / CPU 配额（且小于可见核数）/ 显式注入」任一成立即视为容器。
- **`scripts/deploy.sh` 进程定位依赖 proot 特征**：`/proc/PID/exe` 匹配 `*prooted*` 是 Altare 封装特有的，换到 bwrap / fakechroot 等封装会漏杀旧进程。改为以进程自己报告的 `argv[0]` 为主要判据（`pgrep -x` 已限定进程名，再校验 argv[0] 含 lightpanel），保留原判据作为兼容。
- **`scripts/deploy.sh` 限额透传**：内存与 CPU 注入值同磁盘配额一样走位置参数 + 旧进程环境继承 + 启动/回滚双向 export，重启后不丢。

### 测试

- 新增 `handlers/container_probe_test.go`（13 个用例）：`/proc/self/cgroup` 的 v2 / v1 / 混合模式解析、mountinfo 的 cgroup2 挂载解析、挂载根剥离、宿主内存比对（含 95% 边界）、B 类子路径落位、B 类变种拒绝、只限 CPU 仍判定为容器、C 类 + 注入兜底、真机 systemd 会话不误判、文件系统可信度判定。
- `handlers/container_test.go` 两处 cgroup 布局测试补假 `/proc`（大容量 `MemTotal`），避免在 Linux 上跑测试时读到真实内存而被可信度校验干扰。
- `handlers/container_disk_test.go` 新增 statfs 探针注入与三档降级断言（含 5 种宿主聚合文件系统）。
- `go vet ./handlers/` 干净，`go test ./handlers/` 全通过（22s）。

### 验证

沙盒部署 `v1.3.2-alt.7`（sha256 `609a0053…52d6`），`/api/container` 返回 `limit_source=cgroup`、4.4 GB / 1.26 核 / 512 PIDs / 15.0 GB，与 alt.6 完全一致——**A 类平台上的显示结果零变化**，改造只影响探测失败或被判定不可信的场景。公网浏览器实测：首页「容器」标签切换正常、`/system` 容器块 5 张卡、来源标注未出现（探测可信时不显示）。

## [v1.3.2-alt.6] - 2026-12-12

**上游基线**：`v1.3.2` = `4135bab`（`alt.4` / `alt.5` 为中间产物：`alt.4` 未透传配额环境，`alt.5` 已修但移动端栅格未覆盖，均被本版取代）

### 新增

- **容器磁盘配额卡片**：容器视图第 4 张卡由 Swap 换成「磁盘配额」，显示平台分配的 15.0 GB 与面板数据目录真实占用（实测 220.0 MB），Swap 用量并入卡片下方说明行；`/system` 的容器块同步扩为 5 张卡（内存 / CPU / PIDs / Swap / 磁盘配额）。
- **`LIGHTPANEL_DISK_QUOTA_MB`**：平台磁盘配额（MiB）的注入变量，由 `scripts/deploy.sh` 透传、`/root/watchdog.sh` 常驻。缺失时卡片显示「未提供」并提示注入变量，不编造数字。
- **`handlers/container_disk.go`**：配额解析 + 数据目录占用统计（`filepath.WalkDir`，仅累加普通文件，60 秒 TTL 缓存），`diskView()` 统一派生文案与百分比；`/api/container` 与 `/api/overview` 的 `container` 增加 `disk_quota_bytes` / `disk_data_bytes`。

### 修复

- **「应用管理」页点『容器』没反应**：根因是静态资源被两层缓存复用。`http.FileServer` 读嵌入文件时 `ModTime` 为零，既不发 `Last-Modified` 也不发 `ETag`；面板挂在 Cloudflare 后面，边缘节点长期复用旧 `apps.js`，而 HTML 是动态渲染的新版——结果是页面出现了新标签按钮，但对应的点击处理在那份旧脚本里根本不存在。实测抓到该状态：HTML 已含磁盘配额卡，底部说明文案却仍是旧版。修正三条：
  1. `staticHandler` 改为按内容 sha256 下发 `ETag` + `Cache-Control: no-cache`，强制回源校验，内容不变回 304；
  2. 模板统一改用 `{{asset "x.js"}}`，拼成 `/static/x.js?v=<静态资源内容指纹>`——查询串参与 CDN 缓存键，指纹一变即视为新资源，确定性绕开浏览器与边缘两层缓存（涉及 13 个模板、28 处引用）；
  3. 新增 `handlers/asset_test.go` 守住「模板不得出现裸 `/static/` 引用」，避免回归。
- **容器说明行在「主机」视图下也显示**：该 `div` 缺省 `display:none`，只有点过标签才会被 JS 收起；补上内联隐藏，首屏即与主机视图一致。
- **`scripts/deploy.sh` 磁盘配额未透传**：`LIGHTPANEL_DISK_QUOTA_MB` 只在部署机设置，远端 heredoc 拿不到；改为第 4 个位置参数传入，启动与回滚均带 `PANEL_QUOTA`。
- **`/system` 容器块在窄屏挤成 5 列**：`panel.css` 的移动端覆盖规则原本只匹配 `repeat(4`，补 `repeat(5` 后回落 2 列。

### 测试

- 新增 `handlers/container_disk_test.go`：配额解析（含空值 / 非数字 / 负数 / 前后空白）、无配额文案、超额封顶 100%、目录遍历跳过缺失根目录与只统计普通文件、静态资源 `ETag` + `304` 回源校验。
- 更新 `handlers/container_test.go` 两页容器视图断言的字段与文案（新增「磁盘配额」「15.0 GB」、说明行初始隐藏）。
- `go vet ./handlers/` 干净，`go test ./handlers/` 全通过。

### 部署

- `dist/lightpanel-v1.3.2-alt.6-linux-amd64.tar.gz`（sha256 `9455d79a…3175`）已部署沙盒，`/health` 版本核对通过；浏览器实测：主机视图无残留说明行、点『容器』正常切换并显示 15.0 GB 配额、`/system` 窄屏 2 列可读。
- `/root/watchdog.sh` 启动行补 `LIGHTPANEL_DISK_QUOTA_MB=15360`（备份 `/root/watchdog.sh.bak-20261212-153434`），保证自愈重启后配额不丢。

## [v1.3.2-alt.3] - 2026-12-12

**上游基线**：`v1.3.2` = `4135bab`

### 新增

- **容器资源视图**（首页统计卡新增「主机 / 容器」切换，规范 F3「实现与文档一致」）。原实现的 CPU / 内存 / 磁盘三项在容器内读的是宿主数据：`/proc/meminfo` 报 187.8 GiB、`/proc/stat` 有 32 个 cpu 行、`statfs` 报宿主 3.5 T 盘，而沙盒 cgroup 实际只有 4.4 GiB 内存与 1.26 核 CPU 配额——容器内存真实占用 4.2% 时面板会显示约 55%，误差约 13 倍。新增 cgroup 视角：
  - 内存取 `memory.max` / `memory.current` / `memory.peak`，占比以**容器限额**为分母；
  - CPU 取 `cpu.max` 换算核数，用量用 `cpu.stat` 的 `usage_usec` 每 2 秒差分，分母为配额而非宿主核数；
  - PIDs 取 `pids.current` / `pids.max`，Swap 取 `memory.swap.*`；
  - cgroup v2 优先、v1 路径回退（`memory/memory.limit_in_bytes`、`cpu/cpu.cfs_quota_us`、`cpuacct/cpuacct.usage`）；`max` 与 v1 的 8 EiB 魔数一律判为「不限」，不当作 0 显示；
  - 非容器环境 `Detected=false`，模板隐藏切换按钮并保留原有主机视图，不显示 0 值。
- **`GET /api/container`**（鉴权包装，只读、`no-store`），返回 cgroup 原始限额与用量；`/api/overview` 在原字段基础上新增 `container` 字段，`cpu` / `mem` / `disk` / `apps` 语义不变，保持向后兼容。
- **首页与「系统监控」页同时改造**：首页统计区新增「主机 / 容器」切换，容器视图随 `/api/overview` 每 5 秒刷新（`apps.js` 内 `refreshContainer`，字节格式化与后端 `formatSize` 口径一致）；`/system` 为整页 5 秒重载，改为两组指标上下并列，避免切换状态被重载重置。两处均标注「〈主机〉视图的 CPU/内存/磁盘为宿主机数据，容器磁盘无独立配额」，避免误读。
- 新增 `handlers/container.go`；cgroup 根目录支持 `LIGHTPANEL_CGROUP_ROOT` 覆盖（默认 `/sys/fs/cgroup`），仅为可测试性存在——Windows 开发机无 cgroup，测试可指向临时目录构造真实文件布局。

### 修复

- **`scripts/deploy.sh` 启动面板时漏传 `LIGHTPANEL_PORT`，导致每次部署都误报「启动失败」**。沙盒用 `LIGHTPANEL_PORT=31957` 覆盖默认 `31956`，而 `31956` 被 Caddy 占用：脚本以裸环境启动新二进制 → `listen tcp 127.0.0.1:31956: bind: address already in use` → 进程立即退出，实际是 `watchdog.sh`（自带 `LIGHTPANEL_PORT=31957`）兜底拉起。表现为「脚本报失败、面板却在跑新版本」。修正：
  1. 启动前从运行中进程的 `/proc/<pid>/environ` 读取 `LIGHTPANEL_PORT` / `LIGHTPANEL_HOST` / `LIGHTPANEL_DATA_DIR`；进程不在时静态解析 `/root/watchdog.sh`，最后才回落环境变量或配置默认值；
  2. 启动与回滚统一走 `start_panel()`，按与 watchdog 相同的方式分离并写 `/root/lp_run.log`；
  3. 探活改判据：不再看「进程是否存在」，改为轮询 `/health` 直到返回本次产物的版本号（版本从产物名解析），30 秒超时才算失败，并提示 `tail -20 /root/lp_run.log`。既容忍旧进程释放端口的延迟，也能识别「进程在但版本没换」的静默失败。

### 测试

- 新增 `handlers/container_test.go`，11 条用例覆盖：`max` 语义、`cpu.max` 的 quota/period 换算（含实测 1.26 核）、v1 纳秒→微秒换算、越界保护、`Detected` 与限额一致性、接口 200/405 与 JSON 结构、ID 截断；并用**实测沙盒数值**构造 cgroup v2 与 v1 两套临时文件布局做端到端解析断言（197 MB / 4.4 GiB → 4%、`max` → 不限、v1 8 EiB 魔数 → 非容器）
- 新增模板渲染用例：Windows 开发机上 `Detected` 恒为 false，容器分支永不被 `TestAllTemplatesRender` 覆盖，故用构造视图单独断言首页与 `/system` 的容器 DOM 存在且文案正确
- `go vet ./...` 0 告警；`go test ./... -count=1` 全绿（23.3s）

### 部署验证（2026-12-12，Altare 沙盒）

- 经免代理 SSH 通道部署（`scripts/deploy.sh 127.0.0.1 2222 ...`，全程不设代理变量）：双端 sha256 `d658724f…` 一致，备份 `/root/lightpanel.bak-20261212-144112`，`/health` 版本校验通过，`OpenList` 随面板自启恢复为 1 实例
- 同屏对照实测（同一时刻）：主机视图 `mem=55% cpu=65% disk=30% procs=31`；容器视图 `mem=6% cpu=0% pids=91/512 limit=4.4 GiB cores=1.26 swap=不限`。两者差异即本次修复要解决的问题
- 公网隧道复核：`/?v=<ts>` 302（跳登录页，符合预期）

### 附注

`handlers/tpl_index.go`、`tpl_settings.go` 等 `tpl_*.go` 中的 `htmlXxx` 变量**未被注册也未引用**：实际模板由 `templates.go` 用 `embed.ParseFS("web/templates/*.html")` 加载，`refactor_test.go` 亦按模板名渲染。这批变量是历次重构残留的死代码，与 `web/templates/` 已明显分叉（前者用 `.stat-card`，后者用 `.metrics`），改它们不生效。本次前端改动一律落在 `web/templates/` 与 `web/static/`；是否删除这批死代码需单独确认。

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
