package main

import (
	"os"
	"strings"
	"testing"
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
		"initialdb-strip",
		"initialDBStripPoll",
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
