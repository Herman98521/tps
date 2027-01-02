package main

import (
	"os"
	"strings"
	"testing"
	"time"
)

// 初始数据库（公开、跳过、全量）：瘦身不带私密字段、设置页
// 入口、首次登录拉取/跳过弹窗、本地查表接线都在。
func TestInitialDBPublicSkipFull(t *testing.T) {
	sc := slimScene(Scene{
		Slug: "x", Title: "T", Description: "secret-desc",
		Hash: "abc", Hashes: []string{"abc"}, InEmby: true,
		ResourceCount: 3, Similar: []Scene{{Slug: "y"}},
	})
	if sc.Description != "" || sc.Hash != "" || len(sc.Hashes) != 0 ||
		sc.InEmby || sc.ResourceCount != 0 || len(sc.Similar) != 0 {
		t.Fatalf("slimScene must strip detail/private fields: %+v", sc)
	}
	if sc.Slug != "x" || sc.Title != "T" {
		t.Fatalf("slimScene must keep card fields: %+v", sc)
	}
	names := sortedInitialDBShards(initialDBManifest{Shards: []initialDBShard{
		{Name: "initialdb-002.ndjson.gz"}, {Name: "initialdb-001.ndjson.gz"}}})
	if len(names) != 2 || names[0] != "initialdb-001.ndjson.gz" {
		t.Fatalf("shard ordering: %v", names)
	}
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"['initialdb','初始数据库']",
		"初始数据库（TPDB 全量本地索引）",
		"拉取公开初始数据库",
		"后台全量拉取 TPDB",
		"导出并发布到公开 GitHub",
		"initialdbmodal",
		"跳过，先正常用",
		"initialDBPrompt();",
		"initialdb-bar-fill",
		"initialdb-modal-fill",
		"initialDBPaint",
		"进度常显",
		"索引完整，全局筛选走本地查表",
	} {
		if !strings.Contains(string(html), want) {
			t.Fatalf("frontend missing %q", want)
		}
	}
	src, err := os.ReadFile("initialdb.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"scene_index_emby",
		"initialdb_partitions",
		"manifest.json",
		"SHA256",
		"initialdb_skipped",
		"localListScenesGlobal",
		`"per_page": {"25"}`, // TPDB per_page max 25; 100 = HTTP 422, crawl never starts
	} {
		if !strings.Contains(string(src), want) {
			t.Fatalf("initialdb.go missing %q", want)
		}
	}
	scenes, err := os.ReadFile("scenes.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(scenes), "localListScenesGlobal(page, perPage, f)") {
		t.Fatal("listScenesGlobal must try the local index first")
	}
}

func TestInitialDBCrawlPerPageWithinTPDBMax(t *testing.T) {
	src, err := os.ReadFile("initialdb.go")
	if err != nil {
		t.Fatal(err)
	}
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(html), "initialdb-strip") {
		t.Fatal("bottom initialdb strip must not be always shown (底部不要常显)")
	}
	if strings.Contains(string(src), `"per_page": {"100"}`) {
		t.Fatal("initialdb crawl must not request per_page=100 (TPDB max 25, HTTP 422)")
	}
	sc, err := os.ReadFile("scenecache.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sc), "ADD COLUMN IF NOT EXISTS slug") {
		t.Fatal("scene_cache DDL must add slug column for older installs (sc.slug does not exist)")
	}
}

