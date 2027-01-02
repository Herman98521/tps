package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestSceneInEmby(t *testing.T) {
	idx := buildEmbyIndex([]embyItem{
		{Name: "Perfect Vixi Spreads Her Legs", Date: "2026-12-28", Studios: []string{"Vixen"}, People: []string{"Vixi Rafi"}},
		{Name: "Hotel Vixen Season 3 Episode 11", Path: "/media/Vixen/Blacked 26 09 25 Gizelle Blanco Hotel Vixen Season 3 Episode 11 2160p.mp4", Date: "2026-09-25"},
		{Name: "Good Time Girl", Date: "2025-01-01", Studios: []string{"Other"}, People: []string{"Someone Else"}},
	})
	// Exact title + date + studio.
	if !sceneInEmby(idx, Scene{Title: "Perfect Vixi Spreads Her Legs", Date: "2026-12-28", Site: "Vixen", Performers: []string{"Vixi Rafi"}}) {
		t.Fatal("exact title/date/studio should be in Emby")
	}
	// File-name form contains title tokens + studio + date.
	if !sceneInEmby(idx, Scene{Title: "Hotel Vixen Season 3 Episode 11", Date: "2026-09-25", Site: "Blacked", Performers: []string{"Gizelle Blanco"}}) {
		t.Fatal("file name form should be in Emby")
	}
	// Same title, different date/studio/performer: not this scene.
	if sceneInEmby(idx, Scene{Title: "Good Time Girl", Date: "2026-06-06", Site: "Vixen", Performers: []string{"Stefania"}}) {
		t.Fatal("same title with conflicting date/studio/performer must not mark")
	}
	// Not in library.
	if sceneInEmby(idx, Scene{Title: "Never Downloaded This", Date: "2026-01-01", Site: "Vixen"}) {
		t.Fatal("absent scene must not mark")
	}
	if sceneInEmby(nil, Scene{Title: "Perfect Vixi Spreads Her Legs"}) {
		t.Fatal("nil index must not mark")
	}
}

// Marking a page must not redo regex tokenising for every
// library item per scene: hay and the studio/people compact
// keys are precomputed once in buildEmbyIndex and only read
// while matching, with the matching semantics unchanged
// (same-title conflict does not mark, file-name form marks,
// studio+date+performer fallback marks).
func TestEmbyIndexPrecomputesHayAndKeys(t *testing.T) {
	raw := []embyItem{
		{Name: "Perfect Vixi Spreads Her Legs", Date: "2026-12-28", Studios: []string{"Vixen"}, People: []string{"Vixi Rafi"}},
		{Name: "Hotel Vixen Season 3 Episode 11", Path: "/media/Vixen/Blacked 26 09 25 Gizelle Blanco Hotel Vixen Season 3 Episode 11 2160p.mp4", Date: "2026-09-25"},
		{Name: "Good Time Girl", Date: "2025-01-01", Studios: []string{"Other"}, People: []string{"Someone Else"}},
		{Name: "Untitled Entry", Date: "2026-03-04", Studios: []string{"Deeper"}, People: []string{"Maitland Ward"}},
	}
	idx := buildEmbyIndex(raw)
	for i, it := range idx.items {
		if want := compactKey(it.Name + " " + fileBaseNoExt(it.Path)); it.hay != want {
			t.Fatalf("item %d hay not precomputed: got %q want %q", i, it.hay, want)
		}
		if it.studioKeys == nil || it.peopleKeys == nil {
			t.Fatalf("item %d studio/people keys not precomputed", i)
		}
		for _, s := range it.Studios {
			if !it.studioKeys[compactKey(s)] {
				t.Fatalf("item %d missing precomputed studio key for %q", i, s)
			}
		}
		for _, p := range it.People {
			if !it.peopleKeys[compactKey(p)] {
				t.Fatalf("item %d missing precomputed people key for %q", i, p)
			}
		}
	}
	if raw[0].hay != "" || raw[0].studioKeys != nil || raw[0].peopleKeys != nil {
		t.Fatal("buildEmbyIndex must not mutate the caller's slice")
	}
	// Semantics unchanged: exact title, file-name form,
	// same-title conflict, and studio+date+performer fallback
	// (title matches nothing, fallback still marks).
	if !sceneInEmby(idx, Scene{Title: "Perfect Vixi Spreads Her Legs", Date: "2026-12-28", Site: "Vixen", Performers: []string{"Vixi Rafi"}}) {
		t.Fatal("exact title/date/studio should still be in Emby")
	}
	if !sceneInEmby(idx, Scene{Title: "Hotel Vixen Season 3 Episode 11", Date: "2026-09-25", Site: "Blacked", Performers: []string{"Gizelle Blanco"}}) {
		t.Fatal("file name form should still be in Emby")
	}
	if sceneInEmby(idx, Scene{Title: "Good Time Girl", Date: "2026-06-06", Site: "Vixen", Performers: []string{"Stefania"}}) {
		t.Fatal("same title with conflicting date/studio/performer must still not mark")
	}
	if !sceneInEmby(idx, Scene{Title: "Something Else Entirely", Date: "2026-03-04", Site: "Deeper", Performers: []string{"Maitland Ward"}}) {
		t.Fatal("studio+date+performer fallback should still mark")
	}
	if sceneInEmby(idx, Scene{Title: "Something Else Entirely", Date: "2026-03-04", Site: "Deeper", Performers: []string{"Nobody Here"}}) {
		t.Fatal("fallback with wrong performer must not mark")
	}
	// The per-scene matching path must not recompute library
	// compact keys: no compactKey over item name/path/studios/
	// people outside buildEmbyIndex.
	eg, err := os.ReadFile("emby.go")
	if err != nil {
		t.Fatal(err)
	}
	src := string(eg)
	start := strings.Index(src, "func sceneInEmby")
	end := strings.Index(src, "// applyEmbyMarks")
	if start < 0 || end < 0 || end <= start {
		t.Fatal("sceneInEmby section not found")
	}
	matchPath := src[start:end]
	for _, banned := range []string{"compactKey(it.Name", "fileBaseNoExt(it.Path)", "compactKey(s)", "it.People", "it.Studios"} {
		if strings.Contains(matchPath, banned) {
			t.Fatalf("matching path must reuse precomputed keys, found %q", banned)
		}
	}
	if !strings.Contains(matchPath, "hay := it.hay") {
		t.Fatal("matching path must read the precomputed hay")
	}
}

