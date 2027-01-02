package main

import (
	"strings"
	"testing"
)

// User rule 2027-01-02: batch download submits scenes that
// already have resources first (one by one, selection order),
// then searches the no-resource scenes one by one, downloads
// the best found, skips not-found.
func TestBatchDownloadOrder(t *testing.T) {
	items := []Scene{
		{Title: "NoRes1"}, {Title: "Has1"}, {Title: "NoRes2"},
		{Title: "Has2"}, {Title: "NoRes3"},
	}
	var events []string
	deps := batchDownloadDeps{
		cached: func(sc Scene) (resourceResult, bool) {
			if strings.HasPrefix(sc.Title, "Has") {
				return resourceResult{Items: []Resource{{Magnet: "magnet:" + sc.Title}}}, true
			}
			if sc.Title == "NoRes2" { // empty cached row: still phase two
				return resourceResult{}, true
			}
			return resourceResult{}, false
		},
		search: func(sc Scene) resourceResult {
			events = append(events, "search:"+sc.Title)
			if sc.Title == "NoRes3" {
				return resourceResult{Errors: []string{"没找到"}}
			}
			return resourceResult{Items: []Resource{{Magnet: "magnet:" + sc.Title}}}
		},
		download: func(sc Scene, best Resource) map[string]any {
			events = append(events, "download:"+sc.Title)
			return map[string]any{"status": "ok", "title": sc.Title}
		},
	}
	results := runBatchDownload(items, deps)
	want := []string{
		"download:Has1", "download:Has2",
		"search:NoRes1", "download:NoRes1",
		"search:NoRes2", "download:NoRes2",
		"search:NoRes3",
	}
	if strings.Join(events, ",") != strings.Join(want, ",") {
		t.Fatalf("events = %v, want %v", events, want)
	}
	if len(results) != 5 {
		t.Fatalf("results = %d, want 5", len(results))
	}
	last := results[4]
	if last["status"] != "error" || last["title"] != "NoRes3" ||
		!strings.Contains(last["message"].(string), "已跳过") {
		t.Fatalf("not-found result = %v", last)
	}
}
