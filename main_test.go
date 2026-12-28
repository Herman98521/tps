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

func TestImageCacheGuards(t *testing.T) {
	for _, bad := range []string{
		"file:///etc/passwd", "ftp://example.com/a.jpg",
		"http://127.0.0.1/a.jpg", "http://10.10.10.10/a.jpg",
		"http://192.168.1.1/a.jpg", "http://[::1]/a.jpg", "",
	} {
		if _, err := validateImageURL(bad); err == nil {
			t.Fatalf("should reject %q", bad)
		}
	}
	if _, err := validateImageURL("https://8.8.8.8/a.jpg"); err != nil {
		t.Fatalf("public IP rejected: %v", err)
	}
	a := imageCacheName("https://cdn.example.com/x.jpg", "image/jpeg")
	b := imageCacheName("https://cdn.example.com/x.jpg", "image/jpeg")
	if a != b || len(a) < 10 {
		t.Fatalf("cache name not deterministic: %s %s", a, b)
	}
}

func TestResourceCacheTTL(t *testing.T) {
	now := int64(10_000_000)
	if !resourceCacheFresh(3, now-365*24*3600, now) {
		t.Fatal("resource cache should be permanent")
	}
	if !resourceCacheFresh(0, now-365*24*3600, now) {
		t.Fatal("empty resource cache should be permanent too")
	}
}

func TestNormTPDBPerformerGenderAndLogo(t *testing.T) {
	sc := normTPDB(map[string]any{
		"id": "1", "title": "T", "date": "2027-01-27",
		"site": map[string]any{"name": "Evil Angel", "short_name": "EvilAngel", "logo": "https://x/logo.png"},
		"performers": []any{
			map[string]any{"name": "Kelly", "gender": "FEMALE"},
			map[string]any{"name": "Rocco", "gender": "MALE"},
			map[string]any{"name": "NoGender"},
		},
	})
	if sc.SiteLogo != "https://x/logo.png" || len(sc.PerformerList) != 3 ||
		sc.PerformerList[0].Gender != "FEMALE" || sc.PerformerList[1].Gender != "MALE" ||
		sc.PerformerList[2].Gender != "" {
		t.Fatalf("norm wrong: %+v", sc)
	}
}

func TestMergeKeepsTPDBDefaultOrder(t *testing.T) {
	// TPDB default order is not pure date-desc; it must be preserved as-is,
	// with Stash-only scenes appended after, never re-sorted by date.
	tp := []Scene{
		{Source: "tpdb", ID: "1", Title: "First", Date: "2026-12-25"},
		{Source: "tpdb", ID: "2", Title: "Second", Date: "2026-12-27"},
		{Source: "tpdb", ID: "3", Title: "Third", Date: "2026-12-26"},
	}
	st := []Scene{{Source: "stash", ID: "a", Title: "Stash Only", Date: "2026-12-28"}}
	out := mergeScenes(tp, st)
	want := []string{"First", "Second", "Third", "Stash Only"}
	if len(out) != len(want) {
		t.Fatalf("merge len wrong: %+v", out)
	}
	for i, w := range want {
		if out[i].Title != w {
			t.Fatalf("order[%d]=%s want %s (%+v)", i, out[i].Title, w, out)
		}
	}
}