func TestEmbySettingsPageWiring(t *testing.T) {
	b, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(b)
	for _, want := range []string{
		"['emby','EMBY']", "emby:[['emby','媒体服务器']]",
		"Emby 服务器地址", "Emby API 密钥", "测试连接",
		"embycheck", "titlerow", "emby_known", "/api/emby/test",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("frontend missing %q", want)
		}
	}
}

// Exactly two marker sets, settings picks one: frosted
// circle check left of the title, or a black-gold bookmark
// ribbon hanging from the cover top; never both on one card.
// Only when Emby has it; absent shows
// nothing, no text, and no-resource shows no badge. Marks
// only after a successful sync (emby_known).
func TestEmbyFourWayCardMarks(t *testing.T) {
	b, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(b)
	for _, want := range []string{
		"(s.emby_known&&s.in_emby)", "embycheck", "embyribbon",
		".embyribbon{position:absolute;top:0;left:14px",
		".titlerow{display:flex;align-items:center;gap:7px",
		".embycheck{flex:none;display:inline-flex",
		"emby_known=!!(d.emby_known||[])[i]",
		"Emby 区分方式（一共两套）", "方式一 · 标题旁圆勾", "方式二 · 黑金书签",
		`body:not([data-emby-marker="ribbon"]) .embyribbon{display:none}`,
		`body[data-emby-marker="ribbon"] .embycheck{display:none}`,
		"pickEmbyMarkerStyle", "emby_marker_style",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("four-way card marks missing %q", want)
		}
	}
	sc, err := os.ReadFile("scenes.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(sc), "`json:\"emby_known,omitempty\"`") {
		t.Fatal("Scene must carry emby_known")
	}
	eg, err := os.ReadFile("emby.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(eg), "items[i].EmbyKnown = true") {
		t.Fatal("applyEmbyMarks must set EmbyKnown only with a synced index")
	}
}

