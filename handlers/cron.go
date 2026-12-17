package handlers

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lightpanel/config"
	"lightpanel/models"
)

// 定时任务模块（alt.23）。
//
// 设计约束（来自 docs/项目规范.md 与本项目的受限沙盒环境）：
//   - 调度器在面板进程内完成，受限沙盒（proot）没有 crond/systemd，不能依赖外部守护；
//   - 任务表落盘（config/cron_tasks.json），重启后恢复，不补跑错过的任务
//     （面板停机期间到点的任务直接跳到下一个周期，避免重启后雪崩）；
//   - 执行复用 shellCommand：bash -c + 独立进程组，超时杀整组；
//   - 日志落盘且限量：每任务最多 30 份、单份 64KB，保护容器磁盘配额；
//   - 同任务串行：手动运行与调度触发互斥，避免输出与状态互相覆盖。

const (
	cronMaxNameLen     = 64
	cronMaxCommandLen  = 8192
	cronDefaultTimeout = 300
	cronMaxTimeout     = 7200
	cronMaxLogBytes    = 64 * 1024
	cronLogKeepRuns    = 30
	cronLogMaxTotalBytes = 32 * 1024 * 1024 // 全部任务日志总量上限（C1：份数之外的字节闸）
	cronMaxSearchYears = 8 // nextCronRun 的搜索上限（覆盖 2 月 29 日这类低频表达式）
	cronTickInterval   = time.Second
)

var cronMu sync.Mutex
var cronRunning = make(map[string]bool) // taskID -> 正在执行

// cronTasksLoaded 保证任务表只从磁盘加载一次；运行期改动直接写回。
var cronTasksLoaded bool

func loadCronTasks() []models.CronTask {
	cronMu.Lock()
	defer cronMu.Unlock()
	if !cronTasksLoaded {
		var tasks []models.CronTask
		if err := LoadJSON(config.ConfigCron, &tasks); err != nil {
			tasks = nil
		}
		cronTasksLoaded = true
		cronTasks = tasks
	}
	return append([]models.CronTask(nil), cronTasks...)
}

var cronTasks []models.CronTask

// saveCronTasksLocked 写回任务表，**调用方必须已持有 cronMu**。
// Go 的 sync.Mutex 不可重入：executeCronTask 在锁内更新字段后直接调它，
// 若再走一层加锁包装会自死锁（alt.23 实测卡死）。
func saveCronTasksLocked() error {
	return WriteJSON(config.ConfigCron, cronTasks)
}

func findCronTask(id string) *models.CronTask {
	for i := range cronTasks {
		if cronTasks[i].ID == id {
			return &cronTasks[i]
		}
	}
	return nil
}

// ensureCronLoadedLocked 保证任务表已从磁盘读入；调用方必须已持有 cronMu。
// 正常路径上 startCronScheduler 启动时就加载过了，这里只防"接口先于调度器被调用"
// 时把已有任务表当成空表覆盖掉。
func ensureCronLoadedLocked() {
	if !cronTasksLoaded {
		loadCronTasksUnsafe()
	}
}

// ---------- cron 表达式 ----------

type cronFields struct {
	minutes, hours, doms, months, dows []int
}

// parseCronSchedule 解析标准 5 段表达式（分 时 日 月 周），支持
// *、a-b、a-b/n、*/n、a,b,c 与单值。返回 nil 表示非法。
func parseCronSchedule(expr string) (*cronFields, error) {
	parts := strings.Fields(expr)
	if len(parts) != 5 {
		return nil, fmt.Errorf("cron 表达式必须是 5 段（分 时 日 月 周），当前 %d 段", len(parts))
	}
	bounds := [][2]int{{0, 59}, {0, 23}, {1, 31}, {1, 12}, {0, 6}}
	f := &cronFields{}
	for i, part := range parts {
		set, err := parseCronField(part, bounds[i][0], bounds[i][1])
		if err != nil {
			return nil, fmt.Errorf("第 %d 段（%s）: %v", i+1, part, err)
		}
		switch i {
		case 0:
			f.minutes = set
		case 1:
			f.hours = set
		case 2:
			f.doms = set
		case 3:
			f.months = set
		case 4:
			f.dows = set
		}
	}
	if len(f.minutes) == 0 || len(f.hours) == 0 || len(f.doms) == 0 ||
		len(f.months) == 0 || len(f.dows) == 0 {
		return nil, fmt.Errorf("表达式字段为空")
	}
	return f, nil
}

