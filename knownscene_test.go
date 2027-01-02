package main

import (
	"os"
	"strings"
	"testing"
)

// RSS / plugin-test / redirect collection knows the exact scene
// it matched. Its magnets must be stored under that scene's slug
// key only: under the fuzzy identity aliases (title, site+date,
// performer+title) they also surfaced, marked matched, on other
// scenes sharing the title or the site+date.
func TestKnownSceneSlugPinning(t *testing.T) {
	entry := externalEntry{
		Code: "Vixen.27.01.01", Title: "Besties", Site: "Vixen",
		Date: "2027-01-01", Performers: []string{"Emiri Momota"},
		Magnet:    "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
		Name:      "Vixen.27.01.01.Besties.1080p",
		Source:    "RSS · 示例",
		SceneSlug: "vixen-besties-2027",
	}
	aliases := entryAliases(entry)
	if len(aliases) != 1 || aliases[0] != "import:slug:vixen-besties-2027" {
		t.Fatalf("known-scene aliases = %v, want only the slug key", aliases)
	}
	for _, a := range aliases {
		if strings.Contains(a, "title") || strings.Contains(a, "sitedate") {
			t.Fatalf("known-scene entry leaked fuzzy alias %q", a)
		}
	}
	// Grouping (the store path) keeps the single slug key.
	groups, unmatched, bad, _ := groupExternalEntries([]externalEntry{entry}, "RSS · 示例")
	if unmatched != 0 || bad != 0 || len(groups) != 1 ||
		len(groups[0].aliases) != 1 || groups[0].aliases[0] != "import:slug:vixen-besties-2027" {
		t.Fatalf("groups=%+v unmatched=%d bad=%d", groups, unmatched, bad)
	}
	// The owning scene derives the slug key; a same-title,
	// same-site+date different scene does not.
	own := Scene{Slug: "vixen-besties-2027", Title: "Besties",
		Site: "Vixen", SiteShort: "Vixen", Date: "2027-01-01",
		Performers: []string{"Emiri Momota"}}
	other := Scene{Slug: "vixen-besties-other", Title: "Besties",
		Site: "Vixen", SiteShort: "Vixen", Date: "2027-01-01",
		Performers: []string{"Emiri Momota"}}
	ownKeys := map[string]bool{}
	for _, k := range sceneImportAliases(own, deriveCodes(own)) {
		ownKeys[k] = true
	}
	if !ownKeys["import:slug:vixen-besties-2027"] {
		t.Fatal("owning scene does not derive its slug key")
	}
	for _, k := range sceneImportAliases(other, deriveCodes(other)) {
		if k == "import:slug:vixen-besties-2027" {
			t.Fatal("same-title/same-site+date scene derives the other scene's slug key")
		}
	}
	// External import entries (no SceneSlug) keep fuzzy aliases:
	// identity asserted by the file is unchanged.
	entry.SceneSlug = ""
	foundTitle := false
	for _, a := range entryAliases(entry) {
		if a == "import:title:besties" {
			foundTitle = true
		}
	}
	if !foundTitle {
		t.Fatal("external import lost its title alias")
	}
}

// The one-time migration moves only RSS/redirect items whose
// recorded scene is known; everything else stays in place.
func TestSplitKnownSceneItems(t *testing.T) {
	slugByHash := map[string]string{
		"aaaa": "scene-a",
		"bbbb": "scene-b",
		"cccc": "scene-c",
		"dddd": "scene-d",
	}
	items := []Resource{
		{Hash: "AAAA", Source: "RSS · 示例"},            // moves to scene-a
		{Hash: "bbbb", Source: "转投 · ThePirateBay"},   // moves to scene-b
		{Hash: "cccc", Source: "插件测试 · 示例"},           // no record: stays
		{Hash: "dddd", Source: "外部导入"},                // file identity: stays
		{Hash: "eeee", Source: "RSS · 示例"},            // unrecorded: stays
		{Hash: "aaaa", Sources: []string{"RSS · 示例"}}, // unioned source: moves
	}
	keep, moved := splitKnownSceneItems(items, slugByHash)
	if len(keep) != 3 {
		t.Fatalf("keep = %+v, want 3 items", keep)
	}
	if len(moved["scene-a"]) != 2 || len(moved["scene-b"]) != 1 ||
		len(moved["scene-c"]) != 0 || len(moved["scene-d"]) != 0 {
		t.Fatalf("moved = %+v", moved)
	}
	for _, r := range keep {
		if r.Hash == "AAAA" || r.Hash == "bbbb" {
			t.Fatalf("recorded RSS/redirect item stayed behind: %+v", r)
		}
	}
}

// Theme/mode/festival/snow/nav switches re-render the settings
// page only while actually on it: setTab stays 'system' after
// leaving settings, so an unguarded renderSettings() replaced
// the scene page with settings when the user changed theme or
// closed the snow from the top bar.
func TestSettingsRerenderGuardedByPage(t *testing.T) {
	b, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(b)
	if strings.Contains(html, "if(setTab==='system')renderSettings()") {
		t.Fatal("unguarded settings re-render remains")
	}
	if n := strings.Count(html, "if(window._onSettingsPage&&setTab==='system')renderSettings()"); n != 5 {
		t.Fatalf("guarded settings re-renders = %d, want 5", n)
	}
	// RSS progress polling likewise stops once settings is left,
	// so a refresh finishing later cannot repaint the scene page
	// with the settings records view.
	if !strings.Contains(html, "if(!window._onSettingsPage||setTab!=='rss')return;") {
		t.Fatal("RSS polling is not guarded by the settings page")
	}
}