func TestEmbyCornerMarkNotPill(t *testing.T) {
	b, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(b)
	// Two sets only: title-left frosted circle check OR the
	// cover-top black-gold bookmark ribbon. The old green
	// pill, corner text and absent/no-resource labels must
	// not come back.
	for _, gone := range []string{"✓ Emby 已有", "embybadge", "card.inemby", "embycorner", "noresbadge", ">无资源</span>", "两处一起显示"} {
		if strings.Contains(html, gone) {
			t.Fatalf("old Emby pill/frame still present: %q", gone)
		}
	}
	if !strings.Contains(html, ".embycheck{flex:none;display:inline-flex;align-items:center;justify-content:center;width:19px;height:19px;border-radius:50%;background:rgba(10,12,16,.55)") {
		t.Fatal("Emby mark must be the frosted-glass circle check")
	}
	if !strings.Contains(html, `<div class="titlerow">${embyMark}<h3 class="mq"`) {
		t.Fatal("Emby check must sit left of the title")
	}
	if !strings.Contains(html, "embyRibbon=(s.emby_known&&s.in_emby)") ||
		!strings.Contains(html, `class="embyribbon"`) ||
		!strings.Contains(html, "width:11px;height:18px") {
		t.Fatal("Emby bookmark ribbon must hang from the cover top only when Emby has it")
	}
	// Ribbon shrunk to half size (was 22x36, user: 太大了再小一倍).
	if strings.Contains(html, "width:22px;height:36px") ||
		!strings.Contains(html, ".embyribbon svg{width:6px;height:6px}") ||
		!strings.Contains(html, ".scenetable .embyribbon{left:4px;width:8px;height:13px") {
		t.Fatal("Emby ribbon must stay half size (11x18 card, 8x13 table)")
	}
}

