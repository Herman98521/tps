package main

import (
	"os"
	"strings"
	"testing"
)

// 不匹配资源转投 (user, 2027-01-02): a resource that does not
// match the scene it was found under is matched against other
// scenes by strong combination and cached there; the current
// page keeps showing it mismatch.
func TestMismatchRedirect(t *testing.T) {
	// The reported example parses into site + performers + title
	// even without a date, so candidate search can find the
	// Besties scene.
	id := guessRSSIdentity("Blacked - Emiri Momota, Dolly Orchid - Besties Take Turns Cumming On His BBC 720p")
	if id.Site != "Blacked" {
		t.Fatalf("site guess = %q, want Blacked", id.Site)
	}
	if !strings.Contains(id.Title, "Besties Take Turns Cumming On His BBC") {
		t.Fatalf("title guess = %q, want it to contain the Besties title", id.Title)
	}
	// 720p/1080p of one release group into one candidate search.
	a := redirectGroupKey(Resource{Name: "Blacked - Emiri Momota, Dolly Orchid - Besties Take Turns Cumming On His BBC 720p"})
	b := redirectGroupKey(Resource{Name: "Blacked - Emiri Momota, Dolly Orchid - Besties Take Turns Cumming On His BBC 1080p"})
	if a != b {
		t.Fatalf("group keys differ: %q vs %q", a, b)
	}
	// Hooks: final search build and cache hit both queue the
	// background redirect; storage reuses storeMatchedMagnets
	// (alias cache + background unpack) and 最近 recording.
	for file, wants := range map[string][]string{
		"resources.go":   {"queueMismatchRedirects(sc, items)", "queueMismatchRedirects(sc, d.Items)", "annotateRedirectTargets(d.Items", "annotateRedirectTargets(result.Items", "refreshRedirectAnnotation(run.waitEarly(), sc)", "refreshRedirectAnnotation(result, sc)"},
		"web/index.html": {"✅ 转投成功", "直达匹配场景 →", "redirect_slug", "redirect_pending", "无感刷新", "未匹配列表", "失败列表", "重试所有未匹配", "重试所有失败", "重新匹配", "删除", "rematchOneSweepItem", "deleteOneSweepItem", "数据库不再存此资源", "取消全量转投"},
		"rss.go":         {"origin_link", "原场景：", "lookupRedirectOrigin"},
		"redirect.go":    {"matchRSSScene(rssEntry{Title: group[0].Name}, group)", "storeMatchedMagnets(sc, rs, label", "recordCollectedScene(sc, label)", `"转投"`, "mismatch_redirects", "backfillRedirectRecordsFromCache", "backfill-v1", "resourceHashOf", "refreshRedirectAnnotation", "findRedirectTargetsInSlugCache", "redirectHashSpellings", "sweepRunning", "recordSweepFailure", "redirectSweepFailure"},
		"main.go":        {"redirectDDL", "backfillRedirectRecordsFromCache()"},
	} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(raw), want) {
				t.Errorf("%s missing %q", file, want)
			}
		}
	}
}

// Same title, different scene: an exact title alone must not
// match when the name carries a conflicting performer, site or
// date (user screenshot 2027-01-02: Anilos Stefania "Good Time
// Girl" surfaced on the Helina Dream scene of the same title).
func TestTitleAloneConflictNotMatched(t *testing.T) {
	helina := Scene{Slug: "anilos-good-time-girl-helina", Title: "Good Time Girl",
		Site: "Anilos", SiteShort: "Anilos", Date: "2024-12-29",
		Performers: []string{"Helina Dream"}}
	stefania := Scene{Slug: "anilos-good-time-girl-stefania", Title: "Good Time Girl",
		Site: "Anilos", SiteShort: "Anilos", Date: "2020-11-27",
		Performers: []string{"Stefania"}}
	cases := []struct {
		sc   Scene
		name string
		want string
	}{
		{helina, "Anilos.20.11.27.Stefania.Good.Time.Girl.XXX.1080p", "mismatch"}, // date+performer conflict
		{helina, "Anilos Stefania Good Time Girl XXX 1080p", "mismatch"},          // performer conflict, no date
		{helina, "[OtherSite] Good Time Girl 1080p", "mismatch"},                  // site conflict
		{helina, "Good Time Girl 1080p", "ok"},                                    // title alone, no conflict
		{helina, "Anilos Helina Dream Good Time Girl 1080p", "ok"},                // performer corroborates
		{helina, "Anilos.24.12.29.Stefania.Good.Time.Girl.XXX.1080p", "ok"},       // site+date corroborates
		{stefania, "Anilos.20.11.27.Stefania.Good.Time.Girl.XXX.1080p", "ok"},     // the scene it belongs to
	}
	for _, c := range cases {
		status, reasons := verifyMatch(c.sc, deriveCodes(c.sc), []string{c.name})
		if status != c.want {
			t.Errorf("verifyMatch(%s, %q) = %s %v, want %s", c.sc.Slug, c.name, status, reasons, c.want)
		}
	}
}

