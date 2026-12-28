package main

import (
	"testing"
)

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
	// q/exclude/hash are upstream filters: never re-checked locally.
	if !(Filters{Q: "zzz", Exclude: "alpha", Hash: "nope"}).match(sc) {
		t.Fatal("upstream filters must not kill locally")
	}
	// Entity id filters are upstream too (the Vixen bug): a site_id filter
	// must not be re-checked against the local site name.
	if !(Filters{SiteID: 3372, Site: "Vixen", PerformerID: 95967, TagID: 70, Tag: "Anal"}).match(sc) {
		t.Fatal("entity id filters must not kill locally")
	}
	if (Filters{DurMax: 30}).match(sc) {
		t.Fatal("duration max failed")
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

func TestBuildTPDBParams(t *testing.T) {
	f := Filters{Q: "rocco", Exclude: "vr", Hash: "abc", SiteID: 3372, Site: "Vixen",
		PerformerID: 95967, TagID: 70, Tag: "Anal", Director: "Bob",
		Gender: "Female", DateFrom: "2026-01-01", DateTo: "2026-12-31"}
	v := buildTPDBParams(f, 2)
	want := map[string]string{
		"page": "2", "per_page": "20", "q": "rocco", "exclude": "vr", "hash": "abc",
		"site_id": "3372", "performer_id": "95967", "tags[70]": "Anal",
		"performer_genders[Female]": "Female",
		"date":                      "2026-01-01", "date_operation": ">=",
	}
	for k, w := range want {
		if v.Get(k) != w {
			t.Fatalf("param %s=%q want %q (all %v)", k, v.Get(k), w, v)
		}
	}
	if got := v["directors[]"]; len(got) != 1 || got[0] != "Bob" {
		t.Fatalf("directors[]=%v", got)
	}
	if v.Has("orderBy") {
		t.Fatal("orderBy must not be sent (TPDB default order)")
	}
	// date_to only -> <= upstream
	v2 := buildTPDBParams(Filters{DateTo: "2026-12-31"}, 1)
	if v2.Get("date") != "2026-12-31" || v2.Get("date_operation") != "<=" {
		t.Fatalf("date_to params wrong: %v", v2)
	}
	if genderTitle("TRANSGENDER_FEMALE") != "Transgender Female" ||
		genderTitle("NON_BINARY") != "Non-Binary" || genderTitle("FEMALE") != "Female" {
		t.Fatal("genderTitle wrong")
	}
}

func TestNormTPDBSlugAndDirectors(t *testing.T) {
	sc := normTPDB(map[string]any{
		"id": "x", "slug": "vixen-some-scene", "title": "T",
		"directors": []any{map[string]any{"name": "Bob"}, map[string]any{"name": "Ann"}},
	})
	if sc.Slug != "vixen-some-scene" || sc.Director != "Bob, Ann" {
		t.Fatalf("slug/director wrong: %+v", sc)
	}
}

func TestSPAPaths(t *testing.T) {
	for _, ok := range []string{"/", "/scenes", "/performers", "/performer-sites",
		"/sites", "/tags", "/scenes/some-slug", "/settings", "/settings/source",
		"/settings/download", "/settings/rules", "/settings/system"} {
		if !isSPAPath(ok) {
			t.Fatalf("%s should be an SPA page route", ok)
		}
	}
	for _, no := range []string{"/api/scenes", "/img", "/healthz", "/logo.png", "/movies"} {
		if isSPAPath(no) {
			t.Fatalf("%s must not be an SPA page route", no)
		}
	}
}

func TestNormTPDBDetailFields(t *testing.T) {
	sc := normTPDB(map[string]any{
		"id": "uuid-1", "_id": float64(12039306), "slug": "manyvids-x", "title": "T",
		"date": "2026-12-28", "duration": float64(632), "rating": 4.5,
		"sku": "8097330", "external_id": "ext-9", "created": "2026-12-28 10:00:00",
		"url": "https://example.com/scene",
		"site": map[string]any{"id": float64(3372), "name": "Vixen", "short_name": "vixen",
			"logo": "https://cdn.theporndb.net/logo.png", "favicon": "https://cdn.theporndb.net/fav.png"},
		"background": map[string]any{"large": "https://cdn.theporndb.net/bg.jpg"},
		"image":      "https://origin.example.com/img.jpg",
		"tags":       []any{map[string]any{"id": float64(70), "name": "Anal"}},
		"performers": []any{map[string]any{"name": "Jane", "_id": float64(84060),
			"image": "https://cdn.theporndb.net/jane.jpg",
			"extra": map[string]any{"gender": "Female", "birthday": "1999-06-15"}}},
		"directors": []any{map[string]any{"name": "Bob"}},
		"hashes":    []any{map[string]any{"hash": "abc123"}},
	})
	if sc.NumericID != 12039306 || sc.Rating != 4.5 || sc.Code != "8097330" ||
		sc.ExternalID != "ext-9" || sc.Created == "" || sc.SiteID != 3372 ||
		sc.SiteFavicon == "" || sc.Poster != "https://cdn.theporndb.net/bg.jpg" {
		t.Fatalf("detail fields wrong: %+v", sc)
	}
	if len(sc.TagList) != 1 || sc.TagList[0].ID != 70 || len(sc.Hashes) != 1 ||
		len(sc.Directors) != 1 || sc.Director != "Bob" {
		t.Fatalf("tag/hash/director wrong: %+v", sc)
	}
	if len(sc.PerformerList) != 1 || sc.PerformerList[0].ID != 84060 ||
		sc.PerformerList[0].Age != 27 || sc.PerformerList[0].Image == "" {
		t.Fatalf("performer wrong: %+v", sc.PerformerList)
	}
	if ageAt("2000-12-29", "2026-12-28") != 25 || ageAt("", "2026-12-28") != 0 {
		t.Fatal("ageAt wrong")
	}
}