// Library selection: only ticked libraries are fetched
// (ParentId per library), empty selection means all, and a
// selection whose libraries vanished errors instead of
// silently marking everything absent.
func TestEmbyLibrarySelection(t *testing.T) {
	all := []embyLibrary{{ID: "1", Name: "欧美"}, {ID: "2", Name: "日韩"}, {ID: "3", Name: "电影"}}
	sel, missing := selectEmbyLibraries(all, nil)
	if len(sel) != 3 || len(missing) != 0 {
		t.Fatal("empty selection must mean all libraries")
	}
	sel, missing = selectEmbyLibraries(all, []string{"2", "9"})
	if len(sel) != 1 || sel[0].Name != "日韩" || len(missing) != 1 {
		t.Fatalf("partial selection wrong: %+v missing %v", sel, missing)
	}
	if got := formatEmbyLibraryIDs([]string{" 2 ", "2", "", "1"}); got != "2,1" {
		t.Fatalf("library ids normalize wrong: %q", got)
	}

	var parents []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/System/Info":
			fmt.Fprint(w, `{"ServerName":"NAS"}`)
		case r.URL.Path == "/Users":
			fmt.Fprint(w, `[{"Id":"u1","Name":"porn"}]`)
		case r.URL.Path == "/Users/u1/Views":
			fmt.Fprint(w, `{"Items":[{"Id":"1","Name":"欧美"},{"Id":"2","Name":"日韩"}]}`)
		case r.URL.Path == "/Users/u1/Items":
			parents = append(parents, r.URL.Query().Get("ParentId"))
			fmt.Fprintf(w, `{"TotalRecordCount":1,"Items":[{"Id":"it-%s","Name":"Scene %s","PremiereDate":"2026-12-28T00:00:00Z"}]}`,
				r.URL.Query().Get("ParentId"), r.URL.Query().Get("ParentId"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cfg := embyConfig{Enabled: true, URL: srv.URL, APIKey: "k", LibraryIDs: []string{"2"}}
	msg, err := embySync(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(parents) != 1 || parents[0] != "2" {
		t.Fatalf("only selected library must be fetched, ParentIds=%v", parents)
	}
	if !strings.Contains(msg, "已选 1/2 个媒体库（日韩）") {
		t.Fatalf("sync summary must name selected libraries: %s", msg)
	}
	if libs := loadEmbyLibraryCatalog(); len(libs) != 2 {
		t.Fatalf("library catalog must persist for checkboxes: %+v", libs)
	}
	cfg.LibraryIDs = []string{"gone"}
	if _, err := embySync(cfg); err == nil || !strings.Contains(err.Error(), "获取媒体库") {
		t.Fatalf("vanished selection must error plainly, got %v", err)
	}
}

func TestEmbyLibrarySelectionWiring(t *testing.T) {
	b, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(b)
	for _, want := range []string{
		"媒体库选择", "获取媒体库", "已选择 ", "embylib",
		"/api/emby/libraries", "emby_library_ids", "loadEmbyLibraries",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("library selection frontend missing %q", want)
		}
	}
}

func TestEmbyMarkerStyleTwoSetsOnly(t *testing.T) {
	if normalizeEmbyMarkerStyle("ribbon") != "ribbon" || normalizeEmbyMarkerStyle("check") != "check" || normalizeEmbyMarkerStyle("both") != "check" || normalizeEmbyMarkerStyle("") != "check" {
		t.Fatal("marker style must be exactly check or ribbon")
	}
}

// Library naming "Studio.YY.MM.DD <Chinese title>" (reported
// 2027-01-02: Emby has Slayed.22.03.08, TPS card Subbing
// 2022-03-08 showed no Emby mark): no English title and no
// performer names in the item name, premiere date may be a
// year-only scrape. Studio+written date must mark when
// exactly one library item fits; same studio another date
// must not; two distinct same-studio same-date items need
// performer/title to tell apart.
func TestSceneInEmbyStudioDateChineseName(t *testing.T) {
	scene := Scene{Title: "Subbing", Date: "2022-03-08", Site: "Slayed",
		Performers: []string{"Aria Valencia", "Vanna Bardot"}}
	idx := buildEmbyIndex([]embyItem{
		{Name: "Slayed.22.03.08 侍奉", Path: "/media/欧美无码/S/Slayed.22.03.08 侍奉.mkv", Date: "2022-01-01"},
		{Name: "MILFY.24.10.09 饥渴女上司", Path: "/media/欧美无码/M/MILFY.24.10.09 饥渴女上司.mkv", Date: "2024-01-01"},
		{Name: "Tushy.20.02.05 品鉴", Path: "/media/欧美无码/T/Tushy.20.02.05 品鉴.mkv"},
	})
	if !sceneInEmby(idx, scene) {
		t.Fatal("Slayed.22.03.08 Chinese-name item must mark Subbing 2022-03-08")
	}
	if sceneInEmby(idx, Scene{Title: "Duet", Date: "2022-03-15", Site: "Slayed",
		Performers: []string{"Anna Claire Clouds", "Khloe Kapri"}}) {
		t.Fatal("same studio, different date must not mark")
	}
	if !sceneInEmby(idx, Scene{Title: "Whatever English Title", Date: "2024-10-09", Site: "MILFY",
		Performers: []string{"Someone", "Else"}}) {
		t.Fatal("MILFY.24.10.09 Chinese-name item must mark by studio+written date")
	}
	// Same film copied into two selected libraries: one
	// distinct item, still marks.
	dup := buildEmbyIndex([]embyItem{
		{Name: "Slayed.22.03.08 侍奉", Path: "/media/欧美无码/S/Slayed.22.03.08 侍奉.mkv"},
		{Name: "Slayed.22.03.08 侍奉", Path: "/media/收藏/Slayed.22.03.08 侍奉.mkv"},
	})
	if !sceneInEmby(dup, scene) {
		t.Fatal("duplicate copies of the same item must still mark")
	}
	// Two distinct same-studio same-date items, no performer
	// or title evidence: do not guess.
	two := buildEmbyIndex([]embyItem{
		{Name: "Slayed.22.03.08 侍奉", Path: "/media/Slayed.22.03.08 侍奉.mkv"},
		{Name: "Slayed.22.03.08 另一部", Path: "/media/Slayed.22.03.08 另一部.mkv"},
	})
	if sceneInEmby(two, scene) {
		t.Fatal("two same-studio same-date items without performer/title must not guess")
	}
	// ...but performer metadata tells them apart.
	twoP := buildEmbyIndex([]embyItem{
		{Name: "Slayed.22.03.08 侍奉", Path: "/media/Slayed.22.03.08 侍奉.mkv",
			People: []string{"Aria Valencia", "Vanna Bardot"}},
		{Name: "Slayed.22.03.08 另一部", Path: "/media/Slayed.22.03.08 另一部.mkv",
			People: []string{"Other One", "Other Two"}},
	})
	if !sceneInEmby(twoP, scene) {
		t.Fatal("performer metadata must tell same-studio same-date items apart")
	}
	// One-word title inside a file name, premiere date exact.
	one := buildEmbyIndex([]embyItem{
		{Name: "Slayed Subbing 2160p", Date: "2022-03-08"},
	})
	if !sceneInEmby(one, scene) {
		t.Fatal("one-word title in file name with exact date must mark")
	}
	oneBad := buildEmbyIndex([]embyItem{
		{Name: "Slayed Subbing 2160p", Date: "2020-01-01", People: []string{"Other One"}},
	})
	if sceneInEmby(oneBad, scene) {
		t.Fatal("one-word title with conflicting date/performer must not mark")
	}
}

// Every page that shows a scene must show the Emby mark:
// list cards (home/performer/studio/tag/search via sceneCard),
// table view, detail page, similar scenes, and the 最近 page
// whose counts refresh patches cards in place. Backend marks
// list/similar/detail/resource-counts; the frontend renders
// the same two marker sets on each surface.
func TestEmbyMarkOnAllPages(t *testing.T) {
	b, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(b)
	for _, want := range []string{
		"function embyMarksHTML(s)", "function patchEmbyCard(card,sc)",
		"const{check:embyMark,ribbon:embyRibbon}=embyMarksHTML(s)",
		// table view: ribbon on thumb, check left of title
		"const em=embyMarksHTML(s);", "${em.ribbon}</td>",
		`<td class="ttitle">${em.check}<a onclick="sceneTableTitleClick`,
		// detail page: ribbon on hero, check left of title
		"const em=embyMarksHTML(s);",
		`onerror="imgErr(this)">${em.ribbon}</div>`,
		`<div class="dtitle"><h2>${em.check}${esc(s.title)}</h2>`,
		// 最近 in-place patch after counts refresh
		"patchEmbyCard(card,sc);",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("Emby mark missing on a page surface: %q", want)
		}
	}
	for _, fn := range []string{"scenes.go", "main.go"} {
		fb, err := os.ReadFile(fn)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(fb), "applyEmbyMarks(") {
			t.Fatalf("%s must apply Emby marks", fn)
		}
	}
}