// Historical sweep collects every cached mismatch once, by hash,
// skipping imported/uploaded rows whose identity is asserted.
func TestCollectHistoricalMismatches(t *testing.T) {
	h1 := "0123456789abcdef0123456789abcdef01234567"
	h2 := "89abcdef0123456789abcdef0123456789abcdef"
	results := []resourceResult{
		{Items: []Resource{
			{Hash: h1, Name: "Anilos Stefania Good Time Girl", MatchStatus: "mismatch"},
			{Hash: h2, Name: "Matched One", MatchStatus: "ok"},
			{Hash: h2, Name: "Imported", MatchStatus: "mismatch", Imported: true},
		}},
		{Items: []Resource{
			{Hash: strings.ToUpper(h1), Name: "Anilos Stefania Good Time Girl 720p", MatchStatus: "mismatch"},
			{Hash: h2, Name: "Other Mismatch", MatchStatus: "mismatch"},
			{Hash: "bad", Name: "Bad Hash", MatchStatus: "mismatch"},
		}},
	}
	got := collectHistoricalMismatches(results)
	if len(got) != 2 || got[0].Hash != h1 || got[1].Hash != h2 {
		t.Fatalf("collectHistoricalMismatches = %+v, want h1+h2 once each", got)
	}
	raw, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "go sweepHistoricalMismatchRedirects()") {
		t.Fatal("startup does not launch the historical mismatch sweep")
	}
}

func TestRedirectSearchPendingOnce(t *testing.T) {
	files := map[string][]string{
		"redirect.go":     {"redirect_search_pending", "markRedirectSearchPending", "consumeRedirectSearchPending", "pending_at>searched_at", "backfillRedirectSearchPending"},
		"clientdirect.go": {"consumeRedirectSearchPending(sc)"},
		"resources.go":    {"consumeRedirectSearchPending(sc)"},
		"main.go":         {"backfillRedirectSearchPending()"},
	}
	for f, wants := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range wants {
			if !strings.Contains(string(b), w) {
				t.Fatalf("%s missing %s", f, w)
			}
		}
	}
}

func TestRedirectSweepWiring(t *testing.T) {
	raw, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"全量转投", "redirectSweepBtn", "redirectSweepBar", "/api/redirect/sweep", "pollRedirectSweep"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("frontend missing %s", want)
		}
	}
	// 失败列表打开后自动折叠 (user, 2027-01-02): poll must keep
	// the open state + list scroll, and skip redraw when unchanged.
	for _, want := range []string{"redirectSweepOpen", "redirectSweepFailSig", "redirectSweepList-", "sweepListHTML", "cancelRedirectSweep", "redirectSweepCancelBtn", "redirectSweepProgress"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("frontend missing sweep failure open-state %s", want)
		}
	}
	raw, err = os.ReadFile("redirect.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"runRedirectSweep(true, req.Retry)", "redirectSweepHandler", "sweepCancelled", "recordSweepVerdict", "originKeyMatches", "import:slug:"} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("redirect.go missing %s", want)
		}
	}
	// 全量转投成功一个发一个通知 (user, 2027-01-02): the sweep
	// notifies inside the group loop, never aggregates to the end.
	src := string(raw)
	if strings.Contains(src, "notifyAgg") {
		t.Fatal("sweep still aggregates notifications until the end")
	}
	notifyAt := strings.Index(src, "notifyRedirect(sc, origin, storedRes, storedLabel)")
	progressAt := strings.LastIndex(src, "redirectSweepState.Done = doneCount")
	if notifyAt < 0 || progressAt < 0 || notifyAt > progressAt {
		t.Fatal("sweep does not notify immediately per successful group")
	}
	// 全量转投提速 (user, 2027-01-02: 674 组速度太慢): groups
	// match on parallel workers, no fixed per-group sleep, and
	// candidate queries are cached/shared in rss.go.
	for _, want := range []string{"workers := sweepConcurrency()", "jobs := make(chan string)", "storeMu.Lock()"} {
		if !strings.Contains(src, want) {
			t.Fatalf("redirect.go missing parallel sweep %s", want)
		}
	}
	if strings.Contains(src, "time.Sleep(200 * time.Millisecond)") {
		t.Fatal("sweep still sleeps 200ms per group")
	}
	rss, err := os.ReadFile("rss.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(src, "originKeysByHash") || !strings.Contains(src, "resolveOriginScene") || !strings.Contains(src, "deriveCodes(sc)") {
		t.Fatal("sweep origin-scene recovery missing")
	}
	if !strings.Contains(string(rss), "tpdbCandidateChunk") ||
		!strings.Contains(string(rss), "candidateCache") ||
		!strings.Contains(string(rss), "rssEntityCalls") ||
		!strings.Contains(string(rss), "matchLocalSceneCache") ||
		!strings.Contains(string(rss), "60*time.Minute") {
		t.Fatal("candidate/entity cache reuse missing")
	}
}

