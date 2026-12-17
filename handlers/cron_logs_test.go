package handlers

// C1 日志压缩测试。覆盖：单一压缩存储（.log.gz）、读取接口解压、
// 份数闸、字节闸、旧明文 .log 迁移、旧 meta 自带 Output 的兼容读取。

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"lightpanel/config"
)

// 一次执行后：正文只在 .log.gz，meta.json 不含 Output，读取接口能解压还原。
func TestCronLogCompressedStore(t *testing.T) {
	cronTestEnv(t)
	rec := cronPost(t, apiCronCreate, url.Values{
		"name": {"压缩任务"}, "schedule": {"* * * * *"}, "command": {"echo compress-me"},
	})
	var created struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	rec = cronPost(t, apiCronRun, url.Values{"id": {created.ID}})
	if rec.Code != http.StatusOK {
		t.Fatalf("运行失败: %s", rec.Body.String())
	}
	waitFor(t, 5*time.Second, func() bool {
		tasks := loadCronTasks()
		return len(tasks) == 1 && tasks[0].LastStatus == "成功"
	})

	dir := filepath.Join(config.CronLogsDir, created.ID)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var gzCount, logCount, metaCount int
	for _, e := range entries {
		switch {
		case strings.HasSuffix(e.Name(), ".log.gz"):
			gzCount++
		case strings.HasSuffix(e.Name(), ".log"):
			logCount++
		case strings.HasSuffix(e.Name(), ".meta.json"):
			metaCount++
		}
	}
	if gzCount != 1 || logCount != 0 {
		t.Fatalf("应只有 .log.gz（无明文 .log）：gz=%d log=%d", gzCount, logCount)
	}
	if metaCount != 1 {
		t.Fatalf("meta.json 缺失: %v", entries)
	}
	// meta 不含 Output 字段（单一存储）。
	data, _ := os.ReadFile(filepath.Join(dir, "run-"+itoa(loadCronTasks()[0].LastRunAt)+".meta.json"))
	var meta struct {
		Output string `json:"output"`
	}
	json.Unmarshal(data, &meta)
	if meta.Output != "" {
		t.Fatalf("meta.json 不应含 Output: %s", data)
	}
	// 读取接口解压还原。
	rec = httptest.NewRecorder()
	apiCronLogs(rec, httptest.NewRequest(http.MethodGet, "/api/cron/logs/"+created.ID, nil))
	var logs struct {
		Runs []struct {
			Output string `json:"output"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &logs); err != nil {
		t.Fatal(err)
	}
	if len(logs.Runs) != 1 || !strings.Contains(logs.Runs[0].Output, "compress-me") {
		t.Fatalf("读取接口应返回解压后的输出: %+v", logs.Runs)
	}
}

// 份数闸：超过 cronLogKeepRuns 次执行后，最旧的被删。
func TestCronLogCountPrune(t *testing.T) {
	cronTestEnv(t)
	dir := filepath.Join(config.CronLogsDir, "task-count")
	os.MkdirAll(dir, 0755)
	for i := 0; i < cronLogKeepRuns+5; i++ {
		base := "run-" + itoa(int64(1000000000+i))
		os.WriteFile(filepath.Join(dir, base+".log.gz"), []byte("x"), 0600)
		os.WriteFile(filepath.Join(dir, base+".meta.json"), []byte("{}"), 0600)
	}
	pruneCronLogs("task-count")
	entries, _ := os.ReadDir(dir)
	metaCount := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".meta.json") {
			metaCount++
		}
	}
	if metaCount != cronLogKeepRuns {
		t.Fatalf("应保留 %d 次执行（meta.json 数），得到 %d", cronLogKeepRuns, metaCount)
	}
}

// 字节闸：总量超 cronLogMaxTotalBytes 时，最旧任务目录被删。
func TestCronLogByteBudget(t *testing.T) {
	old := config.CronLogsDir
	config.CronLogsDir = t.TempDir()
	defer func() { config.CronLogsDir = old }()

	// 两个任务目录：旧目录装 40MB，新目录装 1MB → 总量超 32MB 上限。
	oldDir := filepath.Join(config.CronLogsDir, "task-old")
	newDir := filepath.Join(config.CronLogsDir, "task-new")
	for _, d := range []string{oldDir, newDir} {
		os.MkdirAll(d, 0755)
	}
	f, _ := os.Create(filepath.Join(oldDir, "run-1.log.gz"))
	f.Write(make([]byte, 40*1024*1024))
	f.Close()
	os.WriteFile(filepath.Join(oldDir, "run-1.meta.json"), []byte("{}"), 0600)
	f2, _ := os.Create(filepath.Join(newDir, "run-1.log.gz"))
	f2.Write(make([]byte, 1024))
	f2.Close()
	os.WriteFile(filepath.Join(newDir, "run-1.meta.json"), []byte("{}"), 0600)

	// 旧目录 mtime 提前，保证先删它。
	past := time.Now().Add(-2 * time.Hour)
	os.Chtimes(oldDir, past, past)

	cronPruneOverBudget()
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatal("超预算时应删除最旧任务目录")
	}
	if _, err := os.Stat(newDir); err != nil {
		t.Fatal("新任务目录不应被删")
	}
}

// 迁移：旧明文 .log 见到时压缩成 .log.gz（自愈，不丢数据）。
func TestCronLogMigratesLegacyLog(t *testing.T) {
	cronTestEnv(t)
	dir := filepath.Join(config.CronLogsDir, "task-legacy")
	os.MkdirAll(dir, 0755)
	const body = "#!/bin/bash legacy content\n"
	os.WriteFile(filepath.Join(dir, "run-123.log"), []byte(body), 0600)
	os.WriteFile(filepath.Join(dir, "run-123.meta.json"), []byte(`{"task_id":"task-legacy"}`), 0600)

	pruneCronLogs("task-legacy")

	gz, gErr := readGzipFile(filepath.Join(dir, "run-123.log.gz"))
	if gErr != nil {
		t.Fatalf("迁移后应存在 .log.gz: %v", gErr)
	}
	if string(gz) != body {
		t.Fatalf("迁移内容不一致: %q", gz)
	}
	if _, err := os.Stat(filepath.Join(dir, "run-123.log")); !os.IsNotExist(err) {
		t.Fatal("旧明文 .log 应被移除")
	}
}

// 兼容读取：旧版 meta.json 自带 Output（无 .log/.gz）时，接口仍返回输出。
func TestCronLogLegacyMetaFallback(t *testing.T) {
	cronTestEnv(t)
	rec := cronPost(t, apiCronCreate, url.Values{
		"name": {"兼容任务"}, "schedule": {"* * * * *"}, "command": {"true"},
	})
	var created struct {
		ID string `json:"id"`
	}
	json.Unmarshal(rec.Body.Bytes(), &created)

	dir := filepath.Join(config.CronLogsDir, created.ID)
	os.MkdirAll(dir, 0755)
	// 手工构造旧版 meta（带 Output），无 .log/.gz。
	oldMeta := `{"task_id":"` + created.ID + `","task_name":"兼容任务","started_at":1,"output":"legacy-output-visible","truncated":false}`
	os.WriteFile(filepath.Join(dir, "run-1.meta.json"), []byte(oldMeta), 0600)

	rec = httptest.NewRecorder()
	apiCronLogs(rec, httptest.NewRequest(http.MethodGet, "/api/cron/logs/"+created.ID, nil))
	var logs struct {
		Runs []struct {
			Output string `json:"output"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &logs); err != nil {
		t.Fatal(err)
	}
	if len(logs.Runs) != 1 || logs.Runs[0].Output != "legacy-output-visible" {
		t.Fatalf("旧 meta 的 Output 应回退可见: %+v", logs.Runs)
	}
}

// itoa 转 strconv（lint 要求不重复造轮子）。
func itoa(n int64) string { return strconv.FormatInt(n, 10) }