// Global (cross-page) 资源/Emby filter: the left filter panel
// section scans every page under the other filters; the per-page
// 全选本页 menu stays as-is. Both selects set means both hold.
func TestGlobalResourceEmbyFilter(t *testing.T) {
	hasBoth := Scene{ResourceCount: 3, EmbyKnown: true, InEmby: true}
	hasResOnly := Scene{ResourceCount: 3, EmbyKnown: true}
	embyOnly := Scene{EmbyKnown: true, InEmby: true}
	neither := Scene{EmbyKnown: true}
	unknown := Scene{ResourceCount: 3} // Emby never synced
	cases := []struct {
		f    Filters
		sc   Scene
		want bool
	}{
		{Filters{Resource: "has", Emby: "has"}, hasBoth, true},
		{Filters{Resource: "has", Emby: "has"}, hasResOnly, false},
		{Filters{Resource: "has", Emby: "has"}, embyOnly, false},
		{Filters{Resource: "has"}, hasResOnly, true},
		{Filters{Resource: "none"}, neither, true},
		{Filters{Resource: "none"}, hasBoth, false},
		{Filters{Emby: "has"}, embyOnly, true},
		{Filters{Emby: "none"}, neither, true},
		// Not synced: neither Emby已有 nor Emby没有.
		{Filters{Emby: "has"}, unknown, false},
		{Filters{Emby: "none"}, unknown, false},
		{Filters{}, neither, true},
	}
	for i, c := range cases {
		if got := globalFilterMatch(c.sc, c.f); got != c.want {
			t.Errorf("case %d: globalFilterMatch(%+v, %+v) = %v, want %v", i, c.sc, c.f, got, c.want)
		}
	}
	if globalFilterValue("bogus") != "" || globalFilterValue("has") != "has" {
		t.Fatal("globalFilterValue must only accept has/none")
	}
	// Wiring: panel section, params, NAS scan, phone-direct scan,
	// and the per-page menu retained.
	b, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	for _, want := range []string{
		"fitem('全局筛选'", `id="f_resource"`, `id="f_emby"`,
		"全局筛选：跨所有页，只显示符合的",
		"'resource','emby','favourite','collected'",
		"directScenesGlobal", "全选本页 Emby已有", "全选本页 Emby没有",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	sb, err := os.ReadFile("scenes.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"listScenesGlobal", "scanGlobalMatches", "globalScanCap = 10000", "globalScanWorkers", "sceneListEntryMode(f, p, 100, false, false)"} {
		if !strings.Contains(string(sb), want) {
			t.Errorf("scenes.go missing %q", want)
		}
	}
}

// AVDB-style speed (李总 2027-01-02 23:08: AVDB 已入库一秒不到
// 全加载、几万部量级): marking must be index lookups, and the
// candidate indexes must not miss anything the old full-library
// scan found. Each case below is one the candidate generation
// could plausibly drop.
func TestEmbyIndexCandidatesDoNotMiss(t *testing.T) {
	items := []embyItem{
		// Written date glued to a resolution: hay digit run is
		// 2203081080, longer than the date itself.
		{Name: "Slayed.22.03.08 侍奉", Path: "/m/Slayed.22.03.08.1080p.strm"},
		// One-word title inside a file name.
		{Name: "Vixen 24 05 10 Wildside 2160p", Path: "/m/Vixen.24.05.10.Wildside.strm", Studios: []string{"Vixen"}, People: []string{"Ann A"}},
		// Multi-token title in file name + written full date.
		{Name: "Blacked.2023.03.18.Hotel.Vixen.Episode.11", Path: "/m/x.strm"},
		// Premiere-date-only item (no written date anywhere).
		{Name: "中文名", Path: "/m/中文名.strm", Date: "2022-03-01", Studios: []string{"Slayed"}, People: []string{"Vanessa Sky", "Violet Starr"}},
		// Same studio+date pair: indistinguishable, never guess.
		{Name: "Tushy.20.02.05 甲", Path: "/m/Tushy.20.02.05.甲.strm"},
		{Name: "Tushy.20.02.05 乙", Path: "/m/Tushy.20.02.05.乙.strm"},
	}
	idx := buildEmbyIndex(items)
	cases := []struct {
		sc   Scene
		want bool
	}{
		{Scene{Title: "Subbing", Site: "Slayed", Date: "2022-03-08", Performers: []string{"Aria Valencia", "Vanna Bardot"}}, true},
		{Scene{Title: "Wildside", Site: "Vixen", Date: "2024-05-10", Performers: []string{"Ann A"}}, true},
		{Scene{Title: "Hotel Vixen Episode 11", Site: "Blacked", Date: "2023-03-18"}, true},
		{Scene{Title: "Snaccs", Site: "Slayed", Date: "2022-03-01", Performers: []string{"Vanessa Sky", "Violet Starr"}}, true},
		{Scene{Title: "Whatever", Site: "Tushy", Date: "2020-02-05"}, false},
		{Scene{Title: "Not In Library At All", Site: "Slayed", Date: "2019-01-01"}, false},
	}
	for i, c := range cases {
		if got := sceneInEmby(idx, c.sc); got != c.want {
			t.Errorf("case %d: sceneInEmby(%+v) = %v, want %v", i, c.sc, got, c.want)
		}
	}
	if len(idx.byDate["2022-03-08"]) == 0 || len(idx.byGram) == 0 {
		t.Fatal("byDate/byGram indexes must be built at sync time")
	}
}

// The 23:02 hang: NAS scanned 2000, matched 0, returned a
// warning; the frontend treated empty+warning as failure and
// rescanned over the phone network into TPDB 429s. A finished
// global scan (global_scanned>0) is a success to render, and
// prefetch must never carry global-filter params.
func TestGlobalEmptyResultIsNotFailure(t *testing.T) {
	b, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	src := string(b)
	for _, want := range []string{
		"!(d.global_scanned>0)",
		"if(params.get('resource')||params.get('emby'))continue;",
		"if(params.get('resource')||params.get('emby'))return;",
		"const cap=10000",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if strings.Contains(src, "const cap=2000") {
		t.Error("phone-direct global scan must not keep the 2000 cap")
	}
}