func TestOriginKeyMatches(t *testing.T) {
	sc := Scene{Slug: "vixen-insatiable-azul", Site: "Vixen", Date: "2024-01-26",
		Title: "Insatiable Azul", Performers: []string{"Azul Hermosa"}}
	for _, suffix := range []string{
		"vixen240126", "vixen20240126", "insatiableazul",
		"vixeninsatiableazul", "azulhermosainsatiableazul",
		"azulhermosavixen20240126", "vixeninsatiableazul",
	} {
		if !originKeyMatches(sc, suffix) {
			t.Fatalf("origin key %q should match", suffix)
		}
	}
	if originKeyMatches(sc, "blacked250801") {
		t.Fatal("unrelated origin key matched")
	}
}

// 未匹配列表每条重新匹配/删除 (user, 2027-01-02): each list
// item carries its hashes and both buttons; delete purges the
// resource from the DB and tombstones the hash so search/RSS/
// redirect never store it again; bulk buttons renamed
// 重试所有未匹配/重试所有失败.
func TestSweepItemRematchDeleteButtons(t *testing.T) {
	raw, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	for _, want := range []string{"重试所有未匹配", "重试所有失败",
		"rematchOneSweepItem", "deleteOneSweepItem", "重新匹配",
		"action:'rematch'", "action:'delete'", "数据库不再存此资源",
		"data-hashes"} {
		if !strings.Contains(html, want) {
			t.Fatalf("frontend missing per-item sweep button %s", want)
		}
	}
	for _, gone := range []string{"重试未匹配的", "重试失败的"} {
		if strings.Contains(html, gone) {
			t.Fatalf("old bulk retry label %s still in frontend", gone)
		}
	}
	raw, err = os.ReadFile("redirect.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	for _, want := range []string{"deleted_resources", "deleteUnmatchedResources",
		"rematchOneSweepItem", "collectResourcesByHash", "filterDeletedResources",
		"array_agg(hash)", "DELETE FROM resource_cache", "preview_backlog"} {
		if !strings.Contains(src, want) {
			t.Fatalf("redirect.go missing per-item rematch/delete %s", want)
		}
	}
	// Deleted hashes are filtered on the search-serve path too,
	// so a re-search cannot store the magnet again.
	raw, err = os.ReadFile("resources.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "items = filterDeletedResources(items)") {
		t.Fatal("search result does not filter deleted resources")
	}
}


// 已转投标签/直达按钮缺失 (user, 2027-01-02, again, phone+
// desktop): the same magnet spelled hex on one page and
// base32 on another never matched its verdict row, and the
// cache backfill only recognised 转投-sourced slug rows, so
// RSS/插件测试-first stores left no tag. Hash identity is now
// canonical hex everywhere, verdict lookup expands both
// spellings, and a missing verdict falls back to slug-cache
// proof on every detail load (no throttle).
func TestRedirectTagHashSpellingsAndCacheProof(t *testing.T) {
	hexHash := "0123456789abcdef0123456789abcdef01234567"
	spellings := hashSpellings(hexHash)
	if len(spellings) != 2 {
		t.Fatalf("spellings = %v, want hex+base32", spellings)
	}
	base32Hash := spellings[1]
	if got := resourceHashOf(Resource{Hash: base32Hash}); got != hexHash {
		t.Fatalf("resourceHashOf(base32) = %q, want %q", got, hexHash)
	}
	if got := resourceHashOf(Resource{Magnet: "magnet:?xt=urn:btih:" + base32Hash}); got != hexHash {
		t.Fatalf("resourceHashOf(magnet base32) = %q, want %q", got, hexHash)
	}
	expanded := redirectHashSpellings([]string{hexHash})
	if len(expanded) != 2 || expanded[0] != hexHash || expanded[1] != base32Hash {
		t.Fatalf("redirectHashSpellings = %v, want both spellings", expanded)
	}
	if redirectCacheProofScore(Resource{Source: "转投 · ThePirateBay"}) <=
		redirectCacheProofScore(Resource{Source: "RSS · pornrips"}) {
		t.Fatal("转投 source must outrank RSS cache proof")
	}
	if redirectCacheProofScore(Resource{Source: "RSS · pornrips"}) == 0 {
		t.Fatal("RSS slug store must count as cache proof")
	}
	raw, err := os.ReadFile("redirect.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"findRedirectTargetsInSlugCache(missHashes, fromSlug)",
		"lower(mr.hash) = ANY($1)",
		"data::text ILIKE ANY($1)",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("redirect.go missing %q", want)
		}
	}
}