func parseCronField(part string, min, max int) ([]int, error) {
	var out []int
	for _, piece := range strings.Split(part, ",") {
		step := 1
		body := piece
		if idx := strings.Index(body, "/"); idx >= 0 {
			var err error
			step, err = strconv.Atoi(body[idx+1:])
			if err != nil || step <= 0 {
				return nil, fmt.Errorf("步长 %q 非法", body[idx+1:])
			}
			body = body[:idx]
		}
		lo, hi := min, max
		if body != "*" {
			if idx := strings.Index(body, "-"); idx >= 0 {
				a, e1 := strconv.Atoi(body[:idx])
				b, e2 := strconv.Atoi(body[idx+1:])
				if e1 != nil || e2 != nil || a < min || b > max || a > b {
					return nil, fmt.Errorf("区间 %q 非法", piece)
				}
				lo, hi = a, b
			} else {
				v, err := strconv.Atoi(body)
				if err != nil || v < min || v > max {
					return nil, fmt.Errorf("数值 %q 超出范围 %d-%d", piece, min, max)
				}
				lo, hi = v, v
			}
		}
		for v := lo; v <= hi; v += step {
			out = append(out, v)
		}
	}
	return out, nil
}

func (f *cronFields) matches(t time.Time) bool {
	contains := func(set []int, v int) bool {
		for _, x := range set {
			if x == v {
				return true
			}
		}
		return false
	}
	// 日与周同时受限时取并集（cron 惯例：两者都写了非 * 值则任一命中即触发）。
	return contains(f.minutes, t.Minute()) && contains(f.hours, t.Hour()) &&
		contains(f.doms, t.Day()) && contains(f.months, int(t.Month())) &&
		contains(f.dows, int(t.Weekday()))
}

// nextCronRun 计算严格晚于 after 的下一次触发时刻。
// 从下一分钟逐分钟搜索，上限 cronMaxSearchYears 年（覆盖 2 月 29 日）。
func nextCronRun(expr string, after time.Time) (time.Time, error) {
	f, err := parseCronSchedule(expr)
	if err != nil {
		return time.Time{}, err
	}
	candidate := after.Add(time.Minute).Truncate(time.Minute)
	limit := candidate.AddDate(cronMaxSearchYears, 0, 0)
	for !candidate.After(limit) {
		if f.matches(candidate) {
			return candidate, nil
		}
		candidate = candidate.Add(time.Minute)
	}
	return time.Time{}, fmt.Errorf("在 %d 年内找不到匹配时刻（表达式可能永不触发）", cronMaxSearchYears)
}

// describeSchedule 把表达式翻译成中文说明，页面直接展示。
// 只覆盖常用模式，其余回落到原文，避免维护一张大映射表。
func describeSchedule(expr string) string {
	f, err := parseCronSchedule(expr)
	if err != nil {
		return expr
	}
	// full 判断「集合等于该字段的完整取值域」，而不是「连续」——
	// 单值集合（如分钟的 0）连续但不是全集，不能当成 *。
	full := func(set []int, size int) bool { return len(set) == size }
	fullRest := full(f.hours, 24) && full(f.doms, 31) && full(f.months, 12) && full(f.dows, 7)
	at := func() string { return fmt.Sprintf("%02d:00", f.hours[0]) }
	fixedTime := len(f.minutes) == 1 && f.minutes[0] == 0 && len(f.hours) == 1
	// 具体模式必须先于通用判断：0 3 * * * 的日/月/周都是 *，
	// 若先走 fullRest 会误判成「每小时整点」。
	if fixedTime && full(f.doms, 31) && full(f.months, 12) && full(f.dows, 7) {
		return "每天 " + at()
	}
	if fixedTime && full(f.doms, 31) && full(f.months, 12) && len(f.dows) == 1 {
		return "每" + weekName(f.dows[0]) + " " + at()
	}
	if fixedTime && len(f.doms) == 1 && full(f.months, 12) && full(f.dows, 7) {
		return "每月 " + strconv.Itoa(f.doms[0]) + " 日 " + at()
	}
	if fullRest {
		if full(f.minutes, 60) {
			return "每分钟"
		}
		// 每 N 分钟：分钟从 0 起、步长均匀
		if len(f.minutes) > 1 && f.minutes[0] == 0 && uniformStep(f.minutes) {
			return "每 " + strconv.Itoa(f.minutes[1]-f.minutes[0]) + " 分钟"
		}
		return "每小时整点"
	}
	if len(f.minutes) == 1 && f.minutes[0] == 0 && len(f.hours) == 1 && full(f.doms, 31) && full(f.months, 12) && full(f.dows, 7) {
		return "每天 " + fmt.Sprintf("%02d:00", f.hours[0])
	}
	if len(f.minutes) == 1 && f.minutes[0] == 0 && len(f.hours) == 1 && full(f.doms, 31) && full(f.months, 12) && len(f.dows) == 1 {
		return "每" + weekName(f.dows[0]) + " " + fmt.Sprintf("%02d:00", f.hours[0])
	}
	if len(f.minutes) == 1 && f.minutes[0] == 0 && len(f.hours) == 1 && len(f.doms) == 1 && full(f.months, 12) && full(f.dows, 7) {
		return "每月 " + strconv.Itoa(f.doms[0]) + " 日 " + fmt.Sprintf("%02d:00", f.hours[0])
	}
	return expr + "（服务器本地时间）"
}

