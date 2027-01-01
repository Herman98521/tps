package main

import (
	"os"
	"strings"
	"testing"
)

// 最近 page: nav slot formerly Wiki, collected scenes newest
// first; plugin test hits are matched + cached, not test-only.
func TestLatestCollectedPage(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(html)
	for _, want := range []string{
		"['tags','Tags','/tags'],['latest','Latest','/latest']]",
		"'Latest':['最近','Latest','最近']",
		"if(path==='/latest')return latestPage();",
		"function latestPage(){renderTabs('latest')",
		"api('/api/latest?page='+p+'&per_page='+perPage)",
		"sceneCard(sc,i,false)",
		"sc.collect_source",
		"收录</span>",
		"还没有收录记录",
		// Wiki page retained, entry in settings footer
		"if(path==='/wiki')return wikiPage();",
		"navTo('/wiki')",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("frontend missing latest %q", want)
		}
	}
	if strings.Contains(s, "['wiki','Wiki','/wiki']") {
		t.Fatal("Wiki nav item must be gone (replaced by 最近)")
	}
	if !isSPAPath("/latest") || !isSPAPath("/wiki") {
		t.Fatal("/latest and /wiki must both be SPA paths")
	}
	// Backend wiring: table, record points, plugin-test collect.
	for _, f := range []string{"latest.go", "rss.go", "resources.go", "plugins.go", "main.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src := string(b)
		switch f {
		case "latest.go":
			for _, want := range []string{"collected_scenes", "ORDER BY collected_at DESC",
				"backfillCollectedFromRSS", "recordCollectedScene"} {
				if !strings.Contains(src, want) {
					t.Fatalf("latest.go missing %q", want)
				}
			}
		case "rss.go":
			if !strings.Contains(src, `recordCollectedScene(sc, "RSS · "+feed.Name)`) {
				t.Fatal("RSS collection must record into 最近")
			}
		case "resources.go":
			for _, want := range []string{`origin == "manual" || origin == "batch"`,
				`recordCollectedScene(sc, label)`, `"auto"`} {
				if !strings.Contains(src, want) {
					t.Fatalf("resources.go missing %q", want)
				}
			}
		case "plugins.go":
			for _, want := range []string{"matchRSSScene(rssEntry{Title: keyword}, items)",
				"storeMatchedMagnets(sc, matched, source, u)",
				"recordCollectedScene(sc, source)", "collected_scene"} {
				if !strings.Contains(src, want) {
					t.Fatalf("plugins.go missing %q", want)
				}
			}
		case "main.go":
			if !strings.Contains(src, `path == "/api/latest"`) ||
				!strings.Contains(src, "collectedDDL") {
				t.Fatal("main.go missing /api/latest route or collectedDDL")
			}
		}
	}
	// No DB: record is a no-op, list is an empty page.
	recordCollectedScene(Scene{Slug: "x", Title: "X"}, "手动搜索")
	out := latestCollectedScenes(1, 25)
	if out["total"] != 0 || out["last_page"] != 1 {
		t.Fatalf("empty latest page = %v", out)
	}
}
