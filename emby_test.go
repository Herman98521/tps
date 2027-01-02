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
	for _, gone := range []string{"✓ Emby 已有", "embybadge", "card.inemby", "embycorner", "noresbadge", "Emby没有", ">无资源</span>", "两处一起显示"} {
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
		!strings.Contains(html, "clip-path:polygon(0 0,100% 0,100% 100%,50% calc(100% - 7px),0 100%)") {
		t.Fatal("Emby bookmark ribbon must hang from the cover top only when Emby has it")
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