// uniformStep 判断集合是否为「起点 + 固定步长」的等差序列。
func uniformStep(set []int) bool {
	if len(set) < 2 {
		return false
	}
	step := set[1] - set[0]
	if step <= 0 {
		return false
	}
	for i := 2; i < len(set); i++ {
		if set[i]-set[i-1] != step {
			return false
		}
	}
	return true
}

func weekName(d int) string {
	names := []string{"日", "一", "二", "三", "四", "五", "六"}
	if d >= 0 && d < len(names) {
		return "周" + names[d]
	}
	return ""
}

// ---------- 调度与执行 ----------

// startCronScheduler 启动进程内调度器。受限沙盒无 crond/systemd，调度必须在面板内。
func startCronScheduler() {
	recoverCronTasks()
	go func() {
		ticker := time.NewTicker(cronTickInterval)
		defer ticker.Stop()
		for range ticker.C {
			cronTick(cronNow())
		}
	}()
}

// recoverCronTasks 重启后恢复任务表：启用中的任务重算 NextRunAt，
// 停机期间错过的触发一律不补跑（跳到下一个周期），避免重启雪崩。
func recoverCronTasks() {
	cronMu.Lock()
	defer cronMu.Unlock()
	if !cronTasksLoaded {
		loadCronTasksUnsafe()
	}
	now := cronNow()
	dirty := false
	for i := range cronTasks {
		t := &cronTasks[i]
		if !t.Enabled {
			continue
		}
		next, err := nextCronRun(t.Schedule, now)
		if err != nil {
			log.Printf("[cron] 任务 %s 表达式无法计算下次运行: %v", t.ID, err)
			continue
		}
		if t.NextRunAt == 0 || t.NextRunAt <= now.Unix() {
			t.NextRunAt = next.Unix()
			dirty = true
		}
	}
	if dirty {
		_ = WriteJSON(config.ConfigCron, cronTasks)
	}
}

func loadCronTasksUnsafe() {
	var tasks []models.CronTask
	if err := LoadJSON(config.ConfigCron, &tasks); err != nil {
		tasks = nil
	}
	cronTasks = tasks
	cronTasksLoaded = true
}

// cronTick 触发所有到点任务。手动运行与调度共用 runCronTask 的互斥。
func cronTick(now time.Time) {
	cronMu.Lock()
	var due []models.CronTask
	for i := range cronTasks {
		t := &cronTasks[i]
		if !t.Enabled || t.NextRunAt == 0 || now.Unix() < t.NextRunAt {
			continue
		}
		next, err := nextCronRun(t.Schedule, time.Unix(t.NextRunAt, 0))
		if err != nil {
			next = time.Unix(t.NextRunAt, 0).Add(24 * time.Hour) // 表达式异常时按天重试，避免忙循环
		}
		t.NextRunAt = next.Unix()
		due = append(due, *t)
	}
	if len(due) > 0 {
		if err := WriteJSON(config.ConfigCron, cronTasks); err != nil {
			log.Printf("[cron] 写回任务表失败: %v", err)
		}
	}
	cronMu.Unlock()
	// C1 字节闸：每 60 秒最多扫一次（ReadDir 有成本，不跟 1s tick 同频）；
	// 总量超上限时按最旧任务目录开始删，与每任务份数闸互补。
	if now.Unix()-atomic.LoadInt64(&lastCronBudgetPrune) >= 60 {
		atomic.StoreInt64(&lastCronBudgetPrune, now.Unix())
		if cronLogsTotalBytes() > cronLogMaxTotalBytes {
			cronPruneOverBudget()
		}
	}
	for _, t := range due {
		go runCronTask(t, false)
	}
}

// lastCronBudgetPrune 上次全量字节闸扫描时间（throttle 用）。
var lastCronBudgetPrune int64

