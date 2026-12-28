package main

import "testing"

func TestMergeTPDBPriority(t *testing.T) {
	tp := []Scene{{Source: "tpdb", ID: "1", Title: "Hot Scene!", Date: "2026-12-28", Site: "Brazzers", SiteShort: "Brazzers"}}
	st := []Scene{
		{Source: "stash", ID: "a", Title: "hot scene", Date: "2026-12-28"},
		{Source: "stash", ID: "b", Title: "Only Stash", Date: "2026-12-27"},
	}
	out := mergeScenes(tp, st)
	if len(out) != 2 || out[0].Source != "tpdb" || out[1].Title != "Only Stash" {
		t.Fatalf("merge wrong: %+v", out)
	}
}

func TestResourceRanking(t *testing.T) {
	items := []Resource{
		{Name: "x 720p"},
		{Name: "x 1080p"},
		{Name: "x 4K"},
		{Name: "x 1080p 中字", SizeBytes: 1},
		{Name: "x 4K 中文字幕"},
		{Name: "x unknown"},
		{Name: "x unknown 中字"},
		{Name: "x 1080p 中字 big", SizeBytes: 99},
	}
	sortResources(items)
	want := []int{0, 1, 2, 2, 3, 4, 5, 6}
	for i, w := range want {
		if items[i].Rank != w {
			t.Fatalf("rank[%d]=%d want %d (%+v)", i, items[i].Rank, w, items)
		}
	}
	if items[2].SizeBytes != 99 {
		t.Fatalf("same tier size desc failed: %+v", items[2])
	}
}

func TestFormatDateDuration(t *testing.T) {
	if formatDate("2026-12-28T10:00:00Z") != "2026.12.28" {
		t.Fatal(formatDate("2026-12-28"))
	}
	if formatDuration(3723) != "01:02:03" {
		t.Fatal(formatDuration(3723))
	}
}

func TestDeriveCodes(t *testing.T) {
	sc := Scene{Title: "Something", Date: "2021-02-01", Site: "Brazzers Exxtra", SiteShort: "BrazzersExxtra"}
	codes := deriveCodes(sc)
	found := false
	for _, c := range codes {
		if c == "BrazzersExxtra.21.02.01" {
			found = true
		}
	}
	if !found {
		t.Fatalf("codes=%v", codes)
	}
}

func TestFilters(t *testing.T) {
	sc := Scene{Title: "Alpha", Date: "2026-01-02", Duration: 3600, Site: "Brazzers",
		Performers: []string{"Jane"}, Tags: []string{"MILF"}, Director: "Bob", Favourite: true}
	if !(Filters{Tag: "milf", DateFrom: "2026-01-01", DurMin: 30, Favourite: "1"}).match(sc) {
		t.Fatal("should match")
	}
	if (Filters{Exclude: "alpha"}).match(sc) {
		t.Fatal("exclude failed")
	}
	if (Filters{Collected: "1"}).match(sc) {
		t.Fatal("collected failed")
	}
}

func TestSanitizeLog(t *testing.T) {
	s := sanitizeLog("GET https://x/?sign=abc123&token=zzz Bearer abc.def")
	if containsFold(s, "abc123") || containsFold(s, "zzz") || containsFold(s, "abc.def") {
		t.Fatalf("not sanitized: %s", s)
	}
}
