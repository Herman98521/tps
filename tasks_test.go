package main

import (
	"os"
	"strings"
	"testing"
)

// Header task indicator (2027-01-02 23:51): weakened small
// text beside the logo, task name line + progress line,
// display only. Guards the aggregation wording and the
// non-clickable header wiring.
func TestHeaderTaskIndicator(t *testing.T) {
	// Initial DB incomplete, not running: still shown (the old
	// bottom strip's contract, moved to the header).
	tk := initialDBHeaderTask(initialDBJob{}, 410, false)
	if tk == nil || tk.Name != "初始数据库" ||
		tk.Detail != "410 / 8,441,327 部 · 0.0% · 补齐中" {
		t.Fatalf("initial task = %+v", tk)
	}
	// Running crawl names itself and carries the job message.
	tk = initialDBHeaderTask(initialDBJob{Kind: "crawl", Running: true, Message: "正在拉 2000-12-08 到 2002-07-02，已入库 12530 部"}, 410, false)
	if tk == nil || tk.Name != "初始数据库全量拉取" ||
		!strings.Contains(tk.Detail, "正在拉 2000-12-08 到 2002-07-02") {
		t.Fatalf("crawl task = %+v", tk)
	}
	// Complete and idle: nothing in the header.
	if tk := initialDBHeaderTask(initialDBJob{}, 8441327, true); tk != nil {
		t.Fatalf("ready idle must hide, got %+v", tk)
	}
	if tk := batchHeaderTask(batchSearchStatus{Running: true, Processed: 503, Total: 560, Pending: 57}); tk == nil ||
		tk.Detail != "503 / 560 部 · 90% · 还剩 57 部" {
		t.Fatalf("batch task = %+v", tk)
	}
	if tk := batchHeaderTask(batchSearchStatus{}); tk != nil {
		t.Fatalf("idle batch must hide, got %+v", tk)
	}
	if tk := crawlHeaderTask(crawlProgress{Running: true, Processed: 1200, Partition: "2022-03-08"}); tk == nil ||
		tk.Percent != -1 || !strings.Contains(tk.Detail, "正在爬 2022-03-08") {
		t.Fatalf("crawl task = %+v", tk)
	}
	// Known total shows as done / total, like the initial DB line.
	if tk := crawlHeaderTask(crawlProgress{Running: true, Processed: 1200, TotalScenes: 8441327}); tk == nil ||
		!strings.Contains(tk.Detail, "已处理 1,200 / 8,441,327 部") {
		t.Fatalf("crawl task with total = %+v", tk)
	}
	if tk := sweepHeaderTask(true, 20, 55); tk == nil || tk.Detail != "20 / 55 组 · 36%" {
		t.Fatalf("sweep task = %+v", tk)
	}
	if tk := embyHeaderTask(true, 10920); tk == nil || tk.Name != "Emby 同步" ||
		!strings.Contains(tk.Detail, "已入库 10,920 部") {
		t.Fatalf("emby task = %+v", tk)
	}
	if tk := embyHeaderTask(false, 10920); tk != nil {
		t.Fatalf("idle emby must hide, got %+v", tk)
	}
	if tk := rssHeaderTask(2, 30, 100); tk == nil || tk.Detail != "30 / 100 条 · 30% · 2 个订阅" {
		t.Fatalf("rss task = %+v", tk)
	}

	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`id="headertask"`, "ht-name", "ht-detail", "ht-bar",
		"pointer-events:none", "/api/tasks/status", "pollHeaderTasks",
		".brandrow{flex:none}", ".version{white-space:nowrap}",
		// Long header lines scroll instead of truncating.
		"htmarquee", "ht-scroll", "--ht-shift", "htSetLine",
	} {
		if !strings.Contains(string(html), want) {
			t.Errorf("index.html missing %q", want)
		}
	}
	// Display only: the indicator must not carry a click handler.
	i := strings.Index(string(html), `id="headertask"`)
	if i >= 0 && strings.Contains(string(html)[i:i+200], "onclick") {
		t.Error("headertask must not be clickable")
	}
}