// claimCronTask 占住一个任务的执行槽；返回 false 表示已有实例在跑。
func claimCronTask(id string) bool {
	cronMu.Lock()
	defer cronMu.Unlock()
	if cronRunning[id] {
		return false
	}
	cronRunning[id] = true
	return true
}

func releaseCronTask(id string) {
	cronMu.Lock()
	delete(cronRunning, id)
	cronMu.Unlock()
}

// runCronTask 调度器入口：占槽失败（正在执行）则本轮跳过。
func runCronTask(t models.CronTask, manual bool) {
	if !claimCronTask(t.ID) {
		if manual {
			log.Printf("[cron] 任务 %s 手动触发时已有实例在运行，跳过", t.Name)
		}
		return
	}
	executeCronTask(t, manual)
}

// executeCronTask 执行一次任务：bash -c 运行命令，超时杀整组，输出落盘。
// 调用方必须已占住该任务的执行槽。
func executeCronTask(t models.CronTask, manual bool) {
	defer releaseCronTask(t.ID)

	start := cronNow()
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(t.TimeoutSec)*time.Second)
	var buf bytes.Buffer
	cmd := shellCommand(ctx, t.Command)
	// 环境变量注入（T3）：主密钥必须从继承的环境里剥掉再追加密文变量。
	// shellCommand 未设置 cmd.Env，子进程默认继承面板全部环境——不剥离的话
	// LIGHTPANEL_SECRET_KEY 会跟着漏进每个任务进程，等于把钥匙交给任务。
	secretEnv, secretErr := secretEnvForTask()
	cmd.Env = buildTaskEnv(os.Environ(), secretEnv)
	cmd.Stdout = &cronLimitedWriter{w: &buf}
	cmd.Stderr = &cronLimitedWriter{w: &buf}
	err := cmd.Run()
	cancel()

	// 密钥解不开时任务照样跑（不阻断），但必须在输出里留下明确原因，
	// 否则任务会以一个莫名其妙的 "变量未设置" 失败，排查要绕一大圈。
	if secretErr != nil {
		fmt.Fprintf(&buf, "\n[密钥] 变量注入失败，本次未注入任何密钥变量：%v\n", secretErr)
		log.Printf("[cron] 任务 %s 密钥注入失败: %v", t.Name, secretErr)
	}

	exitCode := 0
	status := "成功"
	if err != nil {
		status = "失败"
		if ee, ok := err.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			exitCode = -1
		}
	}
	duration := time.Since(start)

	// 日志脱敏（T3）：日志与元数据是同一份文本的两个副本，
	// 脱敏必须在 buf 上一次完成、再分别落盘，否则 .log 与 .meta.json 会出现
	// "一处打码、一处明文"的不一致——那等于没打码。
	output := redactSecrets(buf.String(), secretValues())

	// 落盘日志（任务目录 + 元数据），然后裁剪到 cronLogKeepRuns 份。
	truncated := writeCronLog(t, start, duration, exitCode, status, output)
	pruneCronLogs(t.ID)
	if truncated {
		log.Printf("[cron] 任务 %s 输出超限已截断", t.Name)
	}

	cronMu.Lock()
	if cur := findCronTask(t.ID); cur != nil {
		cur.LastRunAt = start.Unix()
		cur.LastStatus = status
		cur.LastExit = exitCode
		cur.LastDurSec = duration.Milliseconds() / 1000
		if cur.Enabled {
			if next, nerr := nextCronRun(cur.Schedule, start); nerr == nil {
				cur.NextRunAt = next.Unix()
			}
		}
	}
	saveErr := saveCronTasksLocked()
	cronMu.Unlock()
	if saveErr != nil {
		log.Printf("[cron] 写回任务结果失败: %v", saveErr)
	}
	// 通知（T2）：按任务级规则判断（失败/成功/阈值/冷却），失败不阻断任务本身。
	notifyTaskResult(t, status, exitCode)
	RunHook("cron_done", t.ID)
}

// cronLimitedWriter 封顶单次日志体积，防止刷屏任务吃满磁盘配额。
type cronLimitedWriter struct {
	w       *bytes.Buffer
	stopped bool
}

func (l *cronLimitedWriter) Write(p []byte) (int, error) {
	if l.stopped {
		return len(p), nil
	}
	if l.w.Len()+len(p) > cronMaxLogBytes {
		l.w.WriteString("\n…（输出超过 64KB 已截断）\n")
		l.stopped = true
		return len(p), nil
	}
	return l.w.Write(p)
}

