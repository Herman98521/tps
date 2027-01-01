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
		"resources.go": {"queueMismatchRedirects(sc, items)", "queueMismatchRedirects(sc, d.Items)"},
		"redirect.go":  {"matchRSSScene(rssEntry{Title: group[0].Name}, group)", "storeMatchedMagnets(sc, rs, label", "recordCollectedScene(sc, label)", `"转投"`, "mismatch_redirects"},
		"main.go":      {"redirectDDL"},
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
