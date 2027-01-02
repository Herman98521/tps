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

// 限流（李总日志 429 暂停 1m→2m→4m→8m 越停越久）：拉顺
// 清零暂停档、撞限流间隔翻倍封顶 2 秒、连顺 20 页降一档、
// Retry-After 是下限、暂停文案顶部写明等多久。
func TestInitialDBRateLimitAdaptive(t *testing.T) {
	c := &initialDBCrawler{}
	if w := c.onRateLimit(0); w != time.Minute {
		t.Fatalf("first 429 pause = %v, want 1m", w)
	}
	if c.effectiveInterval() != 400*time.Millisecond {
		t.Fatalf("interval after 429 = %v, want 400ms", c.effectiveInterval())
	}
	// 拉顺一页就清零：下次撞还是停 1 分钟，不累积。
	c.onSuccess()
	if w := c.onRateLimit(0); w != time.Minute {
		t.Fatalf("429 after success pause = %v, want 1m (清零)", w)
	}
	if c.effectiveInterval() != 800*time.Millisecond {
		t.Fatalf("interval after second 429 = %v, want 800ms", c.effectiveInterval())
	}
	// 连顺 20 页降一档，慢慢提速回 200ms。
	for i := 0; i < 20; i++ {
		c.onSuccess()
	}
	if c.effectiveInterval() != 400*time.Millisecond {
		t.Fatalf("interval after 20 ok = %v, want 400ms", c.effectiveInterval())
	}
	for i := 0; i < 40; i++ {
		c.onSuccess()
	}
	if c.effectiveInterval() != 200*time.Millisecond {
		t.Fatalf("interval fully recovered = %v, want 200ms", c.effectiveInterval())
	}
	// 间隔封顶 2 秒；没拉顺连撞暂停翻倍封顶 30 分钟。
	c2 := &initialDBCrawler{}
	for i := 0; i < 6; i++ {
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
	// 顶部任务行写明限流暂停等多久，不像卡死。
	task := initialDBHeaderTask(initialDBJob{Kind: "crawl", Running: true,
		Message: "限流暂停中，约8分钟后继续，已入库 12142 部"}, 12142, false)
	if task == nil || !strings.Contains(task.Detail, "限流暂停约8分钟") {
		t.Fatalf("header pause detail = %+v", task)
	}
}