// writeCronLog 把单次执行结果写成 .log（人类可读）与 .meta.json（供 API 读取）两份文件。
// 返回输出是否因超限被截断。
// writeGzipFile 把内容 gzip 后落盘（C1：日志单一压缩存储）。
func writeGzipFile(path string, content []byte) error {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(content); err != nil {
		return err
	}
	if err := zw.Close(); err != nil {
		return err
	}
	return os.WriteFile(path, buf.Bytes(), 0600)
}

// readGzipFile 读并解压 gzip 文件；文件不存在返回错误。
func readGzipFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer zr.Close()
	return io.ReadAll(zr)
}

func writeCronLog(t models.CronTask, start time.Time, duration time.Duration, exitCode int, status, output string) bool {
	dir := filepath.Join(config.CronLogsDir, t.ID)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return false
	}
	name := fmt.Sprintf("run-%d", start.Unix())
	truncated := strings.Contains(output, "已截断")

	// C1 单一压缩存储：正文只落 .log.gz（gzip），meta.json 只存元数据。
	// 旧版同一份内容写两遍（.log 明文 + meta 的 Output 字段），磁盘双倍占用。
	var head strings.Builder
	fmt.Fprintf(&head, "# 定时任务执行日志\n# 任务: %s\n# 开始: %s\n# 结束: %s\n# 耗时: %s\n# 退出码: %d\n# 状态: %s\n---\n",
		t.Name, start.Format("2006-01-02 15:04:05"), cronNow().Format("2006-01-02 15:04:05"),
		formatDuration(duration), exitCode, status)
	body := head.String() + output + "\n"
	if err := writeGzipFile(filepath.Join(dir, name+".log.gz"), []byte(body)); err != nil {
		return truncated
	}
	meta := models.CronRun{
		TaskID: t.ID, TaskName: t.Name, StartedAt: start.Unix(),
		Duration: duration.Milliseconds() / 1000, ExitCode: exitCode, Status: status,
		Truncated: truncated,
	}
	if data, mErr := json.Marshal(meta); mErr == nil {
		_ = os.WriteFile(filepath.Join(dir, name+".meta.json"), data, 0600)
	}
	return truncated
}

// pruneCronLogs 清理任务日志（C1 双闸）：
//   1. 份数闸：每任务保留最近 cronLogKeepRuns 次执行；
//   2. 字节闸：全部任务日志总量超 cronLogMaxTotalBytes 时，从最旧开始删；
//   3. 迁移：旧版明文 .log 见到就压缩成 .log.gz（一次性自愈，不丢数据）。
func pruneCronLogs(taskID string) {
	dir := filepath.Join(config.CronLogsDir, taskID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type run struct {
		base string // run-<unix>（不含扩展名）
		mod  time.Time
	}
	var runs []run
	seen := map[string]bool{}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasSuffix(name, ".meta.json") {
			continue
		}
		info, iErr := e.Info()
		if iErr != nil {
			continue
		}
		base := strings.TrimSuffix(name, ".meta.json")
		runs = append(runs, run{base: base, mod: info.ModTime()})
		seen[base] = true
	}
	// 迁移：旧明文 .log → .log.gz（保留最新一份之外的全部压缩）。
	for _, r := range runs {
		logPath := filepath.Join(dir, r.base+".log")
		gzPath := filepath.Join(dir, r.base+".log.gz")
		if _, sErr := os.Stat(logPath); sErr == nil {
			if _, gErr := os.Stat(gzPath); gErr != nil {
				if data, rErr := os.ReadFile(logPath); rErr == nil {
					_ = writeGzipFile(gzPath, data)
				}
			}
			_ = os.Remove(logPath)
		}
	}
	// 孤儿 .log（无 meta.json 的残留）直接清。
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".log") {
			continue
		}
		base := strings.TrimSuffix(e.Name(), ".log")
		if !seen[base] {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
	if len(runs) <= cronLogKeepRuns {
		return
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].mod.Before(runs[j].mod) })
	for _, r := range runs[:len(runs)-cronLogKeepRuns] {
		_ = os.Remove(filepath.Join(dir, r.base+".meta.json"))
		_ = os.Remove(filepath.Join(dir, r.base+".log.gz"))
		_ = os.Remove(filepath.Join(dir, r.base+".log"))
	}
}