// 限流 v2（李总 2027-01-03 截图，走代理：每约 23 页撞一次
// 429，日志每条都写间隔放慢到 400ms——20 页就提速太急，
// 来回震荡学不会）：起步 1 秒一次、撞一次降一档
// （1s→1.5s→2s）并记住、连顺 500 页才提一小档、暂停
// 30 秒起、恢复后 2 分钟内再撞翻倍、连顺 10 分钟才
// 清零、Retry-After 是下限、顶部文案写明等多久。
func TestInitialDBRateLimitAdaptive(t *testing.T) {
	c := &initialDBCrawler{}
	if c.effectiveInterval() != time.Second {
		t.Fatalf("start interval = %v, want 1s (起步就慢)", c.effectiveInterval())
	}
	if w := c.onRateLimit(0); w != 30*time.Second {
		t.Fatalf("first 429 pause = %v, want 30s", w)
	}
	if c.effectiveInterval() != 1500*time.Millisecond {
		t.Fatalf("interval after 429 = %v, want 1.5s", c.effectiveInterval())
	}
	// 恢复后 2 分钟内再撞：暂停翻倍，间隔再降一档到 2s。
	if w := c.onRateLimit(0); w != time.Minute {
		t.Fatalf("second 429 within 2m pause = %v, want 1m", w)
	}
	if c.effectiveInterval() != 2*time.Second {
		t.Fatalf("interval after second 429 = %v, want 2s", c.effectiveInterval())
	}
	// 拉顺几页不清零、不提速（旧版 20 页就冲回去撞墙）。
	for i := 0; i < 100; i++ {
		c.onSuccess()
	}
	if c.effectiveInterval() != 2*time.Second || c.pause == 0 {
		t.Fatalf("100 smooth pages must not speed up/clear: interval=%v pause=%v",
			c.effectiveInterval(), c.pause)
	}
	// 连顺 500 页才提一小档 2s→1.5s。
	for i := 0; i < 400; i++ {
		c.onSuccess()
	}
	if c.effectiveInterval() != 1500*time.Millisecond {
		t.Fatalf("interval after 500 ok = %v, want 1.5s", c.effectiveInterval())
	}
	// 连顺 10 分钟才清零暂停档。
	c.smoothSince = time.Now().Add(-11 * time.Minute)
	c.onSuccess()
	if c.pause != 0 {
		t.Fatalf("pause after 10 smooth minutes = %v, want cleared", c.pause)
	}
	if w := c.onRateLimit(0); w != 30*time.Second {
		t.Fatalf("429 after clear pause = %v, want 30s", w)
	}
	// 间隔封顶 2 秒；恢复后连撞暂停翻倍封顶 30 分钟。
	c2 := &initialDBCrawler{interval: 2 * time.Second}
	for i := 0; i < 8; i++ {
		c2.onRateLimit(0)
	}
	if c2.effectiveInterval() != 2*time.Second {
		t.Fatalf("interval cap = %v, want 2s", c2.effectiveInterval())
	}
	if w := c2.onRateLimit(0); w != 30*time.Minute {
		t.Fatalf("pause cap = %v, want 30m", w)
	}
	// Retry-After 比暂停档长就按它等。
	c3 := &initialDBCrawler{}
	if w := c3.onRateLimit(15 * time.Minute); w != 15*time.Minute {
		t.Fatalf("Retry-After floor = %v, want 15m", w)
	}
	if fmtRateLimitWait(90*time.Second) != "2分钟" ||
		fmtRateLimitWait(30*time.Second) != "30秒" ||
		fmtRateLimitWait(time.Minute) != "1分钟" {
		t.Fatal("fmtRateLimitWait 口径不对")
	}
	// 学到的慢速记住：持久化键 + 旧 200ms 设置不许把速度拉回去。
	src, err := os.ReadFile("initialdb.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"initialdb_learned_interval_ms",
		"persistInitialDBInterval",
		"tpdbGateWait",
		"initialDBCrawlActive",
		"c.suppressed++", // 日志降噪合并
	} {
		if !strings.Contains(string(src), want) {
			t.Fatalf("initialdb.go missing %q", want)
		}
	}
	sc, err := os.ReadFile("scenecache.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sc), "initialDBCrawlActive()") {
		t.Fatal("scene-cache scheduler must yield during full crawl")
	}
	// 顶部任务行写明限流暂停等多久，不像卡死。
	task := initialDBHeaderTask(initialDBJob{Kind: "crawl", Running: true,
		Message: "限流暂停中，约8分钟后继续，已入库 12142 部"}, 12142, false)
	if task == nil || !strings.Contains(task.Detail, "限流暂停约8分钟") {
		t.Fatalf("header pause detail = %+v", task)
	}
}
