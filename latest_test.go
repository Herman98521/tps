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
		// Covers: one batched GraphQL request for the whole
		// page (aliases), posters stored back into snapshots.
		"findScene(id:", "images{url}", "'/graphql'",
		"collected_posters:got", "一次批量请求直连 TPDB 取回整页封面",
		"sc.collect_source",
		// Cover speed: prewarm at boot, counts async after render
		"prewarmTab('latest',0); // 最近 covers ready before first tap",
		"refreshLatestCounts(seq)", "applyKnownSceneMarks(scenes);",
		"收录</span>",
		"还没有收录记录",
		"latestwrap", ".latestwrap .toolbar-bottom{margin-top:auto",
		".latestwrap .toolbar-green{border-top:0;margin-top:0;padding-top:0}", ".err:empty{display:none}",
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
				"backfillCollectedFromRSS", "recordCollectedScene", "collected_backfill_v2", "rss_magnets", "batch_search_items", "resource_cache", "已缓存资源",
				// Complete snapshot at collection time + one-time
				// upgrade rebuild from local cache; no runtime
				// poster repair, no NAS-side TPDB cover pull.
				"rebuildCollectedSnapshotsOnce", "collected_snapshot_v3",
				"updateCollectedSnapshot", "updateCollectedPosters",
				"collectedPoster"} {
				if !strings.Contains(src, want) {
					t.Fatalf("latest.go missing %q", want)
				}
			}
			for _, banned := range []string{"fillCollectedPosters", "repairCollectedPosters", "fetchSceneDetailUpstream"} {
				if strings.Contains(src, banned) {
					t.Fatalf("latest.go must not contain %q (no poster repair / NAS cover pull)", banned)
				}
			}
		case "rss.go":
			if !strings.Contains(src, `recordCollectedScene(sc, "RSS · "+feed.Name)`) {
				t.Fatal("RSS collection must record into 最近")
			}
			if !strings.Contains(src, "lineIdx") {
				t.Fatal("RSS notify lines must dedupe per scene")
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
			// Regression: backfill must run AFTER pool assignment,
			// not inside initDB where pool is still nil (v1 bug:
			// 最近 page stayed empty despite 74 RSS collections).
			if strings.Index(src, "pool = p") > strings.Index(src, "backfillCollectedFromRSS()") {
				t.Fatal("backfillCollectedFromRSS must be called after pool = p")
			}
			if !strings.Contains(src, "rebuildCollectedSnapshotsOnce()") {
				t.Fatal("startup must run the one-time collected snapshot rebuild")
			}
			if strings.Contains(src, "repairCollectedPosters") {
				t.Fatal("no background poster repair (user: 不要用补的)")
			}
		}
	}
	// No DB: record is a no-op, list is an empty page.
	recordCollectedScene(Scene{Slug: "x", Title: "X"}, "手动搜索")
	if b, err := os.ReadFile("scenecache.go"); err != nil ||
		!strings.Contains(string(b), "collected_posters") ||
		!strings.Contains(string(b), "updateCollectedPosters(d.CollectedPosters)") {
		t.Fatal("scenecache.go must accept collected_posters post-back")
	}
	if updateCollectedPosters(nil) != 0 {
		t.Fatal("updateCollectedPosters without DB must be a no-op")
	}
	out := latestCollectedScenes(1, 25)
	if out["total"] != 0 || out["last_page"] != 1 {
		t.Fatalf("empty latest page = %v", out)
	}
}

func TestLatestListNoBlockingCounts(t *testing.T) {
	b, err := os.ReadFile("latest.go")
	if err != nil { t.Fatal(err) }
	src := string(b)
	i := strings.Index(src, "func latestCollectedScenes")
	if i < 0 { t.Fatal("latestCollectedScenes missing") }
	body := src[i:]
	if strings.Contains(body, "applyResourceCounts") || strings.Contains(body, "applyMarks") {
		t.Fatal("最近 list must not block posters on counts/marks")
	}
	if !strings.Contains(body, "slim := Scene{") {
		t.Fatal("最近 list must return slim card payload")
	}
}

func TestPosterLargeURL(t *testing.T) {
	full := "https://cdn.theporndb.net/scene/73/9d/d5/abc/background/01KXN.jpeg"
	want := "https://cdn.theporndb.net/scene/73/9d/d5/abc/background/c/01KXN-large.jpg"
	if got := posterLargeURL(full); got != want {
		t.Fatalf("posterLargeURL(%q)=%q want %q", full, got, want)
	}
	if got := posterLargeURL(want); got != want {
		t.Fatalf("large changed: %q", got)
	}
}

// Scroll smoothness: mass cards must not carry backdrop blur
// (opaque card bg makes it invisible, snow behind forces a
// re-blur every scroll frame); snow clip rects are cached and
// snow is capped ~30fps.
func TestScrollSmoothPerf(t *testing.T) {
	b, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		".card,.bcard{backdrop-filter:none",
		"content-visibility:auto",
		"body.is-scrolling header",
		"function snowClipRects()",
		"ts-snowState.last<33",
		"Math.min(640,Math.max(180,w*h/1600))",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("frontend missing scroll perf %q", want)
		}
	}
	if strings.Contains(s, "Math.min(1100") {
		t.Fatal("snow flake cap regressed")
	}
}