// cronLogsTotalBytes 统计 cron_logs 目录总字节（字节闸用）。
func cronLogsTotalBytes() int64 {
	var total int64
	root := config.CronLogsDir
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	for _, e := range entries {
		if e.IsDir() {
			sub, sErr := os.ReadDir(filepath.Join(root, e.Name()))
			if sErr != nil {
				continue
			}
			for _, f := range sub {
				if info, iErr := f.Info(); iErr == nil {
					total += info.Size()
				}
			}
		}
	}
	return total
}

// cronPruneOverBudget 全量字节闸：总量超上限时按目录 mtime 从旧到新删任务目录。
// 由调度器周期调用（与 pruneCronLogs 的每任务份数闸互补）。
func cronPruneOverBudget() {
	root := config.CronLogsDir
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	type dir struct {
		name string
		mod  time.Time
		size int64
	}
	var dirs []dir
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		info, iErr := e.Info()
		if iErr != nil {
			continue
		}
		var size int64
		sub, sErr := os.ReadDir(filepath.Join(root, e.Name()))
		if sErr == nil {
			for _, f := range sub {
				if fInfo, fErr := f.Info(); fErr == nil {
					size += fInfo.Size()
				}
			}
		}
		dirs = append(dirs, dir{name: e.Name(), mod: info.ModTime(), size: size})
	}
	total := int64(0)
	for _, d := range dirs {
		total += d.size
	}
	if total <= cronLogMaxTotalBytes {
		return
	}
	sort.Slice(dirs, func(i, j int) bool { return dirs[i].mod.Before(dirs[j].mod) })
	for _, d := range dirs {
		if total <= cronLogMaxTotalBytes {
			break
		}
		_ = os.RemoveAll(filepath.Join(root, d.name))
		total -= d.size
	}
}

func formatDuration(d time.Duration) string {
	sec := int(d.Seconds())
	if sec < 60 {
		return fmt.Sprintf("%d 秒", sec)
	}
	return fmt.Sprintf("%d 分 %d 秒", sec/60, sec%60)
}

// ---------- API ----------

type cronTaskView struct {
	models.CronTask
	ScheduleText string `json:"schedule_text"`
	NextRunText  string `json:"next_run_text"`
	LastRunText  string `json:"last_run_text"`
	NextRunPassed bool  `json:"next_run_passed"` // 下次运行时间已过期（调度器未推进），前端据此提示
}

func taskViews(tasks []models.CronTask) []cronTaskView {
	now := cronNow().Unix()
	out := make([]cronTaskView, 0, len(tasks))
	for _, t := range tasks {
		v := cronTaskView{CronTask: t, ScheduleText: describeSchedule(t.Schedule)}
		v.NextRunText = cronFormatTime(t.NextRunAt, "01-02 15:04")
		if t.LastRunAt > 0 {
			v.LastRunText = cronFormatTime(t.LastRunAt, "01-02 15:04") + " · " + t.LastStatus
			if t.LastStatus == "失败" {
				v.LastRunText += "（退出码 " + strconv.Itoa(t.LastExit) + "）"
			}
		} else {
			v.LastRunText = "尚未运行"
		}
		v.NextRunPassed = t.Enabled && t.NextRunAt > 0 && t.NextRunAt < now
		out = append(out, v)
	}
	return out
}

func apiCronList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"tasks":    taskViews(loadCronTasks()),
		"timezone": cronZoneInfoNow(),
		"options":  cronZoneOptions(),
	})
}

// apiCronSetTimezone 切换任务时区：cron 表达式的语义随之改变，
// 所以必须把启用中任务的下次运行时间按新时区全部重算（已错过的时刻不补跑）。
func apiCronSetTimezone(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	zone := strings.TrimSpace(r.Form.Get("timezone"))
	if err := cronSettingsSet(zone); err != nil {
		cronJSONError(w, err)
		return
	}
	now := cronNow()
	cronMu.Lock()
	ensureCronLoadedLocked()
	for i := range cronTasks {
		t := &cronTasks[i]
		if !t.Enabled {
			continue
		}
		if next, nerr := nextCronRun(t.Schedule, now); nerr == nil {
			t.NextRunAt = next.Unix()
		}
	}
	saveErr := saveCronTasksLocked()
	cronMu.Unlock()
	if saveErr != nil {
		log.Printf("[cron] 切换时区后写回任务表失败: %v", saveErr)
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":       true,
		"tasks":    taskViews(loadCronTasks()),
		"timezone": cronZoneInfoNow(),
	})
}

func apiCronPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	schedule := strings.TrimSpace(r.URL.Query().Get("schedule"))
	next, err := nextCronRun(schedule, cronNow())
	reply := map[string]any{"ok": err == nil, "timezone": cronZoneInfoNow()}
	if err != nil {
		reply["error"] = err.Error()
	} else {
		reply["next_run_at"] = next.Unix()
		reply["next_run_text"] = next.Format("01-02 15:04")
		reply["schedule_text"] = describeSchedule(schedule)
	}
	_ = json.NewEncoder(w).Encode(reply)
}

func validateCronTask(name, schedule, command string, timeout int, notifyOn, failNotify int) (models.CronTask, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > cronMaxNameLen {
		return models.CronTask{}, fmt.Errorf("任务名称必须为 1-%d 个字符", cronMaxNameLen)
	}
	if _, err := parseCronSchedule(schedule); err != nil {
		return models.CronTask{}, err
	}
	command = strings.TrimSpace(command)
	if command == "" {
		return models.CronTask{}, fmt.Errorf("执行命令不能为空")
	}
	if len(command) > cronMaxCommandLen {
		return models.CronTask{}, fmt.Errorf("执行命令超过 %d 字节", cronMaxCommandLen)
	}
	if timeout <= 0 {
		timeout = cronDefaultTimeout
	}
	if timeout > cronMaxTimeout {
		return models.CronTask{}, fmt.Errorf("超时上限 %d 秒", cronMaxTimeout)
	}
	if notifyOn < 0 || notifyOn > 3 {
		notifyOn = 0
	}
	if failNotify < 1 {
		failNotify = 1
	}
	if failNotify > 99 {
		failNotify = 99
	}
	// 校验通过就把字段一起带出去：创建与编辑都必须拿到完整内容，
	// 否则"只返回 timeout"会让编辑接口把名称/表达式/命令写成空值（alt.25 修）。
	return models.CronTask{
		Name:       name,
		Schedule:   strings.TrimSpace(schedule),
		Command:    command,
		TimeoutSec: timeout,
		NotifyOn:   notifyOn,
		FailNotify: failNotify,
	}, nil
}

func apiCronCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	base, err := validateCronTask(r.Form.Get("name"), r.Form.Get("schedule"), r.Form.Get("command"),
		atoiDefault(r.Form.Get("timeout_sec"), cronDefaultTimeout),
		atoiDefault(r.Form.Get("notify_on"), 0), atoiDefault(r.Form.Get("fail_notify"), 1))
	if err != nil {
		cronJSONError(w, err)
		return
	}
	cronMu.Lock()
	defer cronMu.Unlock()
	ensureCronLoadedLocked()
	id := generateSessionToken()[:8]
	t := base
	t.ID = id
	now := cronNow().Unix()
	t.CreatedAt, t.UpdatedAt = now, now
	t.Enabled = true
	if next, nerr := nextCronRun(t.Schedule, cronNow()); nerr == nil {
		t.NextRunAt = next.Unix()
	}
	cronTasks = append(cronTasks, t)
	if err := WriteJSON(config.ConfigCron, cronTasks); err != nil {
		cronJSONError(w, fmt.Errorf("保存任务失败: %v", err))
		return
	}
	RunHook("cron_created", id)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "id": id})
}

func apiCronUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	id := strings.TrimSpace(r.Form.Get("id"))
	base, err := validateCronTask(r.Form.Get("name"), r.Form.Get("schedule"), r.Form.Get("command"),
		atoiDefault(r.Form.Get("timeout_sec"), cronDefaultTimeout),
		atoiDefault(r.Form.Get("notify_on"), 0), atoiDefault(r.Form.Get("fail_notify"), 1))
	if err != nil {
		cronJSONError(w, err)
		return
	}
	cronMu.Lock()
	defer cronMu.Unlock()
	ensureCronLoadedLocked()
	t := findCronTask(id)
	if t == nil {
		cronJSONError(w, fmt.Errorf("任务不存在"))
		return
	}
	if cronRunning[id] {
		cronJSONError(w, fmt.Errorf("任务正在执行中，请稍后再修改"))
		return
	}
	// 只覆盖用户可编辑字段；启用状态、运行历史、创建时间必须原样保留，
	// 否则"编辑一次"就等于把任务重置成新建状态（alt.25 修：曾把名称/命令写成空值）。
	// 通知规则（notify_on/fail_notify）属用户可编辑的业务配置，一并覆盖。
	t.Name, t.Schedule, t.Command, t.TimeoutSec = base.Name, base.Schedule, base.Command, base.TimeoutSec
	t.NotifyOn, t.FailNotify = base.NotifyOn, base.FailNotify
	t.UpdatedAt = cronNow().Unix()
	if t.Enabled {
		if next, nerr := nextCronRun(t.Schedule, cronNow()); nerr == nil {
			t.NextRunAt = next.Unix()
		} else {
			t.NextRunAt = 0
		}
	} else {
		t.NextRunAt = 0
	}
	if err := WriteJSON(config.ConfigCron, cronTasks); err != nil {
		cronJSONError(w, fmt.Errorf("保存任务失败: %v", err))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func apiCronToggle(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	id := strings.TrimSpace(r.Form.Get("id"))
	enabled := r.Form.Get("enabled") == "1"
	cronMu.Lock()
	defer cronMu.Unlock()
	ensureCronLoadedLocked()
	t := findCronTask(id)
	if t == nil {
		cronJSONError(w, fmt.Errorf("任务不存在"))
		return
	}
	t.Enabled = enabled
	t.UpdatedAt = cronNow().Unix()
	if enabled {
		if next, err := nextCronRun(t.Schedule, cronNow()); err == nil {
			t.NextRunAt = next.Unix()
		}
	} else {
		t.NextRunAt = 0
	}
	if err := WriteJSON(config.ConfigCron, cronTasks); err != nil {
		cronJSONError(w, fmt.Errorf("保存任务失败: %v", err))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func apiCronRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	id := strings.TrimSpace(r.Form.Get("id"))
	cronMu.Lock()
	if !cronTasksLoaded {
		loadCronTasksUnsafe()
	}
	t := findCronTask(id)
	running := t != nil && cronRunning[id]
	cronMu.Unlock()
	if t == nil {
		cronJSONError(w, fmt.Errorf("任务不存在"))
		return
	}
	if running {
		cronJSONError(w, fmt.Errorf("任务正在执行中，请稍候"))
		return
	}
	// 先占位再回包：否则第二次请求可能在 executeCronTask 置位前来抢槽。
	if !claimCronTask(id) {
		cronJSONError(w, fmt.Errorf("任务正在执行中，请稍候"))
		return
	}
	run := *t
	go executeCronTask(run, true)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func apiCronDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	_ = r.ParseForm()
	id := strings.TrimSpace(r.Form.Get("id"))
	cronMu.Lock()
	ensureCronLoadedLocked()
	if cronRunning[id] {
		cronMu.Unlock()
		cronJSONError(w, fmt.Errorf("任务正在执行中，无法删除"))
		return
	}
	kept := cronTasks[:0]
	for _, t := range cronTasks {
		if t.ID != id {
			kept = append(kept, t)
		}
	}
	cronTasks = kept
	err := WriteJSON(config.ConfigCron, cronTasks)
	if err == nil {
		_ = os.RemoveAll(filepath.Join(config.CronLogsDir, id))
	}
	cronMu.Unlock()
	if err != nil {
		cronJSONError(w, fmt.Errorf("删除任务失败: %v", err))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func apiCronLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/cron/logs/")
	if id == "" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	dir := filepath.Join(config.CronLogsDir, id)
	cronMu.Lock()
	taskKnown := findCronTask(id) != nil
	cronMu.Unlock()
	if !taskKnown {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]any{"runs": []models.CronRun{}})
		return
	}
	var runs []models.CronRun
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), ".meta.json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			continue
		}
		var run models.CronRun
		if json.Unmarshal(data, &run) != nil {
			continue
		}
		// C1 读取：正文优先 .log.gz（解压），其次旧明文 .log；
		// 都没有时保留 meta 自带的 Output（旧版 meta 自带正文，升级兼容）。
		base := strings.TrimSuffix(e.Name(), ".meta.json")
		if b, gErr := readGzipFile(filepath.Join(dir, base+".log.gz")); gErr == nil {
			run.Output = string(b)
		} else if b, lErr := os.ReadFile(filepath.Join(dir, base+".log")); lErr == nil {
			run.Output = string(b)
		}
		runs = append(runs, run)
	}
	// 最新在前
	for i, j := 0, len(runs)-1; i < j; i, j = i+1, j-1 {
		runs[i], runs[j] = runs[j], runs[i]
	}
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(map[string]any{"runs": runs})
}

func apiCronClearLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	id := strings.TrimPrefix(r.URL.Path, "/api/cron/logs/clear/")
	cronMu.Lock()
	taskKnown := findCronTask(id) != nil
	cronMu.Unlock()
	if !taskKnown {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	_ = os.RemoveAll(filepath.Join(config.CronLogsDir, id))
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func cronJSONError(w http.ResponseWriter, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
}

func atoiDefault(s string, def int) int {
	v, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || v <= 0 {
		return def
	}
	return v
}
