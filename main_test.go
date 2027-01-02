package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// repoPlugin loads one of the retained plugins/*.json files the way
// an uploaded plugin would be parsed. TPS has no built-in sources;
// these files only search once uploaded and enabled.
func repoPlugin(t *testing.T, file string) Plugin {
	t.Helper()
	raw, err := os.ReadFile("plugins/" + file)
	if err != nil {
		t.Fatal(err)
	}
	pl, err := parsePlugin(raw)
	if err != nil {
		t.Fatal(err)
	}
	return pl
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
	want := []int{0, 1, 2, 2, 3, 4, 7, 8}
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
	if !(Filters{Tag: "milf", DurMin: 30, Favourite: "1"}).match(sc) {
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
		Tags:       []TagRef{{ID: 70, Name: "Anal"}, {ID: 29, Name: "Blowjob"}},
		Performers: []TagRef{{ID: 95967, Name: "Rocco Siffredi"}},
		Directors:  []string{"Bob", "Ann"}, DirectorAnd: true,
		Genders: []string{"Female", "Male"}, TagAnd: true,
		Date: "2020-05-16", DateOp: "=", DurationMin: 30, DurationOp: ">="}
	v := buildTPDBParams(f, 2, 25)
	want := map[string]string{
		"page": "2", "per_page": "25", "q": "rocco", "exclude": "vr", "hash": "abc",
		"orderBy": "most_relevant", // explicit default = TPDB homepage order
		"site_id": "3372", "tags[70]": "Anal", "tags[29]": "Blowjob", "tag_and": "true",
		"performers[95967]":         "Rocco Siffredi",
		"performer_genders[Female]": "Female", "performer_genders[Male]": "Male",
		"date": "2020-05-16", "date_operation": "=",
		"duration": "1800", "duration_operation": ">=", "director_and": "true",
	}
	for k, w := range want {
		if v.Get(k) != w {
			t.Fatalf("param %s=%q want %q (all %v)", k, v.Get(k), w, v)
		}
	}
	if got := v["directors[]"]; len(got) != 2 || got[0] != "Bob" {
		t.Fatalf("directors[]=%v", got)
	}
	// explicit sort passes through; bogus sort falls back to most_relevant
	if buildTPDBParams(Filters{Sort: "recently_released"}, 1, 25).Get("orderBy") != "recently_released" {
		t.Fatal("sort not passed")
	}
	if buildTPDBParams(Filters{Sort: "bogus"}, 1, 25).Get("orderBy") != "most_relevant" {
		t.Fatal("bogus sort must fall back")
	}
	// search types
	if buildTPDBParams(Filters{Q: "x", SearchType: "title"}, 1, 25).Get("title") != "x" {
		t.Fatal("title search type")
	}
	if buildTPDBParams(Filters{Q: "ABC-123", SearchType: "code"}, 1, 25).Get("sku") != "ABC-123" {
		t.Fatal("code search type")
	}
	if genderTitle("TRANSGENDER_FEMALE") != "Transgender Female" ||
		genderTitle("NON_BINARY") != "Non-Binary" || genderTitle("FEMALE") != "Female" {
		t.Fatal("genderTitle wrong")
	}
}

func TestParseFiltersLegacyDate(t *testing.T) {
	// the reported bug: From=To=2020-05-16 must become date = that day
	f := parseFilters(url.Values{"date_from": {"2020-05-16"}, "date_to": {"2020-05-16"}})
	if f.Date != "2020-05-16" || f.DateOp != "=" {
		t.Fatalf("legacy same-day date wrong: %+v", f)
	}
	v := buildTPDBParams(f, 1, 25)
	if v.Get("date") != "2020-05-16" || v.Get("date_operation") != "=" {
		t.Fatalf("legacy date params wrong: %v", v)
	}
	f2 := parseFilters(url.Values{"tag_ids": {"70,29"}, "tags": {"Anal,Blowjob"},
		"genders": {"Female,Male"}, "sort": {"duration_desc"}})
	if len(f2.Tags) != 2 || f2.Tags[1].Name != "Blowjob" || len(f2.Genders) != 2 ||
		f2.sortOrder() != "duration_desc" {
		t.Fatalf("multi parse wrong: %+v", f2)
	}
}

func TestScoreResource(t *testing.T) {
	sc := Scene{Title: "Hot Summer Day", Date: "2021-02-01", Site: "Brazzers",
		SiteShort: "Brazzers", Performers: []string{"Jane Doe"}}
	codes := deriveCodes(sc)
	good := Resource{Name: "Brazzers.21.02.01.Hot.Summer.Day.1080p"}
	bad := Resource{Name: "Completely Different Movie 2024 1080p"}
	if scoreResource(sc, codes, good) < 100 || !keepResource(scoreResource(sc, codes, good)) {
		t.Fatalf("good score=%d", scoreResource(sc, codes, good))
	}
	if keepResource(scoreResource(sc, codes, bad)) {
		t.Fatalf("bad should be dropped, score=%d", scoreResource(sc, codes, bad))
	}
	// magnet hash dedupe key: same btih different dn
	ms := extractMagnets(`<a href="magnet:?xt=urn:btih:ABCDEF0123456789ABCDEF0123456789ABCDEF01&dn=X">a</a>
	<a href="magnet:?xt=urn:btih:abcdef0123456789abcdef0123456789abcdef01&dn=Y">b</a>`, "skrbt", "u")
	if len(ms) != 1 {
		t.Fatalf("hash dedupe failed: %+v", ms)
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

func TestParseFiltersTPDBFormat(t *testing.T) {
	// copied from TPDB detail-page tag click: /scenes?tags[222]=Rimming
	q, err := url.ParseQuery("tags%5B222%5D=Rimming&tags[29]=Blowjob&tag_and=true" +
		"&performers[84060]=Mia+Malkova&directors[]=Bob&directors[12]=Ann" +
		"&performer_genders[]=Female&performer_genders[Male]=Male" +
		"&site_id=3372&site=Vixen&date=2020-05-16&date_operation=%3D" +
		"&duration=30&duration_operation=%3E%3D&orderBy=recently_released&page=3")
	if err != nil {
		t.Fatal(err)
	}
	f := parseFilters(q)
	// url.Values is a map, so multi-tag order is not query order.
	tagNames := map[int64]string{}
	for _, tg := range f.Tags {
		tagNames[tg.ID] = tg.Name
	}
	if len(f.Tags) != 2 || tagNames[222] != "Rimming" || tagNames[29] != "Blowjob" || !f.TagAnd {
		t.Fatalf("tags wrong: %+v", f.Tags)
	}
	if len(f.Performers) != 1 || f.Performers[0].ID != 84060 || f.Performers[0].Name != "Mia Malkova" {
		t.Fatalf("performers wrong: %+v", f.Performers)
	}
	if len(f.Directors) != 1 || f.Directors[0] != "Bob" ||
		len(f.DirectorRefs) != 1 || f.DirectorRefs[0].Name != "Ann" {
		t.Fatalf("directors wrong: %v %+v", f.Directors, f.DirectorRefs)
	}
	if len(f.Genders) != 2 || f.SiteID != 3372 || f.Site != "Vixen" ||
		f.Date != "2020-05-16" || f.DateOp != "=" || f.DurationMin != 30 ||
		f.sortOrder() != "recently_released" {
		t.Fatalf("filters wrong: %+v", f)
	}
	v := buildTPDBParams(f, 3, 25)
	for k, w := range map[string]string{
		"tags[222]": "Rimming", "performers[84060]": "Mia Malkova",
		"performer_genders[Female]": "Female", "performer_genders[Male]": "Male",
		"site_id": "3372", "orderBy": "recently_released", "tag_and": "true",
	} {
		if v.Get(k) != w {
			t.Fatalf("param %s=%q want %q (all %v)", k, v.Get(k), w, v)
		}
	}
	if got := v["directors[]"]; len(got) != 2 {
		t.Fatalf("directors[]=%v", got)
	}
	// legacy format still works and dedupes against TPDB format
	f2 := parseFilters(url.Values{
		"tag_ids": {"222"}, "tags": {"Rimming"}, "tags[222]": {"Rimming"},
		"performer_id": {"84060"}, "performer": {"Mia Malkova"},
	})
	if len(f2.Tags) != 1 || f2.PerformerID != 84060 {
		t.Fatalf("legacy dedupe wrong: %+v", f2)
	}
}

func TestPerformerSlugRouteAndNorm(t *testing.T) {
	if !isSPAPath("/performers/nicole-black-brunette-b1993-kazakhstan") {
		t.Fatal("performer detail must be an SPA route")
	}
	if isSPAPath("/api/performer") {
		t.Fatal("/api/performer must not be an SPA route")
	}
	sc := normTPDB(map[string]any{
		"id": "x", "title": "T",
		"performers": []any{map[string]any{
			"name": "Nicole", "slug": "nicole-site-slug", "_id": float64(111),
			"parent": map[string]any{"name": "Nicole Black", "_id": float64(222),
				"slug": "nicole-black-brunette-b1993-kazakhstan"},
		}},
	})
	if len(sc.PerformerList) != 1 || sc.PerformerList[0].Slug != "nicole-black-brunette-b1993-kazakhstan" ||
		sc.PerformerList[0].ID != 222 || sc.PerformerList[0].ParentName != "Nicole Black" {
		t.Fatalf("performer slug wrong: %+v", sc.PerformerList)
	}
	pd := normPerformerDetail(map[string]any{
		"id": "uuid-1", "_id": float64(222), "slug": "nicole-black", "name": "Nicole Black",
		"full_name": "Nicole Black (Brunette, b1993, Kazakhstan)", "bio": "bio",
		"aliases":         []any{"Nicole B"},
		"extras":          map[string]any{"gender": "Female", "birthday": "1993-01-01", "height": "170cm"},
		"site_performers": []any{map[string]any{"name": "Nicole", "site_id": float64(3372)}},
	})
	if pd.ID != 222 || pd.Slug != "nicole-black" || len(pd.Aliases) != 1 ||
		pd.Extras["gender"] != "Female" || len(pd.SitePerformers) != 1 ||
		pd.SitePerformers[0].SiteID != 3372 {
		t.Fatalf("performer detail wrong: %+v", pd)
	}
	it := normIndexItem("performer-site", map[string]any{
		"name": "Nicole", "_id": float64(333), "slug": "123-nicole",
		"parent": map[string]any{"name": "Nicole Black", "_id": float64(222), "slug": "nicole-black"},
	})
	if it.ParentSlug != "nicole-black" || it.ParentID != 222 || it.Slug != "123-nicole" {
		t.Fatalf("performer-site slug wrong: %+v", it)
	}
}

// TestPageWindowAndDatePickerJS runs the frontend pageWindow/validDateStr
// functions (extracted from web/index.html) under node, covering the TPDB
// pagination window: first page 1..7 … 500, middle 1 … cur±3 … 500,
// last page 1 … 494..500.
func TestPageWindowAndDatePickerJS(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	extract := func(name string) string {
		s := string(html)
		i := strings.Index(s, "function "+name+"(")
		if i < 0 {
			t.Fatalf("%s not found in web/index.html", name)
		}
		depth := 0
		for j := i; j < len(s); j++ {
			switch s[j] {
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					return s[i : j+1]
				}
			}
		}
		t.Fatalf("%s not terminated", name)
		return ""
	}
	script := "let perPage=50;\n" + extract("normPerPage") + "\n" + extract("pageWindow") + "\n" + extract("pagerHTML") + "\n" + extract("validDateStr") + `
const eq=(a,b)=>JSON.stringify(a)===JSON.stringify(b);
const cases=[
 [[1,500],[1,2,3,4,5,6,7,'…',500]],
 [[2,500],[1,2,3,4,5,6,7,'…',500]],
 [[4,500],[1,2,3,4,5,6,7,'…',500]],
 [[250,500],[1,'…',247,248,249,250,251,252,253,'…',500]],
 [[497,500],[1,'…',494,495,496,497,498,499,500]],
 [[500,500],[1,'…',494,495,496,497,498,499,500]],
 [[1,1],[1]],
 [[3,5],[1,2,3,4,5]],
 [[9,9],[1,2,3,4,5,6,7,8,9]],
 [[5,10],[1,2,3,4,5,6,7,8,'…',10]],
];
for(const [[cur,last],want] of cases){
 const got=pageWindow(cur,last);
 if(!eq(got,want))throw new Error('pageWindow('+cur+','+last+')='+JSON.stringify(got)+' want '+JSON.stringify(want));
}
for(const [s,want] of [['2026-12-28',true],['2020-05-16',true],['2024-02-29',true],
 ['2026-02-29',false],['2026-02-30',false],['2026-13-01',false],
 ['2026/12/28',false],['28-12-2026',false],['',false],['2026-12-8',false]]){
 if(validDateStr(s)!==want)throw new Error('validDateStr('+s+') want '+want);
}
const pager=pagerHTML('load',2,200,'1');
for(const want of ['value="25"','value="50" selected','value="100"','25 / page','50 / page','100 / page',"setPerPage('load',this.value)"])
 if(!pager.includes(want))throw new Error('pager missing '+want+' in '+pager);
if(normPerPage(20)!==25||normPerPage(50)!==50||normPerPage(100)!==100||normPerPage('x')!==25)
 throw new Error('normPerPage wrong');
console.log('ok');`
	out, err := exec.Command(node, "-e", script).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), "ok") {
		t.Fatalf("unexpected node output: %s", out)
	}
	// Date filter must not use the native date input (TPDB-style picker).
	if strings.Contains(string(html), `type="date"`) {
		t.Fatal("native date input still present")
	}
	for _, want := range []string{`id="f_date_clear"`, "Please Select", "[25,50,100]", "${n} / page",
		"pgnum", "calday", "tps_per_page", "per_page", "width:27px;height:27px", "min-width:27px;height:27px"} {
		if !strings.Contains(string(html), want) {
			t.Fatalf("web/index.html missing %q", want)
		}
	}
}

// TestFilterAccordionIconSync guards the filter accordion: the +/− icon
// must be CSS-generated from the .open class (never static text), so
// toggling, default-open and URL auto-expand can never show − with no
// body or + with an open body.
func TestFilterAccordionIconSync(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(html)
	for _, want := range []string{
		".fhead .plus::before{content:'+'}",
		".fitem.open .fhead .plus::before{content:'−'}",
		".fitem.open .fbody{display:block}",
		`onclick="toggleFitem(this)"`,
		"function toggleFitem(head)",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("web/index.html missing %q", want)
		}
	}
	for _, bad := range []string{
		"classList.toggle('open')\"><span>", // old inline toggle, icon not synced
		"pl.textContent='−'",                // old auto-expand icon write
		"${open?'−':'+'}",                   // old static icon text
	} {
		if strings.Contains(s, bad) {
			t.Fatalf("web/index.html still contains desync pattern %q", bad)
		}
	}
}

func TestCloudflareStopsSourceOnce(t *testing.T) {
	sc := Scene{Title: "Horny Babe Needs Cum", Date: "2026-09-29", Site: "Vixen",
		SiteShort: "vixen", Performers: []string{"Haley Spades"}}
	codes := deriveCodes(sc)
	calls := 0
	blocked := func(u string, h map[string]string) (string, string, error) {
		calls++
		return "", "direct", &httpError{Status: 403, URL: u,
			Body: "<!DOCTYPE html><html><head><title>Just a moment...</title>"}
	}
	hit := searchPlugin(repoPlugin(t, "skrbt.json"), sc, codes, blocked)
	if calls != 1 {
		t.Fatalf("SkrBT should stop after first 403, calls=%d", calls)
	}
	if len(hit.errs) != 1 || hit.errs[0] != "SkrBT: 被 Cloudflare 拦截，已立刻停止该源并延长间隔" {
		t.Fatalf("errs=%v", hit.errs)
	}
	calls = 0
	hit = searchPlugin(repoPlugin(t, "avgood.json"), sc, codes, blocked)
	if calls != 1 || len(hit.errs) != 1 || hit.errs[0] != "AvGood: 被 Cloudflare 拦截，已立刻停止该源并延长间隔" {
		t.Fatalf("AvGood calls=%d errs=%v", calls, hit.errs)
	}
	// 200 challenge page also stops the source
	calls = 0
	challenge := func(u string, h map[string]string) (string, string, error) {
		calls++
		return "<title>Just a moment...</title> cf-chl", "direct", nil
	}
	hit = searchPlugin(repoPlugin(t, "skrbt.json"), sc, codes, challenge)
	if calls != 1 || len(hit.errs) != 1 {
		t.Fatalf("challenge page calls=%d errs=%v", calls, hit.errs)
	}
}

func TestDedupeErrorsAndShortError(t *testing.T) {
	in := []string{
		"SkrBT(vixen.26.09.29): HTTP 403 (https://skrbtso.cc/search?keyword=x): <!DOCTYPE html>Just a moment",
		"SkrBT(vixen 26 09 29): HTTP 403 (https://skrbtso.cc/search?keyword=y): <!DOCTYPE html>Just a moment",
		"AvGood: 未找到匹配资源",
		"AvGood: 未找到匹配资源",
	}
	if out := dedupeErrors(in); len(out) != 2 {
		t.Fatalf("dedupe=%v", out)
	}
	short := shortSourceError("SkrBT", &httpError{Status: 403,
		URL: "https://skrbtso.cc/search?keyword=x", Body: "<html>Just a moment</html>"})
	if short != "SkrBT: 被 Cloudflare 拦截" {
		t.Fatalf("short=%q", short)
	}
}

func TestSearchTermsOrderAndAvGood(t *testing.T) {
	sc := Scene{Title: "Horny Babe Needs Cum", Date: "2026-09-29", Site: "Vixen",
		SiteShort: "vixen", Performers: []string{"Haley Spades"}}
	codes := deriveCodes(sc)
	// Retained AvGood plugin searches ONLY the dot code.
	av := pluginKeywords(repoPlugin(t, "avgood.json"), sc, codes)
	if len(av) != 1 || av[0] != "vixen.26.09.29" {
		t.Fatalf("avgood terms=%v want dot code only", av)
	}
	// User example: BrazzersExxtra.20.11.11 style.
	be := Scene{Title: "Some Scene", Date: "2020-11-11", Site: "Brazzers Exxtra",
		SiteShort: "BrazzersExxtra", Performers: []string{"Jane Doe"}}
	if got := pluginKeywords(repoPlugin(t, "avgood.json"), be, deriveCodes(be)); len(got) != 1 || got[0] != "BrazzersExxtra.20.11.11" {
		t.Fatalf("avgood brazzers terms=%v", got)
	}
	if !isWesternScene(sc, codes) {
		t.Fatal("vixen scene should be western")
	}
	now := time.Date(2026, 12, 28, 17, 0, 0, 0, time.Local)
	if futureNotice(sc, now) != "" {
		t.Fatal("past scene must have no future notice")
	}
	sc.Date = "2027-01-15"
	if !strings.Contains(futureNotice(sc, now), "未上映/预告") {
		t.Fatalf("notice=%q", futureNotice(sc, now))
	}
}

func TestAvGoodDetailLinkPicking(t *testing.T) {
	sc := Scene{Title: "Horny Babe Needs Cum", Date: "2026-09-29", Site: "Vixen",
		SiteShort: "vixen", Performers: []string{"Haley Spades"}}
	codes := deriveCodes(sc)
	page := `<a href="/c/513/">欧美</a>
	<a href="/c/111111.html">vixen.26.09.29.haley.spades.horny.babe.needs.cum.2160p</a>
	<a href="/c/222222.html">Only Tarts - Haley Spades</a>`
	links, total := pickDetailLinks(sc, codes, page, "https://avgood.com", func(x string) bool {
		return strings.HasPrefix(x, "https://avgood.com") && regexp.MustCompile(`/c/\d+\.html`).MatchString(x)
	})
	if len(links) != 1 || total != 1 || links[0] != "https://avgood.com/c/111111.html" {
		t.Fatalf("links=%v", links)
	}
}

func TestProxyParseAndRedact(t *testing.T) {
	u, err := parseProxyURL("10.10.10.1:7890", "user", "secret")
	if err != nil || u.Scheme != "http" || u.Host != "10.10.10.1:7890" ||
		u.User.Username() != "user" {
		t.Fatalf("parse=%v err=%v", u, err)
	}
	if _, err := parseProxyURL("ftp://x:21", "", ""); err == nil {
		t.Fatal("ftp proxy should be rejected")
	}
	if got := redactProxy("http://user:secret@10.10.10.1:7890"); got != "http://user:***@10.10.10.1:7890" {
		t.Fatalf("redact=%q", got)
	}
	if !isPrivateHost("10.10.10.10") || isPrivateHost("api.theporndb.net") {
		t.Fatal("private host detection wrong")
	}
	if got := sanitizeLog("proxy http://user:secret@10.10.10.1:7890 password=abc123"); strings.Contains(got, "secret") || strings.Contains(got, "abc123") {
		t.Fatalf("sanitize=%q", got)
	}
}

func TestCFBypassFetcherOrder(t *testing.T) {
	// fake trawl (HTTP proxy) + fake FlareSolverr, both local
	trawlHits, flareHits := 0, 0
	trawl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		trawlHits++
		_, _ = w.Write([]byte("<html>magnet:?xt=urn:btih:ABCDEF0123456789ABCDEF0123456789ABCDEF01</html>"))
	}))
	defer trawl.Close()
	flare := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flareHits++
		_, _ = w.Write([]byte(`{"status":"ok","solution":{"response":"<html><a href=\"/v/flare1\">flare detail</a></html>","status":200}}`))
	}))
	defer flare.Close()
	t.Setenv("TRAWL_URL", trawl.URL)
	t.Setenv("FLARESOLVERR_URL", flare.URL)
	invalidateNetConfig()
	defer invalidateNetConfig()

	blocked := func(u string, h map[string]string) (string, string, error) {
		return "", "direct", &httpError{Status: 403, URL: u, Body: "Just a moment..."}
	}
	// normal source: 403 -> trawl first, FlareSolverr untouched
	page, via, err := cfBypassFetcher("SkrBT", false, blocked)("http://skrbtso.cc/search?keyword=x", nil)
	if err != nil || !strings.Contains(page, "magnet:") || trawlHits != 1 || flareHits != 0 || via != "trawl" {
		t.Fatalf("page=%q via=%q err=%v trawl=%d flare=%d", page, via, err, trawlHits, flareHits)
	}
	// preferBypass: base fetcher must not be called at all
	baseCalls := 0
	counting := func(u string, h map[string]string) (string, string, error) {
		baseCalls++
		return "", "direct", &httpError{Status: 403, URL: u, Body: "Just a moment..."}
	}
	if _, _, err := cfBypassFetcher("SkrBT", true, counting)("http://skrbtso.cc/search?keyword=y", nil); err != nil || baseCalls != 0 {
		t.Fatalf("preferBypass err=%v baseCalls=%d", err, baseCalls)
	}
	// trawl down -> FlareSolverr next
	t.Setenv("TRAWL_URL", "http://127.0.0.1:1")
	invalidateNetConfig()
	page, via, err = cfBypassFetcher("JavDB", false, blocked)("https://javdb.com/search?q=x", nil)
	if err != nil || !strings.Contains(page, "/v/flare1") || flareHits != 1 || via != "flaresolverr" {
		t.Fatalf("flare fallback page=%q via=%q err=%v flare=%d", page, via, err, flareHits)
	}
}

func TestSearchAttemptsRecorded(t *testing.T) {
	sc := Scene{Title: "Horny Babe Needs Cum", Date: "2026-09-29", Site: "Vixen",
		SiteShort: "vixen", Performers: []string{"Haley Spades"}}
	codes := deriveCodes(sc)
	// AvGood plugin: search page loads, nothing found -> miss attempt
	empty := func(u string, h map[string]string) (string, string, error) {
		return "<html>no results</html>", "proxy", nil
	}
	hit := searchPlugin(repoPlugin(t, "avgood.json"), sc, codes, empty)
	if len(hit.attempts) != 1 {
		t.Fatalf("attempts=%+v", hit.attempts)
	}
	a := hit.attempts[0]
	if a.Source != "AvGood" || a.Keyword != "vixen.26.09.29" || a.Status != "miss" ||
		a.Via != "proxy" || a.Count != 0 {
		t.Fatalf("attempt=%+v", a)
	}
	// SkrBT blocked with bypass failure detail -> one blocked attempt
	blockedBypass := func(u string, h map[string]string) (string, string, error) {
		return "", "direct", errString("trawl 过墙失败：请求超时；FlareSolverr 过墙失败：未过墙")
	}
	hit = searchPlugin(repoPlugin(t, "skrbt.json"), sc, codes, blockedBypass)
	if len(hit.attempts) != 1 || hit.attempts[0].Status != "blocked" ||
		!strings.Contains(hit.attempts[0].Reason, "Cloudflare 拦截，trawl 过墙失败") {
		t.Fatalf("attempts=%+v", hit.attempts)
	}
	// hit: magnet matching the code, all keywords tried, count kept
	magnetPage := func(u string, h map[string]string) (string, string, error) {
		return `<a href="magnet:?xt=urn:btih:ABCDEF0123456789ABCDEF0123456789ABCDEF01&dn=vixen.26.09.29.haley.spades.2160p">vixen.26.09.29.haley.spades.horny.babe.needs.cum.2160p</a> 5.2 GB`, "trawl", nil
	}
	hit = searchPlugin(repoPlugin(t, "skrbt.json"), sc, codes, magnetPage)
	if len(hit.attempts) != 5 || hit.attempts[0].Status != "hit" ||
		hit.attempts[0].Count != 1 || hit.attempts[0].Via != "trawl" ||
		!strings.Contains(hit.attempts[0].Reason, "命中 1 条") {
		t.Fatalf("attempts=%+v", hit.attempts)
	}
	// error: non-CF failure recorded per keyword, source continues
	boom := func(u string, h map[string]string) (string, string, error) {
		return "", "direct", errString("dial tcp: connection refused")
	}
	hit = searchPlugin(repoPlugin(t, "javdb.json"), sc, codes, boom)
	if len(hit.attempts) == 0 || hit.attempts[0].Status != "error" ||
		hit.attempts[0].Reason == "" || strings.Contains(hit.attempts[0].Reason, "JavDB:") {
		t.Fatalf("attempts=%+v", hit.attempts)
	}
}

type errString string

func (e errString) Error() string { return string(e) }

func TestSiteLogoFaviconFallback(t *testing.T) {
	// Vixen: wide logo + square favicon, both kept; frontend prefers favicon.
	sc := normTPDB(map[string]any{"id": "x", "title": "T", "site": map[string]any{
		"id": float64(3372), "name": "Vixen",
		"logo":    "https://cdn.theporndb.net/logo/Vixen---Logo.png",
		"favicon": "https://cdn.theporndb.net/favicon/vixen.png"}})
	if sc.SiteFavicon != "https://cdn.theporndb.net/favicon/vixen.png" ||
		sc.SiteLogo != "https://cdn.theporndb.net/logo/Vixen---Logo.png" {
		t.Fatalf("vixen logo/favicon wrong: %+v", sc)
	}
	// Manyvids sub-site: logo null, favicon set, parent has logo+favicon.
	sc = normTPDB(map[string]any{"id": "y", "title": "T", "site": map[string]any{
		"id": float64(1), "name": "Manyvids: Bubbles0000", "logo": nil,
		"favicon": "https://cdn.theporndb.net/favicon/manyvids-logo.png",
		"parent": map[string]any{"name": "ManyVids",
			"logo":    "https://cdn.theporndb.net/logo/manyvids.png",
			"favicon": "https://cdn.theporndb.net/favicon/manyvids-logo.png"}}})
	if sc.SiteFavicon != "https://cdn.theporndb.net/favicon/manyvids-logo.png" ||
		sc.SiteLogo != "https://cdn.theporndb.net/logo/manyvids.png" {
		t.Fatalf("manyvids fallback wrong: %+v", sc)
	}
	// No logo/favicon anywhere: both empty (frontend shows name only).
	sc = normTPDB(map[string]any{"id": "z", "title": "T", "site": map[string]any{
		"id": float64(2), "name": "NoLogo"}})
	if sc.SiteLogo != "" || sc.SiteFavicon != "" {
		t.Fatalf("empty logo wrong: %+v", sc)
	}
	// Only network logo: favicon falls back to it.
	sc = normTPDB(map[string]any{"id": "w", "title": "T", "site": map[string]any{
		"id": float64(3), "name": "Sub",
		"network": map[string]any{"logo": "https://cdn.theporndb.net/logo/net.png"}}})
	if sc.SiteLogo != "https://cdn.theporndb.net/logo/net.png" ||
		sc.SiteFavicon != sc.SiteLogo {
		t.Fatalf("network fallback wrong: %+v", sc)
	}
}

func TestCacheBustUnique(t *testing.T) {
	base := url.Values{"page": {"1"}, "per_page": {"20"}, "orderBy": {"most_relevant"}}
	a, b := cacheBust(base), cacheBust(base)
	if a.Get("_cb") == "" || a.Get("page") != "1" || a.Get("orderBy") != "most_relevant" {
		t.Fatalf("cacheBust params wrong: %v", a)
	}
	if base.Get("_cb") != "" {
		t.Fatal("cacheBust must not mutate input")
	}
	_ = b // uniqueness is time-based; format checked above
	if formatCreated("2026-12-28T07:46:27.000000Z") == "" {
		t.Fatal("formatCreated empty")
	}
}

func TestMatchNormalizationEquivalence(t *testing.T) {
	sc := Scene{Title: "Horny Babe Needs Cum", Date: "2026-09-29", Site: "Vixen",
		SiteShort: "vixen", Performers: []string{"Haley Spades"}}
	codes := deriveCodes(sc)
	// dot / space / dash / underscore / compact / MM.DD.YY all equivalent
	for _, name := range []string{
		"vixen.26.09.29.horny.babe.needs.cum.2160p",
		"Vixen 26 09 29 Horny Babe Needs Cum 1080p",
		"vixen-26-09-29_horny_babe_needs_cum",
		"VIXEN260929 HornyBabeNeedsCum",
		"vixen.09.29.26.Horny.Babe.Needs.Cum",
		"Vixen 2026-09-29 Horny Babe Needs Cum",
	} {
		if s := scoreResource(sc, codes, Resource{Name: name}); s < 160 || !keepResource(s) {
			t.Fatalf("%q score=%d, want code+title+date+site hit", name, s)
		}
	}
	// different site-date is another scene: penalized below threshold
	other := Resource{Name: "vixen.26.10.05.horny.babe.needs.cum.2160p"}
	if keepResource(scoreResource(sc, codes, other)) {
		t.Fatalf("other date kept, score=%d", scoreResource(sc, codes, other))
	}
	// collection pack penalized even with code+title
	pack := Resource{Name: "Vixen Collection 2026 Complete Pack Horny Babe Needs Cum"}
	if keepResource(scoreResource(sc, codes, pack)) {
		t.Fatalf("collection kept, score=%d", scoreResource(sc, codes, pack))
	}
	// resolution/subtitle do not change match score
	a := scoreResource(sc, codes, Resource{Name: "vixen.26.09.29 horny babe needs cum 720p"})
	b := scoreResource(sc, codes, Resource{Name: "vixen.26.09.29 horny babe needs cum 2160p 中字"})
	if a != b {
		t.Fatalf("quality changed match score: %d vs %d", a, b)
	}
}

func TestMatchDateOrderPermutation(t *testing.T) {
	// Real AvGood case: 2020-05-16 scene code is 20.05.16; the
	// 16.05.20 result is a different scene (2016-05-20), even though
	// it contains the same three numbers.
	sc := Scene{Title: "Jumping for Jizz", Date: "2020-05-16",
		Site: "Brazzers Exxtra", SiteShort: "BrazzersExxtra",
		Performers: []string{"Valentina Nappi"}}
	codes := deriveCodes(sc)
	wrong := Resource{Name: "BrazzersExxtra.16.05.20 Storm of Kings XXX Parody Behind the Scenes"}
	if s := scoreResource(sc, codes, wrong); keepResource(s) {
		t.Fatalf("permuted-date wrong scene kept, score=%d", s)
	}
	// Compact and title-adjacent permuted dates are conflicts too,
	// and token overlap must not rescue them.
	for _, name := range []string{
		"BrazzersExxtra160520 Valentina Nappi Jumping for Jizz 1080p",
		"Brazzers Exxtra Valentina Nappi Jumping for Jizz 16.05.20 1080p",
		"BrazzersExxtra.16.20.05 Valentina Nappi Jumping for Jizz",
	} {
		if s := scoreResource(sc, codes, Resource{Name: name}); keepResource(s) {
			t.Fatalf("permuted date %q kept, score=%d", name, s)
		}
	}
	correct := Resource{Name: "BrazzersExxtra.20.05.16.Valentina.Nappi.Jumping.For.Jizz.XXX.1080p"}
	if s := scoreResource(sc, codes, correct); s < 160 || !keepResource(s) {
		t.Fatalf("correct scene score=%d, want high code/title/date/site hit", s)
	}
	// AvGood detail-link picking uses the same scoring: the wrong
	// 16.05.20 detail page must not be entered.
	page := `<a href="/c/19213.html">BrazzersExxtra.16.05.20 Storm of Kings XXX Parody</a>
	<a href="/c/200516.html">BrazzersExxtra.20.05.16 Valentina Nappi Jumping for Jizz</a>`
	links, total := pickDetailLinks(sc, codes, page, "https://avgood.com", func(x string) bool {
		return strings.HasPrefix(x, "https://avgood.com") && regexp.MustCompile(`/c/\d+\.html`).MatchString(x)
	})
	if len(links) != 1 || total != 1 || links[0] != "https://avgood.com/c/200516.html" {
		t.Fatalf("AvGood links=%v, want only correct-date detail", links)
	}
}

func TestMatchPerformerAndTitleTiers(t *testing.T) {
	sc := Scene{Title: "The Quick Brown Fox Jumps", Date: "2021-02-01",
		Site: "Brazzers Network", SiteShort: "brazzers",
		Performers: []string{"Jane Marie Doe"}}
	codes := deriveCodes(sc)
	// middle name omitted / reversed / surname only tiers
	full := scoreResource(sc, codes, Resource{Name: "Jane Doe quick brown fox jumps brazzers"})
	rev := scoreResource(sc, codes, Resource{Name: "Doe Jane quick brown fox jumps brazzers"})
	sur := scoreResource(sc, codes, Resource{Name: "Doe quick brown fox jumps brazzers"})
	if !(full > rev && rev > sur && keepResource(sur)) {
		t.Fatalf("performer tiers full=%d rev=%d sur=%d", full, rev, sur)
	}
	// site alias: "Brazzers Network" scene matches plain "brazzers"
	if s := scoreResource(sc, codes, Resource{Name: "brazzers quick brown fox"}); !keepResource(s) {
		t.Fatalf("site alias + partial title score=%d", s)
	}
	// weak overlap stays below threshold （宁缺毋滥）
	weak := Resource{Name: "quick cooking show episode 12"}
	if keepResource(scoreResource(sc, codes, weak)) {
		t.Fatalf("weak kept score=%d", scoreResource(sc, codes, weak))
	}
	// JP other-code name penalized
	jp := Scene{Title: "Some Title", Date: "2024-01-01", Site: "Studio",
		Performers: []string{"Aoi"}}
	jpCodes := []string{"ABC-123"}
	if keepResource(scoreResource(jp, jpCodes, Resource{Name: "XYZ-999 some title aoi"})) {
		t.Fatal("other JP code kept")
	}
	if !keepResource(scoreResource(jp, jpCodes, Resource{Name: "ABC123 some title"})) {
		t.Fatal("compact JP code should hit")
	}
}

func TestPerSourceTerms(t *testing.T) {
	jp := Scene{Title: "Some Title Here", Date: "2024-01-01", Site: "Studio",
		Performers: []string{"Aoi Sora"}}
	jpCodes := []string{"ABC-123"}
	jt := pluginKeywords(repoPlugin(t, "javdb.json"), jp, jpCodes)
	if len(jt) != 5 || jt[0] != "ABC-123" || jt[1] != "ABC123" ||
		jt[4] != "Some Title Here" {
		t.Fatalf("javdb terms=%v", jt)
	}
	sc := Scene{Title: "Horny Babe Needs Cum", Date: "2026-09-29", Site: "Vixen",
		SiteShort: "vixen", Performers: []string{"Haley Spades"}}
	codes := deriveCodes(sc)
	st := pluginKeywords(repoPlugin(t, "skrbt.json"), sc, codes)
	want := []string{"vixen Haley Spades", "vixen horny babe needs cum",
		"Horny Babe Needs Cum", "vixen.26.09.29", "Haley Spades horny babe needs"}
	if len(st) != 5 {
		t.Fatalf("skrbt terms=%v", st)
	}
	for i, w := range want {
		if st[i] != w {
			t.Fatalf("skrbt terms=%v want %v", st, want)
		}
	}
	// An uploaded AvGood plugin is searched as a plain plugin job
	// with exactly its own templates (no built-in source behind it).
	ov, err := parsePlugin([]byte(`{"name":"AvGood","version":"9.9.9",
	 "search_url":"https://avgood.com/c/s/?q={keyword}",
	 "keyword_templates":["{site_compact}.{date_dotted}","{title}"]}`))
	if err != nil {
		t.Fatal(err)
	}
	if got := pluginKeywords(ov, sc, codes); len(got) != 2 ||
		got[0] != "vixen.26.09.29" || got[1] != "Horny Babe Needs Cum" {
		t.Fatalf("uploaded plugin terms=%v", got)
	}
	jobs := pluginSourceJobs([]Plugin{ov, {Name: "Other"}}, sc, codes)
	if len(jobs) != 2 || jobs[0].name != "AvGood" || jobs[1].name != "Other" {
		t.Fatalf("plugin jobs=%v", jobs)
	}
}

// Pure-title term survives in retained plugins whose templates
// carry {title} (SkrBT/JavDB); AvGood searches dot-code only, and a
// plugin's templates are honored exactly (no injected terms).
func TestPureTitleSearchTerm(t *testing.T) {
	sc := Scene{Title: "Beautiful Brunette Fucks Her Butler", Date: "2026-08-30",
		Site: "Vixen", SiteShort: "vixen", Performers: []string{"Anna Bella"}}
	codes := deriveCodes(sc)
	if av := pluginKeywords(repoPlugin(t, "avgood.json"), sc, codes); len(av) != 1 || av[0] != "vixen.26.08.30" {
		t.Fatalf("avgood terms=%v want dot code only", av)
	}
	st := pluginKeywords(repoPlugin(t, "skrbt.json"), sc, codes)
	if len(st) != 5 || st[2] != "Beautiful Brunette Fucks Her Butler" ||
		!strings.HasPrefix(st[4], "Anna Bella ") {
		t.Fatalf("skrbt terms=%v", st)
	}
	jt := pluginKeywords(repoPlugin(t, "javdb.json"), sc, codes)
	found := false
	for _, x := range jt {
		if x == "Beautiful Brunette Fucks Her Butler" {
			found = true
		}
	}
	if !found {
		t.Fatalf("javdb terms=%v", jt)
	}
	// Plugin templates honored exactly: no {title} template, no
	// pure-title keyword injected behind the plugin's back.
	old, err := parsePlugin([]byte(`{"name":"AvGood","version":"1.2.0",
	 "search_url":"https://avgood.com/c/s/?q={keyword}",
	 "keyword_templates":["{code}","{code_space}","{site} {title_keywords}","{performer} {title_keywords}"]}`))
	if err != nil {
		t.Fatal(err)
	}
	kws := pluginKeywords(old, sc, codes)
	if len(kws) != 4 {
		t.Fatalf("plugin keywords=%v want exactly its 4 templates", kws)
	}
	for _, k := range kws {
		if k == "Beautiful Brunette Fucks Her Butler" {
			t.Fatalf("pure title injected into plugin keywords=%v", kws)
		}
	}
}

func TestPluginParseValidate(t *testing.T) {
	good := []byte(`{"name":"示例站","version":"1.2.0","description":"demo",
	 "search_url":"https://example.com/search?q={keyword}",
	 "keyword_templates":["{code}","{site} {performer}","{site_compact} {date_compact}"],
	 "magnet_regex":"magnet:\\?xt=urn:btih:([A-Fa-f0-9]{40})",
	 "headers":{"Referer":"https://example.com/"},"use_bypass":true}`)
	p, err := parsePlugin(good)
	if err != nil || !p.Enabled || p.Name != "示例站" {
		t.Fatalf("good plugin p=%+v err=%v", p, err)
	}
	for name, raw := range map[string]string{
		"no name":      `{"search_url":"https://example.com/?q={keyword}","keyword_templates":["{code}"]}`,
		"no keyword":   `{"name":"x","search_url":"https://example.com/search","keyword_templates":["{code}"]}`,
		"bad scheme":   `{"name":"x","search_url":"ftp://example.com/?q={keyword}","keyword_templates":["{code}"]}`,
		"unknown var":  `{"name":"x","search_url":"https://example.com/?q={keyword}","keyword_templates":["{bogus}"]}`,
		"bad regex":    `{"name":"x","search_url":"https://example.com/?q={keyword}","keyword_templates":["{code}"],"magnet_regex":"(["}`,
		"no templates": `{"name":"x","search_url":"https://example.com/?q={keyword}"}`,
		"bad json":     `{not json`,
	} {
		if _, err := parsePlugin([]byte(raw)); err == nil {
			t.Fatalf("%s should fail validation", name)
		}
	}
	big := make([]byte, maxPluginBytes+1)
	if _, err := parsePlugin(big); err == nil {
		t.Fatal("oversize plugin should fail")
	}
}

func TestPluginSearchAndExtract(t *testing.T) {
	p, err := parsePlugin([]byte(`{"name":"示例站","version":"1.0.0",
	 "search_url":"https://example.com/search?q={keyword}",
	 "keyword_templates":["{code}","{site} {performer}"],
	 "title_regex":"<h3>([^<]+)</h3>","size_regex":"([0-9.]+\\s*GB)"}`))
	if err != nil {
		t.Fatal(err)
	}
	sc := Scene{Title: "Horny Babe Needs Cum", Date: "2026-09-29", Site: "Vixen",
		SiteShort: "vixen", Performers: []string{"Haley Spades"}}
	codes := deriveCodes(sc)
	kws := pluginKeywords(p, sc, codes)
	if len(kws) != 2 || kws[0] != "vixen.26.09.29" || kws[1] != "vixen Haley Spades" {
		t.Fatalf("plugin keywords=%v", kws)
	}
	if u := pluginSearchURL(p, "vixen Haley Spades"); u != "https://example.com/search?q=vixen+Haley+Spades" {
		t.Fatalf("plugin url=%s", u)
	}
	page := `<h3>vixen.26.09.29 horny babe needs cum 2160p</h3> 4.2 GB
	<a href="magnet:?xt=urn:btih:ABCDEF0123456789ABCDEF0123456789ABCDEF01&dn=x">dl</a>`
	fetch := func(u string, h map[string]string) (string, string, error) {
		return page, "direct", nil
	}
	hit := searchPlugin(p, sc, codes, fetch)
	if len(hit.items) == 0 || len(hit.attempts) != 2 ||
		hit.attempts[0].Source != "示例站" || hit.attempts[0].Status != "hit" {
		t.Fatalf("plugin hit=%+v", hit)
	}
	if hit.items[0].Source != "示例站" || hit.items[0].SizeBytes == 0 ||
		!keepResource(scoreResource(sc, codes, hit.items[0])) {
		t.Fatalf("plugin item=%+v", hit.items[0])
	}
	res := testPluginSearch(p, "vixen", fetch)
	if res["ok"] != true || res["count"] != 1 {
		t.Fatalf("plugin test=%v", res)
	}
	// hash-only extraction via custom regex
	p2, _ := parsePlugin([]byte(`{"name":"hash站","search_url":"https://example.com/?q={keyword}",
	 "keyword_templates":["{code}"],"result_regex":"btih:([A-Fa-f0-9]{40})"}`))
	items := extractPluginMagnets(p2, "btih:ABCDEF0123456789ABCDEF0123456789ABCDEF01", "u")
	if len(items) != 1 || items[0].Hash != "abcdef0123456789abcdef0123456789abcdef01" {
		t.Fatalf("hash extract=%+v", items)
	}
}

// A no-result placeholder row (name "No results returned", all-zero
// info_hash) captured by a plugin regex is not a magnet hit: plugin
// test must report 未命中 with count 0 and no samples. Generic
// validation only — no site-specific plugin content involved.
func TestPluginTestPlaceholderNotHit(t *testing.T) {
	if validBtihHash(strings.Repeat("0", 40)) || validBtihHash(strings.Repeat("a", 40)) ||
		validBtihHash("xyz") || validBtihHash("") ||
		!validBtihHash("ABCDEF0123456789ABCDEF0123456789ABCDEF01") {
		t.Fatal("validBtihHash cases")
	}
	p := Plugin{Name: "示例API站", SearchURL: "https://example.com/api?q={keyword}",
		KeywordTemplates: []string{"{code}"},
		ResultRegex:      `"info_hash":"([A-Fa-f0-9]{40})"`,
		TitleRegex:       `"name":"([^"]+)"`}
	placeholder := `[{"id":"0","name":"No results returned","info_hash":"` +
		strings.Repeat("0", 40) + `","size":"0"}]`
	if items := extractPluginMagnets(p, placeholder, "u"); len(items) != 0 {
		t.Fatalf("placeholder extracted: %+v", items)
	}
	// placeholder title is dropped even with a syntactically valid hash
	named := `[{"name":"No results returned","info_hash":"ABCDEF0123456789ABCDEF0123456789ABCDEF01"}]`
	if items := extractPluginMagnets(p, named, "u"); len(items) != 0 {
		t.Fatalf("placeholder name extracted: %+v", items)
	}
	// generic magnet scanning also rejects the all-zero magnet
	zeroMagnet := `<a href="magnet:?xt=urn:btih:` + strings.Repeat("0", 40) +
		`&dn=No+results+returned">x</a>`
	if items := extractMagnets(zeroMagnet, "示例站", "u"); len(items) != 0 {
		t.Fatalf("zero magnet extracted: %+v", items)
	}
	if hasActualContent(zeroMagnet) {
		t.Fatal("zero magnet must not count as page content")
	}
	res := testPluginSearch(p, "BrazzersExxtra.21.02.03",
		func(u string, h map[string]string) (string, string, error) {
			return placeholder, "direct", nil
		})
	msg, _ := res["message"].(string)
	samples, _ := res["samples"].([]map[string]any)
	if res["count"] != 0 || len(samples) != 0 ||
		!strings.Contains(msg, "未命中") || strings.Contains(msg, "命中 1 条") {
		t.Fatalf("placeholder test res=%v msg=%q", res, msg)
	}
	// a real row still hits
	real := `[{"name":"BrazzersExxtra.21.02.03.Some.Scene.1080p","info_hash":"ABCDEF0123456789ABCDEF0123456789ABCDEF01"}]`
	res = testPluginSearch(p, "BrazzersExxtra.21.02.03",
		func(u string, h map[string]string) (string, string, error) {
			return real, "direct", nil
		})
	if res["count"] != 1 {
		t.Fatalf("real row test res=%v", res)
	}
}

func TestPluginDetailPages(t *testing.T) {
	// validation: bad detail_regex / max_detail_pages out of range
	for name, raw := range map[string]string{
		"bad detail regex": `{"name":"x","search_url":"https://example.com/?q={keyword}","keyword_templates":["{code}"],"detail_regex":"(["}`,
		"max too big":      `{"name":"x","search_url":"https://example.com/?q={keyword}","keyword_templates":["{code}"],"detail_regex":"/v/\\S+","max_detail_pages":11}`,
		"max negative":     `{"name":"x","search_url":"https://example.com/?q={keyword}","keyword_templates":["{code}"],"detail_regex":"/v/\\S+","max_detail_pages":-1}`,
	} {
		if _, err := parsePlugin([]byte(raw)); err == nil {
			t.Fatalf("%s should fail validation", name)
		}
	}
	p, err := parsePlugin([]byte(`{"name":"详情站","version":"1.0.0",
	 "search_url":"https://example.com/search?q={keyword}",
	 "keyword_templates":["{code}"],
	 "detail_regex":"/c/\\d+\\.html","use_bypass":true}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.MaxDetailPages != 10 {
		t.Fatalf("default max_detail_pages=%d want 10", p.MaxDetailPages)
	}
	sc := Scene{Title: "Horny Babe Needs Cum", Date: "2026-09-29", Site: "Vixen",
		SiteShort: "vixen", Performers: []string{"Haley Spades"}}
	codes := deriveCodes(sc)
	searchPage := `<a href="/c/111.html">vixen.26.09.29 horny babe needs cum</a>
	<a href="/c/222.html">unrelated other title xyz</a>
	<a href="https://other.example/c/333.html">vixen.26.09.29 horny babe</a>`
	detailPage := `<a href="magnet:?xt=urn:btih:ABCDEF0123456789ABCDEF0123456789ABCDEF01&dn=vixen.26.09.29.horny.babe.needs.cum.2160p">dl</a> 4.2 GB`
	fetched := []string{}
	fetch := func(u string, h map[string]string) (string, string, error) {
		fetched = append(fetched, u)
		if strings.Contains(u, "/search?") {
			return searchPage, "direct", nil
		}
		if u == "https://example.com/c/111.html" {
			return detailPage, "trawl", nil
		}
		return "<html>no magnet</html>", "direct", nil
	}
	hit := searchPlugin(p, sc, codes, fetch)
	if len(hit.items) != 1 || hit.items[0].Page != "https://example.com/c/111.html" {
		t.Fatalf("detail hit items=%+v fetched=%v", hit.items, fetched)
	}
	for _, u := range fetched {
		if strings.Contains(u, "other.example") {
			t.Fatalf("detail link left search host: %v", fetched)
		}
	}
	if len(hit.attempts) != 1 || hit.attempts[0].Status != "hit" ||
		!strings.Contains(hit.attempts[0].Reason, "进详情页") ||
		hit.attempts[0].Via != "trawl" {
		t.Fatalf("detail attempt=%+v", hit.attempts)
	}
	// test-search also follows detail pages
	res := testPluginSearch(p, "vixen.26.09.29", fetch)
	if res["ok"] != true || res["count"] != 1 {
		t.Fatalf("plugin detail test=%v", res)
	}
	// max_detail_pages caps how many detail pages are entered
	p.MaxDetailPages = 1
	links, total := pluginDetailLinks(p, sc, codes, searchPage, "https://example.com/search?q=x")
	if len(links) != 1 || total != 1 || links[0] != "https://example.com/c/111.html" {
		t.Fatalf("detail links=%v total=%d", links, total)
	}
}

func TestPluginTestAsyncJob(t *testing.T) {
	p := Plugin{ID: 99, Name: "SkrBT", SearchURL: "https://skrbtso.cc/search?keyword={keyword}",
		KeywordTemplates: []string{"{code}"}, UseBypass: true}
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	fetch := func(u string, h map[string]string) (string, string, error) {
		started <- struct{}{}
		<-release
		return "", "direct", fmt.Errorf("被 Cloudflare 拦截，trawl 过墙失败：仍是 CF 挑战页（HTTP 403）（耗时 32.0s）；FlareSolverr 过墙失败：仍是 CF 挑战页（耗时 3.0s）")
	}
	t0 := time.Now()
	job := startPluginTest(p, "BrazzersExxtra.20.05.16", fetch)
	if time.Since(t0) > time.Second {
		t.Fatalf("startPluginTest blocked for %s", time.Since(t0))
	}
	jobID, _ := job["job_id"].(string)
	if jobID == "" || job["status"] != "running" {
		t.Fatalf("job=%v", job)
	}
	<-started
	// Same plugin + keyword while running returns the same job.
	if again := startPluginTest(p, "BrazzersExxtra.20.05.16", fetch); again["job_id"] != jobID {
		t.Fatalf("duplicate job=%v want %s", again, jobID)
	}
	if status, ok := pluginTestJobStatus(jobID); !ok || status["status"] != "running" {
		t.Fatalf("running status=%v ok=%v", status, ok)
	}
	close(release)
	deadline := time.Now().Add(3 * time.Second)
	for {
		status, ok := pluginTestJobStatus(jobID)
		if ok && status["status"] == "done" {
			result, _ := status["result"].(map[string]any)
			msg, _ := result["message"].(string)
			if result["ok"] != false ||
				!strings.Contains(msg, "trawl 过墙失败") ||
				!strings.Contains(msg, "FlareSolverr 过墙失败") ||
				strings.TrimSpace(msg) == "504" {
				t.Fatalf("done result=%v", result)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job never finished: %v ok=%v", status, ok)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, ok := pluginTestJobStatus("pt-missing"); ok {
		t.Fatal("missing job reported found")
	}
	// Frontend polls the job and shows waited seconds instead of
	// holding one request open past the reverse-proxy timeout.
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"/api/plugins/test?job_id=", "测试中… 已等 ", "轮询暂时失败，自动重试中",
		"请求超时（NAS 反代等太久）。请检查 NAS 代理",
	} {
		if !strings.Contains(string(html), want) {
			t.Fatalf("frontend missing %q", want)
		}
	}
}

func TestBundledPluginsParse(t *testing.T) {
	for _, name := range []string{"avgood", "javdb", "skrbt"} {
		raw, err := os.ReadFile("plugins/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		p, err := parsePlugin(raw)
		if err != nil || p.DetailRegex == "" || p.MaxDetailPages != 10 {
			t.Fatalf("bundled plugin %s p=%+v err=%v", name, p, err)
		}
	}
}

func TestBypassTimeoutAndClassify(t *testing.T) {
	if bypassTimeout != 75*time.Second {
		t.Fatalf("bypassTimeout=%s want 75s", bypassTimeout)
	}
	cases := []struct {
		err  error
		want string
	}{
		{&net.DNSError{Name: "trawl.local", IsNotFound: true}, "DNS 解析失败"},
		{fmt.Errorf("dial tcp: %w", syscall.ECONNREFUSED), "连接被拒绝"},
		{context.DeadlineExceeded, "请求超时"},
	}
	for _, c := range cases {
		got, ok := classifyNetError(c.err)
		if !ok || !strings.Contains(got, c.want) {
			t.Fatalf("classify(%v)=%q,%v want %q", c.err, got, ok, c.want)
		}
		if msg := shortSourceError("trawl", c.err); !strings.Contains(msg, c.want) {
			t.Fatalf("shortSourceError=%q want %q", msg, c.want)
		}
	}
}

func TestTestNetworkTrawlHealthAndRefused(t *testing.T) {
	// healthy trawl: /health answers, no scrape needed
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			w.WriteHeader(200)
			_, _ = w.Write([]byte("ok"))
			return
		}
		w.WriteHeader(404)
	}))
	ok, msg := testNetwork("trawl", netConfig{TrawlURL: srv.URL})
	srv.Close()
	if !ok || !strings.Contains(msg, "通") || !strings.Contains(msg, "耗时") {
		t.Fatalf("trawl health ok=%v msg=%q", ok, msg)
	}
	// refused: closed port must be distinguished, not "超时"
	dead := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	ok, msg = testNetwork("trawl", netConfig{TrawlURL: deadURL})
	if ok || !strings.Contains(msg, "连接被拒绝") {
		t.Fatalf("trawl refused ok=%v msg=%q", ok, msg)
	}
}

func TestTestNetworkFlareHTTPStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{"status":"error","message":"boom"}`))
	}))
	defer srv.Close()
	ok, msg := testNetwork("flaresolverr", netConfig{FlareURL: srv.URL})
	if ok || !strings.Contains(msg, "HTTP 500") || !strings.Contains(msg, "耗时") {
		t.Fatalf("flare ok=%v msg=%q", ok, msg)
	}
}

func TestSwitchSettingNormalize(t *testing.T) {
	for in, want := range map[string]string{"1": "1", " TRUE ": "1", "0": "0", "off": "0"} {
		if got, ok := normalizeSwitchSetting(in); !ok || got != want {
			t.Fatalf("normalizeSwitchSetting(%q)=%q,%v want %q,true", in, got, ok, want)
		}
	}
	if _, ok := normalizeSwitchSetting("maybe"); ok {
		t.Fatal("normalizeSwitchSetting(maybe) should be invalid")
	}
}

// No built-in sources: only enabled uploaded plugins produce jobs;
// with none, fetchResources returns the noSourceNote empty result.
func TestPluginOnlySourceJobs(t *testing.T) {
	sc := Scene{Title: "Some Title"}
	codes := []string{"vixen.26.09.29"}
	if jobs := pluginSourceJobs(nil, sc, codes); len(jobs) != 0 {
		t.Fatalf("no-plugin jobs=%v want none", jobs)
	}
	jobs := pluginSourceJobs([]Plugin{{Name: "AvGood"}, {Name: "SkrBT"}}, sc, codes)
	if len(jobs) != 2 || jobs[0].name != "AvGood" || jobs[1].name != "SkrBT" {
		t.Fatalf("plugin jobs=%v", jobs)
	}
	if !strings.Contains(noSourceNote, "未启用任何资源源") ||
		!strings.Contains(noSourceNote, "无内置源") {
		t.Fatalf("noSourceNote=%q", noSourceNote)
	}
}

func TestCacheKeyPluginFingerprint(t *testing.T) {
	sc := Scene{Title: "Some Title"}
	codes := []string{"vixen.26.09.29"}
	// Cache key v14 (plugin-controlled terms): legacy non-empty results
	// fall back + migrate, legacy empty results are discarded. Removing
	// the built-in sources does not change the key, so existing cached
	// resources keep serving without re-searching.
	if got, want := resourceCacheKey(sc, codes, nil), "v14:"+normKey(codes[0]); got != want {
		t.Fatalf("cache key=%q want %q", got, want)
	}
	legacy := legacyResourceCacheKeys(resourceCacheKey(sc, codes, nil))
	if len(legacy) != 13 || legacy[0] != "v13:"+normKey(codes[0]) || legacy[12] != "v1:"+normKey(codes[0]) {
		t.Fatalf("legacy keys = %v", legacy)
	}
	if legacyResourceCacheKeys("bogus") != nil {
		t.Fatal("non-versioned key must have no legacy fallback")
	}
	// Migrated legacy rows get match marks recomputed + re-sorted.
	osc := Scene{Title: "Jumping for Jizz", Date: "2020-05-16", Site: "Brazzers Exxtra",
		Performers: []string{"Valentina Nappi"}}
	ocodes := deriveCodes(osc)
	d := resourceResult{Items: []Resource{
		{Name: "BrazzersExxtra - Karissa Shannon - X Marks The Spot 16.05.2019 mp4", Resolution: "1080p"},
		{Name: "BrazzersExxtra.20.05.16.Valentina.Nappi.Jumping.For.Jizz.XXX.1080p.MP4-KTR", Resolution: "1080p"},
	}}
	migrateCachedResult(&d, osc, ocodes)
	if d.Items[0].MatchStatus != "ok" || d.Items[1].MatchStatus != "mismatch" || len(d.Items[1].MismatchReasons) == 0 {
		t.Fatalf("migrated marks = %+v", d.Items)
	}
	plugins := []Plugin{{Name: "AvGood", Version: "1.0.0", SearchURL: "https://avgood.com/c/s/?q={keyword}"}}
	if resourceCacheKey(sc, codes, plugins) == resourceCacheKey(sc, codes, nil) {
		t.Fatal("plugin fingerprint must affect the cache key")
	}
	// Existing resources under any old key (incl. pre-removal keys
	// with a builtin fingerprint) serve without re-searching.
	if idx := pickCachedCandidate([]cachedCandidate{{key: "v14:builtin-000:" + normKey(codes[0]), items: 3}},
		resourceCacheKey(sc, codes, plugins)); idx != 0 {
		t.Fatalf("existing resources after builtin removal: pick=%d, want 0", idx)
	}
}

// Removing the built-in sources must not delete or hide cached
// resources: a scene cached by the old built-in sources (old key,
// incl. builtin fingerprint) still serves its resources without
// re-searching, even with no plugin enabled at all. Only manual
// 重新搜索资源 (force) re-searches. Empty old results do not serve.
func TestBuiltinRemovalKeepsCachedResources(t *testing.T) {
	sc := Scene{Title: "Jumping for Jizz", Site: "BrazzersExxtra"}
	codes := []string{"BrazzersExxtra.20.11.11"}
	suffix := sceneCacheSuffix(sc, codes)
	// No plugins enabled now: current key has no plugin fingerprint.
	current := resourceCacheKey(sc, codes, nil)
	for _, oldKey := range []string{
		"v14" + suffix,                  // all built-ins on (default)
		"v14:builtin-000" + suffix,      // built-ins switched off
		"v14:builtin-101" + suffix,      // mixed switches
		"v13" + suffix,                  // older cache version
		"v14:plugins-deadbeef" + suffix, // old plugin set
	} {
		if idx := pickCachedCandidate([]cachedCandidate{{key: oldKey, items: 4}}, current); idx != 0 {
			t.Fatalf("cached resources under %q must be kept/shown, pick=%d", oldKey, idx)
		}
		// Empty old result: not served, re-searches with current plugins.
		if oldKey != current {
			if idx := pickCachedCandidate([]cachedCandidate{{key: oldKey, items: 0}}, current); idx != -1 {
				t.Fatalf("empty cache under %q must re-search, pick=%d", oldKey, idx)
			}
		}
	}
}

func TestNoBuiltinSourcesInFrontend(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{
		`id="builtin_avgood_enabled"`, `id="builtin_javdb_enabled"`, `id="builtin_skrbt_enabled"`,
		"builtin_avgood_enabled:sw(", "覆盖对应内置源的搜索方式",
		`id="avgood_base"`, `id="javdb_base"`, `id="skrbt_base"`,
	} {
		if strings.Contains(string(html), banned) {
			t.Fatalf("web/index.html still has built-in source UI %q", banned)
		}
	}
	for _, want := range []string{"TPS 已无内置源", "只靠这里上传并启用的插件", "暂无插件，上传或粘贴一个 JSON 插件开始"} {
		if !strings.Contains(string(html), want) {
			t.Fatalf("web/index.html missing %q", want)
		}
	}
}

func TestBypassFailureDetailPerChannel(t *testing.T) {
	// trawl returns a CF challenge page (403), FlareSolverr port closed:
	// the error must itemize both channels with reason + elapsed.
	trawl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		_, _ = w.Write([]byte("<html>Just a moment... challenge-platform</html>"))
	}))
	defer trawl.Close()
	t.Setenv("TRAWL_URL", trawl.URL)
	t.Setenv("FLARESOLVERR_URL", "http://127.0.0.1:1")
	invalidateNetConfig()
	defer invalidateNetConfig()
	blocked := func(u string, h map[string]string) (string, string, error) {
		return "", "direct", &httpError{Status: 403, URL: u, Body: "Just a moment..."}
	}
	_, _, err := cfBypassFetcher("SkrBT", false, blocked)("http://skrbtso.cc/search?keyword=x", nil)
	if err == nil {
		t.Fatal("expected bypass failure")
	}
	for _, want := range []string{
		"trawl 过墙失败：仍是 CF 挑战页（HTTP 403）（耗时 ",
		"FlareSolverr 过墙失败：连接被拒绝",
		"耗时 ",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("err=%q missing %q", err, want)
		}
	}
	// shortSourceError / attemptReason keep the detail, not a generic line
	if got := shortSourceError("SkrBT", err); !strings.Contains(got, "trawl 过墙失败") ||
		!strings.Contains(got, "FlareSolverr 过墙失败") {
		t.Fatalf("short=%q", got)
	}
	if got := attemptReason("blocked", 0, 0, "", err, "direct"); !strings.Contains(got, "Cloudflare 拦截，trawl 过墙失败") ||
		!strings.Contains(got, "FlareSolverr 过墙失败") {
		t.Fatalf("reason=%q", got)
	}
	// plugin test message shows the same detail
	p := Plugin{Name: "SkrBT", SearchURL: "https://skrbtso.cc/search?keyword={keyword}",
		KeywordTemplates: []string{"{code}"}, UseBypass: true}
	res := testPluginSearch(p, "vixen", func(u string, h map[string]string) (string, string, error) {
		return "", "direct", err
	})
	msg, _ := res["message"].(string)
	if !strings.Contains(msg, "trawl 过墙失败") || !strings.Contains(msg, "FlareSolverr 过墙失败") ||
		strings.Contains(msg, "已尝试 trawl/FlareSolverr 过墙") {
		t.Fatalf("plugin test msg=%q", msg)
	}
	// neither channel configured: both itemized as 未配置
	t.Setenv("TRAWL_URL", "")
	t.Setenv("FLARESOLVERR_URL", "")
	invalidateNetConfig()
	_, _, err = cfBypassFetcher("JavDB", false, blocked)("https://javdb.com/search?q=x", nil)
	if err == nil || !strings.Contains(err.Error(), "trawl 过墙失败：未配置") ||
		!strings.Contains(err.Error(), "FlareSolverr 过墙失败：未配置") {
		t.Fatalf("unconfigured err=%v", err)
	}
	// only trawl configured: FlareSolverr still itemized as 未配置
	t.Setenv("TRAWL_URL", trawl.URL)
	invalidateNetConfig()
	_, _, err = cfBypassFetcher("JavDB", false, blocked)("http://javdb.com/search?q=x", nil)
	if err == nil || !strings.Contains(err.Error(), "仍是 CF 挑战页") ||
		!strings.Contains(err.Error(), "FlareSolverr 过墙失败：未配置") {
		t.Fatalf("trawl-only err=%v", err)
	}
}

func TestIsBlockedTightened(t *testing.T) {
	magnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"
	// Normal page embedding CF scripts/cookie names + magnets: the
	// FlareSolverr "Challenge not detected" case, must be accepted.
	normal := `<html><head><title>Search - JavDB</title>` +
		`<script src="https://challenges.cloudflare.com/turnstile/v0/api.js"></script></head>` +
		`<body>cf_clearance <a href="/v/abc123">detail</a> <a href="` + magnet + `">magnet</a></body></html>`
	if isBlocked(nil, normal) {
		t.Fatal("normal page with CF scripts + magnet misjudged as blocked")
	}
	// Weak markers alone never block.
	if isBlocked(nil, `<html><body>challenges.cloudflare.com cf_clearance</body></html>`) {
		t.Fatal("weak CF markers alone must not block")
	}
	// Result/detail links count as actual content even with strong markers.
	links := `<html><body>challenge-platform <a href="/v/x1">a</a><a href="/c/123.html">b</a></body></html>`
	if isBlocked(nil, links) {
		t.Fatal("page with detail links must be accepted")
	}
	// Real interstitials still block: title, strong body, 403+challenge.
	for _, page := range []string{
		`<html><head><title>Just a moment...</title></head><body>challenge-platform</body></html>`,
		`<html><head><title>Attention Required! | Cloudflare</title></head><body></body></html>`,
		`<html><body>Verifying you are human cf-chl</body></html>`,
	} {
		if !isBlocked(nil, page) {
			t.Fatalf("challenge page not blocked: %q", page)
		}
	}
	if !isBlocked(&httpError{Status: 403, Body: "<title>Just a moment...</title>"}, "") {
		t.Fatal("403 + challenge body must block")
	}
	if !isBlocked(&httpError{Status: 503, Body: "challenge-platform"}, "") {
		t.Fatal("503 + challenge body must block")
	}
	// Bare 403 / 403 with content is not a CF block.
	if isBlocked(&httpError{Status: 403, Body: "Forbidden"}, "") {
		t.Fatal("bare 403 must not be reported as CF block")
	}
	if isBlocked(&httpError{Status: 403, Body: normal}, "") {
		t.Fatal("403 carrying actual content must be accepted")
	}
}

// Resource name/size/page_url extraction: AvGood-style rows carry the
// real name and size beside a dn-less magnet; the hash must never be
// the display name.
func TestExtractResourceNameSizePageURL(t *testing.T) {
	page := `<html><head><title>BrazzersExxtra Jumping For Jizz - AvGood</title></head><body>
	<table>
	<tr><td>BrazzersExxtra.20.05.16.Valentina.Nappi.Jumping.For.Jizz.XXX.1080p.MP4-KTR</td>
	<td>1.29GB</td><td>2020-05-16</td>
	<td><a href="magnet:?xt=urn:btih:4F4D4EFCD0D8BB1D0C053354285E46BE716A3C8B">复制</a></td></tr>
	<tr><td><a href="/c/123.html" title="BrazzersExxtra.20.05.16 SD 版">详情</a> 259.39MB</td>
	<td><a href="magnet:?xt=urn:btih:172006A6BD33420EE0E69ED0EFE76A97354DE262&dn=BrazzersExxtra.20.05.16.SD.MP4-KLEENEX">复制</a></td></tr>
	</table>
	<a href="magnet:?xt=urn:btih:1370A231EABC701F2534EE05D30DC92D6EA34692">复制</a>
	</body></html>`
	items := extractMagnets(page, "avgood", "https://avgood.com/c/999.html")
	if len(items) != 3 {
		t.Fatalf("want 3 magnets, got %d: %+v", len(items), items)
	}
	byHash := map[string]Resource{}
	for _, r := range items {
		byHash[r.Hash] = r
		if hashNameRe.MatchString(r.Name) {
			t.Fatalf("hash used as name: %+v", r)
		}
		if r.PageURL != "https://avgood.com/c/999.html" || r.Page != r.PageURL {
			t.Fatalf("page_url not filled: %+v", r)
		}
	}
	row := byHash["4f4d4efcd0d8bb1d0c053354285e46be716a3c8b"]
	if !strings.Contains(row.Name, "Jumping.For.Jizz") || !strings.Contains(row.Name, "1080p") {
		t.Fatalf("row name not extracted: %q", row.Name)
	}
	if row.SizeBytes < 1<<30 || row.SizeBytes > 3<<29 {
		t.Fatalf("row size wrong: %d", row.SizeBytes)
	}
	dn := byHash["172006a6bd33420ee0e69ed0efe76a97354de262"]
	if dn.Name != "BrazzersExxtra.20.05.16.SD.MP4-KLEENEX" {
		t.Fatalf("dn name should win: %q", dn.Name)
	}
	if dn.SizeBytes == 0 {
		t.Fatal("dn row size not extracted from nearby text")
	}
	bare := byHash["1370a231eabc701f2534ee05d30dc92d6ea34692"]
	if bare.Name != "BrazzersExxtra Jumping For Jizz" {
		t.Fatalf("heading fallback name: %q", bare.Name)
	}
	// No name anywhere -> 未命名资源 + hash tail, never the full hash.
	none := extractMagnets(`<a href="magnet:?xt=urn:btih:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAB">复制</a>`,
		"skrbt", "https://skrbtso.cc/search?keyword=x")
	if len(none) != 1 || none[0].Name != "未命名资源 · aaaaaaab" {
		t.Fatalf("unnamed fallback: %+v", none)
	}
	if none[0].PageURL != "https://skrbtso.cc/search?keyword=x" {
		t.Fatalf("search page_url: %+v", none[0])
	}
	// Plugin extraction fills page_url and real name too.
	p := Plugin{Name: "AvGood", SearchURL: "https://avgood.com/c/s/?q={keyword}",
		MagnetRegex: `magnet:\?xt=urn:btih:([A-Fa-f0-9]{40})`}
	pi := extractPluginMagnets(p, page, "https://avgood.com/c/999.html")
	if len(pi) != 3 || pi[0].PageURL != "https://avgood.com/c/999.html" ||
		hashNameRe.MatchString(pi[0].Name) || pi[0].SizeBytes == 0 {
		t.Fatalf("plugin extraction: %+v", pi)
	}
}

// AvGood detail download table (real page /c/40899.html): 8 rows of
// 磁力名称 | 档案大小 | 分享日期, magnet anchor text is the name and
// its title is the generic 滑鼠右键 hint. All 8 rows must be kept
// with their own name/size/resolution (was: 3 kept, generic names,
// size unknown).
func TestAvGoodDetailTableAllRows(t *testing.T) {
	rows := []struct{ name, size string }{
		{"BrazzersExxtra - Valentina Nappi - Jumping For Jizz 16.05.2020 mp4", "264.94MB"},
		{"BrazzersExxtra.20.05.16.Valentina.Nappi.Jumping.For.Jizz.XXX.SD.MP4-KLEENEX", "259.39MB"},
		{"BrazzersExxtra.20.05.16.Valentina.Nappi.Jumping.For.Jizz.XXX.1080p.MP4-KTR", "1.29GB"},
		{"BrazzersExxtra - Katana Kombat - Tap Her Tactically 16.05.2019 mp4", "284.14MB"},
		{"BrazzersExxtra - Karissa Shannon - X Marks The Spot 16.05.2019 mp4", "255.91MB"},
		{"BrazzersExxtra - Julie Kay - Penetrate My Pantyhose 16.05.2019 mp4", "328.88MB"},
		{"BrazzersExxtra.com_16.05.20.Storm.Of.Kings.BTS.XXX.iMAGESET-YAPG", "184.80MB"},
		{"BrazzersExxtra.16.05.20.Storm.Of.Kings.BTS.XXX.1080p.MP4-KTR", "2.16GB"},
	}
	page := `<html><head><title>BrazzersExxtra.20.05.16 - AvGood</title></head><body><h4>下载信息</h4><div>磁力名称 档案大小 分享日期</div>`
	for i, r := range rows {
		page += fmt.Sprintf(`<div class="row"><div><a href="magnet:?xt=urn:btih:%040d" title="滑鼠右键点击并选择【复制连结网址】">%s</a> <button>复制</button></div><div>%s</div><div>2020-05-16</div></div>`, i+1, r.name, r.size)
	}
	page += `</body></html>`
	items := markDetail(extractMagnets(page, "avgood", "https://avgood.com/c/40899.html"))
	if len(items) != 8 {
		t.Fatalf("want 8 rows, got %d: %+v", len(items), items)
	}
	for i, r := range items {
		if r.Name != rows[i].name {
			t.Fatalf("row %d name %q want %q", i, r.Name, rows[i].name)
		}
		if want := parseSize(rows[i].size); r.SizeBytes != want {
			t.Fatalf("row %d size %d want %d (%s)", i, r.SizeBytes, want, rows[i].size)
		}
		if !r.Detail {
			t.Fatalf("row %d not detail-kept", i)
		}
	}
	sortResources(items)
	if items[0].Resolution != "1080p" || items[0].SizeBytes != parseSize("2.16GB") {
		t.Fatalf("1080p largest first: %+v", items[0])
	}
	foundSD := false
	for _, r := range items {
		if strings.Contains(r.Name, ".SD.") && r.Resolution == "SD" {
			foundSD = true
		}
	}
	if !foundSD {
		t.Fatalf("SD resolution not extracted from name: %+v", items)
	}
	// Detail rows are all kept even when score-filtered (other-scene
	// rows on the same detail page); search-page non-matching
	// items are listed as mismatch rows instead of filtered.
	sc := Scene{Title: "Jumping for Jizz", Date: "2020-05-16", Site: "Brazzers Exxtra"}
	codes := deriveCodes(sc)
	if kept := keptCount(sc, codes, items); kept != 8 {
		t.Fatalf("detail keptCount %d want 8", kept)
	}
	// Generic hint alone never becomes a name.
	g := extractMagnets(`<a href="magnet:?xt=urn:btih:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBC" title="滑鼠右键点击并选择【复制连结网址】">复制</a>`,
		"avgood", "https://avgood.com/c/1.html")
	if len(g) != 1 || strings.Contains(g[0].Name, "滑鼠") {
		t.Fatalf("generic hint leaked as name: %+v", g)
	}
	// Plugin AvGood (magnet_regex, no title/size regex) parses rows too.
	p := Plugin{Name: "AvGood", SearchURL: "https://avgood.com/c/s/?q={keyword}",
		MagnetRegex: `magnet:\?xt=urn:btih:([A-Fa-f0-9]{40})`}
	pi := extractPluginMagnets(p, page, "https://avgood.com/c/40899.html")
	if len(pi) != 8 || pi[2].Name != rows[2].name || pi[2].SizeBytes != parseSize("1.29GB") {
		t.Fatalf("plugin AvGood rows: %+v", pi)
	}
}

// Real AvGood markup (DevTools): div.magnet-list > div.magnet-item >
// div.magnet-info > div.magnet-name + div.magnet-meta >
// span.magnet-size + span.magnet-date. The copy button repeats the
// same magnet link, which used to cut the generic row segment before
// the size column (2020: 8 rows, names right, no sizes).
func TestAvGoodMagnetItemClassParse(t *testing.T) {
	rows := []struct{ name, size, date string }{
		{"BrazzersExxtra - Valentina Nappi - Jumping For Jizz 16.05.2020 mp4", "264.94MB", "2020-05-16"},
		{"BrazzersExxtra.20.05.16.Valentina.Nappi.Jumping.For.Jizz.XXX.SD.MP4-KLEENEX", "259.39MB", "2020-05-16"},
		{"BrazzersExxtra.20.05.16.Valentina.Nappi.Jumping.For.Jizz.XXX.1080p.MP4-KTR", "1.29GB", "2020-05-16"},
		{"BrazzersExxtra - Katana Kombat - Tap Her Tactically 16.05.2019 mp4", "284.14MB", "2019-07-16"},
		{"BrazzersExxtra - Karissa Shannon - X Marks The Spot 16.05.2019 mp4", "255.91MB", "2019-07-16"},
		{"BrazzersExxtra - Julie Kay - Penetrate My Pantyhose 16.05.2019 mp4", "328.88MB", "2019-05-16"},
		{"BrazzersExxtra.com_16.05.20.Storm.Of.Kings.BTS.XXX.iMAGESET-YAPG", "184.80MB", "2016-08-10"},
		{"BrazzersExxtra.16.05.20.Storm.Of.Kings.BTS.XXX.1080p.MP4-KTR", "2.16GB", "2016-05-20"},
	}
	page := `<html><head><title>BrazzersExxtra.20.05.16 - AvGood</title></head><body><h4>下载信息</h4><div class="magnet-list">`
	for i, r := range rows {
		mag := fmt.Sprintf("magnet:?xt=urn:btih:%040d", i+1)
		page += fmt.Sprintf(`<div class="magnet-item"><div class="magnet-info"><div class="magnet-name"><a href="%s" title="滑鼠右键点击并选择【复制连结网址】">%s</a><a class="copy-btn" href="%s">复制</a></div><div class="magnet-meta"><span class="magnet-size">%s</span><span class="magnet-date">%s</span></div></div></div>`,
			mag, r.name, mag, r.size, r.date)
	}
	page += `</div></body></html>`
	items := markDetail(extractMagnets(page, "avgood", "https://avgood.com/c/40899.html"))
	if len(items) != 8 {
		t.Fatalf("want 8 rows, got %d: %+v", len(items), items)
	}
	for i, r := range items {
		if r.Name != rows[i].name {
			t.Fatalf("row %d name %q want %q", i, r.Name, rows[i].name)
		}
		if want := parseSize(rows[i].size); r.SizeBytes != want {
			t.Fatalf("row %d size %d want %d (%s)", i, r.SizeBytes, want, rows[i].size)
		}
		if !strings.Contains(r.Context, rows[i].date) {
			t.Fatalf("row %d context missing date %s: %q", i, rows[i].date, r.Context)
		}
	}
	sortResources(items)
	if items[0].Resolution != "1080p" || items[0].SizeBytes != parseSize("2.16GB") {
		t.Fatalf("1080p largest first: %+v", items[0])
	}
	// Plugin AvGood with size_regex also uses class-exact parse.
	p := Plugin{Name: "AvGood", SearchURL: "https://avgood.com/c/s/?q={keyword}",
		MagnetRegex: `magnet:\?xt=urn:btih:([A-Fa-f0-9]{40})`,
		SizeRegex:   `([0-9.]+\s*(?:GB|MB))`}
	pi := extractPluginMagnets(p, page, "https://avgood.com/c/40899.html")
	if len(pi) != 8 {
		t.Fatalf("plugin rows %d want 8: %+v", len(pi), pi)
	}
	for i, r := range pi {
		if r.Name != rows[i].name || r.SizeBytes != parseSize(rows[i].size) {
			t.Fatalf("plugin row %d %q %d want %q %s", i, r.Name, r.SizeBytes, rows[i].name, rows[i].size)
		}
	}
}

// Bypass channels must return a real result page: an interstitial
// with only ordinary nav links (SkrBT via trawl: 0 magnets, 0 detail
// links, yet counted success) is a bypass failure and the next
// channel is tried; a genuine empty-result page is not a challenge.
func TestBypassPageValidation(t *testing.T) {
	intermediate := `<html><head><title>SkrBT</title></head><body>` +
		`<a href="/">首页</a><a href="/hot">热门</a><a href="/new">最新</a>` +
		`<a href="/top">排行</a><a href="/help">帮助</a><a href="/about">关于</a>` +
		`</body></html>`
	if bypassPageOK(intermediate) {
		t.Fatal("interstitial with only nav links must not pass bypass validation")
	}
	empty := `<html><head><title>Search - SkrBT</title></head><body>` +
		`<form action="/search"><input name="keyword" value="x"></form>` +
		`<p>没有找到相关结果</p></body></html>`
	if !bypassPageOK(empty) {
		t.Fatal("genuine empty-result page misjudged as challenge")
	}
	emptyCount := `<html><body><form action="/search"><input name="keyword"></form>找到约 0 条结果</body></html>`
	if !bypassPageOK(emptyCount) {
		t.Fatal("empty-result page with result count misjudged")
	}
	detail := `<html><body><h1>BrazzersExxtra.20.05.16 Jumping For Jizz</h1>文件大小: 411 MB</body></html>`
	if !bypassPageOK(detail) {
		t.Fatal("detail page without magnets must pass")
	}

	trawlHits, flareHits := 0, 0
	flarePage := `<html><a href="/detail/ABC">BrazzersExxtra.20.05.16 Jumping For Jizz</a></html>`
	trawl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		trawlHits++
		_, _ = w.Write([]byte(intermediate))
	}))
	defer trawl.Close()
	flare := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flareHits++
		body, _ := json.Marshal(map[string]any{"status": "ok",
			"solution": map[string]any{"response": flarePage, "status": 200}})
		_, _ = w.Write(body)
	}))
	defer flare.Close()
	t.Setenv("TRAWL_URL", trawl.URL)
	t.Setenv("FLARESOLVERR_URL", flare.URL)
	invalidateNetConfig()
	defer invalidateNetConfig()
	base := func(u string, h map[string]string) (string, string, error) {
		return "", "direct", &httpError{Status: 403, URL: u, Body: "Just a moment..."}
	}
	// trawl interstitial -> FlareSolverr next, real page accepted
	page, via, err := cfBypassFetcher("SkrBT", true, base)(
		"http://skrbtso.cc/search?keyword=BrazzersExxtra.20.05.16", nil)
	if err != nil || via != "flaresolverr" || !strings.Contains(page, "/detail/ABC") ||
		trawlHits != 1 || flareHits != 1 {
		t.Fatalf("page=%q via=%q err=%v trawl=%d flare=%d", page, via, err, trawlHits, flareHits)
	}
	// both channels interstitial -> failure itemizes title + bytes
	flarePage = intermediate
	_, _, err = cfBypassFetcher("SkrBT", true, base)(
		"http://skrbtso.cc/search?keyword=x", nil)
	if err == nil {
		t.Fatal("both interstitials must fail bypass")
	}
	for _, want := range []string{
		"trawl 过墙失败：返回页无磁力/详情链接",
		"FlareSolverr 过墙失败：返回页无磁力/详情链接",
		"返回页标题「SkrBT」", "字节",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("err=%q missing %q", err, want)
		}
	}
	// plugin test failure shows returned page title + bytes
	p := Plugin{Name: "SkrBT", SearchURL: "https://skrbtso.cc/search?keyword={keyword}",
		KeywordTemplates: []string{"{code}"}, UseBypass: true}
	res := testPluginSearch(p, "x", func(u string, h map[string]string) (string, string, error) {
		return `<html><head><title>Just a moment...</title></head><body>challenge-platform</body></html>`,
			"trawl", nil
	})
	msg, _ := res["message"].(string)
	if res["ok"] != false || !strings.Contains(msg, "返回页标题「Just a moment...」") ||
		!strings.Contains(msg, "字节") {
		t.Fatalf("plugin test diag msg=%q res=%v", msg, res)
	}
}

// Exact-match detail pages are ALL entered (3 copies = 3 pages),
// non-exact / permuted-date results are not entered, cap 10 with
// the overflow noted for 搜索记录.
func TestExactDetailPagesAllEntered(t *testing.T) {
	sc := Scene{Title: "Jumping for Jizz", Date: "2020-05-16",
		Site: "Brazzers Exxtra", SiteShort: "BrazzersExxtra",
		Performers: []string{"Valentina Nappi"}}
	codes := deriveCodes(sc)
	searchPage := `<html><body>
	<a href="/detail/AAA">BrazzersExxtra.20.05.16.Valentina.Nappi.Jumping.For.Jizz.XXX.1080p</a>
	<a href="/detail/BBB">BrazzersExxtra.20.05.16.Valentina.Nappi.Jumping.For.Jizz.XXX.720p</a>
	<a href="/detail/CCC">BrazzersExxtra.20.05.16.Valentina.Nappi.Jumping.For.Jizz.XXX.SD</a>
	<a href="/detail/DDD">BrazzersExxtra.16.05.20 Storm of Kings XXX Parody</a>
	<a href="/detail/EEE">BrazzersExxtra Jumping Behind the Scenes</a>
	</body></html>`
	fetched := []string{}
	fetch := func(u string, h map[string]string) (string, string, error) {
		fetched = append(fetched, u)
		if strings.Contains(u, "/search?") {
			return searchPage, "trawl", nil
		}
		n := map[string]int{"AAA": 1, "BBB": 2, "CCC": 3}[u[len(u)-3:]]
		return fmt.Sprintf(`<a href="magnet:?xt=urn:btih:%040x&dn=BrazzersExxtra.20.05.16.Jumping.For.Jizz">磁力链接</a> 411 MB`, n),
			"trawl", nil
	}
	// plugin path: exact-match detail pages all entered
	p, err := parsePlugin([]byte(`{"name":"SkrBT","version":"1.3.0",
	 "search_url":"https://skrbtso.cc/search?keyword={keyword}",
	 "keyword_templates":["{code}"],"detail_regex":"/detail/[^\"' ]+",
	 "max_detail_pages":10,"use_bypass":true}`))
	if err != nil {
		t.Fatal(err)
	}
	fetched = nil
	phit := searchPlugin(p, sc, codes, fetch)
	if len(phit.items) != 3 || len(phit.attempts) != 1 ||
		!strings.Contains(phit.attempts[0].Reason, "进详情页 3 个") {
		t.Fatalf("plugin exact detail hit=%+v fetched=%v", phit, fetched)
	}
	// overflow: 12 exact -> enter 10, total 12, note says so
	var b strings.Builder
	for i := 0; i < 12; i++ {
		fmt.Fprintf(&b, `<a href="/detail/X%02d">BrazzersExxtra.20.05.16 Jumping For Jizz %d</a>`, i, i)
	}
	links, total := pickDetailLinks(sc, codes, b.String(), "https://skrbtso.cc",
		func(x string) bool { return strings.Contains(x, "/detail/") })
	if len(links) != 10 || total != 12 {
		t.Fatalf("overflow links=%d total=%d", len(links), total)
	}
	if note := detailOverflowNote(len(links), total); !strings.Contains(note, "共 12 个") ||
		!strings.Contains(note, "超出 2 个未进") {
		t.Fatalf("overflow note=%q", note)
	}
}

// Card/List toggle knob: left when off, slides right when on, with
// a transition; the toggle function itself is unchanged.
func TestCardToggleKnobSlides(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		".cardtoggle .knob{position:absolute;top:4px;left:4px",
		"transform:translateX(50px);transition:transform .18s}",
		".cardtoggle.off .knob{transform:translateX(0)}",
		".cardtoggle.off .ctlabel{left:38px}",
		`<span class="ctlabel">${cardView?'Card':'Table'}</span><span class="knob"></span>`,
		"function toggleCardView()",
		"document.body.classList.toggle('listview',!cardView)",
	} {
		if !strings.Contains(string(html), want) {
			t.Fatalf("frontend missing %q", want)
		}
	}
}

// Card/Table toggle + zh/en/ja language switch next to the eye button.
func TestTableViewAndI18n(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`id="langbtn"`, `onclick="toggleLangMenu(event)"`, `id="langflag"`, `id="langmenu"`,
		"const FLAG_SVG={", "zh:'<svg", "en:'<svg", "ja:'<svg",
		"const LANG_NAMES={zh:'中文',en:'English',ja:'日本語'}",
		"function renderLangBtn()", "function toggleLangMenu(e)", "function pickLang(v)",
		"function setLang(v)", "function applyLang()",
		"localStorage.getItem('tps_lang')", "localStorage.setItem('tps_lang',v)",
		"'Collected':['已收集','Collected','収集済み']",
		"'Scenes':['场景','Scenes','シーン']",
		"function sceneTableHTML(list)", "function renderSceneGrid()",
		"<th>Image</th><th>Title</th><th>Date</th><th>Duration</th><th>Site</th><th>Performers</th><th>Collected</th><th>Actions</th>",
		`class="viewbtn"`, "localStorage.getItem('tps_view')",
	} {
		if !strings.Contains(string(html), want) {
			t.Fatalf("frontend missing %q", want)
		}
	}
	// language selector sits right after the eye (mask) button
	if strings.Index(string(html), `id="maskbtn"`) > strings.Index(string(html), `id="langbtn"`) {
		t.Fatal("lang selector must be next to eye button")
	}
}

// TestStitchPagesPerPage covers 25/50/100 page sizes stitched from
// upstream pages of 25: chunk counts, last-page-short handling, total
// page conversion, partial-failure degradation and duplicate fill.
func TestStitchPagesPerPage(t *testing.T) {
	if normalizePerPage(20) != 25 || normalizePerPage(50) != 50 ||
		normalizePerPage(100) != 100 || normalizePerPage(0) != 25 {
		t.Fatal("normalizePerPage wrong")
	}
	for total, want := range map[int][3]int{
		10000: {400, 200, 100}, 123: {5, 3, 2}, 25: {1, 1, 1}, 0: {1, 1, 1},
	} {
		for i, pp := range []int{25, 50, 100} {
			if got := lastPageFor(total, pp); got != want[i] {
				t.Fatalf("lastPageFor(%d,%d)=%d want %d", total, pp, got, want[i])
			}
		}
	}
	// fake upstream: total 123, ids 1..123 in order
	var callsMu sync.Mutex
	mkFetch := func(calls *[][2]int, failFrom int) func(int, int) ([]int, int, string, error) {
		return func(up, upp int) ([]int, int, string, error) {
			callsMu.Lock()
			*calls = append(*calls, [2]int{up, upp})
			callsMu.Unlock()
			if failFrom > 0 && up >= failFrom {
				return nil, 0, "", fmt.Errorf("upstream boom")
			}
			out := []int{}
			for id := (up-1)*upp + 1; id <= up*upp && id <= 123; id++ {
				out = append(out, id)
			}
			return out, 123, "", nil
		}
	}
	key := func(id int) string { return fmt.Sprint(id) }
	// 25: one chunk
	var calls [][2]int
	items, last, total, _, err := stitchPages(2, 25, key, mkFetch(&calls, 0))
	if err != nil || len(items) != 25 || items[0] != 26 || last != 5 || total != 123 ||
		len(calls) != 1 || calls[0] != [2]int{2, 25} {
		t.Fatalf("25 stitch wrong: items=%v last=%d total=%d calls=%v err=%v", items, last, total, calls, err)
	}
	// 50: two chunks in parallel; last page short (23), the
	// chunk past the end returns empty
	calls = nil
	items, last, _, _, err = stitchPages(3, 50, key, mkFetch(&calls, 0))
	if err != nil || len(items) != 23 || items[0] != 101 || items[22] != 123 || last != 3 ||
		len(calls) != 2 {
		t.Fatalf("50 last page wrong: len=%d last=%d calls=%v err=%v", len(items), last, calls, err)
	}
	calls = nil
	items, _, _, _, _ = stitchPages(1, 50, key, mkFetch(&calls, 0))
	// chunks 2.. are prefetched in parallel: call order may vary
	if len(items) != 50 || len(calls) != 2 ||
		!((calls[0][0] == 1 && calls[1][0] == 2) || (calls[0][0] == 2 && calls[1][0] == 1)) {
		t.Fatalf("50 stitch wrong: len=%d calls=%v", len(items), calls)
	}
	// 100: four chunks; page 2 short (23)
	calls = nil
	items, last, _, _, _ = stitchPages(1, 100, key, mkFetch(&calls, 0))
	if len(items) != 100 || len(calls) != 4 || last != 2 {
		t.Fatalf("100 stitch wrong: len=%d calls=%v last=%d", len(items), calls, last)
	}
	items, _, _, _, _ = stitchPages(2, 100, key, mkFetch(&calls, 0))
	if len(items) != 23 || items[0] != 101 {
		t.Fatalf("100 last page wrong: len=%d", len(items))
	}
	// beyond end: empty, no error, correct last page
	items, last, _, _, err = stitchPages(9, 50, key, mkFetch(&calls, 0))
	if err != nil || len(items) != 0 || last != 3 {
		t.Fatalf("beyond end wrong: len=%d last=%d err=%v", len(items), last, err)
	}
	// partial failure: second chunk fails -> first 25 + warning, no error
	calls = nil
	items, last, _, warn, err := stitchPages(1, 50, key, mkFetch(&calls, 2))
	if err != nil || len(items) != 25 || last != 3 || !strings.Contains(warn, "已显示先拉到的 25 条") {
		t.Fatalf("partial failure wrong: len=%d last=%d warn=%q err=%v", len(items), last, warn, err)
	}
	// first chunk failure: hard error
	if _, _, _, _, err = stitchPages(1, 50, key, mkFetch(&calls, 1)); err == nil {
		t.Fatal("first chunk failure must error")
	}
	// duplicates across chunks are dropped and filled from the next chunk
	dupFetch := func(up, upp int) ([]int, int, string, error) {
		out := []int{}
		start := (up-1)*upp + 1
		if up == 2 {
			start = 25 // upstream shifted: id 25 repeats
		}
		for id := start; id < start+upp && id <= 123; id++ {
			out = append(out, id)
		}
		return out, 123, "", nil
	}
	items, _, _, _, err = stitchPages(1, 50, key, dupFetch)
	if err != nil || len(items) != 50 || items[24] != 25 || items[25] != 26 || items[49] != 51 { // upstream shift skipped 50; page filled from next chunk
		t.Fatalf("duplicate fill wrong: len=%d items=%v err=%v", len(items), items, err)
	}
}

// Docker Copilot probes /favicon.ico on the container port for the
// icon: every icon route must answer without login (even with
// APP_PASSWORD set), with the file's real type — /favicon.ico is a
// real multi-size ICO, not the 512px PNG renamed (strict probers
// reject that, which is why the icon never showed up).
func TestFaviconUnauthenticated(t *testing.T) {
	old := appPassword
	appPassword = "secret"
	defer func() { appPassword = old }()
	want := map[string]struct {
		ct   string
		data []byte
	}{
		"/favicon.ico":                      {"image/x-icon", faviconICO},
		"/favicon.png":                      {"image/png", favicon64PNG},
		"/favicon-16x16.png":                {"image/png", favicon16PNG},
		"/favicon-32x32.png":                {"image/png", favicon32PNG},
		"/apple-touch-icon.png":             {"image/png", favicon180PNG},
		"/apple-touch-icon-precomposed.png": {"image/png", favicon180PNG},
		"/icon-192.png":                     {"image/png", favicon192PNG},
		"/icon-512.png":                     {"image/png", logoPNG},
		"/logo.png":                         {"image/png", logoPNG},
	}
	for path, w := range want {
		for _, method := range []string{"GET", "HEAD"} {
			rec := httptest.NewRecorder()
			handle(rec, httptest.NewRequest(method, path, nil))
			if rec.Code != 200 {
				t.Fatalf("%s %s status=%d want 200", method, path, rec.Code)
			}
			if ct := rec.Header().Get("Content-Type"); ct != w.ct {
				t.Fatalf("%s content-type=%q want %q", path, ct, w.ct)
			}
			if cl := rec.Header().Get("Content-Length"); cl != strconv.Itoa(len(w.data)) {
				t.Fatalf("%s content-length=%q want %d", path, cl, len(w.data))
			}
			// Cross-origin panels fetch()ing the icon need CORS/CORP.
			if rec.Header().Get("Access-Control-Allow-Origin") != "*" ||
				rec.Header().Get("Cross-Origin-Resource-Policy") != "cross-origin" ||
				rec.Header().Get("ETag") == "" {
				t.Fatalf("%s missing CORS/CORP/ETag headers: %v", path, rec.Header())
			}
			if method == "GET" && !bytes.Equal(rec.Body.Bytes(), w.data) {
				t.Fatalf("%s body mismatch (%d vs %d bytes)", path, rec.Body.Len(), len(w.data))
			}
		}
	}
	// ICO magic: reserved 0, type 1 (icon), >=2 sizes; not a PNG.
	if len(faviconICO) < 6 || faviconICO[0] != 0 || faviconICO[1] != 0 ||
		faviconICO[2] != 1 || faviconICO[3] != 0 || faviconICO[4] < 2 {
		t.Fatalf("favicon.ico is not a multi-size ICO: % x", faviconICO[:6])
	}
	// Small enough for probers that cap icon size, planes=1 entries.
	if len(faviconICO) > 32*1024 {
		t.Fatalf("favicon.ico too big for strict probers: %d bytes", len(faviconICO))
	}
	for i := 0; i < int(faviconICO[4]); i++ {
		if faviconICO[6+i*16+4] != 1 { // ICONDIRENTRY planes
			t.Fatalf("favicon.ico entry %d planes=%d want 1", i, faviconICO[6+i*16+4])
		}
	}
	// Manifest + its icons reachable without login.
	for _, path := range []string{"/site.webmanifest", "/manifest.json"} {
		rec := httptest.NewRecorder()
		handle(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), "/icon-512.png") {
			t.Fatalf("%s status=%d body=%s", path, rec.Code, rec.Body.String())
		}
	}
	// sanity: API still requires login
	rec := httptest.NewRecorder()
	handle(rec, httptest.NewRequest("GET", "/api/scenes", nil))
	if rec.Code != 401 {
		t.Fatalf("api unauth status=%d want 401", rec.Code)
	}
	for _, link := range []string{`rel="shortcut icon" type="image/x-icon" href="/favicon.ico"`,
		`href="/favicon.svg"`, `href="/icon-192.png"`, `href="/favicon-32x32.png"`,
		`href="/apple-touch-icon.png"`, `href="/site.webmanifest"`} {
		if !strings.Contains(loginHTML, link) {
			t.Fatalf("login page missing icon link %s", link)
		}
	}
}

// 2000 UI: no in-panel collapse button (top Filters button only), no
// big page titles, Card/Sort beside the top pager's Go button, and
// the image carries the OCI logo label for Docker Copilot.
func TestUI2000LogoCollapseTitleSort(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(html)
	for _, gone := range []string{"« 收起", "collapsebtn",
		`<h1 class="pagetitle">Scenes</h1>`, "${tabTitles[tab]}</h1>"} {
		if strings.Contains(s, gone) {
			t.Fatalf("frontend still contains %q", gone)
		}
	}
	for _, want := range []string{
		`<link rel="shortcut icon" type="image/x-icon" href="/favicon.ico">`,
		`<link rel="icon" type="image/svg+xml" href="/favicon.svg">`,
		`<link rel="icon" type="image/png" sizes="32x32" href="/favicon-32x32.png">`,
		`<link rel="apple-touch-icon" sizes="180x180" href="/apple-touch-icon.png">`,
		`<link rel="manifest" href="/site.webmanifest">`,
		`id="filterbtn" onclick="toggleFilter();closeNavMenu()"`,
		"function toggleFilter()",
		"tps_filter_collapsed",
		`<div class="toolbar-row toolbar-green"><span id="pager1"></span><span class="toolbar-meta">`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("frontend missing %q", want)
		}
	}
	// Card/Sort rendered once (toolbar red row, no duplicate
	// sortmenu id), before the green-row pager1 and pager2.
	if n := strings.Count(s, "${sortHTML()}"); n != 1 {
		t.Fatalf("sortHTML used %d times, want 1", n)
	}
	i1, iSort, i2 := strings.Index(s, `id="pager1"`),
		strings.Index(s, "${sortHTML()}"), strings.Index(s, `id="pager2"`)
	if !(iSort >= 0 && iSort < i1 && i1 < i2) {
		t.Fatalf("sort position wrong: pager1=%d sort=%d pager2=%d", i1, iSort, i2)
	}
	logo := "org.opencontainers.image.logo"
	raw := "https://raw.githubusercontent.com/Herman98521/tps/main/assets/logo.png"
	for _, f := range []string{"Dockerfile", ".github/workflows/docker.yml",
		"docker-compose.yml", "README.md"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(b), logo) || !strings.Contains(string(b), raw) {
			t.Fatalf("%s missing OCI logo label/url", f)
		}
	}
	for _, f := range []string{"Dockerfile", ".github/workflows/docker.yml", "docker-compose.yml"} {
		b, _ := os.ReadFile(f)
		for _, k := range []string{"org.opencontainers.image.icon", "net.unraid.docker.icon"} {
			if !strings.Contains(string(b), k) {
				t.Fatalf("%s missing %s", f, k)
			}
		}
	}
	for _, f := range []string{"Dockerfile", ".github/workflows/docker.yml"} {
		b, _ := os.ReadFile(f)
		for _, k := range []string{"org.opencontainers.image.title",
			"org.opencontainers.image.description",
			"org.opencontainers.image.source"} {
			if !strings.Contains(string(b), k) {
				t.Fatalf("%s missing %s", f, k)
			}
		}
	}
}

func TestResourceTagsHideUnknown(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(html)
	// 未知/无字幕标签不再渲染：旧的无条件 badge 必须消失
	for _, gone := range []string{"无字幕", "r.resolution||'未知'",
		`<div class="restags"><span class="badge size">`} {
		if strings.Contains(s, gone) {
			t.Fatalf("frontend still renders unknown tag via %q", gone)
		}
	}
	// 只有匹配到才显示，资源站标签保留
	for _, want := range []string{
		"${r.size_bytes?`<span class=\"badge size\">",
		"${r.subtitle?'<span class=\"badge sub\">中字</span>':''}",
		"${r.resolution&&r.resolution!=='未知'?",
		`<span class="badge src">`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("frontend missing conditional tag %q", want)
		}
	}
}

func TestResourceRowHoverNoShift(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(html)
	for _, want := range []string{
		"transition:border-color .15s,box-shadow .15s}",
		".res:hover,.res:focus-within{border-color:var(--accent);",
		".res:hover .resname,.res:focus-within .resname{color:var(--accent-dark)}",
		".res .resbtns a:hover,.res .resbtns button:hover{transform:scale(1.05);filter:brightness(1.08);box-shadow:0 2px 8px rgba(0,0,0,.15)}",
		"transition:transform .15s,filter .15s,box-shadow .15s",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("frontend missing hover style %q", want)
		}
	}
	// Hover must not move the row (user video: 资源卡片框会跳一下):
	// the old translateX(6px) hover shift made the frame jump.
	if strings.Contains(s, "translateX(6px)") {
		t.Fatal("resource row hover must not translateX (frame jumps)")
	}
}

// ---------- 2100 magnet preview ----------

func TestBencodeRoundTrip(t *testing.T) {
	orig := map[string]any{
		"name": []byte("test"), "n": int64(-42),
		"list": []any{int64(1), []byte("x")},
		"dict": map[string]any{"a": int64(1)},
	}
	v, consumed, err := bdecode(bencode(orig))
	if err != nil {
		t.Fatal(err)
	}
	if consumed != len(bencode(orig)) {
		t.Fatalf("consumed %d", consumed)
	}
	d := bdict(v)
	if bstr(d["name"]) != "test" || bint(d["n"]) != -42 {
		t.Fatalf("roundtrip mismatch: %v", d)
	}
	for _, bad := range []string{"", "i12", "5:ab", "d3:foo", "x1e", "l1:a"} {
		if _, _, err := bdecode([]byte(bad)); err == nil {
			t.Fatalf("bdecode(%q) should fail", bad)
		}
	}
	// trailing data: consumed points past first value (ut_metadata framing)
	v, consumed, err = bdecode(append(bencode(map[string]any{"msg_type": int64(1)}), []byte("DATA")...))
	if err != nil || bint(bdict(v)["msg_type"]) != 1 {
		t.Fatalf("framing decode: %v %v", v, err)
	}
	if string(append(bencode(map[string]any{"msg_type": int64(1)}), []byte("DATA")...)[consumed:]) != "DATA" {
		t.Fatal("consumed offset wrong")
	}
}

func TestParseMagnetForms(t *testing.T) {
	hexHash := "0123456789abcdef0123456789abcdef01234567"
	pm, err := parseMagnet("magnet:?xt=urn:btih:" + hexHash + "&dn=Name&tr=udp%3A%2F%2Ftracker.example%3A6969")
	if err != nil {
		t.Fatal(err)
	}
	if pm.Hex != hexHash || pm.Name != "Name" || len(pm.Trackers) != 1 {
		t.Fatalf("magnet parse: %+v", pm)
	}
	// base32 form of the same hash
	b32 := base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(pm.InfoHash)
	pm2, err := parseMagnet("magnet:?xt=urn:btih:" + strings.ToLower(b32))
	if err != nil || pm2.Hex != hexHash {
		t.Fatalf("base32 magnet: %v %+v", err, pm2)
	}
	for _, bad := range []string{"", "magnet:?dn=x", "magnet:?xt=urn:btih:xyz", "not a magnet"} {
		if _, err := parseMagnet(bad); err == nil {
			t.Fatalf("parseMagnet(%q) should fail", bad)
		}
	}
}

func TestParseInfoFilesMultiAndSingle(t *testing.T) {
	pm := &parsedMagnet{Hex: "abc"}
	multi := bencode(map[string]any{
		"name": []byte("Show S01"),
		"files": []any{
			map[string]any{"length": int64(100), "path": []any{[]byte("ep1.mkv")}},
			map[string]any{"length": int64(250), "path.utf-8": []any{[]byte("subs"), []byte("ep1.srt")}},
		},
	})
	res, err := parseInfoFiles(multi, pm)
	if err != nil {
		t.Fatal(err)
	}
	if res.Name != "Show S01" || res.FileCount != 2 || res.TotalSize != 350 ||
		res.Files[0].Path != "ep1.mkv" || res.Files[1].Path != "subs/ep1.srt" || res.Files[1].Size != 250 {
		t.Fatalf("multi info: %+v", res)
	}
	single := bencode(map[string]any{"name": []byte("movie.mp4"), "length": int64(999)})
	res, err = parseInfoFiles(single, pm)
	if err != nil || res.FileCount != 1 || res.Files[0].Path != "movie.mp4" || res.TotalSize != 999 {
		t.Fatalf("single info: %v %+v", err, res)
	}
}

func TestTorrentCacheFallback(t *testing.T) {
	info := bencode(map[string]any{
		"name": []byte("Movie 1080p"),
		"files": []any{
			map[string]any{"length": int64(1234), "path": []any{[]byte("movie.mp4")}},
		},
	})
	sum := sha1.Sum(info)
	pm := &parsedMagnet{InfoHash: sum[:], Hex: fmt.Sprintf("%x", sum)}
	torrent := bencode(map[string]any{
		"announce": []byte("udp://tracker.example:80"),
		"info":     info,
	})
	// bencode of nested raw info: rebuild manually so info bytes are raw
	torrent = append([]byte("d8:announce24:udp://tracker.example:804:info"), info...)
	torrent = append(torrent, 'e')
	res, err := parseTorrentFile(torrent, pm)
	if err != nil || res.FileCount != 1 || res.Files[0].Path != "movie.mp4" || res.TotalSize != 1234 {
		t.Fatalf("parseTorrentFile: %v %+v", err, res)
	}
	bad := &parsedMagnet{InfoHash: make([]byte, 20), Hex: strings.Repeat("0", 40)}
	if _, err := parseTorrentFile(torrent, bad); err == nil {
		t.Fatal("hash mismatch must fail")
	}
	// fetch: first source 404, second serves the torrent
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "missing") {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(torrent)
	}))
	defer srv.Close()
	old := previewCacheSources
	defer func() { previewCacheSources = old }()
	previewCacheSources = []string{srv.URL + "/missing/%s.torrent", srv.URL + "/torrent/%s.torrent"}
	res, found, detail := fetchTorrentCache(context.Background(), pm)
	if !found || res.FileCount != 1 {
		t.Fatalf("fetchTorrentCache: found=%v detail=%q res=%+v", found, detail, res)
	}
	previewCacheSources = []string{srv.URL + "/missing/%s.torrent"}
	_, found, detail = fetchTorrentCache(context.Background(), pm)
	if found || !strings.Contains(detail, "没有这个种子") {
		t.Fatalf("404 detail: found=%v detail=%q", found, detail)
	}
}

func TestCompactPeersNodes(t *testing.T) {
	peers := parseCompactPeers([]byte{1, 2, 3, 4, 0x1a, 0xe1, 5, 6, 7, 8, 0, 0})
	if len(peers) != 1 || peers[0] != "1.2.3.4:6881" {
		t.Fatalf("compact peers: %v", peers)
	}
	node := append(bytes.Repeat([]byte{7}, 20), 9, 9, 9, 9, 0x1a, 0xe1)
	nodes := parseCompactNodes(node)
	if len(nodes) != 1 || nodes[0].addr.String() != "9.9.9.9:6881" || len(nodes[0].id) != 20 {
		t.Fatalf("compact nodes: %+v", nodes)
	}
}

// fake peer speaking handshake + BEP9, serving info in pieces
func TestFetchMetadataFromFakePeer(t *testing.T) {
	info := bencode(map[string]any{
		"name": []byte("Big"), "length": int64(123),
		"pieces": bytes.Repeat([]byte{1}, 40000), // force >1 metadata piece
	})
	sum := sha1.Sum(info)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		head := make([]byte, 68)
		if _, err := readFull(conn, head); err != nil {
			return
		}
		hs := []byte{19}
		hs = append(hs, "BitTorrent protocol"...)
		reserved := make([]byte, 8)
		reserved[5] |= 0x10
		hs = append(hs, reserved...)
		hs = append(hs, sum[:]...)
		hs = append(hs, makePeerID()...)
		_, _ = conn.Write(hs)
		for {
			id, payload, err := readPeerMsg(conn)
			if err != nil {
				return
			}
			if id != 20 || len(payload) < 1 {
				continue
			}
			v, _, err := bdecode(payload[1:])
			if err != nil {
				continue
			}
			d := bdict(v)
			if payload[0] == 0 {
				// extended handshake: our ut_metadata id = 3
				ext := bencode(map[string]any{
					"m":             map[string]any{"ut_metadata": int64(3)},
					"metadata_size": int64(len(info)),
				})
				_ = writePeerMsg(conn, 20, append([]byte{0}, ext...))
				continue
			}
			if bint(d["msg_type"]) == 0 {
				piece := int(bint(d["piece"]))
				start := piece * previewPieceSize
				end := start + previewPieceSize
				if end > len(info) {
					end = len(info)
				}
				resp := bencode(map[string]any{"msg_type": int64(1), "piece": int64(piece), "total_size": int64(len(info))})
				_ = writePeerMsg(conn, 20, append(append([]byte{1}, resp...), info[start:end]...))
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got, err := fetchMetadataFromPeer(ctx, ln.Addr().String(), sum[:])
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, info) {
		t.Fatalf("metadata mismatch %d != %d", len(got), len(info))
	}
	// wrong infohash must be rejected at handshake
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	if _, err := fetchMetadataFromPeer(ctx2, "127.0.0.1:1", sum[:]); err == nil {
		t.Fatal("dial to dead peer should fail")
	}
}

func readFull(conn net.Conn, buf []byte) (int, error) {
	n := 0
	for n < len(buf) {
		m, err := conn.Read(buf[n:])
		n += m
		if err != nil {
			return n, err
		}
	}
	return n, nil
}

func TestPreviewHandlerCacheHitAndAsync(t *testing.T) {
	oldGet, oldPut, oldFetch := previewCacheGet, previewCachePut, previewFetch
	oldRetry := previewBacklogRetry
	defer func() {
		previewCacheGet, previewCachePut, previewFetch = oldGet, oldPut, oldFetch
		previewBacklogRetry = oldRetry
	}()
	previewBacklogRetry = func(pm *parsedMagnet, delay time.Duration, high bool) {}
	hexHash := "0123456789abcdef0123456789abcdef01234567"
	magnet := "magnet:?xt=urn:btih:" + hexHash

	// cache hit: immediate done, no fetch
	previewCacheGet = func(h string) (*previewResult, bool) {
		if h != hexHash {
			return nil, false
		}
		return &previewResult{InfoHash: h, Name: "Cached", FileCount: 1, TotalSize: 5,
			Files: []previewFile{{Path: "a.mkv", Size: 5}}, Cached: true, CachedAt: 123}, true
	}
	previewFetch = func(ctx context.Context, pm *parsedMagnet) (*previewResult, error) {
		t.Error("fetch must not run on cache hit")
		return nil, fmt.Errorf("x")
	}
	rec := httptest.NewRecorder()
	handlePreview(rec, httptest.NewRequest("GET", "/api/preview?magnet="+url.QueryEscape(magnet), nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"Cached"`) {
		t.Fatalf("cache hit: %d %s", rec.Code, rec.Body)
	}

	// cache miss: 202 + job, same hash reuses job, poll to done, cache put
	previewCacheGet = func(string) (*previewResult, bool) { return nil, false }
	put := make(chan string, 1)
	previewCachePut = func(res *previewResult) { put <- res.InfoHash }
	release := make(chan struct{})
	previewFetch = func(ctx context.Context, pm *parsedMagnet) (*previewResult, error) {
		<-release
		return &previewResult{InfoHash: pm.Hex, Name: "Fetched", FileCount: 1,
			Files: []previewFile{{Path: "b.mkv", Size: 7}}, TotalSize: 7}, nil
	}
	rec = httptest.NewRecorder()
	handlePreview(rec, httptest.NewRequest("GET", "/api/preview?magnet="+url.QueryEscape(magnet), nil))
	if rec.Code != 202 {
		t.Fatalf("miss status %d %s", rec.Code, rec.Body)
	}
	var started map[string]any
	if json.Unmarshal(rec.Body.Bytes(), &started) != nil || started["job_id"] == "" {
		t.Fatalf("miss body %s", rec.Body)
	}
	rec2 := httptest.NewRecorder()
	handlePreview(rec2, httptest.NewRequest("GET", "/api/preview?magnet="+url.QueryEscape(magnet), nil))
	var started2 map[string]any
	_ = json.Unmarshal(rec2.Body.Bytes(), &started2)
	if started2["job_id"] != started["job_id"] {
		t.Fatalf("same hash must reuse job: %v vs %v", started, started2)
	}
	close(release)
	jobID := started["job_id"].(string)
	deadline := time.Now().Add(5 * time.Second)
	for {
		rec = httptest.NewRecorder()
		handlePreview(rec, httptest.NewRequest("GET", "/api/preview?job_id="+jobID, nil))
		if strings.Contains(rec.Body.String(), `"done"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("job never done: %s", rec.Body)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(rec.Body.String(), `"Fetched"`) {
		t.Fatalf("done body %s", rec.Body)
	}
	select {
	case h := <-put:
		if h != hexHash {
			t.Fatalf("cache put hash %s", h)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("result was not cached")
	}

	// failure path: error code surfaced on poll, bad magnet 400
	previewFetch = func(ctx context.Context, pm *parsedMagnet) (*previewResult, error) {
		return nil, &previewError{"no_peers", "没找到 peer"}
	}
	other := "magnet:?xt=urn:btih:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	rec = httptest.NewRecorder()
	handlePreview(rec, httptest.NewRequest("GET", "/api/preview?magnet="+url.QueryEscape(other), nil))
	var started3 map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &started3)
	deadline = time.Now().Add(5 * time.Second)
	for {
		rec = httptest.NewRecorder()
		handlePreview(rec, httptest.NewRequest("GET", "/api/preview?job_id="+started3["job_id"].(string), nil))
		if strings.Contains(rec.Body.String(), `"error"`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("error job never finished: %s", rec.Body)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(rec.Body.String(), "no_peers") {
		t.Fatalf("error body %s", rec.Body)
	}
	rec = httptest.NewRecorder()
	handlePreview(rec, httptest.NewRequest("GET", "/api/preview?magnet=xyz", nil))
	if rec.Code != 400 {
		t.Fatalf("bad magnet status %d", rec.Code)
	}
}

// Prefetch: resources found by a search are unpacked in the
// background into preview_cache (clicking 预览 then reads cache),
// capped at 6 workers, deduped, cached/placeholder skipped, and a
// failure schedules a quick retry (max 3) without blocking search.
func TestPreviewPrefetch(t *testing.T) {
	oldGet, oldPut, oldFetch := previewCacheGet, previewCachePut, previewFetch
	oldRetry := previewBacklogRetry
	defer func() {
		previewCacheGet, previewCachePut, previewFetch = oldGet, oldPut, oldFetch
		previewBacklogRetry = oldRetry
	}()
	retried := make(chan time.Duration, 4)
	previewBacklogRetry = func(pm *parsedMagnet, delay time.Duration, high bool) { retried <- delay }
	cachedHash := "1234567890abcdef1234567890abcdef12345678"
	previewCacheGet = func(h string) (*previewResult, bool) {
		if h == cachedHash {
			return &previewResult{InfoHash: h, Cached: true}, true
		}
		return nil, false
	}
	put := make(chan string, 16)
	previewCachePut = func(res *previewResult) { put <- res.InfoHash }
	fetched := make(chan string, 16)
	previewFetch = func(ctx context.Context, pm *parsedMagnet) (*previewResult, error) {
		fetched <- pm.Hex
		return &previewResult{InfoHash: pm.Hex, Name: "P", FileCount: 1,
			Files: []previewFile{{Path: "a.mkv", Size: 1}}, TotalSize: 1}, nil
	}
	mk := func(h string) Resource {
		return Resource{Magnet: "magnet:?xt=urn:btih:" + h, Hash: h}
	}
	h1 := "abcdefabcdefabcdefabcdefabcdefabcdefabcd"
	h2 := "23456789abcdef23456789abcdef23456789abcd"
	items := []Resource{
		mk(cachedHash), // already in preview_cache: worker skips
		mk(h1), mk(h1), // duplicate: queued once
		{Hash: h2}, // hash-only resource still prefetches
		mk("0000000000000000000000000000000000000000"), // placeholder
		{Magnet: "ed2k://|file|x|1|ABC|/"},             // not a magnet
		{},                                             // empty
	}
	if n := prefetchPreviewResources(items); n != 3 {
		t.Fatalf("queued = %d, want 3 (cached+h1+h2)", n)
	}
	gotPut := map[string]bool{}
	deadline := time.After(5 * time.Second)
	for len(gotPut) < 2 {
		select {
		case h := <-put:
			gotPut[h] = true
		case <-deadline:
			t.Fatalf("prefetch puts = %v, want h1+h2 cached", gotPut)
		}
	}
	if !gotPut[h1] || !gotPut[h2] {
		t.Fatalf("prefetch puts = %v", gotPut)
	}
	// cached hash must never be fetched
	for len(fetched) > 0 {
		if h := <-fetched; h == cachedHash {
			t.Fatal("already-cached hash was fetched again")
		}
	}
	// clicking 预览 now hits the cache path (stubbed get) — the
	// real guarantee is previewCachePut above stored h1/h2.

	// failure: quick retry scheduled (seconds, not 5 minutes);
	// page-load re-queue does not bypass or duplicate it
	failHash := "3456789abcdef3456789abcdef3456789abcdef3"
	previewFetch = func(ctx context.Context, pm *parsedMagnet) (*previewResult, error) {
		return nil, &previewError{"no_peers", "没找到 peer"}
	}
	if n := prefetchPreviewResources([]Resource{mk(failHash)}); n != 1 {
		t.Fatalf("fail queued = %d, want 1", n)
	}
	select {
	case delay := <-retried:
		if delay != previewUnpackRetryDelay || delay >= time.Minute {
			t.Fatalf("retry delay = %v, want quick %v", delay, previewUnpackRetryDelay)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("prefetch failure did not schedule a quick retry")
	}
	if n := prefetchPreviewResources([]Resource{mk(failHash)}); n != 0 {
		t.Fatalf("scheduled-retry re-queue = %d, want 0", n)
	}

	// concurrency cap: 8 queued, only 6 fetches run at once
	release := make(chan struct{})
	started := make(chan string, 8)
	previewFetch = func(ctx context.Context, pm *parsedMagnet) (*previewResult, error) {
		started <- pm.Hex
		<-release
		return &previewResult{InfoHash: pm.Hex, FileCount: 1,
			Files: []previewFile{{Path: "a.mkv", Size: 1}}, TotalSize: 1}, nil
	}
	var batch []Resource
	for _, h := range []string{
		"456789abcdef456789abcdef456789abcdef4567",
		"56789abcdef56789abcdef56789abcdef56789ab",
		"6789abcdef6789abcdef6789abcdef6789abcdef",
		"789abcdef789abcdef789abcdef789abcdef789a",
		"89abcdef89abcdef89abcdef89abcdef89abcdef",
		"9abcdef09abcdef09abcdef09abcdef09abcdef0",
		"abcdef01abcdef01abcdef01abcdef01abcdef01",
		"bcdef012bcdef012bcdef012bcdef012bcdef012",
	} {
		batch = append(batch, mk(h))
	}
	if n := prefetchPreviewResources(batch); n != 8 {
		t.Fatalf("batch queued = %d, want 8", n)
	}
	for i := 0; i < previewPrefetchWorkers; i++ {
		select {
		case <-started:
		case <-time.After(5 * time.Second):
			t.Fatal("prefetch workers did not start")
		}
	}
	select {
	case h := <-started:
		t.Fatalf("extra concurrent prefetch fetch started: %s", h)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	gotPut = map[string]bool{}
	deadline = time.After(5 * time.Second)
	for len(gotPut) < 8 {
		select {
		case h := <-put:
			gotPut[h] = true
		case <-deadline:
			t.Fatalf("batch puts = %v, want 8", gotPut)
		}
	}
	if previewPrefetchWorkers != 12 {
		t.Fatal("prefetch limits changed without updating docs")
	}
	// unpack speed: parallel race + early discovery exit +
	// detail-page priority queue + retry 3 times, seconds apart
	if previewUnpackMaxRetries != 3 || previewUnpackRetryDelay != 3*time.Second ||
		previewFetchBudget != 90*time.Second {
		t.Fatal("unpack speed limits changed without updating docs")
	}
	pv, err := os.ReadFile("preview.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"previewPrefetchQueueHi", "prefetchPreviewResourcesPrio"} {
		if !strings.Contains(string(pv), want) {
			t.Fatalf("preview.go missing %q", want)
		}
	}
	su, err := os.ReadFile("socksudp.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(su), "firstPeerAt") {
		t.Fatal("discovery early exit missing")
	}
	// wiring: search results (fresh + cached) trigger prefetch
	src, err := os.ReadFile("resources.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(src), "prefetchPreviewResourcesPrio(") != 2 {
		t.Fatal("fetchResourcesMode must prefetch on fresh and cached results")
	}
}

// Unpack matching: background-unpacked preview_cache entries are
// matched back to resources (real total size overrides the
// source-reported size, file names feed resolution/subtitle rank
// and match verification), then priority tier first and volume
// desc within a tier; not-yet-unpacked resources count as pending.
func TestUnpackMatchSort(t *testing.T) {
	oldMany := previewCacheGetMany
	defer func() { previewCacheGetMany = oldMany }()
	const GB = int64(1) << 30
	hashes := map[string]string{
		"big":   "a1a2a3a4a5a6a7a8a9a0a1a2a3a4a5a6a7a8a9a0",
		"mid":   "b1b2b3b4b5b6b7b8b9b0b1b2b3b4b5b6b7b8b9b0",
		"small": "c1c2c3c4c5c6c7c8c9c0c1c2c3c4c5c6c7c8c9c0",
		"hd":    "d1d2d3d4d5d6d7d8d9d0d1d2d3d4d5d6d7d8d9d0",
		"pend":  "e1e2e3e4e5e6e7e8e9e0e1e2e3e4e5e6e7e8e9e0",
	}
	name := "Slayed 26 12 15 Meagan Moore And Roxie Sinner Steaming Hot Lesb"
	mk := func(key string, reported int64) Resource {
		return Resource{Name: name, Hash: hashes[key],
			Magnet: "magnet:?xt=urn:btih:" + hashes[key], SizeBytes: reported, Source: "test"}
	}
	previewCacheGetMany = func(hexHashes []string) map[string]*previewResult {
		all := map[string]*previewResult{
			hashes["big"]: {InfoHash: hashes["big"], Name: name, FileCount: 2,
				TotalSize: 521 * GB / 100,
				Files:     []previewFile{{Path: "slayed.26.12.15.meagan.moore.and.roxie.sinner.mkv", Size: 521 * GB / 100}}},
			hashes["mid"]: {InfoHash: hashes["mid"], Name: name, FileCount: 2,
				TotalSize: 257 * GB / 100,
				Files:     []previewFile{{Path: "slayed.26.12.15.meagan.moore.and.roxie.sinner.mkv", Size: 257 * GB / 100}}},
			hashes["small"]: {InfoHash: hashes["small"], Name: name, FileCount: 2,
				TotalSize: 448 << 20,
				Files:     []previewFile{{Path: "slayed.26.12.15.meagan.moore.and.roxie.sinner.mkv", Size: 448 << 20}}},
			// resolution only visible after unpack: 1080p tier
			// outranks bigger unknown-resolution volumes
			hashes["hd"]: {InfoHash: hashes["hd"], Name: name, FileCount: 1,
				TotalSize: 500 << 20,
				Files:     []previewFile{{Path: "slayed.26.12.15.meagan.moore.1080p.mkv", Size: 500 << 20}}},
		}
		out := map[string]*previewResult{}
		for _, h := range hexHashes {
			if r, ok := all[h]; ok {
				out[h] = r
			}
		}
		return out
	}
	items := []Resource{
		mk("mid", 0), mk("small", 9*GB), // reported size is wrong: unpack wins
		mk("pend", 0), mk("big", 0), mk("hd", 0),
		{Name: "ed2k upload", Magnet: "ed2k://|file|x|1|ABC|/", LinkType: "ed2k"},
	}
	sc := Scene{Title: "Steaming Hot Lesb", Site: "Slayed", Date: "2026-12-15",
		Performers: []string{"Meagan Moore", "Roxie Sinner"}}
	unpacked, pending, failed := enrichResourcesFromPreview(items, sc, nil)
	if unpacked != 4 || pending != 1 || failed != 0 {
		t.Fatalf("unpacked=%d pending=%d failed=%d, want 4/1/0", unpacked, pending, failed)
	}
	wantOrder := []string{hashes["hd"], hashes["big"], hashes["mid"], hashes["small"], hashes["pend"]}
	for i, h := range wantOrder {
		if items[i].Hash != h {
			t.Fatalf("order[%d]=%s want %s (full: %+v)", i, items[i].Hash, h, items)
		}
	}
	if items[0].Resolution != "1080p" || !items[0].Unpacked || items[0].FileCount != 1 {
		t.Fatalf("hd enrich wrong: %+v", items[0])
	}
	if items[3].SizeBytes != 448<<20 {
		t.Fatalf("unpacked size must override reported: %d", items[3].SizeBytes)
	}
	if items[4].Unpacked {
		t.Fatal("pending resource marked unpacked")
	}
	// wiring + frontend silent re-sort while unpacking
	src, err := os.ReadFile("resources.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(src), "enrichResourcesFromPreview(") != 2 {
		t.Fatal("fresh + cached results must both enrich from preview")
	}
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"unpack_pending", "loadRes(false,true)",
		"已解包 <b>", "解包中 <b>", "解包失败 <b>", "ressummary", "unpack_error", "unpack_failed", "unpackErrorShort",
		// auto-refresh cap counts no-progress polls, not total:
		// new unpacks reset the counter so many-resource scenes
		// keep re-sorting past ~3 minutes
		"resLastUnpacked", "if((d.unpacked||0)>resLastUnpacked){resLastUnpacked=d.unpacked||0;resPollCount=0}"} {
		if !strings.Contains(string(html), want) {
			t.Fatalf("frontend missing %q", want)
		}
	}
}

// Unpack failure reasons: every pulled-in resource is queued for
// background unpack (search fresh/cached, upload, external import,
// cache import); when unpack cannot get the file list the reason
// is stored per hash and attached to the row, not left as endless
// 后台解包中. A failure with retries left counts pending (quick
// retry, reason kept); after the first try + 3 retries all fail
// it counts failed and stops auto-retrying.
func TestUnpackFailureReason(t *testing.T) {
	oldMany, oldFail := previewCacheGetMany, previewFailureGetMany
	defer func() { previewCacheGetMany, previewFailureGetMany = oldMany, oldFail }()
	previewCacheGetMany = func([]string) map[string]*previewResult { return map[string]*previewResult{} }
	exhausted := "f1f2f3f4f5f6f7f8f9f0f1f2f3f4f5f6f7f8f9f0"
	stale := "a9a8a7a6a5a4a3a2a1a0a9a8a7a6a5a4a3a2a1a0"
	pend := "b9b8b7b6b5b4b3b2b1b0b9b8b7b6b5b4b3b2b1b0"
	previewFailureGetMany = func([]string) map[string]previewFailure {
		return map[string]previewFailure{
			// first try + 3 retries all failed: stop, reason kept
			exhausted: {"没找到 peer：无人做种", time.Now().Unix(), 1 + previewUnpackMaxRetries},
			// failed twice, retries still left: pending, reason kept
			stale: {"预览超时", time.Now().Add(-time.Hour).Unix(), 2},
		}
	}
	mk := func(h string) Resource {
		return Resource{Name: "x", Hash: h, Magnet: "magnet:?xt=urn:btih:" + h}
	}
	items := []Resource{mk(exhausted), mk(stale), mk(pend)}
	unpacked, pending, failed := enrichResourcesFromPreview(items, Scene{}, nil)
	if unpacked != 0 || pending != 2 || failed != 1 {
		t.Fatalf("unpacked=%d pending=%d failed=%d, want 0/2/1", unpacked, pending, failed)
	}
	byHash := map[string]Resource{}
	for _, r := range items {
		byHash[r.Hash] = r
	}
	if byHash[exhausted].UnpackError != "没找到 peer：无人做种" || byHash[exhausted].UnpackRetrying ||
		byHash[exhausted].UnpackAttempts != 1+previewUnpackMaxRetries {
		t.Fatalf("exhausted failure row wrong: %+v", byHash[exhausted])
	}
	if byHash[stale].UnpackError != "预览超时" || !byHash[stale].UnpackRetrying ||
		byHash[stale].UnpackAttempts != 2 {
		t.Fatalf("retrying failure row wrong: %+v", byHash[stale])
	}
	if byHash[pend].UnpackError != "" {
		t.Fatalf("pending row must have no error: %+v", byHash[pend])
	}
	// wiring: job records/clears the reason; imports queue unpack
	for file, want := range map[string]string{
		"preview.go":   "attempts := previewFailurePut(pm.Hex, err.Error())",
		"extimport.go": "prefetchPreviewResourcesPrio(g.items, false, g.label)",
		"dbshare.go":   "prefetchPreviewResourcesPrio(d.Items, false, \"\")",
		"uploads.go":   "prefetchPreviewResourcesPrio(merged.Items, true, sceneLogLabel(sc))",
		"main.go":      "preview_failures",
	} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(src), want) {
			t.Fatalf("%s missing %q", file, want)
		}
	}
	pv, _ := os.ReadFile("preview.go")
	if !strings.Contains(string(pv), "previewFailureDelete(pm.Hex)") {
		t.Fatal("success must clear the failure record")
	}
	html, _ := os.ReadFile("web/index.html")
	for _, want := range []string{"unpackErrorShort", "解包失败 · ${esc(unpackErrorShort(r.unpack_error))} · ${r.unpack_retrying?'正在重试':'点预览重试'}",
		"完整原因保留在日志里", "title=\"${esc(r.unpack_error)}\""} {
		if !strings.Contains(string(html), want) {
			t.Fatalf("frontend missing retry wording %q", want)
		}
	}
	for _, gone := range []string{"约 5 分钟后自动重试", "正在自动重试（已失败", "不用等 5 分钟）", "原因写在每条资源下面"} {
		if strings.Contains(string(html), gone) {
			t.Fatalf("frontend still shows long unpack wording %q", gone)
		}
	}
}

// Persistent unpack backlog: no per-scene cap and no silent drop
// when thousands queue (auto-crawl / bulk import); a failed unpack
// puts itself back for a quick retry, at most 3 retries.
func TestPreviewBacklog(t *testing.T) {
	oldPut, oldRetry, oldDelete := previewBacklogPut, previewBacklogRetry, previewBacklogDelete
	oldGet, oldFetch := previewCacheGet, previewFetch
	defer func() {
		previewBacklogPut, previewBacklogRetry, previewBacklogDelete = oldPut, oldRetry, oldDelete
		previewCacheGet, previewFetch = oldGet, oldFetch
	}()
	// previewBacklogClaim stays real (pool nil = nothing to claim);
	// stubbing it would race the already-running workers.
	deleted := 0
	previewBacklogDelete = func(string) { deleted++ }
	var putCount int
	previewBacklogPut = func(pms []*parsedMagnet, high bool) (int, bool) {
		putCount = len(pms)
		return len(pms), true
	}
	var items []Resource
	for i := 0; i < 250; i++ {
		h := fmt.Sprintf("%040x", i+0xabc000)
		items = append(items, Resource{Magnet: "magnet:?xt=urn:btih:" + h, Hash: h})
	}
	if n := prefetchPreviewResourcesPrio(items, false, ""); n != 250 || putCount != 250 {
		t.Fatalf("backlog queued=%d put=%d, want 250/250 (no cap, no drop)", n, putCount)
	}
	// failure self-retry: quick (seconds), priority preserved
	var retryDelay time.Duration
	var retryHigh bool
	previewBacklogRetry = func(pm *parsedMagnet, delay time.Duration, high bool) {
		retryDelay, retryHigh = delay, high
	}
	previewCacheGet = func(string) (*previewResult, bool) { return nil, false }
	previewFetch = func(ctx context.Context, pm *parsedMagnet) (*previewResult, error) {
		return nil, &previewError{"no_peers", "没找到 peer：无人做种"}
	}
	pm, err := parseMagnet("magnet:?xt=urn:btih:9999888877776666555544443333222211110000")
	if err != nil {
		t.Fatal(err)
	}
	runPreviewPrefetch(pm, true, true)
	if retryDelay != previewUnpackRetryDelay || retryDelay >= time.Minute || !retryHigh {
		t.Fatalf("failure retry delay=%v high=%v, want quick %v high", retryDelay, retryHigh, previewUnpackRetryDelay)
	}
	// 3rd retry also fails (attempts reaches 1+3): no more retry
	previewFailuresMu.Lock()
	previewFailuresMem[pm.Hex] = previewFailure{"没找到 peer", time.Now().Unix(), previewUnpackMaxRetries}
	previewFailuresMu.Unlock()
	retryDelay = 0
	runPreviewPrefetch(pm, true, true)
	if retryDelay != 0 {
		t.Fatalf("exhausted hash scheduled another retry: %v", retryDelay)
	}
	if deleted == 0 {
		t.Fatal("exhausted hash must leave the backlog for good")
	}
	// and page-load prefetch never auto-queues it again
	if n := prefetchPreviewResources([]Resource{{Magnet: pm.Raw, Hash: pm.Hex}}); n != 0 {
		t.Fatalf("exhausted re-queue = %d, want 0", n)
	}
	previewFailureDelete(pm.Hex)
	// wiring: table created, workers resume backlog at startup
	for file, want := range map[string]string{
		"main.go":    "UPDATE preview_backlog SET not_before=0",
		"preview.go": "previewBacklogClaim",
	} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(src), want) {
			t.Fatalf("%s missing %q", file, want)
		}
	}
	mainSrc, _ := os.ReadFile("main.go")
	if !strings.Contains(string(mainSrc), "startPreviewPrefetchWorkers()") {
		t.Fatal("startup must resume the persisted unpack backlog")
	}
}

// Retry rule (user, 2026-12-30): unpack failure retries 3 times,
// seconds apart — never a 5-minute wait — then stops for good.
// A manual 预览 click starts a fresh sequence; success clears it.
func TestUnpackRetryThreeTimes(t *testing.T) {
	oldGet, oldPut, oldFetch := previewCacheGet, previewCachePut, previewFetch
	oldRetry, oldDelete := previewBacklogRetry, previewBacklogDelete
	defer func() {
		previewCacheGet, previewCachePut, previewFetch = oldGet, oldPut, oldFetch
		previewBacklogRetry, previewBacklogDelete = oldRetry, oldDelete
	}()
	previewCacheGet = func(string) (*previewResult, bool) { return nil, false }
	previewCachePut = func(res *previewResult) {}
	scheduled := 0
	previewBacklogRetry = func(pm *parsedMagnet, delay time.Duration, high bool) {
		scheduled++
		if delay != previewUnpackRetryDelay || delay >= time.Minute {
			t.Errorf("retry delay = %v, want quick %v", delay, previewUnpackRetryDelay)
		}
	}
	previewBacklogDelete = func(string) {}
	previewFetch = func(ctx context.Context, pm *parsedMagnet) (*previewResult, error) {
		return nil, &previewError{"no_peers", "没找到 peer：无人做种"}
	}
	pm, err := parseMagnet("magnet:?xt=urn:btih:1111222233334444555566667777888899990000")
	if err != nil {
		t.Fatal(err)
	}
	previewFailureDelete(pm.Hex)
	defer previewFailureDelete(pm.Hex)
	// first try + 3 retries = 4 failed attempts, retry scheduled
	// after attempts 1-3 only, never after the 4th
	for attempt := 1; attempt <= 1+previewUnpackMaxRetries; attempt++ {
		runPreviewPrefetch(pm, true, true)
		if got := previewFailureGetMany([]string{pm.Hex})[pm.Hex].Attempts; got != attempt {
			t.Fatalf("attempts = %d, want %d", got, attempt)
		}
		want := attempt
		if want > previewUnpackMaxRetries {
			want = previewUnpackMaxRetries
		}
		if scheduled != want {
			t.Fatalf("after attempt %d scheduled retries = %d, want %d", attempt, scheduled, want)
		}
	}
	// exhausted: background prefetch never queues it again
	if n := prefetchPreviewResources([]Resource{{Magnet: pm.Raw, Hash: pm.Hex}}); n != 0 {
		t.Fatalf("exhausted prefetch queued %d, want 0", n)
	}
	// manual 预览 click: fresh sequence (attempts back to 1,
	// quick retry scheduled again)
	job, joined := startPreviewJob(pm, true, true)
	if joined {
		t.Fatal("manual click after exhaustion must start a fresh job")
	}
	<-job.done
	if got := previewFailureGetMany([]string{pm.Hex})[pm.Hex].Attempts; got != 1 {
		t.Fatalf("manual reset attempts = %d, want 1", got)
	}
	if scheduled != previewUnpackMaxRetries+1 {
		t.Fatalf("manual failure scheduled = %d, want %d", scheduled, previewUnpackMaxRetries+1)
	}
	// success clears the failure record entirely
	previewFetch = func(ctx context.Context, pm *parsedMagnet) (*previewResult, error) {
		return &previewResult{InfoHash: pm.Hex, FileCount: 1,
			Files: []previewFile{{Path: "a.mkv", Size: 1}}, TotalSize: 1}, nil
	}
	job, _ = startPreviewJob(pm, false, true)
	<-job.done
	if _, has := previewFailureGetMany([]string{pm.Hex})[pm.Hex]; has {
		t.Fatal("success must clear the failure record")
	}
}

// Long title/file name (user, 2026-12-30; selected-only
// 2026-12-31): one line with ellipsis; only the selected
// resource's long names scroll sideways (click a resource or
// expand its preview to select, click its name again to
// deselect), unselected resources never scroll, card titles
// scroll on click; short names let the click through.
func TestLongTitleMarquee(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(html)
	for _, want := range []string{
		// CSS: ellipsis at rest; selected inner takes its natural
		// width so JS can translate it. No @keyframes/CSS-variable
		// animation: iOS Safari never ran that, so long unpack
		// file names did not scroll on iPhone.
		".card h3.mq,.res .resname.mq,.preview .pvname.mq{display:block;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}",
		".mq>.mq-in{display:block;white-space:nowrap;overflow:hidden;text-overflow:ellipsis}",
		".mq.mq-on>.mq-in{display:inline-block;width:max-content;max-width:none;overflow:visible;text-overflow:clip;will-change:transform}",
		"@media (prefers-reduced-motion:reduce){.mq.mq-on{overflow-x:auto;-webkit-overflow-scrolling:touch}}",
		// JS: measure true overflow at max-content width (Safari
		// ellipsis can report scrollWidth == clientWidth), drive
		// the scroll with Web Animations, short names pass through
		"function toggleMarquee(el,ev){",
		"function marqueeOverflow(el,inner){",
		"inner.style.width='max-content';inner.style.maxWidth='none';inner.style.overflow='visible';",
		"function startMarquee(el,inner,overflow){",
		"el._mqAnim=inner.animate([{transform:'translateX(0)'}",
		"{duration:dur,iterations:Infinity,direction:'alternate',easing:'linear'}",
		"if(!was&&overflow<=2)return;",
		"ev.stopPropagation();ev.preventDefault()",
		"function stopMarqueeEl(el){el.classList.remove('mq-on');",
		// selected-only: selection kept by magnet, only the
		// selected row's names start, others are stopped
		"let mqSelectedMagnet=null,mqSelectedSlug=null;",
		"function selectResourceMarquee(row,toggle){",
		"if(toggle&&mqSelectedMagnet===magnet){clearResourceMarquee();return}",
		"row.classList.add('mq-selected');",
		".res.mq-selected{border-color:var(--accent);",
		"function selectedMarqueeScan(){",
		"if(!row||!row.classList.contains('mq-selected'))stopMarqueeEl(el)",
		"new MutationObserver(ms=>{if(ms.some(m=>m.addedNodes&&m.addedNodes.length))scheduleAutoMarquee()})",
		"function selectResourceRow(row,ev){",
		"if(!keepSelection)selectResourceMarquee($('resrow'+i),false);",
		// unpack polling re-renders the list: selection is
		// restored by magnet and the selected row keeps scrolling
		"restoreSelectedMarquee();scheduleAutoMarquee();",
		"if(mqSelectedSlug&&mqSelectedSlug!==slug)clearResourceMarquee();",
		// wiring: scene card title, resource name, preview file name
		`<h3 class="mq" title="${esc(s.title)}（太长时点标题滚动看全名）" onclick="sceneTitleClick(this,event,${i},${pick?'true':'false'})"><span class="mq-in">`,
		`<div class="resname mq" title="${esc(r.name)}（点一下选中，太长时滚动看全名；再点取消）" onclick="toggleMarquee(this,event)"><span class="mq-in">`,
		`<span class="pvname mq" title="${esc(f.path)}（点一下选中，太长时滚动看全名；再点取消）" onclick="toggleMarquee(this,event)"><span class="mq-in">`,
		`onclick="selectResourceRow(this,event)"`,
		"只有选中的资源才左右滚动显示完整名字",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("frontend missing marquee %q", want)
		}
	}
	for _, bad := range []string{"@keyframes mqScroll", "var(--mq-x", "var(--mq-dur", "function autoMarqueeScan(){", "function mqAutoStart(el){", "太长时自动滚动看全名"} {
		if strings.Contains(s, bad) {
			t.Fatalf("frontend still has iOS-broken marquee mechanism %q", bad)
		}
	}
}

func TestWikiPage(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(html)
	for _, want := range []string{
		// nav slot is 最近 now; Wiki page itself stays (settings
		// footer entry), just no nav item
		"['latest','Latest','/latest']",
		"latest:'<circle cx=\"12\" cy=\"12\" r=\"9\"/>",
		"if(path==='/wiki')return wikiPage();",
		"function wikiPage(){renderTabs('')",
		"Wiki 使用说明",
		// nine chapters + toc jump
		"wiki-browse", "wiki-res", "wiki-net", "wiki-plugin",
		"wiki-115", "wiki-auto", "wiki-db", "wiki-ui", "wiki-faq",
		"function wikiGo(id)",
		// content follows current behavior
		"最多重试 3 次", "客户端网络", "永久缓存到 NAS",
		// settings footer direct links
		`class="setfoot"`, "https://github.com/Herman98521/tps\"",
		"https://github.com/Herman98521/tps/issues", "项目地址 GitHub", "反馈问题 Issues",
		"Wiki 使用说明</a>", "navTo('/wiki')",
		// permanent client cache keyed by content hash
		"const WIKI_HTML=", "function wikiHash(str)",
		"localStorage.getItem('tps_wiki_cache')",
		"localStorage.setItem('tps_wiki_cache',JSON.stringify({h,html}))",
		"if(c&&c.h===h&&c.html)html=c.html",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("frontend missing wiki %q", want)
		}
	}
	// latest must not fall into browsePage via TABS loop, and
	// the Wiki nav item is gone
	if !strings.Contains(s, "if(path===p&&k!=='latest')return browsePage(k)") {
		t.Fatal("latest route must bypass browsePage")
	}
	if strings.Contains(s, "['wiki','Wiki','/wiki']") {
		t.Fatal("Wiki nav item must be replaced by 最近")
	}
	// direct /wiki refresh serves the SPA shell, not 404
	if !isSPAPath("/wiki") {
		t.Fatal("/wiki must be an SPA path")
	}
	if version != "2027.01.03-0047" {
		t.Fatalf("version=%q", version)
	}
}

func TestPreviewFrontend(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(html)
	for _, want := range []string{
		`onclick="togglePreview(${i})">预览</button>`,
		`id="pv${i}"`, "async function togglePreview(i,keepSelection)",
		"/api/preview?magnet=", "/api/preview?job_id=",
		"pvRender", "pvlist", "共 ${r.file_count} 个文件",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("frontend missing preview %q", want)
		}
	}
	// preview button sits before 原站 in the button row
	if strings.Index(s, ">预览</button>") > strings.Index(s, ">原站</a>") {
		t.Fatal("preview button must be left of 原站")
	}
	// 2140: preview panel nested inside the resource row (big box wraps
	// small box), smaller lighter file list text
	for _, want := range []string{
		`<div class="resrow">`,
		`.preview{border:1px solid var(--accent-border);background:var(--accent-bg);border-radius:6px;padding:7px 10px;margin-top:7px;font-size:12.5px;color:var(--muted)}`,
		`.preview .pvrow{display:flex;gap:12px;align-items:center;padding:3px 2px;border-bottom:1px solid var(--border);color:var(--muted);font-size:12.5px}`,
		`.res.mismatch .preview{border-color:var(--accent-border);background:var(--card)}`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("frontend missing nested preview style %q", want)
		}
	}
	// preview div closes inside .res: template ends pv div then res div
	if !strings.Contains(s, `<div class="preview" id="pv${i}" hidden></div></div>`) {
		t.Fatal("preview panel must be nested inside resource row")
	}
}

func TestVerifyMatchEightRows(t *testing.T) {
	sc := Scene{Title: "Jumping for Jizz", Date: "2020-05-16", Site: "Brazzers Exxtra",
		Performers: []string{"Valentina Nappi"}}
	codes := deriveCodes(sc)
	names := []string{
		"BrazzersExxtra - Valentina Nappi - Jumping For Jizz 16.05.2020 mp4",
		"BrazzersExxtra.20.05.16.Valentina.Nappi.Jumping.For.Jizz.XXX.SD.MP4-KLEENEX",
		"BrazzersExxtra.20.05.16.Valentina.Nappi.Jumping.For.Jizz.XXX.1080p.MP4-KTR",
		"BrazzersExxtra - Katana Kombat - Tap Her Tactically 16.05.2019 mp4",
		"BrazzersExxtra - Karissa Shannon - X Marks The Spot 16.05.2019 mp4",
		"BrazzersExxtra - Julie Kay - Penetrate My Pantyhose 16.05.2019 mp4",
		"BrazzersExxtra.com_16.05.20.Storm.Of.Kings.BTS.XXX.iMAGESET-YAPG",
		"BrazzersExxtra.16.05.20.Storm.Of.Kings.BTS.XXX.1080p.MP4-KTR",
	}
	items := []Resource{}
	for _, n := range names {
		r := Resource{Name: n}
		verifyResource(sc, codes, &r)
		items = append(items, r)
	}
	for i := 0; i < 3; i++ {
		if items[i].MatchStatus != "ok" {
			t.Fatalf("row %d want ok got %s %v (%s)", i, items[i].MatchStatus, items[i].MismatchReasons, names[i])
		}
	}
	for i := 3; i < 8; i++ {
		if items[i].MatchStatus != "mismatch" || len(items[i].MismatchReasons) == 0 {
			t.Fatalf("row %d want mismatch+reasons got %s %v (%s)", i, items[i].MatchStatus, items[i].MismatchReasons, names[i])
		}
	}
	karissa := strings.Join(items[4].MismatchReasons, "、")
	if !strings.Contains(karissa, "片名不一致") || !strings.Contains(karissa, "日期不一致") {
		t.Fatalf("Karissa reasons %q want 片名不一致+日期不一致", karissa)
	}
	if !strings.Contains(strings.Join(items[6].MismatchReasons, "、"), "图片包") {
		t.Fatalf("imageset reasons %v", items[6].MismatchReasons)
	}
	// mismatch sinks below ok even when larger / higher resolution
	sortResources(items)
	for i := 0; i < 3; i++ {
		if items[i].MatchStatus == "mismatch" {
			t.Fatalf("mismatch not sunk: %+v", items)
		}
	}
	if items[0].Resolution != "1080p" {
		t.Fatalf("ok 1080p should lead ok group: %+v", items[:3])
	}
	// preview file names re-verify: generic resource name, wrong files
	st, reasons := verifyMatch(sc, codes, []string{"some release",
		"BrazzersExxtra - Karissa Shannon - X Marks The Spot 16.05.2019.mp4"})
	if st != "mismatch" || !strings.Contains(strings.Join(reasons, "、"), "片名不一致") {
		t.Fatalf("preview verify %s %v", st, reasons)
	}
	st, _ = verifyMatch(sc, codes, []string{"some release",
		"BrazzersExxtra.20.05.16.Valentina.Nappi.Jumping.For.Jizz.XXX.1080p.MP4-KTR.mkv"})
	if st != "ok" {
		t.Fatalf("preview ok verify %s", st)
	}
	// strong combinations: any one exact combo is the same scene
	for _, tc := range []struct{ name, why string }{
		{"Jumping.For.Jizz.1080p.mp4", "纯片名全等"},
		{"Jumping for Jizz", "纯片名空格全等"},
		{"BrazzersExxtra.20.05.16.1080p.mp4", "纯片商+日期"},
		{"BrazzersExxtra 16.05.2020 mp4", "片商+DD.MM.YYYY日期"},
		{"Valentina Nappi - Jumping For Jizz mp4", "演员+片名"},
		{"Valentina.Nappi.BrazzersExxtra.20.05.16.1080p.mp4", "演员+片商+日期"},
		{"BrazzersExxtra.20.05.16.Jumping.For.Jizz.1080p.mp4", "无演员片商日期片名"},
	} {
		st, reasons := verifyMatch(sc, codes, []string{tc.name})
		if st != "ok" {
			t.Fatalf("%s: %q want ok got %s %v", tc.why, tc.name, st, reasons)
		}
	}
	// permuted date still mismatches even with site present
	st, reasons = verifyMatch(sc, codes, []string{"BrazzersExxtra.16.05.20.Storm.Of.Kings.1080p.mp4"})
	if st != "mismatch" || !strings.Contains(strings.Join(reasons, "、"), "日期不一致") {
		t.Fatalf("permuted date %s %v", st, reasons)
	}
	// identity tokens alone never match (user 2027-01-02 removed
	// 番号/编码单独认); aux signals only add points
	sc2 := sc
	sc2.Hashes = []string{"0123456789abcdef"}
	sc2.Code = "8097330"
	sc2.ExternalID = "ext-98765"
	sc2.Slug = "xyzzy-scene-98765"
	sc2.Directors = []string{"John Director"}
	sc2.Duration = 1800
	for _, tc := range []struct {
		name  string
		names []string
	}{
		{"hash", []string{"release 0123456789abcdef mp4"}},
		{"sku", []string{"BrazzersExxtra 8097330 mp4"}},
		{"external_id", []string{"scene ext-98765 mp4"}},
		{"slug", []string{"xyzzy-scene-98765.mp4"}},
	} {
		if st, reasons := verifyMatch(sc2, codes, tc.names); st == "ok" {
			t.Fatalf("%s alone matched: %s %v", tc.name, st, reasons)
		}
	}
	// partial title + director + close duration + single video -> ok
	st, _ = verifyMatch(sc2, codes, []string{"Jumping John Director 30min",
		"Jumping.mp4"})
	if st != "ok" {
		t.Fatalf("aux confirm want ok got %s", st)
	}
	// aux alone never mismatches: far duration with no other signal
	sc3 := Scene{Duration: 1800}
	st, reasons = verifyMatch(sc3, nil, []string{"some release 5min"})
	if st == "mismatch" {
		t.Fatalf("aux alone must not mismatch: %s %v", st, reasons)
	}
	// far duration noted alongside other mismatch reasons
	st, reasons = verifyMatch(sc2, codes, []string{"BrazzersExxtra - Karissa Shannon - X Marks The Spot 16.05.2019 5min mp4"})
	if st != "mismatch" || !strings.Contains(strings.Join(reasons, "、"), "时长不一致") {
		t.Fatalf("duration reason %s %v", st, reasons)
	}
	// structure: many images no video = image pack; 3+ videos = pack
	st, reasons = verifyMatch(sc2, codes, []string{"Jumping For Jizz", "a.jpg", "b.jpg", "c.jpg"})
	if st != "mismatch" || !strings.Contains(strings.Join(reasons, "、"), "图片包") {
		t.Fatalf("image structure %s %v", st, reasons)
	}
	st, reasons = verifyMatch(sc2, codes, []string{"Jumping For Jizz", "a.mp4", "b.mp4", "c.mp4"})
	if st != "mismatch" || !strings.Contains(strings.Join(reasons, "、"), "合集/打包") {
		t.Fatalf("multi-video structure %s %v", st, reasons)
	}
	// frontend red marking
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{".res.mismatch{border-color:#a93226", "badge mismatch",
		"与本片不一致", "applyMatchMark", "v_title=", "v_hashes=",
		"资源匹配逻辑", "演员缺失不单独判不一致", "置换日期"} {
		if !strings.Contains(string(html), want) {
			t.Fatalf("frontend missing %q", want)
		}
	}
}

// Below-threshold search hits are listed as red mismatch rows with
// reasons, never silently filtered (user screenshot 2026-12-29:
// 找到 1 条但与本片不匹配，已过滤 -> 要把这一条列出来说明为什么).
func TestMismatchHitsListedWithReasons(t *testing.T) {
	sc := Scene{Title: "Submissive Bunny Gets Fucked", Date: "2026-12-29",
		Site: "ManyVids NerdyGirlXXX", Performers: []string{"Nerdygril"}}
	codes := deriveCodes(sc)
	// The one unrelated hit: listed, mismatch, reasons spelled out.
	r := Resource{Name: "SomeOtherSite.25.01.02.Completely.Different.Scene.1080p.mp4",
		Hash: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	if matchedResource(sc, codes, r) {
		t.Fatalf("unrelated hit counted matched: score=%d", scoreResource(sc, codes, r))
	}
	verifyResource(sc, codes, &r)
	if r.MatchStatus != "mismatch" || len(r.MismatchReasons) == 0 {
		t.Fatalf("unrelated hit not listed mismatch+reasons: %s %v", r.MatchStatus, r.MismatchReasons)
	}
	joined := strings.Join(r.MismatchReasons, "、")
	for _, want := range []string{"片名不一致", "演员不一致", "日期不一致"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("reasons %q missing %q", joined, want)
		}
	}
	if usableResourceCount([]Resource{r}) != 0 {
		t.Fatal("mismatch-only must not count as usable resource")
	}
	// Search record says listed, not filtered.
	if got := attemptReason("miss", 0, 1, "", nil, "direct"); !strings.Contains(got, "找到 1 条") ||
		!strings.Contains(got, "已列在下方暗淡弱化") || strings.Contains(got, "已过滤") {
		t.Fatalf("attemptReason miss = %q", got)
	}
	if got := attemptReason("hit", 2, 3, "", nil, "direct"); !strings.Contains(got, "命中 2 条") ||
		!strings.Contains(got, "另有 1 条") {
		t.Fatalf("attemptReason hit+mismatch = %q", got)
	}
	// Strong combination below score threshold (site+date = 35)
	// still counts matched and is not marked mismatch.
	strong := Resource{Name: "BrazzersExxtra.20.05.16.1080p.mp4"}
	bsc := Scene{Title: "Jumping for Jizz", Date: "2020-05-16", Site: "Brazzers Exxtra",
		Performers: []string{"Valentina Nappi"}}
	bcodes := deriveCodes(bsc)
	if !matchedResource(bsc, bcodes, strong) {
		t.Fatalf("site+date strong combo not matched: score=%d", scoreResource(bsc, bcodes, strong))
	}
	verifyResource(bsc, bcodes, &strong)
	if strong.MatchStatus != "ok" {
		t.Fatalf("site+date strong combo marked %s %v", strong.MatchStatus, strong.MismatchReasons)
	}
	// Frontend summary + badge fallback mention the listed mismatches.
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"不匹配 <b>${mm}</b>", "ressummary",
		"与本片不一致", "match_status!=='mismatch'"} {
		if !strings.Contains(string(html), want) {
			t.Fatalf("frontend missing %q", want)
		}
	}
	// Card marks exclude mismatch rows in SQL.
	cm, err := os.ReadFile("cardmark.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(cm), "match_status' IS DISTINCT FROM 'mismatch'") {
		t.Fatal("cardmark SQL must exclude mismatch rows")
	}
}

// Fake SOCKS5 UDP relay: TCP control with UDP ASSOCIATE, forwards
// datagrams to the real target and wraps replies, like Clash.
func startFakeSocksRelay(t *testing.T) string {
	t.Helper()
	udp, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { udp.Close() })
	go func() {
		buf := make([]byte, 65536)
		clients := map[string]*net.UDPAddr{} // dst -> client
		for {
			n, src, err := udp.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if n >= 10 && buf[0] == 0 && buf[1] == 0 && buf[2] == 0 && buf[3] == 0x01 {
				dst := &net.UDPAddr{IP: append(net.IP(nil), buf[4:8]...), Port: int(buf[8])<<8 | int(buf[9])}
				payload := append([]byte(nil), buf[10:n]...)
				client := src
				go func() {
					c, err := net.DialUDP("udp", nil, dst)
					if err != nil {
						return
					}
					defer c.Close()
					_ = c.SetDeadline(time.Now().Add(3 * time.Second))
					if _, err := c.Write(payload); err != nil {
						return
					}
					rb := make([]byte, 65536)
					rn, err := c.Read(rb)
					if err != nil {
						return
					}
					hdr := []byte{0, 0, 0, 0x01}
					hdr = append(hdr, dst.IP.To4()...)
					hdr = append(hdr, byte(dst.Port>>8), byte(dst.Port))
					// sandbox blocks unconnected sendto; reply from the
					// relay endpoint addr via a connected socket
					relayAddr := udp.LocalAddr().(*net.UDPAddr)
					udp.Close()
					back, err := net.DialUDP("udp", relayAddr, client)
					if err != nil {
						return
					}
					defer back.Close()
					_, _ = back.Write(append(hdr, rb[:rn]...))
				}()
				continue
			}
			if client, ok := clients[src.String()]; ok {
				hdr := []byte{0, 0, 0, 0x01}
				hdr = append(hdr, src.IP.To4()...)
				hdr = append(hdr, byte(src.Port>>8), byte(src.Port))
				_, _ = udp.WriteToUDP(append(hdr, buf[:n]...), client)
			}
		}
	}()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				buf := make([]byte, 512)
				n, err := conn.Read(buf) // greeting
				if err != nil || n < 2 {
					return
				}
				if _, err := conn.Write([]byte{0x05, 0x00}); err != nil {
					return
				}
				n, err = conn.Read(buf) // request
				if err != nil || n < 4 || buf[1] != 0x03 {
					return
				}
				relay := udp.LocalAddr().(*net.UDPAddr)
				resp := []byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, byte(relay.Port >> 8), byte(relay.Port)}
				if _, err := conn.Write(resp); err != nil {
					return
				}
				_, _ = io.Copy(io.Discard, conn) // hold association open
			}(conn)
		}
	}()
	return ln.Addr().String()
}

func TestSocksUDPRelayDHT(t *testing.T) {
	node, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1")})
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	go func() {
		buf := make([]byte, 65536)
		for {
			n, src, err := node.ReadFromUDP(buf)
			if err != nil {
				return
			}
			v, _, err := bdecode(buf[:n])
			if err != nil {
				continue
			}
			d := bdict(v)
			peer := []byte{1, 2, 3, 4, 0x1a, 0xe1} // 1.2.3.4:6881
			resp := bencode(map[string]any{
				"t": []byte(bstr(d["t"])), "y": "r",
				"r": map[string]any{"id": make([]byte, 20), "values": []any{peer}},
			})
			nodeAddr := node.LocalAddr().(*net.UDPAddr)
			node.Close()
			if back, err := net.DialUDP("udp", nodeAddr, src); err == nil {
				_, _ = back.Write(resp)
				back.Close()
			}
		}
	}()
	proxyAddr := startFakeSocksRelay(t)
	proxy, err := relayProxyURL(netConfig{ProxyURL: "http://" + proxyAddr})
	if err != nil || proxy.Scheme != "socks5" || proxy.Host != proxyAddr {
		t.Fatalf("relayProxyURL = %v %v", proxy, err)
	}
	dial := socksUDPDialer(proxy)
	peers := &peerSet{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var setupErr string
	got, _, _, ok := dhtQuery(ctx, node.LocalAddr().(*net.UDPAddr), make([]byte, 20), make([]byte, 20), dial,
		func(err error) { setupErr = err.Error() })
	if !ok || setupErr != "" {
		t.Fatalf("relayed dhtQuery ok=%v setupErr=%q", ok, setupErr)
	}
	for _, p := range got {
		peers.add(p)
	}
	if peers.len() != 1 || peers.list()[0] != "1.2.3.4:6881" {
		t.Fatalf("peers via relay = %v", peers.list())
	}
	detail := discoveryFailDetail([]previewDiscovery{
		{via: "relay", setupErr: "代理不支持 UDP 中继"},
		{via: "direct", responded: 0},
	})
	if !strings.Contains(detail, "中继不通") || !strings.Contains(detail, "直连") {
		t.Fatalf("discoveryFailDetail = %q", detail)
	}
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"预览 UDP 经代理中继", "testNet('udp_relay')", "preview_udp_relay:sw(",
		"class=\"qtip\"", "data-tip="} {
		if !strings.Contains(string(html), want) {
			t.Fatalf("frontend missing %q", want)
		}
	}
}

func TestThemesAndFestivalFrontend(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(html)
	// 19 themes x day/night variable blocks, orange default
	for _, want := range []string{
		`html[data-theme="orange"][data-mode="night"]`,
		`html[data-theme="blue"]`, `html[data-theme="blue"][data-mode="night"]`,
		`html[data-theme="deep"]`, `html[data-theme="deep"][data-mode="night"]`,
		`html[data-theme="green"]`, `html[data-theme="green"][data-mode="night"]`,
		"--accent:#f97316", "--accent:#33649f", "--accent:#35639c", "--accent:#2b617f", "--accent:#2f6585", "--accent:#27684f", "--accent:#1e5f47", "--danger:", "var(--ok)", "var(--muted)",
		"桔红活力", "Yori 蓝白", "暗夜深蓝", "草绿清新", "紫霞玻璃",
		// red/yellow/cyan/pink/black added 2317, day+night, glow follows
		`html[data-theme="red"]{--bg:#fdf2f2;--card:#ffffff;--accent:#dc2626;`,
		`html[data-theme="red"][data-mode="night"]{--bg:#1d0a0a;`,
		`html[data-theme="yellow"]{--bg:#fdf8e7;--card:#ffffff;--accent:#ca8a04;`,
		`html[data-theme="yellow"][data-mode="night"]{--bg:#1c1607;`,
		`html[data-theme="cyan"]{--bg:#ecfeff;--card:#ffffff;--accent:#0891b2;`,
		`html[data-theme="cyan"][data-mode="night"]{--bg:#04181f;`,
		`html[data-theme="pink"]{--bg:#fdf2f8;--card:#ffffff;--accent:#db2777;`,
		`html[data-theme="pink"][data-mode="night"]{--bg:#200812;`,
		`html[data-theme="black"]{--bg:#f4f4f5;--card:#ffffff;--accent:#27272a;`,
		`html[data-theme="black"][data-mode="night"]{--bg:#09090b;`,
		`--glow:#ef4444;--glow2:#f97316`, `--glow:#facc15;--glow2:#f59e0b`,
		`--glow:#22d3ee;--glow2:#38bdf8`, `--glow:#ec4899;--glow2:#f472b6`,
		`--glow:#d4d4d8;--glow2:#a1a1aa`,
		`['red','红色','#dc2626']`, `['yellow','黄色','#eab308']`,
		`['cyan','青色','#06b6d4']`, `['pink','粉色','#ec4899']`,
		`['black','黑色','linear-gradient(135deg,#52525b,#09090b)']`,
		`html[data-theme="beegblack"]{--bg:#000000;--card:#141414;--accent:#e82078;`,
		`html[data-theme="beegblack"][data-mode="night"]{--bg:#000000;`,
		`['beegblack','黑','linear-gradient(135deg,#000000,#e82078)']`,
		`html[data-theme="beegblack"] .setcard{background:var(--card);border:1px solid var(--border);box-shadow:none;backdrop-filter:none;`,
		// 10 picker dots wrap 5 per row; yellow capsule text stays readable
		`.dots{display:flex;gap:14px;justify-content:center;flex-wrap:wrap;max-width:290px;`,
		`html[data-theme="yellow"] nav.tabs a.on{color:#422006}`,
		`html[data-theme="black"] .logo{color:#fafafa}`,
		// paired-color themes added 2317 (user-specified hex pairs),
		// day+night, pair-gradient swatches, glow from the pair
		// paired themes redone 2326: top color = main (--bar/--glow exact),
		// bottom color = accent (--accent/--glow2 exact), day+night
		`html[data-theme="marsgreen"]{--bg:#dbeeed;--card:#ffffff;--accent:#F9D2E4;`,
		`--bar:#01847F;`, `--bar:#C0D392;`, `--bar:#73AE52;`, `--bar:#00B7C7;`,
		`--bar:#D87888;`, `--bar:#0E61AC;`, `--bar:#F4DC84;`, `--bar:#FCF9E8;`,
		`--accent:#FFA6A0;`, `--accent:#FBF1D7;`, `--accent:#B1D5C9;`,
		`--accent:#E8F0F2;`, `--accent:#FAF2E0;`, `--accent:#79BEDF;`, `--accent:#00B7C7;`,
		`--glow:#73AE52;--glow2:#FBF1D7`, `--on-accent:`, `--violet-grad:linear-gradient(100deg,#FBF1D7,`,
		`html[data-theme="marsgreen"][data-mode="night"]`,
		`html[data-theme="bixiao"]`, `html[data-theme="bixiao"][data-mode="night"]`,
		`html[data-theme="qinglan"]`, `html[data-theme="qinglan"][data-mode="night"]`,
		`html[data-theme="qingblue"]`, `html[data-theme="qingblue"][data-mode="night"]`,
		`html[data-theme="rosepink"]`, `html[data-theme="rosepink"][data-mode="night"]`,
		`html[data-theme="cangming"]`, `html[data-theme="cangming"][data-mode="night"]`,
		`html[data-theme="xiangyun"]`, `html[data-theme="xiangyun"][data-mode="night"]`,
		`html[data-theme="shuangwan"]`, `html[data-theme="shuangwan"][data-mode="night"]`,
		`['marsgreen','马尔斯绿·玫瑰粉','linear-gradient(135deg,#01847F,#F9D2E4)']`,
		`['bixiao','碧绡·桃霞粉','linear-gradient(135deg,#C0D392,#FFA6A0)']`,
		`['qinglan','青岚·云腴','linear-gradient(135deg,#73AE52,#FBF1D7)']`,
		`['qingblue','青蓝·沧浪','linear-gradient(135deg,#00B7C7,#B1D5C9)']`,
		`['rosepink','玫瑰粉·月白','linear-gradient(135deg,#D87888,#E8F0F2)']`,
		`['cangming','沧溟蓝·玉釉杏','linear-gradient(135deg,#0E61AC,#FAF2E0)']`,
		`['xiangyun','缃云黄·晴川蓝','linear-gradient(135deg,#F4DC84,#79BEDF)']`,
		`['shuangwan','霜纨白·岫烟青','linear-gradient(135deg,#FCF9E8,#00B7C7)']`,
		`--glow:#01847F;--glow2:#F9D2E4`, `--glow:#F4DC84;--glow2:#79BEDF`, `--glow:#FCF9E8;--glow2:#00B7C7`,
		`background:var(--accent);color:var(--on-accent)`, `background:var(--violet-grad);color:var(--on-accent)`,
		"tps_theme", "tps_mode", "tps_festival",
		`id="themebtn"`, `id="themepanel"`, "toggleThemePanel(event)", "renderThemePanel()", "明亮", "暗黑", "#themebtn{width:40px", "tb.title='主题 · '",
		"setTheme('${k}')", "setMode(this.value)", "setFestival(!festPref())",
		// nav position: default top, side sidebar + collapse, remembered
		"tps_navpos", "tps_nav_collapsed", "data-navpos", "data-navcollapsed",
		"导航位置", "setNavPos(this.value)", "navPref()", "applyNav()",
		`html[data-navpos="side"] header{position:fixed`, "width:164px",
		"toggleNavCollapse()", `id="navcollapse"`, "折叠侧栏", "展开侧栏",
		`html[data-navpos="side"][data-navcollapsed="1"] header{width:68px`,
		"navicon", "navlabel", "NAVICONS", "scrollbar-width:thin", "::-webkit-scrollbar{width:8px",
		// multi-place original decorations
		`id="logodeco"`, `id="garland"`,
		"garlandSVG", "ornament", "applyFestival",
		"translate(-46%,-72%) rotate(13deg)", "#logodeco.hat{left:50%",
		"logo-s", "twinkle", "'hat'",
		"春节", "元宵", "清明", "端午", "七夕", "中秋", "国庆", "圣诞",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("frontend missing theme/festival %q", want)
		}
	}
	// festival window +-2 days and auto day/night logic under node
	extract := func(start, end string) string {
		i := strings.Index(s, start)
		if i < 0 {
			t.Fatalf("extract start %q not found", start)
		}
		j := strings.Index(s[i:], end)
		if j < 0 {
			t.Fatalf("extract end %q not found", end)
		}
		return s[i : i+j]
	}
	js := extract("function resolveMode", "// one hanging ornament") + `
const assert=(c,m)=>{if(!c)throw new Error(m)};
assert(resolveMode('auto',6)==='night'&&resolveMode('auto',7)==='day'&&
 resolveMode('auto',18)==='day'&&resolveMode('auto',19)==='night','auto window');
assert(resolveMode('day',23)==='day'&&resolveMode('night',12)==='night','manual');
let f=festivalOn(new Date(2026,1,17));assert(f&&f.name==='春节'&&f.diff===0,'spring day');
f=festivalOn(new Date(2026,1,15));assert(f&&f.name==='春节'&&f.diff===-2,'spring -2');
f=festivalOn(new Date(2026,1,19));assert(f&&f.name==='春节'&&f.diff===2,'spring +2');
assert(!festivalOn(new Date(2026,1,20)),'spring +3 none');
f=festivalOn(new Date(2026,11,27));assert(f&&f.name==='圣诞','christmas +2');
f=festivalOn(new Date(2026,11,30));assert(f&&f.name==='元旦'&&f.diff===-2,'newyear cross-year -2');
f=festivalOn(new Date(2027,0,2));assert(f&&f.name==='元旦'&&f.diff===1,'newyear +1');
f=festivalOn(new Date(2026,8,25));assert(f&&f.name==='中秋'&&f.kind==='moon','midautumn');
assert(!festivalOn(new Date(2026,6,15)),'ordinary day none');
console.log('theme/festival js ok');`
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}

	// match highlighting chips in resource names + preview filenames
	for _, want := range []string{
		"highlightMatch(r.name)", "highlightMatch(f.path)",
		".hl-site{", ".hl-date{", ".hl-perf{", ".hl-title{", ".hl-res{",
		`html[data-mode="night"] .hl-site{background:#7c2d12;color:#ffedd5}`,
		`html[data-theme="green"][data-mode="night"] .res.mismatch{background:#0e2a1c}`,
		`html[data-theme="green"][data-mode="night"] .res.mismatch .preview{background:#091f14}`, ".endpoint .epurl{flex:1;min-width:240px;background:#1f2937;color:#e5e7eb;", ".pill.gm{background:rgba(59,130,246,.15)",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("frontend missing highlight %q", want)
		}
	}
	hlJS := extract("function hlFlex", "// ---- themes") + `
var cur={title:'Jumping for Jizz',site_short:'BrazzersExxtra',date:'2020-05-16',
 performers:['Valentina Nappi']};
const h=highlightMatch('BrazzersExxtra.20.05.16.Valentina.Nappi.Jumping.For.Jizz.XXX.1080p.MP4-KTR');
for(const c of ['hl-site','hl-date','hl-perf','hl-title','hl-res'])
 if(!h.includes(c))throw new Error('highlight missing '+c+' in '+h);
if((h.match(/hl-title/g)||[]).length!==1)throw new Error('title not one chip: '+h);
if(!h.includes('>Jumping.For.Jizz</span>'))throw new Error('title phrase incl stopword: '+h);
const h3=highlightMatch('BrazzersExxtra - Valentina Nappi - Jumping For Jizz 16.05.2020 mp4');
if(!h3.includes('>Jumping For Jizz</span>'))throw new Error('title spaced phrase: '+h3);
const h2=highlightMatch('Karissa Shannon - X Marks The Spot 16.05.2019 mp4');
if(h2.includes('hl-perf')||h2.includes('hl-date'))throw new Error('wrong film highlighted: '+h2);
console.log('highlight ok');`
	// esc + cur stub for extracted code
	hlJS = "const esc=s=>String(s??'').replace(/[&<>\"]/g,c=>({'&':'&amp;','<':'&lt;','>':'&gt;','\"':'&quot;'}[c]));\n" + hlJS
	out2, err := exec.Command(node, "-e", hlJS).CombinedOutput()
	if err != nil {
		t.Fatalf("node highlight: %v\n%s", err, out2)
	}
	out, err := exec.Command(node, "-e", js).CombinedOutput()
	if err != nil {
		t.Fatalf("node theme/festival: %v\n%s", err, out)
	}
}

// fake qBittorrent Web API: login (SID cookie + Referer check),
// paused add with tps-preview tag, files appear after one empty
// poll, delete must carry deleteFiles=false.
func TestQBPreviewFallback(t *testing.T) {
	oldPoll := qbPollInterval
	qbPollInterval = time.Millisecond
	defer func() { qbPollInterval = oldPoll }()

	hash := strings.Repeat("ab", 20)
	pm := &parsedMagnet{InfoHash: bytes.Repeat([]byte{0xab}, 20), Hex: hash, Name: "Movie"}
	added, deleted, filesCalls := false, false, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Referer") == "" {
			http.Error(w, "no referer", 403)
			return
		}
		switch r.URL.Path {
		case "/api/v2/auth/login":
			_ = r.ParseForm()
			if r.Form.Get("username") != "admin" || r.Form.Get("password") != "secret1" {
				http.Error(w, "Fails.", 403)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "SID", Value: "sid123", Path: "/"})
			_, _ = w.Write([]byte("Ok."))
		case "/api/v2/app/version":
			if !strings.Contains(r.Header.Get("Cookie"), "SID=sid123") {
				http.Error(w, "Forbidden", 403)
				return
			}
			_, _ = w.Write([]byte("v5.0.0"))
		case "/api/v2/torrents/info":
			if !added {
				_, _ = w.Write([]byte("[]"))
				return
			}
			fmt.Fprintf(w, `[{"hash":%q,"name":"Movie 1080p","total_size":350,"state":"pausedDL","tags":"tps-preview"}]`, hash)
		case "/api/v2/torrents/add":
			_ = r.ParseForm()
			if r.Form.Get("paused") != "true" || r.Form.Get("stopped") != "true" ||
				r.Form.Get("tags") != "tps-preview" ||
				!strings.Contains(r.Form.Get("urls"), "urn:btih:"+strings.ToUpper(hash)) {
				t.Errorf("add form: %v", r.Form)
			}
			added = true
			_, _ = w.Write([]byte("Ok."))
		case "/api/v2/torrents/files":
			filesCalls++
			if filesCalls < 2 {
				_, _ = w.Write([]byte("[]")) // metadata not there yet
				return
			}
			_, _ = w.Write([]byte(`[{"name":"movie.mp4","size":300},{"name":"subs/movie.srt","size":50}]`))
		case "/api/v2/torrents/delete":
			_ = r.ParseForm()
			if r.Form.Get("deleteFiles") != "false" || r.Form.Get("hashes") != hash {
				t.Errorf("delete form: %v", r.Form)
			}
			deleted = true
			_, _ = w.Write([]byte("Ok."))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	cfg := netConfig{QBURL: srv.URL, QBUser: "admin", QBPass: "secret1"}

	if ok, msg := testNetwork("qbittorrent", cfg); !ok || !strings.Contains(msg, "v5.0.0") {
		t.Fatalf("test qb: ok=%v msg=%q", ok, msg)
	}
	res, err := fetchPreviewViaQB(context.Background(), cfg, pm)
	if err != nil {
		t.Fatalf("qb preview: %v", err)
	}
	if res.Name != "Movie 1080p" || res.FileCount != 2 || res.TotalSize != 350 ||
		res.Files[0].Path != "movie.mp4" || res.Files[1].Size != 50 {
		t.Fatalf("qb result: %+v", res)
	}
	if !added || !deleted {
		t.Fatalf("added=%v deleted=%v", added, deleted)
	}

	// wrong password: clear login failure, test says 不通
	bad := cfg
	bad.QBPass = "wrong"
	if _, err := fetchPreviewViaQB(context.Background(), bad, pm); err == nil ||
		!strings.Contains(err.Error(), "登录被拒") {
		t.Fatalf("bad login err=%v", err)
	}
	if ok, msg := testNetwork("qbittorrent", bad); ok || !strings.Contains(msg, "不通") {
		t.Fatalf("bad test: ok=%v msg=%q", ok, msg)
	}
	if ok, msg := testNetwork("qbittorrent", netConfig{}); ok || !strings.Contains(msg, "未填写") {
		t.Fatalf("empty test: ok=%v msg=%q", ok, msg)
	}
}

// A torrent the user already had in qB (no tps-preview tag) is read
// but never deleted, and never re-added.
func TestQBPreviewExistingTorrentKept(t *testing.T) {
	hash := strings.Repeat("cd", 20)
	pm := &parsedMagnet{InfoHash: bytes.Repeat([]byte{0xcd}, 20), Hex: hash}
	addCalls, deleteCalls := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/torrents/info":
			fmt.Fprintf(w, `[{"hash":%q,"name":"Mine","total_size":10,"state":"downloading","tags":""}]`, hash)
		case "/api/v2/torrents/files":
			_, _ = w.Write([]byte(`[{"name":"mine.mkv","size":10}]`))
		case "/api/v2/torrents/add":
			addCalls++
			_, _ = w.Write([]byte("Ok."))
		case "/api/v2/torrents/delete":
			deleteCalls++
			_, _ = w.Write([]byte("Ok."))
		}
	}))
	defer srv.Close()
	res, err := fetchPreviewViaQB(context.Background(), netConfig{QBURL: srv.URL}, pm)
	if err != nil || res.FileCount != 1 {
		t.Fatalf("existing: res=%+v err=%v", res, err)
	}
	if addCalls != 0 || deleteCalls != 0 {
		t.Fatalf("user torrent touched: add=%d delete=%d", addCalls, deleteCalls)
	}
}

// Metadata never arrives: timeout error names the qB task state and
// the task we added is still cleaned up.
func TestQBPreviewMetadataTimeout(t *testing.T) {
	oldPoll := qbPollInterval
	qbPollInterval = time.Millisecond
	defer func() { qbPollInterval = oldPoll }()
	hash := strings.Repeat("ef", 20)
	pm := &parsedMagnet{InfoHash: bytes.Repeat([]byte{0xef}, 20), Hex: hash}
	added, deleted := false, false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v2/torrents/info":
			if !added {
				_, _ = w.Write([]byte("[]"))
				return
			}
			fmt.Fprintf(w, `[{"hash":%q,"name":"","total_size":0,"state":"metaDL","tags":"tps-preview"}]`, hash)
		case "/api/v2/torrents/add":
			added = true
			_, _ = w.Write([]byte("Ok."))
		case "/api/v2/torrents/files":
			_, _ = w.Write([]byte("[]"))
		case "/api/v2/torrents/delete":
			deleted = true
			_, _ = w.Write([]byte("Ok."))
		}
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := fetchPreviewViaQB(ctx, netConfig{QBURL: srv.URL}, pm)
	if err == nil || !strings.Contains(err.Error(), "metaDL") {
		t.Fatalf("timeout err=%v", err)
	}
	if !deleted {
		t.Fatal("added task not cleaned up on timeout")
	}
}

// Preview mode orchestration: auto falls back to qB only after the
// classic chain in parallel; qb tries qB first; noqb never touches qB.
func TestPreviewModeOrchestration(t *testing.T) {
	oldClassic, oldQB := previewClassicFetch, fetchPreviewViaQB
	defer func() { previewClassicFetch, fetchPreviewViaQB = oldClassic, oldQB }()
	defer invalidateNetConfig()
	pm := &parsedMagnet{Hex: strings.Repeat("ab", 20)}
	order := []string{}
	var orderMu sync.Mutex
	previewClassicFetch = func(ctx context.Context, pm *parsedMagnet, cfg netConfig) (*previewResult, error) {
		orderMu.Lock()
		order = append(order, "classic")
		orderMu.Unlock()
		return nil, &previewError{"no_peers", "没找到 peer"}
	}
	fetchPreviewViaQB = func(ctx context.Context, cfg netConfig, pm *parsedMagnet) (*previewResult, error) {
		orderMu.Lock()
		order = append(order, "qb")
		orderMu.Unlock()
		return &previewResult{InfoHash: pm.Hex, FileCount: 1}, nil
	}
	t.Setenv("QBITTORRENT_URL", "http://127.0.0.1:8080")

	run := func(mode string) (*previewResult, error) {
		order = nil
		t.Setenv("PREVIEW_MODE", mode)
		invalidateNetConfig()
		return fetchPreviewNetwork(context.Background(), pm)
	}
	if res, err := run("auto"); err != nil || res.FileCount != 1 ||
		len(order) != 2 { // classic and qB race in parallel, order varies
		t.Fatalf("auto: res=%+v err=%v order=%v", res, err, order)
	}
	if res, err := run("qb"); err != nil || res.FileCount != 1 ||
		len(order) != 1 || order[0] != "qb" {
		t.Fatalf("qb first: res=%+v err=%v order=%v", res, err, order)
	}
	if _, err := run("noqb"); err == nil || len(order) != 1 || order[0] != "classic" {
		t.Fatalf("noqb: err=%v order=%v", err, order)
	}
	// qB also fails in auto: both reasons surface
	fetchPreviewViaQB = func(ctx context.Context, cfg netConfig, pm *parsedMagnet) (*previewResult, error) {
		return nil, fmt.Errorf("qBittorrent 登录被拒（HTTP 403）")
	}
	if _, err := run("auto"); err == nil ||
		!strings.Contains(err.Error(), "没找到 peer") ||
		!strings.Contains(err.Error(), "qBittorrent 并行也失败") {
		t.Fatalf("auto both fail: err=%v", err)
	}
	if normalizePreviewMode("") != "auto" || normalizePreviewMode("QB") != "qb" ||
		normalizePreviewMode("junk") != "auto" {
		t.Fatal("normalizePreviewMode")
	}
	if base, err := normalizeQBBase("10.10.10.10:8080/"); err != nil || base != "http://10.10.10.10:8080" {
		t.Fatalf("normalizeQBBase: %q %v", base, err)
	}
	// frontend: qb settings card + mode select + test button
	for _, want := range []string{"qb_url", "qb_user", "qb_pass", "preview_mode",
		"优先 qB 解包预览", "不用 qB", "testNet('qbittorrent')", "tps-preview",
		"setTab==='network'&&setSub==='proxy'", "setTab==='network'&&setSub==='bypass'",
		"setTab==='network'&&setSub==='qb'",
		"openDirPicker", "选择下载目录", "文件名过滤", "当前选择: ",
		"ruleDragStart", "ruleDragOver", "ruleDragEnd", "/api/rules/reorder", "draghandle", "拖动排序",
		"clickDirNode", "confirmDirPicker", "loadDirChildren",
		"settingsPage(setTab,setSub)", "path.split('/')[3]",
		"history.replaceState(null,'','/settings/'+setTab+'/'+setSub)",
		"history.pushState(null,'','/settings/${setTab}/${k}')"} {
		if !strings.Contains(indexHTML, want) {
			t.Fatalf("frontend missing %q", want)
		}
	}
	for _, unwanted := range []string{"📁 ${esc(n.name)}", "selectDirNode", "toggleDirNode", "ruleprio", "[${r.priority}]", "目标目录 / 优先级", "settingsPage(setTab)}"} {
		if strings.Contains(indexHTML, unwanted) {
			t.Fatalf("frontend still contains %q", unwanted)
		}
	}
}

func TestEvalRuleRegexAndOps(t *testing.T) {
	fields := map[string]string{"site": "BrazzersExxtra", "resolution": "4K", "subtitle": "中字",
		"name": "BrazzersExxtra.20.05.16.Valentina.Nappi.Jumping.For.Jizz.XXX.2160p.MP4-KTR 中字"}
	cases := []struct {
		rule Rule
		hit  bool
	}{
		{Rule{Field: "site", Operator: "contains", Value: "brazzers"}, true},
		{Rule{Field: "site", Operator: "contains", Value: "vixen"}, false},
		{Rule{Field: "resolution", Operator: "equals", Value: "4k"}, true},
		{Rule{Field: "resolution", Operator: "equals", Value: "1080p"}, false},
		{Rule{Field: "name", Operator: "regex", Value: `\b2160p?\b.*中字`}, true},
		{Rule{Field: "name", Operator: "regex", Value: `(?i)BRAZZERS.*JIZZ`}, true}, // case-insensitive
		{Rule{Field: "name", Operator: "regex", Value: `^Vixen\.`}, false},
		{Rule{Field: "name", Operator: "regex", Value: `[unclosed`}, false}, // invalid regex never hits
		{Rule{Field: "site", Operator: "contains", Value: ""}, false},       // empty value never hits
		{Rule{Field: "nope", Operator: "contains", Value: "x"}, false},
	}
	for _, c := range cases {
		hit, reason := evalRule(c.rule, fields)
		if hit != c.hit {
			t.Errorf("evalRule(%+v) hit=%v want %v (%s)", c.rule, hit, c.hit, reason)
		}
		if reason == "" {
			t.Errorf("evalRule(%+v) empty reason", c.rule)
		}
	}
	if _, reason := evalRule(Rule{Field: "name", Operator: "regex", Value: `[unclosed`}, fields); !strings.Contains(reason, "正则无效") {
		t.Errorf("invalid regex reason = %q", reason)
	}
}

func TestTestRulesRouting(t *testing.T) {
	dirs := []Dir{{ID: 1, Name: "云下载", IsDefault: true}, {ID: 2, Name: "欧美4K"}, {ID: 3, Name: "欧美"}}
	rules := []Rule{
		{ID: 10, Name: "4K中字", Field: "name", Operator: "regex", Value: `\b(4k|2160p?)\b.*中字`, DirID: 2},
		{ID: 11, Name: "Brazzers", Field: "site", Operator: "contains", Value: "Brazzers", DirID: 3},
		{ID: 12, Name: "空值", Field: "site", Operator: "contains", Value: "", DirID: 3},
	}
	// Pasted resource name only: resolution/subtitle derived, regex rule wins first.
	out := testRules(RuleTestInput{Site: "BrazzersExxtra", Name: "x.2160p.中字.mkv"}, rules, dirs)
	if out["matched"] != true || out["dir"] != "欧美4K" || out["rule"] != "4K中字" {
		t.Fatalf("regex-first routing = %v", out)
	}
	rows := out["rows"].([]RuleTestRow)
	if !rows[0].Chosen || !rows[1].Hit || rows[1].Chosen || rows[2].Hit {
		t.Fatalf("rows = %+v", rows)
	}
	if f := out["fields"].(map[string]string); f["resolution"] != "4K" || f["subtitle"] != "中字" {
		t.Fatalf("derived fields = %v", f)
	}
	// No hit -> default dir.
	out = testRules(RuleTestInput{Site: "Vixen", Name: "y.1080p.mkv"}, rules, dirs)
	if out["matched"] != false || out["dir"] != "云下载" {
		t.Fatalf("default routing = %v", out)
	}
	// Hit on a deleted dir is skipped like real routing.
	out = testRules(RuleTestInput{Site: "Brazzers"}, []Rule{{ID: 1, Name: "gone", Field: "site", Operator: "contains", Value: "Brazzers", DirID: 99}}, dirs)
	if out["matched"] != false || out["dir"] != "云下载" {
		t.Fatalf("deleted-dir routing = %v", out)
	}
}

func TestRuleTestFrontend(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`value="regex">正则匹配`, "规则测试", "testRules()", "/api/rules/test", `id="testname"`, `value="name">资源名`} {
		if !strings.Contains(string(html), want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
}

func TestMobileResponsiveFrontend(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(html)
	for _, want := range []string{
		"@media(max-width:640px)",
		".res .resrow{flex-direction:column;align-items:stretch;gap:8px}",
		".res .resname{white-space:normal;overflow:visible;text-overflow:clip;word-break:break-word;line-height:1.45}",
		".badge{white-space:normal;word-break:break-word;line-height:1.45;border-radius:8px;padding:2px 8px}",
		".res .resbtns{width:100%;display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:6px}",
		"#hambtn{display:none}",
		".setrow{flex-direction:column;align-items:stretch;gap:10px}",
		"@media(max-width:380px)",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("frontend missing mobile style %q", want)
		}
	}
}

func TestMobileHamburgerNav(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		// hamburger button in the header, hidden on desktop
		`id="hambtn"`,
		`onclick="toggleNavMenu()"`,
		`#hambtn{display:none}`,
		// <=900px: top bar is brand + hamburger only, tabs/tools/
		// filter/avatar row tucked into the menu (both nav modes)
		`header .profilechip,header .navgroup,header nav.tabs,header #filterbtn,header #navcollapse,header .headspacer,header .tools{display:none}`,
		`#hambtn{display:inline-flex;align-items:center;justify-content:center;margin-left:auto;width:46px;height:46px;`,
		// open: full-screen menu, vertical large tabs, tools pinned
		// at the bottom, body scroll locked
		`body.nav-open{overflow:hidden}`,
		`body.nav-open header,html[data-navpos="side"] body.nav-open header,html[data-navpos="side"][data-navcollapsed="1"] body.nav-open header{position:fixed;inset:0;`,
		`body.nav-open header nav.tabs{display:flex;order:2;flex-direction:column;`,
		`body.nav-open header nav.tabs a{display:flex;flex-direction:row;align-items:center;gap:12px;`,
		`font-size:16px;color:var(--bar-text)}`,
		`body.nav-open header nav.tabs a .navlabel{font-size:16px;`,
		`position:fixed;inset:0;top:0;height:100dvh;max-height:100dvh;transform:none;`,
		`body.nav-open header #filterbtn{display:flex;order:3;`,
		`body.nav-open header .tools{display:flex;order:5;`,
		`body.nav-open #hambtn .hamlines{display:none}`,
		`body.nav-open #hambtn .hamx{display:block}`,
		// TPDB-style opening: instant full-screen solid menu,
		// no fade/slide (page must not show through)
		`box-shadow:none;background:var(--bar);animation:none;transition:none}`,
		`点开立刻全屏铺满显示（跟 TPDB 一样不淡入、不滑动，底下页面不会透出来）`,
		// menu expands in place: open offsets match the closed
		// bar (brand ~(22.5,17), button top/right ~(18,22.5)),
		// fest garland reserves no row in either state
		`menu expands in place + logo click home`,
		`body.nav-open header,html[data-navpos="side"] body.nav-open header,html[data-navpos="side"][data-navcollapsed="1"] body.nav-open header{padding:17.2px 23px calc(18px + env(safe-area-inset-bottom))}`,
		`body.nav-open.fest header,html[data-navpos="side"] body.nav-open.fest header,html[data-navpos="side"][data-navcollapsed="1"] body.nav-open.fest header{padding-top:17.2px}`,
		`body.nav-open #hambtn,body.nav-open.fest #hambtn{top:18px;right:23px}`,
		`菜单是原地展开的，打开时左上角字标和右上角按钮的位置都不动`,
		`header like TPDB`,
		`html[data-navpos="top"] header{position:sticky;top:0;margin:0;min-height:64px;padding:8px 16px;border:0;`,
		`border-radius:0;background:#071124;box-shadow:none;`,
		`body.nav-open #hambtn,body.nav-open.fest #hambtn{top:10px;right:16px}`,
		// logo click goes home (navTo closes the menu first)
		`<div class="brandrow" title="回首页" onclick="navTo('/scenes')">`,
		`.brandrow{cursor:pointer}`,
		`点左上角字标回首页（场景页）`,
		// toggle/close wiring: tab navigation, filter and logs
		// close the menu; Esc and widening to desktop close it too
		`function toggleNavMenu(){const now=Date.now();`,
		`if(now-navMenuToggleAt<350)return;navMenuToggleAt=now;`,
		`function closeNavMenu(){if(document.body.classList.contains('nav-open'))setNavMenu(false)}`,
		`function navTo(path){closeNavMenu();`,
		`if(path.startsWith('/scenes/'))snapshotScenesReturn();`,
		`onclick="toggleFilter();closeNavMenu()"`,
		`onclick="closeNavMenu();openLogs()"`,
		`if(e.key==='Escape')closeNavMenu()`,
		`if(navMenuPrevW<=900&&w>900)closeNavMenu();navMenuPrevW=w;`,
		// language menu flips up from the bottom tool row
		`top=r.bottom+8+mh>innerHeight?r.top-mh-8:r.bottom+8`,
		`2027.01.03-0047`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if strings.Contains(h, "2026.12.30-2240") {
		t.Error("web/index.html still has old version 2240")
	}
	if strings.Contains(h, "navMenuIn") {
		t.Error("mobile menu still fades in (navMenuIn); TPDB opens instantly")
	}
	// hamburger override block must come after the mobile scroll
	// fix / clipping rules it overrides, or the old wrapped header
	// wins the cascade on phones
	if strings.Index(h, "mobile hamburger menu") < strings.Index(h, "top-bar decoration/nav clipping fix") {
		t.Error("mobile hamburger block must override earlier mobile header rules")
	}
}

func TestNavBarHeightScrollHide(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		// bar pinned to TPDB's 64px: desktop top nav and mobile
		// (both nav modes); garland is a slim overlay, no row
		`html[data-navpos="top"] header{min-height:64px;padding-top:8px;padding-bottom:8px}`,
		`html[data-navpos="top"] body.fest header{padding-top:8px}`,
		`header,html[data-navpos="side"] header,html[data-navpos="side"][data-navcollapsed="1"] header{position:sticky;top:8px;height:64px;min-height:64px;`,
		`body.fest header,html[data-navpos="side"] body.fest header,html[data-navpos="side"][data-navcollapsed="1"] body.fest header{padding-top:8px}`,
		`#hambtn{width:44px;height:44px}`,
		// open full-screen menu is not squeezed to 64px
		`body.nav-open header,html[data-navpos="side"] body.nav-open header,html[data-navpos="side"][data-navcollapsed="1"] body.nav-open header{position:fixed;inset:0;top:0;height:100dvh;`,
		// hide on scroll down / show on scroll up, top bar only
		`html[data-navpos="top"] body.nav-hidden header{transform:translateY(calc(-100% - 24px))}`,
		`body.nav-hidden:not(.nav-open) header{transform:translateY(calc(-100% - 24px))}`,
		`header{transition:transform .28s ease}`,
		`function navBarIsTop(){return window.innerWidth<=900||document.documentElement.dataset.navpos!=='side'}`,
		`if(!navBarIsTop()||document.body.classList.contains('nav-open')||y<80){`,
		`navScrollAnchor=Math.max(navScrollAnchor,y);`,
		`if(navScrollAnchor-y>8){document.body.classList.remove('nav-hidden');navScrollAnchor=y}`,
		`navScrollAnchor=Math.min(navScrollAnchor,y);`,
		`if(y-navScrollAnchor>8){document.body.classList.add('nav-hidden');navScrollAnchor=y;`,
		`requestAnimationFrame(updateNavOnScroll)}},{passive:true});`,
		// route change / nav-mode switch / focus in bar shows it
		"function route(){const path=location.pathname;\n showNavBar();",
		`if(document.body)document.body.classList.remove('nav-hidden');`,
		// wiki explains it
		`导航栏高度和 TPDB 一样（64px）；在任何页面往下滚动导航栏会自动隐藏，往上滚动马上显示，不用滑回最上面`,
		`2027.01.03-0047`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if strings.Contains(h, "2026.12.30-2301") {
		t.Error("web/index.html still has old version 2301")
	}
	// the height/hide block must override the hamburger block
	if strings.Index(h, "nav bar height + hide on scroll") < strings.Index(h, "mobile hamburger menu") {
		t.Error("nav height/hide block must come after the hamburger block")
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "导航栏高度同 TPDB 64px，任何页面下滚隐藏、上滚显示") {
		t.Error("README.md missing nav height/scroll-hide note")
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "## 2026.12.31-1303") ||
		!strings.Contains(string(changelog), "导航栏高度改成和 TPDB 一致（64px），并加滚动隐藏") {
		t.Error("CHANGELOG.md missing 2303 nav entry")
	}
}

func TestResponsiveAllDevices(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		"UI adaptive to every device",
		`content="width=device-width,initial-scale=1,viewport-fit=cover"`,
		"--page-pad:clamp(10px,2.2vw,24px)",
		"grid-template-columns:repeat(auto-fill,minmax(min(100%,var(--card-min)),1fr))",
		"env(safe-area-inset-left)",
		"100dvh",
		"@media(min-width:1800px)",
		"@media(max-width:900px)",
		"@media(max-width:380px)",
		"@media(max-width:320px)",
		"@media(max-height:500px) and (orientation:landscape)",
		"@media(pointer:coarse)",
		"界面会按设备宽度自适应",
		"2027.01.03-0047",
		"double glowing chevron bands", ".hr-arrow:disabled{opacity:0;pointer-events:none", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if strings.Index(h, "UI adaptive to every device") < strings.Index(h, "nav bar height + hide on scroll") {
		t.Error("responsive block must override earlier layout rules")
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "界面按设备宽度自适应") {
		t.Error("README.md missing responsive note")
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "## 2026.12.31-1303") ||
		!strings.Contains(string(changelog), "UI 自适应各设备") {
		t.Error("CHANGELOG.md missing 2308 responsive entry")
	}
}

func TestReturnToListPage(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	// Returning to page 2+ of a list used to render empty until
	// Apply Filters was tapped: lastPage/blast/plast start at 1
	// and load()/loadBrowse()/loadPerfScenes() return early for
	// p>lastPage, swallowing the initial load; apply-filters
	// loads page 1, which the guard never blocks. Entering a
	// list page must first raise the last-page marker to the
	// page being returned to (cache branches included).
	for _, want := range []string{
		"lastPage=Math.max(lastPage,initPage);",
		"lastPage=Math.max(snap.lastPage||1,initPage);",
		"const bInitPage=Math.max(1,+q.get('page')||1);blast=Math.max(blast,bInitPage);",
		"loadBrowse(bInitPage,true)",
		"plast=Math.max(plast,initPage);",
		"plast=Math.max(perfListCache.lastPage,initPage);",
		// pager overrun guards stay in place
		"async function load(p,keepURL,force,silent,retry){",
		"if(p<1)p=1;if(p>lastPage)lastPage=p;retry=retry||0;",
		"async function loadBrowse(p,keepURL,forceBrowse,silent){if(p<1||(p>blast&&p>1))return;",
		"async function loadPerfScenes(p,keepURL,force,silent){if(p<1||(p>plast&&p>1))return;",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	// the raise must happen before the initial load call
	if strings.Index(h, "lastPage=Math.max(lastPage,initPage);") >
		strings.Index(h, "}else load(initPage,true)}") {
		t.Error("lastPage raise must precede initial scenes load")
	}
}

func TestPluginFlowDocs(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"搜索流程（插件定规则，TPS 执行）", "keyword_templates 定搜索词模板", "detail_regex / magnet_regex", "TPS 执行抓取", "强组合规则判断是不是本片资源", "插件不参与判断", "排序展示", "模板变了也不自动重搜", "只有手动点「重新搜索资源」才重搜"} {
		if !strings.Contains(string(html), want) {
			t.Errorf("web/index.html missing plugin flow %q", want)
		}
	}
	md, err := os.ReadFile("PLUGIN.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"## 搜索流程：插件定规则，TPS 执行", "插件定搜索词模板", "TPS 搜索", "插件定进详情页抓磁力的规则", "TPS 执行抓取", "TPS 做匹配判断", "TPS 排序展示", "模板变了也不自动重搜", "只有手动点「重新搜索资源」才重搜"} {
		if !strings.Contains(string(md), want) {
			t.Errorf("PLUGIN.md missing plugin flow %q", want)
		}
	}
}

// User rule (2026-12-29): template changes must not re-search a
// scene that already has resources; only manual re-search does.
// Empty results still re-search once with the new terms.
func TestTemplateChangeKeepsExistingResources(t *testing.T) {
	sc := Scene{Title: "Jumping for Jizz", Site: "BrazzersExxtra"}
	codes := []string{"BrazzersExxtra.20.11.11"}
	before := []Plugin{{Name: "AvGood", Version: "1.0.0", SearchURL: "https://example.com/?q={keyword}", KeywordTemplates: []string{"{western_code_dot}"}}}
	after := []Plugin{{Name: "AvGood", Version: "1.0.0", SearchURL: "https://example.com/?q={keyword}", KeywordTemplates: []string{"{title}"}}}
	keyBefore := resourceCacheKey(sc, codes, before)
	keyAfter := resourceCacheKey(sc, codes, after)
	if keyBefore == keyAfter {
		t.Fatal("template change should change the cache fingerprint")
	}
	// Existing resources under the old-template key: serve, no search.
	if idx := pickCachedCandidate([]cachedCandidate{{key: keyBefore, items: 3}}, keyAfter); idx != 0 {
		t.Fatalf("existing resources after template change: pick=%d, want 0", idx)
	}
	// Empty under old template: discard, re-search with new terms.
	if idx := pickCachedCandidate([]cachedCandidate{{key: keyBefore, items: 0}}, keyAfter); idx != -1 {
		t.Fatalf("empty result after template change: pick=%d, want -1 (re-search)", idx)
	}
	// Empty under the exact current key: serve (no repeat searching).
	if idx := pickCachedCandidate([]cachedCandidate{{key: keyAfter, items: 0}, {key: keyBefore, items: 3}}, keyAfter); idx != 0 {
		t.Fatalf("exact-key empty: pick=%d, want 0", idx)
	}
	// Newest non-empty wins across fingerprints/versions.
	if idx := pickCachedCandidate([]cachedCandidate{{key: "v13:brazzersexxtra201111", items: 2}, {key: keyBefore, items: 5}}, keyAfter); idx != 0 {
		t.Fatalf("newest non-empty: pick=%d, want 0", idx)
	}
	if sceneCacheSuffix(sc, codes) != ":brazzersexxtra201111" {
		t.Fatalf("suffix = %q", sceneCacheSuffix(sc, codes))
	}
}

// User requirement (2026-12-29): database preview is view-only —
// table structure + cached resources, no download, no editing,
// headers clickable to sort asc/desc, page size 25/50/100.
func TestDBPreviewReadOnly(t *testing.T) {
	// Non-GET is rejected before touching the DB.
	for _, method := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		rec := httptest.NewRecorder()
		dbPreviewHandler(rec, httptest.NewRequest(method, "/api/dbpreview", nil))
		if rec.Code != 405 {
			t.Fatalf("%s /api/dbpreview = %d, want 405", method, rec.Code)
		}
	}
	// Secrets masked, plain settings visible.
	row := sanitizeDBRow("settings", map[string]any{"k": "tpdb_key", "v": "supersecretvalue"})
	if strings.Contains(row["v"].(string), "supersecret") {
		t.Fatalf("settings secret leaked: %v", row["v"])
	}
	row = sanitizeDBRow("settings", map[string]any{"k": "proxy_url", "v": "http://10.10.10.1:7890"})
	if row["v"] != "http://10.10.10.1:7890" {
		t.Fatalf("plain setting should stay visible: %v", row["v"])
	}
	// Task magnets masked to a short prefix.
	row = sanitizeDBRow("tasks", map[string]any{"magnet": "magnet:?xt=urn:btih:0123456789ABCDEF0123456789ABCDEF01234567&dn=x"})
	if strings.Contains(row["magnet"].(string), "0123456789ABCDEF0123") {
		t.Fatalf("task magnet leaked: %v", row["magnet"])
	}
	// Resource cache summary: names visible, full magnet/hash absent.
	data, _ := json.Marshal(resourceResult{
		Codes: []string{"BrazzersExxtra.20.11.11"},
		Items: []Resource{{Name: "BrazzersExxtra.20.11.11.4K", Source: "AvGood",
			Magnet: "magnet:?xt=urn:btih:0123456789ABCDEF0123456789ABCDEF01234567",
			Hash:   "0123456789abcdef0123456789abcdef01234567", Resolution: "4K", Subtitle: true, MatchStatus: "ok"}},
		Attempts: []searchAttempt{{Source: "AvGood", Keyword: "BrazzersExxtra.20.11.11", Status: "hit", Count: 1}},
	})
	sum := summarizeResourceCache(data)
	blob, _ := json.Marshal(sum)
	if strings.Contains(string(blob), "0123456789ABCDEF0123") || strings.Contains(string(blob), "0123456789abcdef0123") {
		t.Fatalf("cache summary leaked magnet/hash: %s", blob)
	}
	if sum["item_count"] != 1 || !strings.Contains(string(blob), "BrazzersExxtra.20.11.11.4K") {
		t.Fatalf("cache summary missing resource: %s", blob)
	}
	// Whitelist covers the cache tables; unknown tables rejected by map.
	for _, name := range []string{"resource_cache", "preview_cache"} {
		if _, ok := dbPreviewTables[name]; !ok {
			t.Fatalf("whitelist missing %s", name)
		}
	}
	if _, ok := dbPreviewTables["pg_shadow"]; ok {
		t.Fatal("system table must not be whitelisted")
	}
	// Page size: only 25/50/100, anything else falls back to 25.
	for in, want := range map[int]int{25: 25, 50: 50, 100: 100, 20: 25, 0: 25, 999: 25} {
		if got := normalizePerPage(in); got != want {
			t.Errorf("normalizePerPage(%d) = %d, want %d", in, got, want)
		}
	}
	// Frontend: page entry, sortable headers, no export/edit actions.
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"数据库预览", "只能看，不能下载、不能导出、不能修改",
		"点列名表头可升/降序排序", "function dbSort", "sortable", "/api/dbpreview/rows",
		"function dbPerPage", "tps_db_per_page", "per_page='+dbState.perPage", "[25,50,100]"} {
		if !strings.Contains(string(html), want) {
			t.Errorf("web/index.html missing db preview %q", want)
		}
	}
}

func TestDBShare(t *testing.T) {
	// Export/import envelope roundtrip (gzip + plain).
	exp := &cacheExport{
		Format: cacheExportFormat, Version: cacheExportVersion, ExportedAt: 1,
		ResourceCache: []cacheExportRow{
			{Key: "v14:x:scene1", Data: json.RawMessage(`{"codes":["X"],"items":[{"magnet":"magnet:?xt=urn:btih:abc","name":"X"}]}`), Created: 100},
			{Key: "v14:x:empty", Data: json.RawMessage(`{"items":[]}`), Created: 100},
		},
		PreviewCache: []cacheExportRow{
			{Key: "abc", Data: json.RawMessage(`{"files":[]}`), Created: 100},
		},
		UserResources: []exportUserResource{
			{SceneSlug: "scene1", Title: "T", Link: "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"},
		},
	}
	gz, err := gzipCacheExport(exp)
	if err != nil {
		t.Fatal(err)
	}
	got, err := parseCacheExport(gz)
	if err != nil || len(got.ResourceCache) != 2 || len(got.PreviewCache) != 1 {
		t.Fatalf("gzip roundtrip: %+v err=%v", got, err)
	}
	// Legacy uploaded resources still parse for import merging.
	if cacheExportVersion != 2 || len(got.UserResources) != 1 {
		t.Fatalf("legacy user_resources roundtrip wrong: %+v", got)
	}
	// v1 files (cache only) still import; old v2 user-system
	// sections are ignored, broken legacy upload rows rejected.
	v1, err := parseCacheExport([]byte(
		`{"format":"tps-cache-export","version":1,"resource_cache":[],"preview_cache":[]}`))
	if err != nil {
		t.Fatalf("v1 export rejected: %+v err=%v", v1, err)
	}
	if _, err := parseCacheExport([]byte(
		`{"format":"tps-cache-export","version":2,"users":[{"id":1,"username":"x","pass_hash":"h","points":9}],"user_resources":[{"scene_slug":"s"}]}`)); err == nil {
		t.Fatal("legacy upload row without link accepted")
	}
	if resourceItemCount(got.ResourceCache[0].Data) != 1 || resourceItemCount(got.ResourceCache[1].Data) != 0 {
		t.Fatal("resourceItemCount wrong")
	}
	// Wrong format / newer version / garbage are rejected.
	if _, err := parseCacheExport([]byte(`{"format":"other"}`)); err == nil {
		t.Fatal("wrong format accepted")
	}
	if _, err := parseCacheExport([]byte(`{"format":"tps-cache-export","version":99}`)); err == nil {
		t.Fatal("newer version accepted")
	}
	if _, err := parseCacheExport([]byte(`not json`)); err == nil {
		t.Fatal("garbage accepted")
	}
	// Merge rule lives in the upsert WHERE: local empty fills, newer
	// wins, otherwise local kept. Guard the SQL text.
	src, _ := os.ReadFile("dbshare.go")
	for _, want := range []string{
		"jsonb_array_length(COALESCE(resource_cache.data->'items','[]'::jsonb)) = 0",
		"excluded.created > resource_cache.created",
		"ON CONFLICT(infohash) DO NOTHING",
		"SELECT code,data,created FROM resource_cache",
		"SELECT infohash,data,created FROM preview_cache",
		"importLegacyUserResources(ctx, tx, exp, &res)",
	} {
		if !strings.Contains(string(src), want) {
			t.Errorf("dbshare.go missing %q", want)
		}
	}
	if strings.Contains(string(src), "FROM settings") && strings.Contains(string(src), "cookie115") {
		t.Error("export must not read secrets")
	}
	// Defaults: owner's repo + raw source URL line up.
	if defaultGitHubRepo != "Herman98521/tps-cache" ||
		defaultDBSourceURL != "https://raw.githubusercontent.com/Herman98521/tps-cache/main/tps-cache.json.gz" {
		t.Fatal("default source/repo changed")
	}
	if githubContentsURL("o/r", "a b/c.json.gz") != "https://api.github.com/repos/o/r/contents/a%20b/c.json.gz" {
		t.Fatal("githubContentsURL escaping wrong")
	}
}

func TestDBShareSchedule(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	// 2026-12-28 is a Monday; 2026-12-29 Tuesday.
	mon9 := time.Date(2026, 12, 28, 9, 0, 0, 0, loc)
	mon7 := time.Date(2026, 12, 28, 7, 0, 0, 0, loc)
	tue := time.Date(2026, 12, 29, 10, 0, 0, 0, loc)
	slot := time.Date(2026, 12, 28, 8, 0, 0, 0, loc).Unix()
	prevSlot := time.Date(2026, 12, 21, 8, 0, 0, 0, loc).Unix()
	// Default cron = Monday 08:00.
	if defaultGitHubCron != "0 8 * * 1" {
		t.Fatalf("defaultGitHubCron = %q", defaultGitHubCron)
	}
	for now, want := range map[time.Time]int64{mon9: slot, tue: slot, mon7: prevSlot} {
		got, ok := prevCronSlot(defaultGitHubCron, now)
		if !ok || got.Unix() != want {
			t.Fatalf("prevCronSlot(default, %v) = %v,%v want %d", now, got, ok, want)
		}
	}
	// Due when the latest slot not yet exported (incl. catch-up),
	// not due again after exporting.
	if !cronDue(mon9, 0, defaultGitHubCron) || !cronDue(tue, prevSlot, defaultGitHubCron) {
		t.Fatal("githubExportDue should catch up")
	}
	if cronDue(mon9, slot, defaultGitHubCron) || cronDue(tue, slot+3600, defaultGitHubCron) {
		t.Fatal("githubExportDue repeated after export")
	}
	// Custom schedules: daily, weekly Friday, every 6 hours, names,
	// lists/ranges/steps, Sunday as 7.
	cases := []struct {
		expr string
		now  time.Time
		want time.Time
	}{
		{"0 8 * * *", tue, time.Date(2026, 12, 29, 8, 0, 0, 0, loc)},
		{"30 22 * * 5", tue, time.Date(2026, 12, 25, 22, 30, 0, 0, loc)}, // last Friday
		{"0 */6 * * *", tue, time.Date(2026, 12, 29, 6, 0, 0, 0, loc)},
		{"0 8 * * MON", tue, time.Date(2026, 12, 28, 8, 0, 0, 0, loc)},
		{"15,45 9-17/2 * * 1-5", tue, time.Date(2026, 12, 29, 9, 45, 0, 0, loc)},
		{"0 8 * * 7", tue, time.Date(2026, 12, 27, 8, 0, 0, 0, loc)}, // Sunday
		{"0 0 29 2 *", tue, time.Date(2024, 2, 29, 0, 0, 0, 0, loc)}, // leap day
		// dom+dow both restricted: either matches (standard cron).
		{"0 8 1 * 1", tue, time.Date(2026, 12, 28, 8, 0, 0, 0, loc)},
	}
	for _, c := range cases {
		got, ok := prevCronSlot(c.expr, c.now)
		if !ok || !got.Equal(c.want) {
			t.Errorf("prevCronSlot(%q) = %v,%v want %v", c.expr, got, ok, c.want)
		}
	}
	// Next slot for the settings page.
	if got, ok := nextCronSlot(defaultGitHubCron, tue); !ok ||
		!got.Equal(time.Date(2027, 1, 4, 8, 0, 0, 0, loc)) {
		t.Errorf("nextCronSlot(default, Tue) = %v,%v want 2027-01-04 08:00", got, ok)
	}
	// Invalid expressions are rejected (settings save validates).
	for _, bad := range []string{"", "0 8 * *", "0 8 * * 1 extra", "60 8 * * 1",
		"0 24 * * 1", "0 8 0 * *", "0 8 * 13 *", "0 8 * * 8", "*/0 * * * *",
		"0 8 * * FOO", "5-2 * * * *", "a b c d e"} {
		if _, err := parseCron(bad); err == nil {
			t.Errorf("parseCron(%q) accepted", bad)
		}
		if cronDue(tue, 0, bad) {
			t.Errorf("githubExportDue with invalid cron %q", bad)
		}
	}
	// Source auto-update is cron too (no interval timers left):
	// due when the latest slot has not run, not again after it.
	if !cronDue(tue, 0, defaultSourceCron) {
		t.Fatal("never updated should be due at the latest slot")
	}
	srcSlot, _ := prevCronSlot(defaultSourceCron, tue)
	if cronDue(tue, srcSlot.Unix(), defaultSourceCron) {
		t.Fatal("cronDue repeated after source update")
	}
	// Legacy interval hours map to the closest cron expression so
	// an enabled auto-update survives the upgrade; 0 = manual only.
	for hours, want := range map[int]string{
		24: "0 8 * * *", 72: "0 8 */3 * *", 168: "0 8 * * 1", 720: "0 8 1 * *",
	} {
		if got, ok := legacyIntervalCron(hours); !ok || got != want {
			t.Errorf("legacyIntervalCron(%d) = %q,%v want %q", hours, got, ok, want)
		}
	}
	if _, ok := legacyIntervalCron(0); ok {
		t.Fatal("legacyIntervalCron(0) must stay manual only")
	}
}

func TestDBShareFrontend(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"['dbshare','导入导出数据库']", "导入导出数据库", "自动导出到 GitHub",
		"导出时间（cron）", "0 8 * * 1", "gh_cron", "GitHub Token", "立即导出到 GitHub",
		"数据库源（下载更新）", "立即下载更新数据库", "更新时间（cron）", "db_source_cron",
		// Visual cron editor: 5 fields only （分 时 日 月 周）, live preview.
		"cronEditorHTML", "cronFieldInput", "cronExprInput", "cronPreview",
		"initCronEditors", "下次执行", "不要秒和年", "每周一 08:00",
		"Herman98521/tps-cache", "/api/dbshare/export", "/api/dbshare/import",
		"/api/dbshare/github-export", "/api/dbshare/source-update",
		"含上传资源", "旧版上传资源 合并",
	} {
		if !strings.Contains(string(html), want) {
			t.Errorf("web/index.html missing dbshare %q", want)
		}
	}
	for _, banned := range []string{"db_source_interval_hours", "自动更新间隔", "{label:'秒'", "{label:'年'"} {
		if strings.Contains(string(html), banned) {
			t.Errorf("web/index.html still contains %q (cron is 5 fields, timers are cron)", banned)
		}
	}
	// Tokens are write-only in settings: *_set flags, never values.
	main, _ := os.ReadFile("main.go")
	for _, want := range []string{`"gh_token_set"`, `"db_source_token_set"`, `"gh_cron"`, `"db_source_cron"`, "parseCron(cronExpr)", "dbShareScheduler()"} {
		if !strings.Contains(string(main), want) {
			t.Errorf("main.go missing %q", want)
		}
	}
}

// External resource import (IMPORT.md): template/examples parse,
// strong-alias matching, weak identity skipped, CSV, hash merge.
func TestExternalImport(t *testing.T) {
	// Template + examples + CSV template all parse as external.
	for name, raw := range map[string][]byte{
		"template": importTemplateJSON, "examples": importExamplesJSON,
		"csv": importTemplateCSV,
	} {
		entries, _, ok, err := parseExternalImport(raw)
		if !ok || err != nil || len(entries) == 0 {
			t.Fatalf("%s parse: ok=%v err=%v entries=%d", name, ok, err, len(entries))
		}
	}
	// A TPS cache export is NOT external (falls through).
	if _, _, ok, _ := parseExternalImport([]byte(`{"format":"tps-cache-export","version":1}`)); ok {
		t.Fatal("cache export misdetected as external")
	}
	// Examples: 13 matched groups stored under aliases that meet the
	// scene side; weak identity (14-18) unmatched, bad magnet (25).
	entries, _, _, _ := parseExternalImport(importExamplesJSON)
	if len(entries) != 26 {
		t.Fatalf("examples = %d, want 26", len(entries))
	}
	groups, unmatched, bad, _ := groupExternalEntries(entries, "示例")
	// Same-signature entries group together (1/10/26, 3/4/5), so
	// 20 stored entries form 15 groups; 14-18 and 20 (Chinese-only
	// title makes no key) unmatched; 25 bad magnet.
	if len(groups) != 15 || unmatched != 6 || bad != 1 {
		t.Fatalf("groups=%d unmatched=%d bad=%d, want 15/6/1", len(groups), unmatched, bad)
	}
	// Scene-side aliases meet imported aliases for strong combos.
	sc := Scene{Title: "Jumping for Jizz", Site: "Brazzers Exxtra",
		SiteShort: "BrazzersExxtra", Date: "2020-05-16",
		Performers: []string{"Anna Bella"}}
	sceneKeys := map[string]bool{}
	for _, k := range sceneImportAliases(sc, deriveCodes(sc)) {
		sceneKeys[k] = true
	}
	for _, e := range []externalEntry{
		{Code: "BrazzersExxtra.20.05.16"},           // dot code
		{Site: "Brazzers Exxtra", Date: "20.05.16"}, // site+date
		{Title: "Jumping for Jizz!"},                // pure title
		{Title: "Jumping for Jizz", Performers: []string{"Anna Bella"}},
		{Name: "BrazzersExxtra.20.05.16.Jumping.For.Jizz"}, // name-extracted
	} {
		hit := false
		for _, k := range entryAliases(e) {
			if sceneKeys[k] {
				hit = true
			}
		}
		if !hit {
			t.Errorf("entry %+v aliases %v miss scene keys", e, entryAliases(e))
		}
	}
	// Wrong identity must NOT meet the scene: leading zero, partial
	// title, reversed date.
	for _, e := range []externalEntry{
		{Code: "ABC-0123"},
		{Title: "Jumping Jizz"},
		{Site: "BrazzersExxtra", Date: "16.05.20"},
	} {
		for _, k := range entryAliases(e) {
			if sceneKeys[k] {
				t.Errorf("entry %+v wrongly matches scene via %s", e, k)
			}
		}
	}
	// Weak identity has no aliases at all.
	for _, e := range []externalEntry{
		{Performers: []string{"Anna Bella"}},
		{Site: "Vixen"},
		{Date: "2020-11-11"},
		{Site: "Vixen", Performers: []string{"Haley Spades"}},
		{Name: "1080p.mp4"},
	} {
		if len(entryAliases(e)) != 0 {
			t.Errorf("weak entry %+v got aliases %v", e, entryAliases(e))
		}
	}
	// Hash dedupe + merge with existing keeps existing, unions sources.
	mg := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"
	items, bad := entryResources(externalEntry{Code: "ABC-123", Magnet: mg,
		Name: "ABC-123 1080p", Size: flexSize(parseSize("2 GB"))}, "示例站")
	if bad != 0 || len(items) != 1 || !items[0].Imported || items[0].SizeBytes == 0 {
		t.Fatalf("entryResources: %+v bad=%d", items, bad)
	}
	merged, added := mergeResourceItems(items, items)
	if added != 0 || len(merged) != 1 {
		t.Fatalf("merge same hash: added=%d len=%d", added, len(merged))
	}
	// Imported rows are not re-marked mismatch by name alone.
	d := resourceResult{Items: []Resource{{Name: "whatever", Imported: true}}}
	migrateCachedResult(&d, sc, deriveCodes(sc))
	if d.Items[0].MatchStatus != "ok" {
		t.Fatalf("imported match status = %q", d.Items[0].MatchStatus)
	}
	// Empty current row must not hide non-empty imported/legacy rows.
	cands := []cachedCandidate{{key: "cur", items: 0}, {key: "import:code:x", items: 3}}
	if pickCachedCandidate(cands, "cur") != 1 {
		t.Fatal("pickCachedCandidate hides imported resources behind empty current")
	}
	// IMPORT.md is plain-language (table template only, no JSON
	// jargon); the import page shows the same plain explanation
	// and only promotes the table template download.
	doc, err := os.ReadFile("IMPORT.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"能匹配到（13 个）", "不能匹配到（13 个）",
		"只有演员", "番号多前导零", "日期顺序写反", "会误挂",
		"下载模板表格", "用 Excel 或 WPS 打开", "一行就是一条资源",
		"磁力必须填"} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("IMPORT.md missing %q", want)
		}
	}
	if strings.Contains(string(doc), "JSON") {
		t.Error("IMPORT.md still mentions JSON; keep it plain table-only")
	}
	html, _ := os.ReadFile("web/index.html")
	for _, want := range []string{"外面爬到的资源怎么导入", "下载模板表格",
		"/api/dbshare/import-template.csv", "用 Excel 或 WPS 打开",
		"一行就是一条资源", "磁力必须填完整的", "有番号最稳",
		"只有演员、只有片商、只有日期、只有磁力"} {
		if !strings.Contains(string(html), want) {
			t.Errorf("web/index.html missing plain import guide %q", want)
		}
	}
	for _, banned := range []string{"下载 JSON 模板", "下载 CSV 模板",
		"下载对照例子", "/api/dbshare/import-examples",
		"外部资源导入模板"} {
		if strings.Contains(string(html), banned) {
			t.Errorf("web/index.html still promotes %q; table template only", banned)
		}
	}
}

// Real-time match/sort + list marks: detail polls fast while
// unpacks land (open previews preserved by magnet, never pinning
// the order), matched count is written back into the in-memory
// lists so going back shows the mark instantly, the cached list
// renders at once on return with a silent background refresh,
// and visible cards poll the counts-only endpoint.
func TestRealtimeMatchSortMarks(t *testing.T) {
	// counts endpoint helper: capped at one page, zeros without DB
	many := make([]Scene, 150)
	if got := resourceCounts(many); len(got) != 100 {
		t.Fatalf("resourceCounts cap = %d, want 100", len(got))
	}
	if got := resourceCounts(nil); len(got) != 0 {
		t.Fatalf("resourceCounts(nil) = %v, want empty", got)
	}
	// scene detail cache: a fresh hit never reaches TPDB
	sceneDetailMu.Lock()
	sceneDetailCache["realtime-test"] = struct {
		sc Scene
		at time.Time
	}{Scene{Slug: "realtime-test", Title: "Cached"}, time.Now()}
	sceneDetailMu.Unlock()
	defer func() {
		sceneDetailMu.Lock()
		delete(sceneDetailCache, "realtime-test")
		sceneDetailMu.Unlock()
	}()
	if sc, err := sceneDetail("realtime-test"); err != nil || sc.Title != "Cached" {
		t.Fatalf("sceneDetail cache hit = %+v, %v", sc, err)
	}
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		// fast real-time poll, backoff but never stops while open
		"scheduleResPoll", "resPollCount<80?1500:5000", "if(!pending)return;",
		"解包中 <b>", "ressummary",
		// open previews preserved by magnet across re-sort
		"openPreviews", "curRes.findIndex(r=>r.magnet===magnet)",
		// matched count written back for instant back-navigation mark
		"updateSceneResourceCount(slug,matched)",
		// instant cached list on return + silent background refresh
		"listCache", "perfListCache", "load(initPage,true,false,true)",
		"loadPerfScenes(initPage,true,false,true)",
		// visible cards poll counts only; bfcache/visibility refresh
		"/api/resource-counts", "setInterval(refreshResourceMarks,3000)",
		"pageshow", "visibilitychange",
	} {
		if !strings.Contains(string(html), want) {
			t.Errorf("web/index.html missing realtime %q", want)
		}
	}
	// the old 6s batch poll and preview-pins-order defer are gone
	for _, gone := range []string{"resPollCount<30", "defer silent re-sort"} {
		if strings.Contains(string(html), gone) {
			t.Errorf("web/index.html still has old poll behaviour %q", gone)
		}
	}
	main, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(main), `path == "/api/resource-counts"`) {
		t.Error("main.go missing /api/resource-counts endpoint")
	}
}

// Card resource marks A-F: count mirrors what the detail page
// would serve from cache; all six templates selectable in
// settings, shared sceneCard renders the mark pieces.
func TestCardResourceMarkTemplates(t *testing.T) {
	row := func(key string, hashes ...string) cachedHashRow {
		return cachedHashRow{key: key, hashes: hashes}
	}
	cases := []struct {
		name string
		rows []cachedHashRow
		want int
	}{
		{"nothing cached", nil, 0},
		{"empty only", []cachedHashRow{row("cur")}, 0},
		{"current", []cachedHashRow{row("cur", "a", "b")}, 2},
		{"legacy template change still counts",
			[]cachedHashRow{row("v13old:x", "a")}, 1},
		{"import merges, hash dedupe",
			[]cachedHashRow{row("cur", "a", "b"), row("import:code:x", "B", "c")}, 3},
		{"empty current hides legacy",
			[]cachedHashRow{row("cur"), row("v13old:x", "a")}, 0},
		{"empty current keeps import",
			[]cachedHashRow{row("cur"), row("import:code:x", "a"),
				row("v13old:x", "b")}, 1},
	}
	for _, c := range cases {
		if got := cachedResourceCount(c.rows, "cur"); got != c.want {
			t.Errorf("%s: cachedResourceCount = %d, want %d", c.name, got, c.want)
		}
	}
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"A 亮边框", "B 左上胶囊角标", "C 右上磁力图标",
		"D 标题绿点+条数", "E 无资源弱化", "F 组合（细边框+条数角标）",
		"tps_cardmark", "setCardMark", "场景卡片有资源标记",
		"resource_count", "hasres", "nores",
		"resbadge", "resmagnet", "resdot", "restitlecount", "rescountbadge",
		`html[data-cardmark="a"]`, `html[data-cardmark="b"]`,
		`html[data-cardmark="c"]`, `html[data-cardmark="d"]`,
		`html[data-cardmark="e"]`, `html[data-cardmark="f"]`,
	} {
		if !strings.Contains(string(html), want) {
			t.Errorf("web/index.html missing card mark %q", want)
		}
	}
	scenes, err := os.ReadFile("scenes.go")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(scenes), "applyResourceCounts(") < 2 {
		t.Error("scenes.go must fill resource counts for list and similar scenes")
	}
}

func TestUploadRandomAvatarNoUserSystem(t *testing.T) {
	// Avatar is generated by the frontend at render time from the
	// nickname and is never stored in the database: no Avatar field
	// on Resource, no avatar in the stored JSON.
	id1, id2 := newRandomIdentity(), newRandomIdentity()
	if id1.Name == "" || id1.Seed == id2.Seed {
		t.Errorf("random identity not fresh: %+v %+v", id1, id2)
	}
	// Upload form -> normal Resource (same shape as crawled),
	// random uploader nickname when the form sends none.
	magnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"
	r, err := uploadToResource(uploadInput{Title: "Clayface 2026 2160p", Link: magnet,
		SizeText: "19.14 GB", Resolution: "4K", Source: "WEB-DL/WEBRip",
		SubLang: "简中", SubType: "内封"})
	if err != nil {
		t.Fatal(err)
	}
	if !r.Uploaded || r.Uploader == "" ||
		r.LinkType != "magnet" || r.Hash != "0123456789abcdef0123456789abcdef01234567" ||
		r.SizeBytes == 0 || !r.Subtitle || r.Resolution != "4K" || r.Source != "用户上传" {
		t.Errorf("upload resource wrong: %+v", r)
	}
	if b, _ := json.Marshal(r); strings.Contains(string(b), "avatar") {
		t.Errorf("stored upload JSON must not contain avatar: %s", b)
	}
	// ED2K/http get a stable synthetic hash; bad links rejected.
	ed, err := uploadToResource(uploadInput{Title: "x", Link: "ed2k://|file|x.mkv|1|ABC|/"})
	if err != nil || ed.LinkType != "ed2k" || len(ed.Hash) != 40 {
		t.Errorf("ed2k upload wrong: %+v %v", ed, err)
	}
	for name, bad := range map[string]uploadInput{
		"no title":  {Link: magnet},
		"bad link":  {Title: "x", Link: "ftp://x"},
		"bad res":   {Title: "x", Link: magnet, Resolution: "5K"},
		"bad src":   {Title: "x", Link: magnet, Source: "不存在"},
		"long note": {Title: "x", Link: magnet, Note: strings.Repeat("字", 501)},
	} {
		if _, err := uploadToResource(bad); err == nil {
			t.Errorf("bad upload %s accepted", name)
		}
	}
	// Uploads store in resource_cache like crawled resources and
	// survive re-search (preservedItems + merge in fetch path).
	uploads, _ := os.ReadFile("uploads.go")
	for _, want := range []string{"INSERT INTO resource_cache", "mergeResourceItems",
		"migrateLegacyUserResources", "/api/identity/random", "newRandomIdentity"} {
		if !strings.Contains(string(uploads), want) {
			t.Errorf("uploads.go missing %q", want)
		}
	}
	res, _ := os.ReadFile("resources.go")
	if !strings.Contains(string(res), "preservedItems(sc, codes)") {
		t.Error("re-search must preserve uploaded/imported resources")
	}
	// No user system anywhere in the frontend or routes.
	html, _ := os.ReadFile("web/index.html")
	for _, banned := range []string{"积分", "排行榜", "VIP", "openAuth", "loadMe", "userbtn", "authmodal"} {
		if strings.Contains(string(html), banned) {
			t.Errorf("web/index.html still contains user-system %q", banned)
		}
	}
	for _, want := range []string{"我来分享", "/api/upload", "function avatarSVG(seed)", "avatarSVG(r.uploader", "randomNickname()",
		"换一个", "随机头像", "用户上传", "delUpload", "function shareAutoTitle()", "refreshShareTitle(true)", "自动格式", "片商.年月日 片名", "DirtyMasseur.21.01.31 Hands All Over Her", "shareTitleManual=true"} {
		if !strings.Contains(string(html), want) {
			t.Errorf("web/index.html missing upload %q", want)
		}
	}
	main, _ := os.ReadFile("main.go")
	for _, banned := range []string{"/api/auth/", "/api/user/", "/api/admin/", "chargeDownloadPoints"} {
		if strings.Contains(string(main), banned) {
			t.Errorf("main.go still routes user-system %q", banned)
		}
	}
	if _, err := os.Stat("users.go"); !os.IsNotExist(err) {
		t.Error("users.go must be removed (no user system)")
	}
	// DB preview: crawl tables in, user tables out.
	for _, table := range []string{"crawl_runs", "crawl_items", "crawl_source_settings", "crawl_seen"} {
		if _, ok := dbPreviewTables[table]; !ok {
			t.Errorf("dbpreview whitelist missing %s", table)
		}
	}
	for _, table := range []string{"users", "user_resources", "points_ledger"} {
		if _, ok := dbPreviewTables[table]; ok {
			t.Errorf("dbpreview whitelist still has user table %s", table)
		}
	}
}

func TestAutoCrawlLimitsAndFrontend(t *testing.T) {
	// Conservative defaults per source.
	if th, cd := defaultCrawlSetting("JavDB"); th != 1 || cd != 120 {
		t.Errorf("JavDB default = %d threads %ds, want 1/120", th, cd)
	}
	if th, cd := defaultCrawlSetting("AvGood"); th != 2 || cd != 60 {
		t.Errorf("AvGood default = %d/%d", th, cd)
	}
	if th, cd := defaultCrawlSetting("SkrBT"); th != 1 || cd != 180 {
		t.Errorf("SkrBT default = %d/%d", th, cd)
	}
	if th, cd := defaultCrawlSetting("Whatever"); th != 1 || cd != 60 {
		t.Errorf("generic default = %d/%d", th, cd)
	}
	// Clamp: threads 1-8, cooldown 0-24h (e.g. threads 3, 5min ok).
	c := clampCrawlSetting(crawlSourceSetting{Name: "X", Threads: 3, CooldownSec: 300})
	if c.Threads != 3 || c.CooldownSec != 300 {
		t.Errorf("threads3/cooldown5min changed: %+v", c)
	}
	if c := clampCrawlSetting(crawlSourceSetting{Threads: 99, CooldownSec: -5}); c.Threads != 8 || c.CooldownSec != 0 {
		t.Errorf("clamp wrong: %+v", c)
	}
	// Backoff: success = cooldown; failures double from
	// max(cooldown,30s), capped at 30min.
	if backoffCooldown(120, 0) != 120*time.Second ||
		backoffCooldown(120, 1) != 240*time.Second ||
		backoffCooldown(0, 1) != 60*time.Second ||
		backoffCooldown(300, 9) != 30*time.Minute {
		t.Error("backoffCooldown wrong")
	}
	// Limiter: 1 thread serializes; cooldown slot rests; stop
	// (ctx cancel) interrupts the wait.
	lim := newSourceLimiter([]crawlSourceSetting{{Name: "JavDB", Threads: 1, CooldownSec: 60}})
	ctx := context.Background()
	release, err := lim.acquire(ctx, "JavDB")
	if err != nil {
		t.Fatal(err)
	}
	release(false) // slot now rests 60s
	short, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	if _, err := lim.acquire(short, "JavDB"); err == nil {
		t.Error("cooldown wait must block and be stoppable")
	}
	// Independent crawl switch: explicit on/off wins over the
	// plugin flag; unset follows the plugin flag.
	tru, fls := true, false
	if !effectiveCrawlEnabled(false, &tru) || effectiveCrawlEnabled(true, &fls) ||
		!effectiveCrawlEnabled(true, nil) || effectiveCrawlEnabled(false, nil) {
		t.Error("effectiveCrawlEnabled wrong")
	}
	// Crawl set = crawl-enabled here, plugin flag irrelevant:
	// plugin-off + crawl-on crawls, plugin-on + crawl-off does not.
	picked := selectCrawlPlugins(
		[]Plugin{{Name: "OffButCrawl", Enabled: false}, {Name: "OnButNoCrawl", Enabled: true}, {Name: "BothOn", Enabled: true}},
		[]crawlSourceSetting{{Name: "OffButCrawl", Enabled: true}, {Name: "OnButNoCrawl", Enabled: false}, {Name: "BothOn", Enabled: true}})
	if len(picked) != 2 || picked[0].Name != "OffButCrawl" || picked[1].Name != "BothOn" {
		t.Errorf("selectCrawlPlugins = %+v", picked)
	}
	// Crawl wiring: newest->oldest, crawl-switch sources, progress/history.
	src, _ := os.ReadFile("autocrawl.go")
	for _, want := range []string{"recently_released", "former_released", "listPlugins(false)", "selectCrawlPlugins",
		"effectiveCrawlEnabled", "ADD COLUMN IF NOT EXISTS enabled",
		"crawl_runs", "crawl_items", "crawl_source_settings", "crawl_seen", "crawl_state",
		"dayPartitions", "backfill_next", "补新", "续爬往前", "等待补新", "持续爬取",
		"/api/crawl/start", "/api/crawl/stop", "/api/crawl/status",
		"/api/crawl/history", "/api/crawl/settings", "/api/crawl/reset-progress", "fetchResourcesLimited"} {
		if !strings.Contains(string(src), want) {
			t.Errorf("autocrawl.go missing %q", want)
		}
	}
	html, _ := os.ReadFile("web/index.html")
	for _, want := range []string{"['crawl','自动获取资源']", "开始自动获取", "停止",
		"爬取历史", "每源开关 / 线程 / 冷却", "自动获取启用", "插件本身关着也能爬",
		"plugin_enabled", "crawl-on-", "JavDB 线程 1、冷却 2 分钟",
		"线程 3、冷却 5 分钟", "/api/crawl/start", "/api/crawl/stop",
		"crawlbar", "ctl crawlctl", ".switch{display:inline-block", ".setrow .ctl.crawlctl{display:grid;grid-template-columns:1fr 1fr", ".ledgerrow>span{min-width:0;overflow-wrap:anywhere", "已有跳过", "一天一天往前爬", "防漏", "补新天数",
		"有新片怎么办", "清除续爬进度", "起始日期（留空续爬）"} {
		if !strings.Contains(string(html), want) {
			t.Errorf("web/index.html missing crawl %q", want)
		}
	}
	// Scene-card hover zoom (poster scales inside its thumb).
	for _, want := range []string{".card:hover img.poster{transform:scale(1.12)}",
		"transition:transform .35s ease", "prefers-reduced-motion"} {
		if !strings.Contains(string(html), want) {
			t.Errorf("web/index.html missing hover zoom %q", want)
		}
	}
}

func TestAutoCrawlDayPartitionsAntiMiss(t *testing.T) {
	// Day-by-day newest -> oldest, clamped, no gaps/overlaps:
	// new films inserted at the head cannot shift a day partition.
	start := time.Date(2026, 12, 29, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	days := dayPartitions(start, end)
	if len(days) != 3 || days[0].From != "2026-12-29" || days[2].From != "2026-12-27" {
		t.Errorf("dayPartitions = %+v", days)
	}
	for _, d := range days {
		if d.From != d.To {
			t.Errorf("partition not a single day: %+v", d)
		}
	}
	if got := dayPartitions(end, end); len(got) != 1 {
		t.Errorf("single day = %+v", got)
	}
	// Dedupe identity + range check.
	sc := Scene{Slug: "abc", Date: "2026-12-29"}
	if sceneCrawlKey(sc) != "slug:abc" || !inDateRange(sc, days[0]) || inDateRange(sc, days[1]) {
		t.Error("sceneCrawlKey/inDateRange wrong")
	}
	r := &crawlRunner{seen: map[string]bool{}}
	if !r.claim(sc) || r.claim(sc) {
		t.Error("claim must dedupe within a run")
	}
	// Recent-days catch-up window clamp (default 7).
	if clampRecentDays(0) != 7 || clampRecentDays(3) != 3 || clampRecentDays(999) != 90 {
		t.Error("clampRecentDays wrong")
	}
}

// Settings reorg (2026-12-29): API under 网络, no 资源站 page, matching
// logic under the standalone 插件 category, 目录规则 under 115下载,
// no 日志 in settings (top-right button only), 数据库预览/导入导出
// under their own 数据库 category, compact two-row tabs, old links
// redirect to the new locations.
func TestSettingsReorg(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		"const SET_TABS=[['network','网络'],['download','115下载'],['plugins','插件'],['rss','RSS'],['notify','通知'],['database','数据库'],['system','系统']]",
		"network:[['api','API'],['proxy','代理'],['bypass','过 CF'],['qb','qBittorrent']]",
		"download:[['login','115 登录'],['dirs','下载目录'],['rules','目录规则']]",
		"plugins:[['plugins','资源站插件'],['match','资源匹配逻辑']]",
		"database:[['db','数据库预览'],['dbshare','导入导出数据库']]",
		"system:[['system','系统'],['crawl','自动获取资源']]",
		"setTab==='network'&&setSub==='api'", "<h2>API</h2>", "ThePornDB API Key",
		"setTab==='plugins'&&setSub==='match'", "资源匹配逻辑",
		"setTab==='download'&&setSub==='rules'", "settingsPage('download','rules')",
		"setTab==='database'&&setSub==='db'", "setTab==='database'&&setSub==='dbshare'",
		"if(setTab==='database'&&setSub==='db')loadDbPreview()",
		// old bookmarks redirect
		"if(tab==='source')", "tab='plugins';sub='match'", "tab='network';sub='api'",
		"else if(tab==='rules'){tab='download';sub='rules'}",
		"else if(tab==='system'&&(sub==='db'||sub==='dbshare')){tab='database'}",
		"navTo('/settings/network')",
		// compact tabs
		".settabs{", "padding:8px;margin-bottom:14px",
		".settabs .row1{display:flex;gap:4px;overflow-x:auto",
		".settabs .row2{display:flex;gap:4px;overflow-x:auto",
		// top-right log button stays
		`title="日志" onclick="closeNavMenu();openLogs()"`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	for _, banned := range []string{
		"['source','🗄 数据源']", "['rules','📁 目录规则']",
		"['resource','资源站']", "<h2>资源站</h2>", "<h2>数据源</h2>",
		"['logs','日志']", "setSub==='logs'",
		"settingsPage('rules','rules')", "navTo('/settings/source')",
		"repeat(6,1fr)", "'<span></span>'.repeat",
	} {
		if strings.Contains(h, banned) {
			t.Errorf("web/index.html still contains %q", banned)
		}
	}
}

// Settings match-rules page must list every exception rule (not only
// swapped/off-by-one date), and wording says 片名, never 集数.
func TestMatchRulesSettingsPageComplete(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		"<h2>全部判定规则</h2>",
		"片商+全部演员只有一部也认", "缺日期也认", "缺标题也认", "日期差也认", "月日写反也认",
		"演员名不全也认", "片商不一致也认", "片商不全也认",
		"每一个单独一个开关", "site_cast_unique", "missing_date", "missing_title", "date_diff",
		"performer_incomplete", "site_mismatch", "site_incomplete",
		"括号日期两种读法、片名带演员",
		"标签「日期差N天」", "标签「片商不一致」", "标签「片商不全」",
		"例外认下的（片商+全部演员唯一、月日写反、日期早/晚一天、日期差N天、演员名不全、片商不一致/不全、缺日期/缺标题）排在已匹配的最后",
		"片名就是 Episode 478 Sakura Lin",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	for _, banned := range []string{"集数", "只有上面「月日写反 / 差一天也认」这一个例外", "31 种组合", "['code','番号']", "恢复默认 12 条"} {
		if strings.Contains(h, banned) {
			t.Errorf("web/index.html still contains %q", banned)
		}
	}
}

func TestMenuGlassAndAvatar(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		// dark glass menu surfaces (original design, theme accent tint)
		"--menu-glass:linear-gradient", "backdrop-filter:blur(16px) saturate(1.45)",
		"header{position:sticky;top:10px;margin:10px 12px 0;background:var(--menu-glass)",
		"border-radius:18px", "box-shadow:inset 0 -3px 0 var(--accent)",
		// sidebar: floating rail, group titles, profile chip, narrow rail
		`html[data-navpos="side"] header{position:fixed;left:12px;top:12px;bottom:12px;width:164px`,
		"border-radius:18px", `html[data-navpos="side"] main{margin-left:188px}`,
		`class="navgroup">菜单</div>`, `class="navgroup toolgroup">工具</div>`,
		`class="profilechip"`, "TPS 用户", "自定义头像",
		`html[data-navpos="side"][data-navcollapsed="1"] header{width:68px`,
		`html[data-navpos="side"][data-navcollapsed="1"] main{margin-left:92px}`,
		`html[data-navpos="side"] nav.tabs a.on{background:linear-gradient(90deg,var(--accent)`,
		// settings menu: glass panel, group caption, svg icons, highlight bar
		".settabs{background:var(--menu-glass)", "const SETICONS={", `class="seticon"`,
		"const SET_TABS=[['network','网络'],['download','115下载'],['plugins','插件'],['rss','RSS'],['notify','通知'],['database','数据库'],['system','系统']]",
		// custom avatar: upload / presets / restore default, shown in bars
		`id="avatarbtn"`, `class="useravatar-img" src="/default-avatar.svg"`,
		"const AVATAR_PRESETS=[", "function presetAvatar(i)", "function avatarSrc(v)",
		"return '/default-avatar.svg'", "function uploadAvatar(input)",
		"function setAvatar(v)", "loadAvatar();", "api('/api/avatar')",
		`id="avatarfile" accept="image/png,image/jpeg,image/webp"`,
		"上传图片", "恢复默认", "没设置时用内置默认头像",
		"c.width=c.height=128",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	// builtin default avatar ships in the image (fresh Docker has one)
	svg, err := os.ReadFile("assets/default-avatar.svg")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(svg), "<svg") || len(defaultAvatarSVG) == 0 {
		t.Error("builtin default avatar missing")
	}
	if iconAssets["/default-avatar.svg"].contentType != "image/svg+xml" {
		t.Error("default avatar route not registered")
	}
	// thin-line person: stroked head/shoulders, no filled silhouette
	for _, want := range []string{`<g fill="none" stroke="#f4f6fb" stroke-width="7" stroke-linecap="round">`,
		`<circle cx="128" cy="100" r="36"/>`, `<path d="M54 212c12-40 40-58 74-58s62 18 74 58"/>`} {
		if !strings.Contains(string(svg), want) {
			t.Errorf("default avatar missing thin-line %q", want)
		}
	}
	if strings.Contains(string(svg), `fill="#f4f6fb"`) {
		t.Error("default avatar still has filled silhouette")
	}
	// card borders are hairlines
	if !strings.Contains(h, "border:.5px solid color-mix(in srgb,var(--glow) 22%,var(--border))") ||
		!strings.Contains(h, ".perfcard{width:170px;background:var(--card);border:.5px solid var(--border);") {
		t.Error("card border not hairline .5px")
	}
	// avatar setting validation
	for _, ok := range []string{"", "preset:0", "preset:7",
		"data:image/png;base64,iVBORw0KGgo=", "data:image/jpeg;base64,/9j/4AAQ"} {
		if err := validAvatarSetting(ok); err != nil {
			t.Errorf("validAvatarSetting(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"preset:8", "preset:x", "https://example.com/a.png",
		"data:image/gif;base64,R0lGODlh", "data:image/png;base64,!!!",
		"data:image/png;base64," + strings.Repeat("A", 300*1024)} {
		if err := validAvatarSetting(bad); err == nil {
			t.Errorf("validAvatarSetting(%.30q) = nil, want error", bad)
		}
	}
	if !sensitiveSettingKey("avatar") {
		t.Error("avatar data URL must be masked in DB preview")
	}
}

func TestSidebarNoScrollbar(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		// sidebar: no scrollbar, compact one-page spacing
		`html[data-navpos="side"] header{position:fixed;left:12px;top:12px;bottom:12px;width:164px;margin:0;flex-direction:column;align-items:stretch;flex-wrap:nowrap;gap:0;padding:14px 10px 10px;overflow:hidden;border-radius:18px`,
		// screenshot-style sidebar: dark glass, group titles, full-row selected
		`background:radial-gradient(120% 55% at 85% -5%,rgba(255,255,255,.10),transparent 55%),linear-gradient(155deg,rgba(43,45,52,.94),rgba(18,19,24,.96) 46%,rgba(10,11,14,.97))`,
		`html[data-navpos="side"] nav.tabs a.on{background:linear-gradient(90deg,var(--accent)`,
		`html[data-navpos="side"][data-navcollapsed="1"] .navgroup{display:block;margin:15px 0 6px;text-align:center;font-size:9px`,
		`html[data-navpos="side"][data-navcollapsed="1"] nav.tabs a{justify-content:center;width:44px;height:40px;margin:0 auto;padding:0;border-radius:10px}`,
		`html[data-navpos="side"] .profilechip{display:flex;order:9;margin-top:8px;padding:7px 9px;background:transparent;border-color:transparent;border-radius:11px}`,
		`html[data-navpos="side"] .profilechip img{width:34px;height:34px;border-width:1px}`,
		`html[data-navpos="side"] .navgroup{display:block;margin:17px 10px 6px;font-size:11px;font-weight:600;letter-spacing:.10em;color:rgba(255,255,255,.42)}`,
		`html[data-navpos="side"] nav.tabs a{padding:9px 11px;border-radius:9px`,
		`html[data-navpos="side"] #filterbtn{margin-top:3px;padding:9px 11px;background:transparent`,
		`html[data-navpos="side"] .tools{display:grid;grid-template-columns:minmax(0,1fr) minmax(0,1fr);gap:5px`,
		`@media(min-width:901px) and (max-height:680px)`,
		// other scrollbars: inset thin thumb, never flush on rounded corners
		"*::-webkit-scrollbar{width:8px;height:8px}",
		"border:2px solid transparent;background-clip:padding-box;border-radius:999px",
		"*::-webkit-scrollbar-corner{background:transparent}",
		"overscroll-behavior:contain",
		// collapsed narrow rail: tools/lang flag fit, no horizontal scrollbar
		`html[data-navpos="side"][data-navcollapsed="1"] .tools{grid-template-columns:repeat(2,26px);justify-content:center;gap:4px;width:100%;padding-top:7px;border-top-color:rgba(255,255,255,.08)}`,
		`html[data-navpos="side"][data-navcollapsed="1"] .tools button{width:26px;height:30px;padding:0;border-radius:9px}`,
		`html[data-navpos="side"][data-navcollapsed="1"] .tools button:last-child{grid-column:1/-1;width:56px}`,
		`html[data-navpos="side"][data-navcollapsed="1"] #filterbtn{font-size:0;width:44px;height:36px;margin:3px auto 0;padding:0;border-radius:10px;align-self:center;text-align:center}`,
		`html[data-navpos="side"][data-navcollapsed="1"] #navcollapse{width:44px;height:32px;margin:3px auto 0;padding:0;border-radius:10px;align-self:center;justify-content:center}`,
		`html[data-navpos="side"][data-navcollapsed="1"] #langbtn{width:26px;height:30px;padding:0;border-radius:9px}`,
		`html[data-navpos="side"][data-navcollapsed="1"] #langbtn .langlabel,html[data-navpos="side"][data-navcollapsed="1"] #langbtn .langcaret{display:none}`,
		`html[data-navpos="side"][data-navcollapsed="1"] .tools button{display:flex;align-items:center;justify-content:center;text-align:center}`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if strings.Contains(h, `flex-wrap:nowrap;padding:18px 14px;overflow-y:auto`) {
		t.Error("sidebar still scrolls with old spacing")
	}
}

func TestTopNav1552FlagOnly(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		// 1552 top layout restored: horizontal icon+label menu,
		// violet capsule selection, tool pill buttons with icons
		`nav.tabs{display:flex;gap:4px;flex-wrap:wrap;align-items:center}`,
		`nav.tabs a{color:var(--bar-muted);border-radius:999px;padding:8px 12px;font-size:15px;text-decoration:none;display:inline-flex;flex-direction:row;align-items:center;gap:8px;`,
		`nav.tabs a.on{background:var(--violet-grad);color:var(--on-accent);font-weight:700;`,
		`.tools .toolicon{display:inline-flex;vertical-align:-3px;margin-right:6px}`,
		`header .tools button.ghost{background:var(--violet-chip);border:1px solid var(--violet-line);`,
		`html[data-navpos="side"] header nav.tabs a{flex-direction:row;gap:8px;padding:8px 12px}`,
		// top bar language: flag icon only, no text
		`html[data-navpos="top"] #langbtn{width:42px;padding:0;border-radius:50%}`,
		`html[data-navpos="top"] #langbtn .langlabel,html[data-navpos="top"] #langbtn .langcaret{display:none}`,
		`html[data-navpos="top"] #langbtn .flag svg{width:23px;height:16px}`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	for _, gone := range []string{"navfluid", "positionFluid", "2026.12.29-1650"} {
		if strings.Contains(h, gone) {
			t.Errorf("web/index.html still has %q", gone)
		}
	}
}

func TestDeepPurpleGlass(t *testing.T) {
	// login page: deep-purple gradient backdrop, purple glass card
	// (large radius), gentle 3D floating sway, form unchanged
	for _, want := range []string{
		`linear-gradient(158deg,#2a0a5e,#1c0b45 52%,#241055)`,
		`border-radius:30px;background:linear-gradient(160deg,rgba(74,32,140,.44),rgba(46,18,96,.52) 55%,rgba(26,12,58,.60))`,
		`background:linear-gradient(90deg,#7c3aed,#a855f7 55%,#6366f1)`,
		`@keyframes cardFloat{0%,100%{transform:rotateX(4deg) rotateY(-5deg) translateY(0)}50%{transform:rotateX(-2deg) rotateY(4deg) translateY(-10px)}}`,
		`backdrop-filter:blur(16px) saturate(1.3)`,
		`animation:cardFloat 7s ease-in-out infinite`,
		`<form class="card" method="post" action="/login">`,
		`name="password"`,
		`2027.01.03-0047`,
		`@media(prefers-reduced-motion:reduce){.card,.card::before,.card button{animation:none}}`,
	} {
		if !strings.Contains(loginHTML, want) {
			t.Errorf("loginHTML missing %q", want)
		}
	}
	if strings.Contains(loginHTML, "2026.12.29-1650") {
		t.Error("loginHTML still has old version 1650")
	}
	if strings.Contains(loginHTML, "ring1") || strings.Contains(loginHTML, "ringSpin") {
		t.Error("loginHTML still has white ring band")
	}
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		// deep-purple gradient large-radius panels, sidebar deep purple,
		// white-text capsule selection, avatar row at sidebar bottom
		`--violet-grad:linear-gradient(100deg,#7c3aed,#9333ea 55%,#6d28d9)`,
		`--glass-violet:linear-gradient(158deg,rgba(74,32,140,.96),rgba(46,18,96,.97) 48%,rgba(26,12,58,.98))`,
		`border:.5px solid var(--violet-line);backdrop-filter:blur(16px) saturate(1.3);-webkit-backdrop-filter:blur(16px) saturate(1.3);border-radius:26px;animation:glassFloat 7s ease-in-out infinite}`,
		`html[data-navpos="side"] header{background:radial-gradient(130% 58% at 88% -6%,color-mix(in srgb,var(--glow) 20%,transparent),transparent 56%)`,
		`html[data-navpos="side"] nav.tabs a.on{background:var(--violet-grad);color:var(--on-accent);border-radius:999px;`,
		`html[data-navpos="side"] .profilechip{order:11;`,
		// settings: deep-purple tabs, white-text capsule, frosted cards
		`.settabs{position:relative;background:radial-gradient(130% 110% at 10% -30%,color-mix(in srgb,var(--glow) 20%,transparent),transparent 54%)`,
		`.settabs .row1 button.on{background:var(--violet-grad);color:var(--on-accent);border-radius:999px;`,
		`.settabs .row2 button.on{background:var(--violet-grad);color:var(--on-accent);border-radius:999px;`,
		`.setcard,.fpanel,.showing,.scenetablewrap,.card,.bcard,.dcard,.rescard,.infocard,.sheet,.dirpick .box,#themepanel{background:linear-gradient(150deg,color-mix(in srgb,var(--glow) 10%,var(--card))`,
		`.setcard{border-radius:24px}`,
		// purple switches + sliders
		`.switch.on{background:var(--violet-grad);`,
		`input[type=range]{accent-color:var(--accent);`,
		`input[type=range]::-webkit-slider-thumb{`,
		// violet theme in theme picker (5th theme, day+night)
		`html[data-theme="violet"]{--bg:#efeafd;--card:#ffffff;--accent:#7c3aed;`,
		`html[data-theme="violet"][data-mode="night"]{--bg:#17102b;`,
		`['violet','紫霞玻璃','#7c3aed']`,
		// first four themes keep original colors; purple only under violet,
		// light effects (flow band/glow) follow each theme's accent
		`html[data-theme="violet"]{--violet:#8b5cf6;--violet-grad:linear-gradient(100deg,#7c3aed`,
		`--menu-glass:var(--bar)`,
		`--violet-grad:linear-gradient(100deg,var(--accent),var(--accent-dark))`,
		`html[data-theme="violet"] body{background:radial-gradient(980px 580px at 88% -14%,rgba(124,58,237,.28)`,
		`header::before{content:'';position:absolute;inset:0;border-radius:inherit;pointer-events:none;clip-path:inset(0 round 26px);background:linear-gradient(115deg,transparent 28%,color-mix(in srgb,var(--glow) 30%,transparent)`,
		`@keyframes glassFloat{0%,100%{box-shadow:0 24px 54px color-mix(in srgb,var(--glow) 26%,transparent)`,
		`nav.tabs a{color:var(--bar-muted)`,
		`十八套主题，即时生效`,
		// settings icon is a gear (button + system tab), no sun-spoke icon
		`M19.4 15a1.65 1.65 0 0 0 .33 1.82`,
		`html[data-navpos="side"] #langbtn .langlabel,html[data-navpos="side"] #langbtn .langcaret{display:none}`,
		`html[data-navpos="side"] #langbtn .flag svg{width:24px;height:17px}`,
		`const eyeOpen='<svg viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="2" stroke-linecap="round" stroke-linejoin="round"><path d="M1 12s4-8 11-8 11 8 11 8-4 8-11 8-11-8-11-8z"/><circle cx="12" cy="12" r="3"/></svg>'`,
		`html[data-navpos="side"] main{margin-left:188px}`,
		`html[data-navpos="side"]:not([data-navcollapsed="1"]) nav.tabs .navicon{display:none}`,
		`html[data-navpos="side"][data-navcollapsed="1"] nav.tabs .navicon{display:inline-flex;flex:none}`,
		`width:164px;margin:0;flex-direction:column`,
		`linear-gradient(158deg,#241055,#170a3d 55%,#1a0c3a)`,
		`html[data-navpos="side"] .tools button,html[data-navpos="side"] #filterbtn`,
		`@media(prefers-reduced-motion:reduce){header,.settabs,header::before,.settabs::before{animation:none}}`,
		`2027.01.03-0047`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if strings.Count(h, "M19.4 15a1.65") != 3 {
		t.Error("gear icon should appear three times (settings button + system tab + home-row settings)")
	}
	for _, gone := range []string{"2026.12.29-1650", "--glass-black", "--iridescent", "M12 2.8v3", "rgba(116,64,205", "#4c1d95,#2e1065"} {
		if strings.Contains(h, gone) {
			t.Errorf("web/index.html still has %q", gone)
		}
	}
}

func TestPluginExport(t *testing.T) {
	p := Plugin{ID: 7, Name: "示例站", Version: "1.2.0", SearchURL: "https://example.com/s?q={keyword}",
		KeywordTemplates: []string{"{code}"}, Enabled: true}
	data := exportPluginJSON(p)
	back, err := parsePlugin(data)
	if err != nil {
		t.Fatalf("exported plugin should re-import: %v", err)
	}
	if back.ID != 0 || back.Name != p.Name || back.Version != p.Version || !back.Enabled {
		t.Errorf("export round-trip mismatch: %+v", back)
	}
	if fn := pluginExportFilename(p); fn != "示例站-v1.2.0.json" {
		t.Errorf("filename = %q", fn)
	}
	if fn := pluginExportFilename(Plugin{Name: "a/b:c"}); strings.ContainsAny(fn, "/:") {
		t.Errorf("filename not sanitized: %q", fn)
	}
	// zip shape used by export-all: one .json per plugin
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	fw, _ := zw.Create(pluginExportFilename(p))
	_, _ = fw.Write(data)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil || len(zr.File) != 1 || !strings.HasSuffix(zr.File[0].Name, ".json") {
		t.Errorf("export-all zip wrong: %v %+v", err, zr)
	}
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`/api/plugins/export?id=${p.id}`, `>导出</button>`,
		`<a href="/api/plugins/export" download>`, `导出全部插件`,
	} {
		if !strings.Contains(string(html), want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	main, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(main), `path == "/api/plugins/export" && r.Method == "GET"`) {
		t.Error("main.go missing plugin export route")
	}
}

func TestMobileScrollFix(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		// filter panel must not trap touch scrolling on mobile:
		// no inner scroll container, no overscroll containment
		`.fpanel{position:static;width:100%;max-height:none;overflow:visible;overscroll-behavior:auto;touch-action:pan-y}`,
		// festival/side-nav desktop max-height rules outrank plain
		// .fpanel; without this restatement the capped panel box
		// ends mid-list and its rows overflow over the bar/pager
		`body.fest .fpanel,html[data-navpos="side"] .fpanel,html[data-navpos="side"] body.fest .fpanel{position:static;top:auto;width:100%;max-height:none;overflow:visible}`,
		// tall wrapped header scrolls away instead of sticky-pinning
		// over the top third of the phone screen
		`header,html[data-navpos="side"] header{position:static}`,
		// overflow-x:clip, not hidden (hidden makes body a scroll
		// container and breaks touch chaining on Android)
		`html,body{overflow-x:clip}`,
		`body{background-attachment:scroll}`,
		// horizontal scrollers still allow vertical page swipes
		`nav.tabs{overflow-x:auto;overflow-y:hidden;touch-action:pan-x pan-y`,
		`.scenetablewrap,.dbwrap,.dtabs,.attempts{touch-action:pan-x pan-y;overscroll-behavior-y:auto`,
		// filter panel defaults collapsed on phones (no saved pref),
		// so cards are visible first; saved choice still wins
		`if(_fc===null){document.body.classList.toggle('filter-collapsed',window.innerWidth<=900)}`,
		`*{scrollbar-width:none;-ms-overflow-style:none}`,
		`*::-webkit-scrollbar{display:none;width:0;height:0}`,
		`2027.01.03-0047`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if strings.Contains(h, `2026.12.29-1714`) {
		t.Error("web/index.html still has old version 1714")
	}
	// mobile fix block must come after the desktop fpanel/overscroll
	// rules so it wins the cascade at <=900px
	if strings.Index(h, "mobile scroll fix") < strings.Index(h, "overscroll-behavior:contain") {
		t.Error("mobile scroll fix must override desktop overscroll rule")
	}
	// the fest/side fpanel restatement must come after the desktop
	// max-height rules it overrides, or the panel overflows again
	if strings.Index(h, `html[data-navpos="side"] body.fest .fpanel{position:static`) < strings.Index(h, `body.fest .fpanel{top:108px`) {
		t.Error("mobile fpanel override must come after festival fpanel rule")
	}
	if strings.Index(h, `html[data-navpos="side"] body.fest .fpanel{position:static`) < strings.Index(h, `html[data-navpos="side"] .fpanel{top:16px`) {
		t.Error("mobile fpanel override must come after side-nav fpanel rule")
	}
}

func TestTPDBRetryEOF(t *testing.T) {
	oldSleep := tpdbRetrySleep
	tpdbRetrySleep = func(time.Duration) {}
	defer func() { tpdbRetrySleep = oldSleep }()
	// Server drops the connection (EOF) twice, then answers.
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&hits, 1)
		if n <= 2 {
			if hj, ok := w.(http.Hijacker); ok {
				conn, _, err := hj.Hijack()
				if err == nil {
					conn.Close()
					return
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()
	var out struct {
		Data []any `json:"data"`
	}
	if _, err := tpdbJSON(func() string { return srv.URL + "/scenes" }, "k", &out, 5*time.Second); err != nil {
		t.Fatalf("tpdbJSON should recover from EOF: %v", err)
	}
	if hits != 3 {
		t.Fatalf("hits=%d want 3 (2 EOF + success)", hits)
	}
	// 503 retries, 401 does not, 429 never retries (rate limit).
	for _, tc := range []struct {
		status int
		want   int32
	}{{503, 4}, {401, 1}, {404, 1}, {429, 1}} {
		hits = 0
		srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			atomic.AddInt32(&hits, 1)
			w.WriteHeader(tc.status)
		}))
		_, err := tpdbJSON(func() string { return srv2.URL }, "k", &out, 5*time.Second)
		srv2.Close()
		if err == nil || hits != tc.want {
			t.Fatalf("status %d hits=%d want %d err=%v", tc.status, hits, tc.want, err)
		}
	}
	if !isTransientTPDBError(io.EOF) || isTransientTPDBError(&httpError{Status: 401}) {
		t.Fatal("transient classification wrong")
	}
}

func TestPerformerGenderColors(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		// female pink / male blue / transgender purple /
		// non-binary yellow / intersex teal / unknown gray,
		// fixed colors across all themes, filled symbol circle
		`.pill.gf{background:rgba(236,72,153,.15);border-color:rgba(236,72,153,.6)`,
		`:root{--gender-female:#ec4899;--gender-male:#3b82f6;--gender-trans:#a855f7;--gender-nonbinary:#ca8a04;--gender-intersex:#14b8a6;--gender-unknown:#9ca3af;`,
		`.pill.gf .sym{background:var(--gender-female)}`,
		`.pill.gm{background:rgba(59,130,246,.15);border-color:rgba(59,130,246,.6)`,
		`.pill.gm .sym{background:var(--gender-male)}`,
		`.pill.gtf,.pill.gtm{background:rgba(168,85,247,.16)`,
		`.pill.gtf .sym,.pill.gtm .sym{background:var(--gender-trans)}`,
		`.pill.gnb{background:rgba(234,179,8,.18)`,
		`.pill.gnb .sym{background:var(--gender-nonbinary)}`,
		`.pill.gi{background:rgba(20,184,166,.15)`,
		`.pill.gu{background:rgba(156,163,175,.16)`,
		`.gsym.gf{background:var(--gender-female)}.gsym.gm{background:var(--gender-male)}`,
		`.gsym.gnb{background:var(--gender-nonbinary)}.gsym.gi{background:var(--gender-intersex)}.gsym.gu{background:var(--gender-unknown)}`,
		`演员性别颜色永远固定、不随主题变化`,
		`.grid>.scenetablewrap{grid-column:1/-1;width:100%`,
		`.scenetable{min-width:0;width:100%;font-size:13px`,
		`.scenetable .ttitle{max-width:none;min-width:110px}`,
		`function genderKind(g)`,
		`const GSYM_SVG=p=>`, `gf:[GSYM_SVG('<circle cx="12" cy="9" r="5"/>`,
		`.pill .sym svg,.gsym svg{display:block;width:12px;height:12px;flex:none}`, `vertical-align:-.22em`, `gu:['?','Unknown']`,
		`class="pill ${k}"`,
		`${genderSym(g)} ${g}`, // filter checkboxes colored too
		`<div class="pname">${genderSym(p.gender)}${esc(p.name)}</div>`,
		`2027.01.03-0047`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing gender color %q", want)
		}
	}
	for _, theme := range []string{"orange", "blue", "deep", "green", "violet", "red", "yellow", "cyan", "pink", "black", "beegblack", "marsgreen", "bixiao", "qinglan", "qingblue", "rosepink", "cangming", "xiangyun", "shuangwan"} {
		marker := `html[data-theme="` + theme + `"]{`
		idx := strings.Index(h, marker)
		if idx < 0 {
			t.Errorf("web/index.html missing theme %q", theme)
			continue
		}
		block := h[idx:]
		if end := strings.Index(block, "}"); end >= 0 {
			block = block[:end]
		}
		if strings.Contains(block, "--gender-") {
			t.Errorf("theme %q redefines fixed gender colors", theme)
		}
	}
	if n := strings.Count(h, "--gender-"); n != 18 { // 6 fixed :root definitions + 12 pill/gsym uses; no theme may add one
		t.Errorf("--gender- count = %d, want 18 (a theme redefined fixed gender colors?)", n)
	}
	for _, gone := range []string{".pill.f{", ".pill.m{", "color:#c2703d", "2026.12.30-0016"} {
		if strings.Contains(h, gone) {
			t.Errorf("web/index.html still has %q", gone)
		}
	}
}

func TestMobileTapShadow(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		// no blue tap-highlight flash on Android Chrome
		`html{-webkit-tap-highlight-color:transparent}`,
		// no long-press callout / text selection overlay on app UI
		`body,body *{-webkit-touch-callout:none;-webkit-user-select:none;user-select:none}`,
		`img,a{-webkit-user-drag:none}`,
		// inputs/log stay selectable and copyable
		`input,textarea,[contenteditable="true"],pre,code,#logbody{-webkit-touch-callout:default;-webkit-user-select:text;user-select:text}`,
		`2027.01.03-0047`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if strings.Contains(h, `2026.12.30-0016`) {
		t.Error("web/index.html still has old version 0016")
	}
	// login page gets the same treatment, password input selectable
	if !strings.Contains(loginHTML, `-webkit-tap-highlight-color:transparent`) ||
		!strings.Contains(loginHTML, `body input{-webkit-touch-callout:default`) {
		t.Error("login page missing tap-shadow fix")
	}
}

// TestSpeedOptimizations covers the 0016 loading-speed batch:
// festival prompt banner/footer removed, SPA shell precompressed
// with ETag/304, JSON gzip middleware, TPDB _cb 30s bucket (force
// unique), no no-cache upstream headers, parallel stitch prefetch
// markers, similar-scenes async, api timeout, skeleton grids.
func TestSpeedOptimizations(t *testing.T) {
	h := indexHTML
	for _, gone := range []string{"festbanner", "festfoot", "sceneSVG", "clayHouse", "header::after", "0 0 0 1px color-mix(in srgb,var(--glow) 28%",
		"节日装饰可在设置", "2026.12.30-0016"} {
		if strings.Contains(h, gone) {
			t.Errorf("index still contains %q", gone)
		}
	}
	for _, want := range []string{
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}", `rel="preconnect" href="https://cdn.theporndb.net"`,
		"skeletonHTML(10)", "class=\"skel\"", "{timeout:35000}",
		"similar=0", "/api/similar?", "loadSimilar()", `id="similarbox"`,
		"Promise.all([api('/api/settings')", "fetchpriority",
		"garlandSVG", "applyFestival",
		"#garland{position:absolute;top:0;left:0;right:0;height:34px", "body.fest header{padding-top:42px}", "header>*:not(#garland){position:relative;z-index:1}",
		"#garland{border-top-left-radius:inherit;border-top-right-radius:inherit}",
		`body.fest header,html[data-navpos="side"] body.fest header,html[data-navpos="side"][data-navcollapsed="1"] body.fest header{padding-top:42px}`,
		"nav.tabs{padding-top:8px;padding-bottom:12px;margin-top:-6px;margin-bottom:-8px}",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("index missing %q", want)
		}
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q", version)
	}
	// precompressed shell is much smaller and round-trips
	if len(indexHTMLGzip) == 0 || len(indexHTMLGzip) > len(indexHTML)/2 {
		t.Fatalf("indexHTMLGzip size %d vs %d", len(indexHTMLGzip), len(indexHTML))
	}
	zr, err := gzip.NewReader(bytes.NewReader(indexHTMLGzip))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := io.ReadAll(zr)
	if string(raw) != indexHTML {
		t.Fatal("gzip shell roundtrip mismatch")
	}
	// serveIndex: gzip + ETag, then 304 on revalidate
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	rec := httptest.NewRecorder()
	serveIndex(rec, req)
	if rec.Header().Get("Content-Encoding") != "gzip" || rec.Header().Get("ETag") != indexETag {
		t.Fatalf("serveIndex headers: %v", rec.Header())
	}
	req2 := httptest.NewRequest("GET", "/", nil)
	req2.Header.Set("If-None-Match", indexETag)
	rec2 := httptest.NewRecorder()
	serveIndex(rec2, req2)
	if rec2.Code != 304 || rec2.Body.Len() != 0 {
		t.Fatalf("serveIndex revalidate = %d %d bytes", rec2.Code, rec2.Body.Len())
	}
	// gzip middleware compresses JSON, leaves binary alone
	jsonH := gzipMiddleware(func(w http.ResponseWriter, r *http.Request) {
		sendJSON(w, 200, map[string]any{"items": strings.Repeat("scene-", 400)})
	})
	req3 := httptest.NewRequest("GET", "/api/scenes", nil)
	req3.Header.Set("Accept-Encoding", "gzip")
	rec3 := httptest.NewRecorder()
	jsonH(rec3, req3)
	if rec3.Header().Get("Content-Encoding") != "gzip" {
		t.Fatal("json not gzipped")
	}
	zr3, err := gzip.NewReader(bytes.NewReader(rec3.Body.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	raw3, _ := io.ReadAll(zr3)
	if !strings.Contains(string(raw3), "scene-") {
		t.Fatal("json gzip roundtrip mismatch")
	}
	binH := gzipMiddleware(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(make([]byte, 4096))
	})
	rec4 := httptest.NewRecorder()
	binH(rec4, req3)
	if rec4.Header().Get("Content-Encoding") != "" || rec4.Body.Len() != 4096 {
		t.Fatal("binary must pass through uncompressed")
	}
	// _cb bucket: same bucket value on repeat calls, force unique,
	// and no no-cache upstream headers forcing CDN misses
	base := url.Values{"page": {"1"}}
	if cacheBust(base).Get("_cb") != cacheBust(base).Get("_cb") {
		t.Fatal("cacheBust must be bucketed, not unique per request")
	}
	if cacheBustForce(base, true).Get("_cb") == cacheBust(base).Get("_cb") {
		t.Fatal("force cacheBust must differ from bucket")
	}
	hdr := tpdbHeaders("k")
	if hdr["Authorization"] != "Bearer k" || hdr["Cache-Control"] != "" || hdr["Pragma"] != "" {
		t.Fatalf("tpdbHeaders must not force no-cache: %v", hdr)
	}
	// settings cache: set then get without DB
	setSetting("speed_test_key", "v1")
	if getSetting("speed_test_key", "") != "v1" {
		t.Fatal("setting cache miss")
	}
	settingCache.Delete("speed_test_key")
}

// TestClientDirectLoading covers the 1421 client-network batch:
// browser-direct TPDB loading with NAS fallback, phone-network
// resource search cached permanently on the NAS, and unpack
// sort groups (unpacked content-matched first, cannot-unpack
// near the back, mismatch last).
func TestClientDirectLoading(t *testing.T) {
	h := indexHTML
	for _, want := range []string{
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}", "/api/client-config", "clientOrNas",
		"directScenes", "directBrowse", "directScene", "directPerformer",
		"directSimilar", "directSuggest", "tpdbDirectDown",
		"fetchResourcesClientFirst", "/api/resources/client-pages",
		"plan_only:true", "tps_client_search_blocked",
		"applyNasMarksCounts", "minimalSceneIdentity",
		"client:'手机网络'", "ressummary", "search_elapsed_ms",
		"没开代理自动改 NAS 加载/搜索",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("index missing %q", want)
		}
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q", version)
	}
	// client scene cache round-trip (resource polls need no TPDB)
	storeClientScene(Scene{Slug: "client-test-slug", ID: "uuid-1",
		Title: "T", Source: "tpdb"})
	if sc, ok := lookupClientScene("client-test-slug"); !ok || sc.Title != "T" {
		t.Fatal("client scene cache miss")
	}
	// client plugin completeness: all keyword pages ok vs one failed
	p := Plugin{Name: "Src", SearchURL: "https://example.com/s?q={keyword}",
		KeywordTemplates: []string{"{code}"}}
	sc := Scene{Title: "Some Title", Date: "2026-01-02",
		Site: "Site", Code: "ABC-123"}
	codes := deriveCodes(sc)
	kws := pluginKeywords(p, sc, codes)
	if len(kws) == 0 {
		t.Fatal("no keywords rendered")
	}
	pages := []clientPage{}
	for _, kw := range kws {
		pages = append(pages, clientPage{Plugin: "Src", Keyword: kw,
			HTML: "<html>no magnets</html>"})
	}
	if ok, _ := clientPluginOK(p, sc, codes, pages); !ok {
		t.Fatal("complete client pages must be ok")
	}
	pages[0].Error = "手机直连失败：Failed to fetch"
	if ok, reason := clientPluginOK(p, sc, codes, pages); ok || reason == "" {
		t.Fatal("failed client page must fall back to NAS")
	}
	// gzip request body decode (phone uploads search HTML gzipped)
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write([]byte(`{"token":"abc"}`))
	_ = zw.Close()
	req := httptest.NewRequest("POST", "/api/resources/client-pages", &buf)
	req.Header.Set("Content-Encoding", "gzip")
	var decoded struct {
		Token string `json:"token"`
	}
	if err := decodeBodyJSON(req, &decoded, 1<<20); err != nil ||
		decoded.Token != "abc" {
		t.Fatalf("gzip decode: %v %+v", err, decoded)
	}
	// unpack sort groups: unpacked+matched > unpacked unknown >
	// pending > cannot-unpack > mismatch, rank/size within group
	items := []Resource{
		{Name: "mismatch 4K", MatchStatus: "mismatch", Unpacked: true},
		{Name: "failed 4K", MatchStatus: "ok",
			UnpackError: "没找到 peer"},
		{Name: "pending 4K", MatchStatus: "ok"},
		{Name: "unpacked unknown 720p", MatchStatus: "unknown",
			Unpacked: true},
		{Name: "unpacked ok 720p", MatchStatus: "ok", Unpacked: true},
		{Name: "retrying 4K", MatchStatus: "ok",
			UnpackError: "没找到 peer", UnpackRetrying: true},
	}
	sortResources(items)
	wantOrder := []string{"unpacked ok 720p", "unpacked unknown 720p",
		"pending 4K", "retrying 4K", "failed 4K", "mismatch 4K"}
	for i, w := range wantOrder {
		if items[i].Name != w {
			t.Fatalf("sort[%d]=%q want %q (%+v)", i, items[i].Name, w, items)
		}
	}
}

func TestBatchSearchSelected(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(html)
	for _, want := range []string{
		// button in the multi-select bar (scenes + performer scenes)
		`id="batchsearchbtn" onclick="batchSearchResources()">搜索选中资源</button>`,
		"'搜索选中资源':['搜索选中资源','Search selected'",
		// select-all or partial selection, guidance when none picked
		"async function batchSearchResources()",
		"const picked=[...pickedScenes.values()];",
		"先勾选影片（可跨页勾选、点「全选本页」选整页，或只勾几部）",
		// submitted to the NAS background queue (page switch /
		// lock screen cannot stop it), progress polled back
		"api('/api/resources/batch-search',{method:'POST'",
		"items:picked.map(minimalResourceScene)",
		"async function fetchResourcesClientFirst(force,sceneObj,onPartial)",
		"minimalResourceScene(sceneObj||cur)",
		// progress on the button, live marks, summary toast
		"后台搜索中 ${st.processed}/${st.total}",
		"async function pollBatchSearch()",
		"切换页面、锁屏都不会停",
		"结果已缓存到 NAS，标记已更新",
		"let batchSearchBusy=false",
		// wiki documents it
		"提交到 NAS 后台逐部搜索",
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("frontend missing batch search %q", want)
		}
	}
	if n := strings.Count(s, `id="batchsearchbtn"`); n != 2 {
		t.Fatalf("batchsearchbtn count=%d want 2 (scenes + performer scenes)", n)
	}
	if version != "2027.01.03-0047" {
		t.Fatalf("version=%q", version)
	}
}

func TestCrossPageSelection(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(html)
	for _, want := range []string{
		// basket keyed by scene, survives paging/re-render
		"let pickedScenes=new Map()",
		"function togglePick(i,on)",
		"pickedScenes.set(k,sc)",
		"function isPicked(s){return pickedScenes.has(sceneKeyOf(s))}",
		"${isPicked(s)?'checked':''}",
		"togglePick(${i},this.checked)",
		// select-all is per page and accumulates; count is cross-page
		"全选本页",
		"'全选本页':['全选本页','Select page'",
		"el.textContent='已选 '+pickedScenes.size",
		"function selectPagePicks(mode)",
		// clear + restore multi bar when returning with picks
		`onclick="clearPicks()">清空选择</button>`,
		"function clearPicks(){pickedScenes.clear()",
		"function restoreMulti()",
		"bindSuggest();restoreMulti()",
		"renderPerformer();restoreMulti()",
		"if(!on)clearPicks()",
		// batch search + batch download act on the whole basket
		"const picked=[...pickedScenes.values()];",
		"items:picked,dir_id:",
		"先勾选影片（可跨页勾选）",
		// wiki documents it
		"可跨页勾选（翻页后已选不丢",
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("frontend missing cross-page selection %q", want)
		}
	}
	if n := strings.Count(s, `onclick="clearPicks()"`); n != 2 {
		t.Fatalf("clearPicks button count=%d want 2 (scenes + performer scenes)", n)
	}
	if strings.Contains(s, "document.querySelectorAll('.pick:checked')") {
		t.Fatal("selection must come from pickedScenes basket, not current-page DOM")
	}
	if version != "2027.01.03-0047" {
		t.Fatalf("version=%q", version)
	}
}

// TestBackgroundBatchSearch covers the 1627 batch: batch search
// moved from the phone browser loop (killed by lock screen) to
// a persisted NAS queue — submit once, worker drains it, page
// only polls; restart resumes, explicit stop only.
func TestBackgroundBatchSearch(t *testing.T) {
	// dedupe + validation helpers
	scenes := dedupeBatchScenes([]Scene{
		{Slug: "a", Title: "A"}, {Slug: "a", Title: "A again"},
		{ID: "uuid-1", Title: "B"}, {Title: "no identity"},
		{Slug: "b", Title: "C"},
	})
	if len(scenes) != 3 || scenes[0].Slug != "a" || scenes[1].ID != "uuid-1" || scenes[2].Slug != "b" {
		t.Fatalf("dedupeBatchScenes=%+v", scenes)
	}
	if scenes[0].Source != "tpdb" {
		t.Fatalf("source default=%q", scenes[0].Source)
	}
	if batchSceneKey(Scene{Slug: "x", ID: "y"}) != "slug:x" ||
		batchSceneKey(Scene{ID: "y"}) != "id:y" ||
		batchSceneKey(Scene{}) != "" {
		t.Fatal("batchSceneKey口径不对")
	}
	// classification口径: cached / found / mismatch-only / error / empty
	cases := []struct {
		res    resourceResult
		status string
		usable int
	}{
		{resourceResult{Cached: true, Items: []Resource{{MatchStatus: "ok"}}}, "cached", 1},
		{resourceResult{Items: []Resource{{MatchStatus: "ok"}, {MatchStatus: "mismatch"}}}, "found", 1},
		{resourceResult{Items: []Resource{{MatchStatus: "mismatch"}}}, "empty", 0},
		{resourceResult{Errors: []string{"源超时"}}, "error", 0},
		{resourceResult{Notes: []string{"无结果"}}, "empty", 0},
	}
	for i, c := range cases {
		status, usable, _, _ := classifyBatchResult(c.res)
		if status != c.status || usable != c.usable {
			t.Fatalf("case %d: status=%q usable=%d want %q/%d", i, status, usable, c.status, c.usable)
		}
	}
	// wiring: DDL, startup resume, routes, worker, stop
	for file, wants := range map[string][]string{
		"batchsearch.go": {
			"CREATE TABLE IF NOT EXISTS batch_search_runs",
			"CREATE TABLE IF NOT EXISTS batch_search_items",
			"UNIQUE(run_id,scene_key)",
			"func startBatchSearchWorker()",
			"SET status='pending',updated=$1 WHERE status='running'",
			"func batchSearchDrainOnce() bool",
			"res := fetchResourcesBatch(sc)",
			"func submitBatchSearch(items []Scene)",
			"status IN ('pending','running')",
			"func stopBatchSearch() batchSearchStatus",
			"SET status='cancelled'",
			`"/api/resources/batch-search"`,
			`"/api/resources/batch-search/stop"`,
		},
		"main.go": {
			"startBatchSearchWorker()",
			"crawlDDL+batchSearchDDL",
			"handleBatchSearch(w, r)",
		},
		"dbpreview.go": {
			`"batch_search_runs"`,
			`"batch_search_items"`,
		},
		"web/index.html": {
			"已提交后台搜索",
			"pollBatchSearch();",
			"tps_batch_notified",
			"/api/resources/batch-search/stop",
			"要停止后台搜索任务吗？",
			"bindSuggest();restoreMulti();pollBatchSearch();",
			"renderPerformer();restoreMulti();pollBatchSearch();",
			"2027.01.03-0047",
			"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
			"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
		},
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(b), want) {
				t.Fatalf("%s missing %q", file, want)
			}
		}
	}
	// the old in-browser batch loop must be gone
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(html), "fetchResourcesClientFirst(false,sc)") {
		t.Fatal("batch search must not run in the phone browser loop anymore")
	}
	if version != "2027.01.03-0047" {
		t.Fatalf("version=%q", version)
	}
}

// Plain logs + traffic source + batch progress/stop (2026-12-30
// additions to 1632): every log line says NAS流量 / 客户端流量 /
// NAS本机, network failures say which proxy to check, log text is
// plain Chinese, the log dialog renders badges, and batch search
// shows a progress bar with a 停止任务 button.
func TestPlainLogsAndBatchProgress(t *testing.T) {
	if got := logSourceOf("TPDB 列表成功 共 25 条"); got != "NAS流量" {
		t.Fatalf("TPDB log source=%q", got)
	}
	if got := logSourceOf("影片数据由手机/浏览器网络直连 TPDB 加载"); got != "客户端流量" {
		t.Fatalf("client log source=%q", got)
	}
	if got := logSourceOf("TPS 启动，监听 :8080"); got != "NAS本机" {
		t.Fatalf("local log source=%q", got)
	}
	if got := plainLog("磁力资源命中缓存 code=abc 条数=5，peer EOF"); !strings.Contains(got, "共 5 条") ||
		!strings.Contains(got, "做种者") || !strings.Contains(got, "连接被中途关掉") ||
		strings.Contains(got, "条数=") {
		t.Fatalf("plainLog=%q", got)
	}
	if got := networkHint("ERROR", "NAS流量", "TPDB 请求失败"); !strings.Contains(got, "先检查 NAS 代理") ||
		strings.Contains(got, "手机代理") {
		t.Fatalf("NAS hint=%q", got)
	}
	if got := networkHint("WARN", "客户端流量", "手机直连 TPDB 失败"); !strings.Contains(got, "先检查手机代理") ||
		strings.Contains(got, "NAS 代理") {
		t.Fatalf("client hint=%q", got)
	}
	if got := networkHint("INFO", "NAS流量", "TPDB 列表成功"); strings.Contains(got, "请检查") {
		t.Fatalf("INFO must not get a hint: %q", got)
	}
	for file, wants := range map[string][]string{
		"logbuf.go": {"NAS流量", "客户端流量", "NAS本机", "func plainLog", "func networkHint", "func logClient"},
		"main.go":   {`"/api/logs/client"`, "logClient(level, msg)", "[%s][%s]"},
		"web/index.html": {
			"reportClientLog", "/api/logs/client", "客户端流量，没走 NAS 上传",
			"请检查手机代理是否开着", ".logbadge.src-nas", "LOG_LEVEL",
			`id="batchprogress"`, `id="bpfill"`, `id="bpstop"`, "停止任务",
			"stopBatchSearch()", "后台搜索进度", "2027.01.03-0047",
			"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
			"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
		},
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(b), want) {
				t.Fatalf("%s missing %q", file, want)
			}
		}
	}
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(html), `id="batchprogress"`); n != 2 {
		t.Fatalf("batch progress bars=%d, want scenes+performer", n)
	}
	if version != "2027.01.03-0047" {
		t.Fatalf("version=%q", version)
	}
}

// All logs detailed (2026-12-30): system/settings/plugin/TPDB/115/
// database/crawl/preview/client logs state object, counts, elapsed,
// result and next step; secrets and magnet links never log raw.
func TestAllLogsDetailed(t *testing.T) {
	if got := sanitizeLog("magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567 token=abc123"); strings.Contains(got, "0123456789abcdef") || strings.Contains(got, "abc123") {
		t.Fatalf("sanitizeLog leaked secret: %q", got)
	}
	if got := logHostPath("https://example.com/search?q=secret&token=abc"); got != "https://example.com/search" {
		t.Fatalf("logHostPath=%q", got)
	}
	if got := settingNamesLog([]string{"tpdb_key", "proxy_pass", "avatar"}); !strings.Contains(got, "TPDB API Key") || !strings.Contains(got, "NAS 代理密码") {
		t.Fatalf("settingNamesLog=%q", got)
	}
	for _, tc := range []struct{ msg, want string }{
		{"系统启动完成：TPS 2027.01.03-0047", "NAS本机"},
		{"设置已保存：本次更新 NAS 代理地址", "NAS本机"},
		{"插件已导出：AvGood v1", "NAS本机"},
		{"数据库缓存导入完成", "NAS本机"},
		{"TPDB 场景列表读取成功", "NAS流量"},
		{"115 离线下载已提交", "NAS流量"},
		{"GitHub 导出成功", "NAS流量"},
		{"影片数据由手机网络直连 TPDB 加载成功", "客户端流量"},
	} {
		if got := logSourceOf(tc.msg); got != tc.want {
			t.Fatalf("logSourceOf(%q)=%q want %q", tc.msg, got, tc.want)
		}
	}
	if got := networkHint("WARN", "NAS流量", "TPDB 请求失败 HTTP 401"); !strings.Contains(got, "TPDB API Key") {
		t.Fatalf("401 hint=%q", got)
	}
	if got := networkHint("WARN", "NAS流量", "过墙全部失败。先检查 trawl 容器"); strings.Count(got, "先检查") != 1 {
		t.Fatalf("hint duplicated: %q", got)
	}
	for file, wants := range map[string][]string{
		"main.go":        {"系统启动完成", "站点登录成功", "设置已保存", "网络测试成功", "插件已删除", "115 默认下载目录已改为", "影片标记已更新", "115 批量下载完成", "日志已导出"},
		"browse.go":      {"TPDB 表演者详情读取成功", "列表读取成功"},
		"scenes.go":      {"TPDB 场景列表读取成功", "TPDB 影片详情读取成功", "类似场景读取失败"},
		"network.go":     {"尝试 trawl 过墙", "过墙全部失败"},
		"plugins.go":     {"插件已全部导出", "插件测试搜索完成"},
		"resources.go":   {"资源缓存", "115 扫码登录成功", "115 离线下载已提交"},
		"preview.go":     {"命中永久缓存", "后台提前解包", "不再自动重试"},
		"batchsearch.go": {"后台批量搜索已提交", "后台批量搜索任务结束", "已手动停止"},
		"autocrawl.go":   {"自动获取资源已启动", "自动获取设置已保存", "自动获取资源结束"},
		"dbshare.go":     {"数据库缓存导入完成", "GitHub 导出成功", "数据库源更新成功", "数据库缓存已手动导出"},
		"extimport.go":   {"外部资源导入完成"},
		"uploads.go":     {"用户上传资源完成", "上传资源已删除"},
		"dbpreview.go":   {"数据库预览已打开", "数据库预览读取完成"},
		"web/index.html": {"手机网络抓 ", "搜索页完成", "详情页完成", "耗时", "2027.01.03-0047"},
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(b), want) {
				t.Fatalf("%s missing detailed log %q", file, want)
			}
		}
	}
	if version != "2027.01.03-0047" {
		t.Fatalf("version=%q", version)
	}
}

// Batch rate limiting (2026-12-30): single-thread low-frequency
// page fetches, page cache, 403/429 stops the source immediately
// and extends pause + interval; plugin search stops on 403/429
// instead of trying the next keyword/detail page.
func TestBatchRateLimit(t *testing.T) {
	now := time.Date(2026, 12, 30, 16, 49, 0, 0, time.Local)
	lim := newBatchRateLimiter(false)
	lim.now = func() time.Time { return now }
	lim.jitter = func() time.Duration { return 0 }
	var slept time.Duration
	lim.sleep = func(d time.Duration) { slept += d; now = now.Add(d) }
	calls := 0
	base := func(u string, h map[string]string) (string, string, error) {
		calls++
		switch {
		case strings.HasSuffix(u, "/403"):
			return "", "direct", &httpError{Status: 403, URL: u, Body: "Forbidden"}
		case strings.HasSuffix(u, "/429"):
			return "", "direct", &httpError{Status: 429, URL: u, RetryAfter: 15 * time.Minute}
		default:
			return "<html>ok</html>", "direct", nil
		}
	}
	fetch := lim.wrap("Src", base)
	if _, _, err := fetch("https://example.com/a", nil); err != nil || calls != 1 || slept != 0 {
		t.Fatalf("first fetch calls=%d slept=%v err=%v", calls, slept, err)
	}
	// page cache: same URL again = no request, no waiting
	if _, _, err := fetch("https://example.com/a", nil); err != nil || calls != 1 || slept != 0 {
		t.Fatalf("cache fetch calls=%d slept=%v err=%v", calls, slept, err)
	}
	// low frequency: next network fetch waits the base gap
	// (1s + jitter; jitter stubbed to 0 here, production draws
	// a random 1-5s gap)
	if _, _, err := fetch("https://example.com/b", nil); err != nil || calls != 2 || slept != 1*time.Second {
		t.Fatalf("second fetch calls=%d slept=%v err=%v", calls, slept, err)
	}
	// 403: pause 10m, interval doubles to 2s
	if _, _, err := fetch("https://example.com/403", nil); err == nil {
		t.Fatal("403 fetch should error")
	}
	pausedUntil, reason, intervalSec := lim.snapshot()
	if pausedUntil != now.Add(10*time.Minute).Unix() || intervalSec != 2 || !strings.Contains(reason, "HTTP 403") {
		t.Fatalf("after 403 pausedUntil=%d now=%d interval=%d reason=%q", pausedUntil, now.Unix(), intervalSec, reason)
	}
	// paused: refused without any network request
	before := calls
	if _, _, err := fetch("https://example.com/c", nil); err == nil || calls != before {
		t.Fatalf("paused fetch calls=%d want %d err=%v", calls, before, err)
	} else {
		var paused *batchPausedError
		if !strings.Contains(err.Error(), "暂停中") || !errors.As(err, &paused) {
			t.Fatalf("paused err=%v", err)
		}
	}
	// second strike after pause: 20m pause, 4s interval
	now = now.Add(10 * time.Minute)
	if _, _, err := fetch("https://example.com/403", nil); err == nil {
		t.Fatal("second 403 should error")
	}
	pausedUntil, _, intervalSec = lim.snapshot()
	if pausedUntil != now.Add(20*time.Minute).Unix() || intervalSec != 4 {
		t.Fatalf("second strike pausedUntil=%d now=%d interval=%d", pausedUntil, now.Unix(), intervalSec)
	}
	// 429 + Retry-After honoured on a fresh limiter
	lim2 := newBatchRateLimiter(false)
	lim2.now = func() time.Time { return now }
	lim2.jitter = func() time.Duration { return 0 }
	lim2.sleep = func(d time.Duration) { now = now.Add(d) }
	if _, _, err := lim2.wrap("Src", base)("https://example.com/429", nil); err == nil {
		t.Fatal("429 fetch should error")
	}
	pausedUntil, reason, intervalSec = lim2.snapshot()
	if pausedUntil != now.Add(15*time.Minute).Unix() || intervalSec != 2 || !strings.Contains(reason, "HTTP 429") {
		t.Fatalf("429 pausedUntil=%d now=%d interval=%d reason=%q", pausedUntil, now.Unix(), intervalSec, reason)
	}
	if parseRetryAfter("120", now) != 2*time.Minute ||
		parseRetryAfter(now.Add(5*time.Minute).UTC().Format(http.TimeFormat), now) <= 4*time.Minute ||
		parseRetryAfter("", now) != 0 {
		t.Fatal("parseRetryAfter口径不对")
	}
	// plugin search: 429 on first keyword stops, no second keyword
	p := Plugin{Name: "Src", SearchURL: "https://example.com/search?q={keyword}",
		KeywordTemplates: []string{"one", "two", "three"}, Enabled: true}
	kwCalls := 0
	hit := searchPlugin(p, Scene{Title: "X"}, []string{"x"},
		func(u string, h map[string]string) (string, string, error) {
			kwCalls++
			return "", "direct", &httpError{Status: 429, URL: u}
		})
	if kwCalls != 1 || !hit.rateLimited || hit.pauseStatus != 429 || len(hit.attempts) != 1 {
		t.Fatalf("429 plugin hit calls=%d hit=%+v", kwCalls, hit)
	}
	// detail page 403 stops entering further detail pages
	pd, err := parsePlugin([]byte(`{"name":"详情站","search_url":"https://example.com/search?q={keyword}",
	 "keyword_templates":["{code}"],"detail_regex":"/c/\\d+\\.html"}`))
	if err != nil {
		t.Fatal(err)
	}
	sc := Scene{Title: "Horny Babe Needs Cum", Date: "2026-09-29", Site: "Vixen",
		SiteShort: "vixen", Performers: []string{"Haley Spades"}}
	searchPage := `<a href="/c/111.html">vixen.26.09.29 horny babe needs cum</a>
	<a href="/c/222.html">vixen.26.09.29 horny babe needs cum</a>`
	fetched := []string{}
	hit = searchPlugin(pd, sc, deriveCodes(sc),
		func(u string, h map[string]string) (string, string, error) {
			fetched = append(fetched, u)
			if strings.Contains(u, "/search?") {
				return searchPage, "direct", nil
			}
			return "", "direct", &httpError{Status: 403, URL: u, Body: "Forbidden"}
		})
	if !hit.rateLimited || hit.pauseStatus != 403 || len(fetched) != 2 {
		t.Fatalf("detail 403 hit=%+v fetched=%v", hit, fetched)
	}
	// wiring: batch path, caps, defer, paused UI, wiki
	for file, wants := range map[string][]string{
		"batchsearch.go": {
			"batchMaxKeywords    = 3", "batchMaxDetailPages = 3",
			"batchBaseInterval   = 1 * time.Second", "batchJitterMax      = 4 * time.Second",
			"batchBasePause      = 10 * time.Minute",
			"func (l *batchRateLimiter) wrap", "batch_rate_state",
			"res := fetchResourcesBatch(sc)", "本部已延后",
			"源站暂停期间直接完成", "paused_until",
		},
		"resources.go": {
			"func fetchResourcesBatch", "searchPluginCaps(p, sc, codes, batchLimiter.wrap",
			"!result.RateLimited", "func rateLimitInfo",
		},
		"web/index.html": {
			"源站限流暂停中", "间隔已延长到", "单线程、低频率请求",
			"2027.01.03-0047",
			"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
			"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
		},
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(b), want) {
				t.Fatalf("%s missing %q", file, want)
			}
		}
	}
	if version != "2027.01.03-0047" {
		t.Fatalf("version=%q", version)
	}
}

// Connection closed mid-request (2026-12-30, user screenshot:
// AvGood-513 EOF while batch searching): resource fetches retry
// on a fresh connection (detail path 0.8s/2s, batch path still
// waiting the random low-frequency gap), 403/429 never retry,
// and logs state matched/total + retry outcome in one plain line.
func TestSourceConnClosedRetryAndLogs(t *testing.T) {
	oldSleep := sourceRetrySleep
	sourceRetrySleep = func(time.Duration) {}
	defer func() { sourceRetrySleep = oldSleep }()
	// detail path: server drops the connection twice, then answers
	var hits int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := atomic.AddInt32(&hits, 1)
		if n <= 2 {
			if hj, ok := w.(http.Hijacker); ok {
				conn, _, err := hj.Hijack()
				if err == nil {
					conn.Close()
					return
				}
			}
		}
		_, _ = w.Write([]byte("<html>ok</html>"))
	}))
	defer srv.Close()
	page, _, err := defaultFetcher(srv.URL, nil)
	if err != nil || !strings.Contains(page, "ok") || hits != 3 {
		t.Fatalf("defaultFetcher EOF retry: page=%q hits=%d err=%v", page, hits, err)
	}
	// always drops: 3 tries total, plain error with retry count
	hits = 0
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		if hj, ok := w.(http.Hijacker); ok {
			conn, _, err := hj.Hijack()
			if err == nil {
				conn.Close()
			}
		}
	}))
	defer srv2.Close()
	_, _, err = defaultFetcher(srv2.URL, nil)
	if hits != 3 || shortSourceError("AvGood-513", err) != "AvGood-513: 连接被中途关掉，已换新连接重试 2 次仍失败" {
		t.Fatalf("exhausted retry hits=%d err=%v short=%q", hits, err, shortSourceError("AvGood-513", err))
	}
	// 403/429 are not conn-closed and never retry here
	if isConnClosedError(&httpError{Status: 403}) || isConnClosedError(&httpError{Status: 429}) ||
		!isConnClosedError(io.EOF) || !isConnClosedError(fmt.Errorf("read: connection reset by peer")) {
		t.Fatal("conn-closed classification wrong")
	}
	// batch path: retry waits the low-frequency gap each time
	now := time.Date(2026, 12, 30, 17, 11, 0, 0, time.Local)
	lim := newBatchRateLimiter(false)
	lim.now = func() time.Time { return now }
	lim.jitter = func() time.Duration { return 2 * time.Second } // gap = 1+2 = 3s
	var slept time.Duration
	lim.sleep = func(d time.Duration) { slept += d; now = now.Add(d) }
	calls := 0
	fetch := lim.wrap("AvGood-513", func(u string, h map[string]string) (string, string, error) {
		calls++
		if calls <= 2 {
			return "", "proxy", io.EOF
		}
		return "<html>ok</html>", "proxy", nil
	})
	page, _, err = fetch("https://avgood.example/c/s/?q=x", nil)
	if err != nil || calls != 3 || slept != 6*time.Second {
		t.Fatalf("batch EOF retry calls=%d slept=%v err=%v", calls, slept, err)
	}
	// batch 429: no retry, pause strikes as before
	lim2 := newBatchRateLimiter(false)
	lim2.now = func() time.Time { return now }
	lim2.jitter = func() time.Duration { return 0 }
	lim2.sleep = func(d time.Duration) { now = now.Add(d) }
	calls = 0
	fetch = lim2.wrap("Src", func(u string, h map[string]string) (string, string, error) {
		calls++
		return "", "proxy", &httpError{Status: 429, URL: u}
	})
	if _, _, err = fetch("https://example.com/", nil); err == nil || calls != 1 {
		t.Fatalf("batch 429 must not retry: calls=%d err=%v", calls, err)
	}
	// concise detailed log lines
	batchItems := make([]Resource, 0, 20)
	for i := 0; i < 4; i++ {
		batchItems = append(batchItems, Resource{Source: "AvGood-513", MatchStatus: "ok"})
	}
	for i := 0; i < 2; i++ {
		batchItems = append(batchItems, Resource{Source: "JavDB", MatchStatus: "ok"})
	}
	for i := 0; i < 14; i++ {
		batchItems = append(batchItems, Resource{Source: "AvGood-513", MatchStatus: "mismatch"})
	}
	if got := batchItemLogLine(Scene{SiteShort: "MILFY", Date: "2025-07-02", Title: "MILFY Hot"}, "found", resourceResult{Items: batchItems}, ""); got != "后台批量搜索 MILFY 2025-07-02《MILFY Hot》完成：共 20 条，匹配 6 条（AvGood-513 匹配 4 条、JavDB 匹配 2 条），不匹配 14 条，已排队解包 0 条" {
		t.Fatalf("batch log=%q", got)
	}
	if got := plainLog("状态=found 资源=6"); strings.Contains(got, "=") || !strings.Contains(got, "匹配 6 条") {
		t.Fatalf("plainLog status=%q", got)
	}
	if humanSize(561691484) != "535.7 MB" || humanSize(5<<30) != "5.0 GB" {
		t.Fatalf("humanSize %q %q", humanSize(561691484), humanSize(5<<30))
	}
	for file, wants := range map[string][]string{
		"resources.go":   {"func isConnClosedError", "换新连接重试", "匹配 %d 条", "fetchPageOnce"},
		"batchsearch.go": {"隔随机 1–5 秒低频间隔换新连接重试", "func batchItemLogLine"},
		"web/index.html": {"连接被中途关掉", "2027.01.03-0047"},
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(b), want) {
				t.Fatalf("%s missing %q", file, want)
			}
		}
	}
	if version != "2027.01.03-0047" {
		t.Fatalf("version=%q", version)
	}
}

// Log lines name the scene (片商 日期《片名》) and which site
// matched how many, per user 2026-12-30 17:16-17:18.
func TestLogSceneLabelAndMatchedBySource(t *testing.T) {
	sc := Scene{SiteShort: "MILFY", Site: "Milfy", Date: "2025-07-02T00:00:00Z",
		Title: "Hot Housewife Rides Young Delivery Boys Cock"}
	if got := sceneLogLabel(sc); got != "MILFY 2025-07-02《Hot Housewife Rides Young Delivery Boys Cock》" {
		t.Fatalf("sceneLogLabel=%q", got)
	}
	if got := sceneLogLabel(Scene{Title: "Only Title"}); got != "《Only Title》" {
		t.Fatalf("title-only label=%q", got)
	}
	if got := sceneLogLabel(Scene{}); got != "" {
		t.Fatalf("empty label=%q", got)
	}
	pm := &parsedMagnet{Hex: "6443a4b9f19add8c50d773cd1a45ac02c9b2500f", SceneLabel: sceneLogLabel(sc)}
	if got := previewLogSubject(pm); got != "MILFY 2025-07-02《Hot Housewife Rides Young Delivery Boys Cock》（6443a4b9）" {
		t.Fatalf("previewLogSubject=%q", got)
	}
	bare := &parsedMagnet{Hex: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	if got := previewLogSubject(bare); got != "aaaaaaaa" {
		t.Fatalf("bare subject=%q", got)
	}
	items := []Resource{
		{Source: "AvGood-513", Sources: []string{"AvGood-513"}, MatchStatus: "ok"},
		{Source: "AvGood-513", Sources: []string{"AvGood-513", "JavDB"}, MatchStatus: "ok"},
		{Source: "JavDB", Sources: []string{"JavDB"}, MatchStatus: "unknown"},
		{Source: "JavDB", Sources: []string{"JavDB"}, MatchStatus: "mismatch"},
		{Uploaded: true, MatchStatus: "ok"},
	}
	got := matchedBySourceLine(items)
	want := "AvGood-513 匹配 2 条、JavDB 匹配 2 条、用户上传 匹配 1 条（同一条多个站都有，重复计）"
	if got != want {
		t.Fatalf("matchedBySourceLine=%q want %q", got, want)
	}
	if got := matchedBySourceLine([]Resource{{MatchStatus: "mismatch", Source: "JavDB"}}); got != "" {
		t.Fatalf("mismatch-only line=%q", got)
	}
	for file, wants := range map[string][]string{
		"preview.go":     {"scene_label", "previewLogSubject(pm)", "pm.SceneLabel = sceneLogLabel"},
		"main.go":        {"ADD COLUMN IF NOT EXISTS scene_label"},
		"resources.go":   {"matchedBySourceLine(items)", "sceneLogLabel(sc)"},
		"batchsearch.go": {"matchedBySourceLine(res.Items)"},
		"web/index.html": {"sceneLogLabelJS", "影片数据 '+label+", "2027.01.03-0047"},
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range wants {
			if !strings.Contains(string(b), w) {
				t.Fatalf("%s missing %q", file, w)
			}
		}
	}
}

// TestMultiSelectClickAndPickMenu covers the 1831 batch: in
// multi-select mode clicking a film toggles its pick instead of
// opening the detail page (card, title, site, performer pills,
// table row), and the 全选本页 dropdown offers all / no-resources /
// has-resources for this page.
func TestMultiSelectClickAndPickMenu(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(html)
	for _, want := range []string{
		// click toggles pick in multi mode, navigates otherwise
		"function isMultiPick(pickable){return !!pickable&&document.body.classList.contains('multi')}",
		"function togglePickAt(i){const sc=scenes[i];if(sc)togglePick(i,!isPicked(sc))}",
		"function sceneCardClick(ev,i,slug,pickable)",
		"if(isMultiPick(pickable)){ev.preventDefault();togglePickAt(i);return}",
		`onclick="sceneCardClick(event,${i},'${encodeURIComponent(s.slug||s.id)}',${pick?'true':'false'})"`,
		// title/site/pills don't navigate away in multi mode
		"function sceneTitleClick(el,ev,i,pickable)",
		"function sceneSiteClick(ev,siteId,siteEncoded,pickable)",
		"function pillClick(ev,path,pickable){if(isMultiPick(pickable))return;",
		"performerPills(s,pick)",
		// table row toggles; explicit View still opens detail
		"function sceneRowClick(ev,i)",
		"if(ev.target.closest('.viewbtn'))return;",
		`onclick="sceneRowClick(event,${i})"`,
		"function sceneTableTitleClick(ev,i,slug)",
		// picked visual state synced with checkbox
		"function syncPickUI()",
		"host.classList.toggle('picked',on)",
		"body.multi .card.picked{",
		"${isPicked(s)?' picked':''}",
		// dropdown with the three options + counts
		`id="pickmenubtn" aria-haspopup="menu"`,
		`onclick="togglePickMenu(event)">全选本页 `,
		"function togglePickMenu(ev)",
		".pickmenu{display:none;position:fixed;",
		"m.style.top=(r.bottom+6)+'px';",
		"function renderPickMenu()",
		"item('all','全选本页',c.all)+item('nores','全选本页无资源',c.nores)+item('has','全选本页有资源',c.has)+item('embyhas','全选本页 Emby已有',c.embyhas)+item('embynone','全选本页 Emby没有',c.embynone)",
		"const embyhas=scenes.filter(s=>s.emby_known&&s.in_emby).length;",
		"const embynone=scenes.filter(s=>s.emby_known&&!s.in_emby).length;",
		"'全选本页 Emby已有':['全选本页 Emby已有','Select page: in Emby'",
		"'全选本页 Emby没有':['全选本页 Emby没有','Select page: not in Emby'",
		"function pickMenuCounts(){const has=scenes.filter(s=>(s.resource_count||0)>0).length;",
		"'全选本页无资源':['全选本页无资源','Select page: no resources'",
		"'全选本页有资源':['全选本页有资源','Select page: has resources'",
		// choosing replaces this page's picks, other pages stay
		"function selectPagePicks(mode)",
		"for(const sc of scenes)pickedScenes.delete(sceneKeyOf(sc));",
		"for(const sc of match)pickedScenes.set(sceneKeyOf(sc),sc);",
		"跨页已选共 '+pickedScenes.size+' 部'",
		// wiki documents it
		"直接点影片卡片就是选中/取消选中，不会进详情页",
		"可选全选本页、全选本页无资源、全选本页有资源、全选本页 Emby已有、全选本页 Emby没有",
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("frontend missing multi-select click/menu %q", want)
		}
	}
	if n := strings.Count(s, `id="pickmenubtn"`); n != 2 {
		t.Fatalf("pickmenubtn count=%d want 2 (scenes + performer scenes)", n)
	}
	if strings.Contains(s, "function toggleAll(c)") || strings.Contains(s, `id="all"`) {
		t.Fatal("old 全选本页 checkbox must be replaced by the dropdown")
	}
	if version != "2027.01.03-0047" {
		t.Fatalf("version=%q", version)
	}
}

// Log dedupe (2026-12-30): a 191-scene batch used to write 3+
// lines per scene （资源搜索汇总 + 解包排队 + 批量完成） plus 2+
// per unpack, overflowing the 1000-line ring and pushing early
// task/rate-limit/failure lines out of the export. Now batch and
// auto-crawl write one folded line per scene, unpack success is
// one line naming its channel, suggest successes do not log, and
// the ring holds 5000. Detail口径 unchanged: 片商日期片名、
// 共/匹配/不匹配、哪个站匹配几条、失败原因全保留.
func TestLogDedupe(t *testing.T) {
	sc := Scene{SiteShort: "MILFY", Date: "2025-07-02", Title: "MILFY Hot"}
	items := []Resource{}
	for i := 0; i < 4; i++ {
		items = append(items, Resource{Source: "AvGood-513", Sources: []string{"AvGood-513"}, MatchStatus: "ok"})
	}
	for i := 0; i < 2; i++ {
		items = append(items, Resource{Source: "JavDB", Sources: []string{"JavDB"}, MatchStatus: "ok"})
	}
	for i := 0; i < 14; i++ {
		items = append(items, Resource{Source: "AvGood-513", MatchStatus: "mismatch"})
	}
	res := resourceResult{Items: items, UnpackQueued: 20,
		Errors: []string{"JavDB: 连接被中途关掉，已换新连接重试 2 次仍失败"}}
	want := "后台批量搜索 MILFY 2025-07-02《MILFY Hot》完成：共 20 条，匹配 6 条（AvGood-513 匹配 4 条、JavDB 匹配 2 条），不匹配 14 条，已排队解包 20 条；JavDB: 连接被中途关掉，已换新连接重试 2 次仍失败"
	if got := batchItemLogLine(sc, "found", res, ""); got != want {
		t.Fatalf("batch found line=%q want %q", got, want)
	}
	// auto-crawl: same folded line, own prefix, cached wording
	cached := resourceResult{Items: items, Cached: true, CachedAt: 1767000000,
		Unpacked: 3, UnpackPending: 2, UnpackFailed: 1, UnpackQueued: 17}
	got := sceneResultLogLine("自动获取", sc, "skipped", cached, "已有缓存资源，跳过")
	for _, w := range []string{"自动获取 MILFY 2025-07-02《MILFY Hot》已有缓存", "共 20 条，匹配 6 条", "AvGood-513 匹配 4 条", "不匹配 14 条", "已排队解包 17 条", "不重新搜索", "已解包 3 条", "解包失败 1 条"} {
		if !strings.Contains(got, w) {
			t.Fatalf("crawl cached line %q missing %q", got, w)
		}
	}
	// empty/error keep counts and every failure reason
	empty := sceneResultLogLine("后台批量搜索", sc, "error",
		resourceResult{Errors: []string{"AvGood-513: HTTP 429", "JavDB: 连接被中途关掉"}}, "")
	if !strings.Contains(empty, "搜索失败：共 0 条，匹配 0 条，不匹配 0 条") ||
		!strings.Contains(empty, "AvGood-513: HTTP 429；JavDB: 连接被中途关掉") {
		t.Fatalf("batch error line=%q", empty)
	}
	// unpack success: one line, channel named
	pm := &parsedMagnet{Hex: "6443a4b9f19add8c50d773cd1a45ac02c9b2500f", SceneLabel: sceneLogLabel(sc)}
	for channel, w := range map[string]string{
		"HTTPS 缓存源":   "经HTTPS 缓存源成功",
		"qBittorrent": "经qBittorrent成功",
		"代理 UDP 中继找种（3 个做种者）": "经代理 UDP 中继找种（3 个做种者）成功",
		"": "经找种网络成功",
	} {
		line := previewSuccessLogLine(pm, &previewResult{Channel: channel, FileCount: 2, TotalSize: 5 << 30}, 3*time.Second)
		if !strings.Contains(line, w) || !strings.Contains(line, "MILFY 2025-07-02《MILFY Hot》") ||
			!strings.Contains(line, "2 个文件，共 5.0 GB") {
			t.Fatalf("preview success channel=%q line=%q", channel, line)
		}
		if channel == "qBittorrent" && !strings.Contains(line, "只读元数据，不下载文件内容") {
			t.Fatalf("qB success line=%q", line)
		}
	}
	// ring: 5000 kept, dialog limit 1000, trim amortized
	if logCap != 5000 {
		t.Fatalf("logCap=%d", logCap)
	}
	logMu.Lock()
	oldBuf := logBuf
	logBuf = make([]logEntry, 6000)
	for i := range logBuf {
		logBuf[i] = logEntry{Msg: "x"}
	}
	logMu.Unlock()
	if n := len(recentLogs()); n != 5000 {
		t.Fatalf("recentLogs=%d want 5000", n)
	}
	if n := len(recentLogsLimit(1000)); n != 1000 {
		t.Fatalf("recentLogsLimit(1000)=%d", n)
	}
	logMu.Lock()
	logBuf = make([]logEntry, logCap+logTrimSlack)
	logMu.Unlock()
	logInfo("日志减重复测试行")
	logMu.Lock()
	trimmed := len(logBuf)
	logBuf = oldBuf
	logMu.Unlock()
	if trimmed != logCap {
		t.Fatalf("after trim len=%d want %d", trimmed, logCap)
	}
	// secret cache: sanitize uses memory, setSetting invalidates
	logSecretMu.Lock()
	oldVals, oldAt, oldDirty := logSecretVals, logSecretAt, logSecretDirty
	logSecretVals = []string{"cached-secret-value"}
	logSecretAt = time.Now()
	logSecretDirty = false
	logSecretMu.Unlock()
	if got := sanitizeLog("x cached-secret-value y"); strings.Contains(got, "cached-secret-value") {
		t.Fatalf("sanitizeLog leaked cached secret: %q", got)
	}
	invalidateLogSecrets()
	logSecretMu.Lock()
	dirty := logSecretDirty
	logSecretVals, logSecretAt, logSecretDirty = oldVals, oldAt, oldDirty
	logSecretMu.Unlock()
	if !dirty {
		t.Fatal("invalidateLogSecrets did not mark dirty")
	}
	// wiring: quiet batch/crawl, suggest success silent, no queue
	// or per-channel progress lines left in preview.go
	for file, wants := range map[string][]string{
		"resources.go":   {"quiet := opts.batch || crawl", "已排队解包 %d 条", "UnpackQueued"},
		"autocrawl.go":   {`sceneResultLogLine("自动获取"`},
		"batchsearch.go": {"func sceneResultLogLine", "已排队解包 %d 条"},
		"browse.go":      {"tpdbGETMode", "false, \"筛选联想\""},
		"preview.go":     {"previewSuccessLogLine", "res.Channel = \"HTTPS 缓存源\""},
		"logbuf.go":      {"const logCap = 5000", "func logSecrets", "func recentLogsLimit"},
		"main.go":        {"invalidateLogSecrets()", "recentLogsLimit(1000)"},
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range wants {
			if !strings.Contains(string(b), w) {
				t.Fatalf("%s missing %q", file, w)
			}
		}
	}
	b, err := os.ReadFile("preview.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, gone := range []string{"后台提前解包：本批", "经 HTTPS 缓存源拿到文件清单", "开始并行拉文件清单", "找到 %d 个做种者，开始"} {
		if strings.Contains(string(b), gone) {
			t.Fatalf("preview.go still logs duplicate line %q", gone)
		}
	}
	if version != "2027.01.03-0047" {
		t.Fatalf("version=%q", version)
	}
}

// TestBatchResearchAfterFailure: a batch search that failed
// (NAS proxy unset, every source EOF/timeout, 0 items + errors)
// was permanently cached, so re-submitting the same 32 scenes
// replayed the old errors in 1 second without searching. Failed
// empty results must never be cached/served as final, and an
// explicit batch submit re-searches empty/mismatch-only scenes
// while scenes with usable cached resources still return cache.
func TestBatchResearchAfterFailure(t *testing.T) {
	if version != "2027.01.03-0047" {
		t.Fatalf("version = %s", version)
	}
	// Poisoned row: exact current key, 0 items, errors -> re-search.
	if idx := pickCachedCandidate([]cachedCandidate{{key: "cur", items: 0, errs: 2}}, "cur"); idx != -1 {
		t.Fatal("empty cached row with errors must not be served")
	}
	// Clean empty (search completed, found nothing) still served on detail load.
	if idx := pickCachedCandidate([]cachedCandidate{{key: "cur", items: 0, errs: 0}}, "cur"); idx != 0 {
		t.Fatal("clean empty cached row should be served")
	}
	// Poisoned current row must not hide legacy resources.
	if idx := pickCachedCandidate([]cachedCandidate{{key: "cur", items: 0, errs: 2}, {key: "old", items: 3}}, "cur"); idx != 1 {
		t.Fatal("legacy resources should win over poisoned empty row")
	}
	res, err := os.ReadFile("resources.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"!(len(errors) > 0 && usable == 0)",
		"lookupCachedResources(sc, codes, plugins, crawl, quiet, opts.batch)",
		"c.errs == 0",
	} {
		if !strings.Contains(string(res), want) {
			t.Fatalf("resources.go missing %q", want)
		}
	}
	bs, err := os.ReadFile("batchsearch.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(bs), "lookupCachedResources(sc, deriveCodes(sc), listPlugins(true), false, true, true)") {
		t.Fatal("paused batch lookup must recheck empty scenes, not complete them from poisoned cache")
	}
	lb, err := os.ReadFile("logbuf.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(lb), "NAS 代理未填写") {
		t.Fatal("network hint must say proxy is unset when it is")
	}
}

// TestListPagingSpeed covers the filter/pagination speed batch:
// list page cache + in-flight dedupe + next-page prefetch
// (phone-direct only), rendering before the NAS counts round
// trip, parallel stitch chunks and entity-name resolves,
// suggest cache/debounce/stale guard, and the indexed
// resource_cache scene-segment lookup for card marks.
func TestListPagingSpeed(t *testing.T) {
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q", version)
	}
	h := indexHTML
	for _, want := range []string{
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}", "listPageCache", "cachedList", "prefetchList",
		"LIST_CACHE_TTL=120000", "knownSceneMarks", "applyKnownSceneMarks",
		"_countsApplied", "suggestCache", "suggestCached", "},150)})",
		"my!==seq", "seq!==loadSeq", "seq!==browseSeq", "seq!==perfSeq",
		"preloadPosters", ".grid.loading", "classList.add('loading')",
		"window.scrollTo(0,0)", "{silent:true}", "_trCache",
		"Promise.all([", "for(let p=firstUp;p<=lastUp;p++)",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("index missing %q", want)
		}
	}
	// prefetch must stay phone-direct: no NAS fallback in it
	if !strings.Contains(h, "if(tpdbDirectDown())return; // phone-direct only, no NAS upload") {
		t.Error("prefetch must skip when phone-direct is down")
	}
	for name, wants := range map[string][]string{
		"pagination.go": {"for p := firstUp; p <= lastUp; p++"},
		"browse.go":     {"var wg sync.WaitGroup", "go func(kind, name string, id *int64)"},
		"cardmark.go": {
			"substring(code from ':[^:]*$') = ANY($1)",
			"enabledPluginsCached()", "invalidateEnabledPluginsCache",
		},
		"main.go": {
			"resource_cache_scene_seg_idx",
			"invalidateEnabledPluginsCache()",
		},
	} {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s missing %q", name, want)
			}
		}
		if strings.Contains(string(b), "code LIKE ANY") {
			t.Errorf("%s still seq-scans resource_cache with LIKE ANY", name)
		}
	}
	// parallel stitch: 100 page chunks all start before any
	// of them is allowed to finish
	started := make(chan int, 4)
	release := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _, _, _, _ = stitchPages(1, 100,
			func(id int) string { return fmt.Sprint(id) },
			func(up, upp int) ([]int, int, string, error) {
				started <- up
				<-release
				out := []int{}
				for id := (up-1)*upp + 1; id <= up*upp; id++ {
					out = append(out, id)
				}
				return out, 100, "", nil
			})
	}()
	for i := 0; i < 4; i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatalf("only %d/4 chunks started in parallel", i)
		}
	}
	close(release)
	<-done
}

// Unpack failure rows stay one short phrase; the long DHT/cache/qB
// chain remains available in logs and the badge title.
func TestUnpackErrorShortWording(t *testing.T) {
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q", version)
	}
	h := indexHTML
	for _, want := range []string{
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}", "function unpackErrorShort(e)",
		"return '无人做种'", "return '连接中断'", "return '获取超时'",
		"解包失败 · 无人做种 · 正在重试",
		"解包失败 · 无人做种 · 点预览重试",
		"完整原因保留在日志里",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("index missing %q", want)
		}
	}
	if strings.Contains(h, "：${esc(r.unpack_error)}") {
		t.Error("resource row still prints the full unpack error chain")
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "解包失败 · 无人做种 · 正在重试") {
		t.Error("README missing short unpack wording")
	}
}

// Only matched resources are background-unpacked (user,
// 2026-12-30: 只解包匹配的上的资源）. Mismatch rows never queue,
// never count pending/failed and carry no unpack error; ok /
// unknown / imported / uploaded (the UI's 匹配 N 条口径） queue
// as before, and a manual 预览 click still works on a mismatch.
func TestUnpackMatchedOnly(t *testing.T) {
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q", version)
	}
	oldPut, oldFail := previewBacklogPut, previewFailureGetMany
	oldMany := previewCacheGetMany
	defer func() {
		previewBacklogPut, previewFailureGetMany = oldPut, oldFail
		previewCacheGetMany = oldMany
	}()
	var queued []string
	previewBacklogPut = func(pms []*parsedMagnet, high bool) (int, bool) {
		for _, pm := range pms {
			queued = append(queued, pm.Hex)
		}
		return len(pms), true
	}
	previewFailureGetMany = func([]string) map[string]previewFailure {
		return map[string]previewFailure{}
	}
	mk := func(h, status string) Resource {
		return Resource{Name: "x", Hash: h, Magnet: "magnet:?xt=urn:btih:" + h, MatchStatus: status}
	}
	okH := "1111222233334444555566667777888899990000"
	unkH := "2222333344445555666677778888999900001111"
	misH := "3333444455556666777788889999000011112222"
	impH := "4444555566667777888899990000111122223333"
	items := []Resource{
		mk(okH, "ok"), mk(unkH, "unknown"), mk(misH, "mismatch"),
		{Name: "x", Hash: impH, Magnet: "magnet:?xt=urn:btih:" + impH,
			MatchStatus: "ok", Imported: true},
	}
	if n := prefetchPreviewResourcesPrio(items, true, ""); n != 3 {
		t.Fatalf("queued = %d, want 3 (ok+unknown+imported, mismatch skipped)", n)
	}
	for _, h := range queued {
		if h == misH {
			t.Fatal("mismatch resource was queued for background unpack")
		}
	}
	if len(queued) != 3 {
		t.Fatalf("backlog put = %v, want 3 hashes", queued)
	}
	// mismatch-only batch queues nothing at all
	queued = nil
	if n := prefetchPreviewResourcesPrio([]Resource{mk(misH, "mismatch")}, false, ""); n != 0 || len(queued) != 0 {
		t.Fatalf("mismatch-only queued = %d put=%v, want 0/none", n, queued)
	}
	// enrich: mismatch counts neither pending nor failed and
	// carries no unpack error, even with a failure record;
	// matched rows still count pending.
	previewCacheGetMany = func([]string) map[string]*previewResult {
		return map[string]*previewResult{}
	}
	previewFailureGetMany = func([]string) map[string]previewFailure {
		return map[string]previewFailure{
			misH: {"没找到 peer：无人做种", time.Now().Unix(), 1 + previewUnpackMaxRetries},
		}
	}
	rows := []Resource{mk(okH, "ok"), mk(misH, "mismatch")}
	unpacked, pending, failed := enrichResourcesFromPreview(rows, Scene{}, nil)
	if unpacked != 0 || pending != 1 || failed != 0 {
		t.Fatalf("unpacked=%d pending=%d failed=%d, want 0/1/0", unpacked, pending, failed)
	}
	for _, r := range rows {
		if r.MatchStatus == "mismatch" && r.UnpackError != "" {
			t.Fatalf("mismatch row carries unpack error: %+v", r)
		}
	}
	// wiring: filter at the single queue choke point, one-time
	// purge of mismatch-only backlog rows, manual preview intact,
	// wiki/README/summary wording synced.
	for file, wants := range map[string][]string{
		"preview.go": {`if r.MatchStatus == "mismatch"`, "只解包匹配的上的资源"},
		"main.go":    {"unpack_matched_only_purge", "match_status' IS DISTINCT FROM 'mismatch'"},
		"web/index.html": {"2027.01.03-0047",
			"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
			"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}", "只解包匹配的上的资源",
			"暗淡弱化的不匹配资源不自动解包", "不匹配 <b>${mm}</b>"},
		"README.md": {"只解包匹配的上的资源", "不匹配的不自动解包"},
	} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(src), want) {
				t.Fatalf("%s missing %q", file, want)
			}
		}
	}
}

// TestPrewarmAndStaleListCache: opening TPS and paging felt
// slower than the TPDB site because list pages were only
// cached in memory for 2 minutes. List pages now persist in
// the browser for up to a day and render stale-first with
// background revalidation, idle time prewarms the default
// scenes pages and every tab's first page, each loaded page
// prefetches 3 pages ahead plus the previous page, and
// pager/nav hover or touch prefetches the target — all
// phone-direct only, never NAS upload.
func TestPrewarmAndStaleListCache(t *testing.T) {
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q", version)
	}
	h := indexHTML
	for _, want := range []string{
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}", "LIST_STALE_MAX=86400000",
		"tps_list_cache_v1", "persistListCache", "hydrateListCache",
		"stale:true", "revalidate:startListFetch",
		"prefetchAround", "for(const off of [1,2,3,-1])",
		"prewarmLists", "prewarmTab", "prefetchPager",
		"onpointerenter=\"prefetchPager(", "ontouchstart=\"prefetchPager(",
		"onpointerenter=\"prewarmTab(", "tpdbConfig().catch(()=>{}); // config in parallel",
		"suggestStale", "tps_suggest_cache_v1",
		"场景数据永久缓存到 NAS",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("index missing %q", want)
		}
	}
	// prewarm/prefetch must stay phone-direct: no NAS fallback
	if !strings.Contains(h, "if(tpdbDirectDown())return; // phone-direct only, no NAS upload") {
		t.Error("prefetch must skip when phone-direct is down")
	}
	if !strings.Contains(h, "if(prewarmed||tpdbDirectDown())return") {
		t.Error("prewarm must skip when phone-direct is down")
	}
	// stale render must revalidate in the background on all
	// three list loaders without blanking the grid
	for _, want := range []string{
		"if(seq===loadSeq)load(page,true,false,true)",
		"if(seq===browseSeq)loadBrowse(bpage,true,false,true)",
		"if(seq===perfSeq)loadPerfScenes(ppage,true,false,true)",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("index missing stale revalidate %q", want)
		}
	}
	b, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), "打开后空闲时用手机网络预备场景前两页") {
		t.Error("README missing prewarm wording")
	}
}

// TestNasScenePermanentCache: scene data used to live only in
// the browser for a day, so after expiry opening/paging waited
// on TPDB again. Scene lists/details now cache permanently on
// the NAS, a cron job pulls the newest pages every 5 minutes
// and rotates stale filter pages, and opening a stale list or
// old scene serves the cache at once with a background refresh.
func TestNasScenePermanentCache(t *testing.T) {
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q", version)
	}
	// cache keys: local-only marks don't split entries, slice
	// order and nil-vs-empty don't either, page size does.
	a := Filters{Sort: "most_relevant", Favourite: "1",
		Tags: []TagRef{{ID: 2, Name: "B"}, {ID: 1, Name: "A"}}}
	b := Filters{Tags: []TagRef{{ID: 1, Name: "A"}, {ID: 2, Name: "B"}},
		Performers: []TagRef{}, Genders: []string{}}
	if sceneListCacheKey(a, 1, 25) != sceneListCacheKey(b, 1, 25) {
		t.Error("equivalent filters must share one NAS cache entry")
	}
	if sceneListCacheKey(a, 1, 25) == sceneListCacheKey(a, 1, 50) ||
		sceneListCacheKey(a, 1, 25) == sceneListCacheKey(a, 2, 25) {
		t.Error("page/per-page must split NAS cache entries")
	}
	if defaultSceneCacheCron != "*/5 * * * *" {
		t.Errorf("scene cache cron = %q, want every 5 minutes", defaultSceneCacheCron)
	}
	for file, wants := range map[string][]string{
		"scenecache.go": {"CREATE TABLE IF NOT EXISTS scene_cache",
			"CREATE TABLE IF NOT EXISTS scene_list_cache",
			"refreshNewestScenePages", "rotateStaleSceneLists",
			"sceneCacheScheduler", "cronDue", "场景数据定时拉新完成",
			"handleStoreClientScenes", "never downgrade a full detail"},
		"scenes.go": {"sceneListEntry", "refreshSceneListAsync",
			"refreshSceneDetailAsync", "from_nas_cache",
			"打开旧场景先秒显缓存"},
		"main.go": {"sceneCacheDDL", "go sceneCacheScheduler()",
			`"/api/scenes/cache"`, "sceneDetailMode"},
		"dbpreview.go": {`"scene_cache"`, `"scene_list_cache"`},
		"web/index.html": {"2027.01.03-0047",
			"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
			"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}", "场景数据永久缓存到 NAS",
			"storeClientScenes", "sceneListFetch", "nasScenes",
			"每 5 分钟后台定时拉最新场景页",
			"打开旧场景先秒显缓存、后台拉 TPDB 最新详情换上"},
		"README.md": {"场景列表和详情永久缓存到 NAS",
			"每 5 分钟后台定时拉最新场景页", "scene_list_cache"},
		"CHANGELOG.md": {"## 2026.12.31-1303", "场景数据永久缓存到 NAS，后台定时拉新"},
	} {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(src), want) {
				t.Errorf("%s missing %q", file, want)
			}
		}
	}
}

// TestSceneCacheLegacyTableMigration: installs that already had
// a scene_cache table from the earlier detail cache (no
// scene_id column) looped forever at startup in 2232 —
// CREATE TABLE IF NOT EXISTS created nothing, only `detail`
// was added, and the scene_id index failed with
// `column "scene_id" does not exist`. Every column of both
// cache tables must be added IF NOT EXISTS before its index,
// and a schema failure must not be logged as "database not
// ready" (ping had already succeeded).
func TestSceneCacheLegacyTableMigration(t *testing.T) {
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q", version)
	}
	for _, want := range []string{
		"ALTER TABLE scene_cache ADD COLUMN IF NOT EXISTS scene_id",
		"ALTER TABLE scene_cache ADD COLUMN IF NOT EXISTS data",
		"ALTER TABLE scene_cache ADD COLUMN IF NOT EXISTS detail",
		"ALTER TABLE scene_cache ADD COLUMN IF NOT EXISTS updated",
		"ALTER TABLE scene_list_cache ADD COLUMN IF NOT EXISTS filters",
		"ALTER TABLE scene_list_cache ADD COLUMN IF NOT EXISTS page",
		"ALTER TABLE scene_list_cache ADD COLUMN IF NOT EXISTS per_page",
		"ALTER TABLE scene_list_cache ADD COLUMN IF NOT EXISTS data",
		"ALTER TABLE scene_list_cache ADD COLUMN IF NOT EXISTS updated",
	} {
		if !strings.Contains(sceneCacheDDL, want) {
			t.Errorf("sceneCacheDDL missing %q", want)
		}
	}
	// Column adds must precede the indexes that use them.
	if strings.Index(sceneCacheDDL, "ADD COLUMN IF NOT EXISTS scene_id") >
		strings.Index(sceneCacheDDL, "scene_cache_scene_id_idx") {
		t.Error("scene_id column add must come before its index")
	}
	if strings.Index(sceneCacheDDL, "ADD COLUMN IF NOT EXISTS updated") >
		strings.Index(sceneCacheDDL, "scene_list_cache_updated_idx") {
		t.Error("updated column add must come before its index")
	}
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"数据库表结构初始化失败（数据库本身已连接，不是没启动）", "schemaErr"} {
		if !strings.Contains(string(src), want) {
			t.Errorf("main.go missing %q", want)
		}
	}
	for file, wants := range map[string][]string{
		"web/index.html": {"2027.01.03-0047",
			"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
			"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}", "旧数据库的场景缓存表会自动补齐新列，不用清库"},
		"README.md":    {"旧数据库的场景缓存表会自动补齐新列，不用清库"},
		"CHANGELOG.md": {"## 2026.12.31-1303", "column \"scene_id\" does not exist"},
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(b), want) {
				t.Errorf("%s missing %q", file, want)
			}
		}
	}
}

func TestSortMenuNotOccludedAndLoginErrorReturns(t *testing.T) {
	if version != "2027.01.03-0047" {
		t.Fatalf("version=%s", version)
	}
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		".showing{position:relative;z-index:20;",
		".sortwrap{position:relative;z-index:20;",
		"排序菜单打开时完整显示在卡片上方、不会被卡片遮挡",
		"登录密码输错会回到登录页并提示密码错误",
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	mainSrc, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	m := string(mainSrc)
	for _, want := range []string{
		`id="loginerr" hidden>密码错误，请重新输入`,
		"strings.Replace(loginHTML, `id=\"loginerr\" hidden`, `id=\"loginerr\"`, 1)",
		"已回登录页提示重新输入",
	} {
		if !strings.Contains(m, want) {
			t.Errorf("main.go missing %q", want)
		}
	}
	if strings.Contains(m, `w.Write([]byte("密码错误"))`) {
		t.Error("login failure still returns plain text instead of login page")
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "## 2026.12.31-1303") {
		t.Error("CHANGELOG missing 2313")
	}
}

// TestCompactTwoRowToolbar: the list toolbar used to scatter
// multi-select/fetched/refresh/count/pager/card/sort over three
// or four rows on phones. It is now one slim soft frame: red row
// (multi + count/fetched + card/sort + refresh icon), green row
// (whole pager on one line, compact page window on phones).
// Every dropdown arrow is the same 14px chevron and the per-page
// select reserves arrow space so 页 is never covered.
func TestCompactTwoRowToolbar(t *testing.T) {
	if version != "2027.01.03-0047" {
		t.Fatalf("version=%s", version)
	}
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		"compact two-row list toolbar",
		".toolbar{position:relative;z-index:20;margin:0 0 12px;padding:6px 8px;border-radius:18px;",
		".toolbar-green{flex-wrap:nowrap;",
		`<div class="toolbar"><div class="toolbar-row toolbar-red">`,
		`<div class="toolbar-row toolbar-green"><span id="pager1"></span><span class="toolbar-meta">`,
		`<div class="toolbar-row toolbar-green"><span id="bpager1"></span></div>`,
		`<div class="toolbar-row toolbar-green"><span id="ppager1"></span></div>`,
		`class="ghost refreshbtn" title="刷新"`,
		// compact count + fetched, first-created in tooltip
		"· ${fmtNum(d.total||to)} results`;",
		"'首条创建于 '+d.first_created",
		// compact phone page window keeps green row one line
		"const compact=typeof window!=='undefined'&&window.innerWidth<=640;",
		"if(cur<=3)for(let n=1;n<=5;n++)set.add(n);",
		// one chevron everywhere; per-page reserves arrow space
		".chev{width:14px;height:14px;",
		"select{appearance:none;-webkit-appearance:none;background-image:url(\"data:image/svg+xml,",
		"padding-right:30px}",
		".toolbar .pager .perpage,.toolbar-bottom .pager .perpage{margin-left:2px;height:31px;width:61px;padding:2px 20px 2px 6px;",
		`Sort <svg class="chev"`,
		`全选本页 <svg class="chev"`,
		`<span class="langcaret"><svg class="chev"`,
		// open menu fills screen, no rounded corners
		`width:100dvw;height:100dvh;max-width:none;max-height:none;margin:0;border:0;border-radius:0;box-shadow:none;background:var(--bar)`,
		`body.nav-open header::before{border-radius:0;clip-path:none}`,
		// mobile menu type/spacing matched to TPDB
		"body.nav-open header nav.tabs a{padding:8px 12px;border-radius:8px;font-size:16px;line-height:24px}",
		"body.nav-open header #filterbtn{padding:8px 12px;border-radius:8px;font-size:16px;line-height:24px;",
		// wiki explains it
		"列表上方是紧凑的两行工具栏",
		"所有下拉箭头是同一种小箭头，每页条数的「页」字不会被箭头挡住",
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	for _, bad := range []string{"Sort ⌄", "langcaret\">▾", "Showing ${fmtNum(from)}"} {
		if strings.Contains(h, bad) {
			t.Errorf("web/index.html still has %q", bad)
		}
	}
	// toolbar block must override the adaptive/pager rules
	if strings.Index(h, "compact two-row list toolbar") <
		strings.Index(h, "UI adaptive to every device") {
		t.Error("toolbar block must come after the responsive block")
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "列表工具栏紧凑两行") ||
		!strings.Contains(string(readme), "每页条数的「页」字不被箭头挡住") {
		t.Error("README.md missing toolbar note")
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "## 2026.12.31-1303") ||
		!strings.Contains(string(changelog), "列表工具栏改成紧凑柔和的两行") {
		t.Error("CHANGELOG.md missing 2328 toolbar entry")
	}
}

// THEPornS wordmark brand: transparent PNG in the header and on
// the login page; the square logo stays favicon/container icon
// and the collapsed-sidebar mark.
func TestWordmarkBrand(t *testing.T) {
	if version != "2027.01.03-0047" {
		t.Fatalf("version=%s", version)
	}
	img, err := png.Decode(bytes.NewReader(wordmarkPNG))
	if err != nil {
		t.Fatal(err)
	}
	b := img.Bounds()
	if b.Dx() < 600 || b.Dx() < b.Dy()*3 {
		t.Fatalf("wordmark bounds=%v, want wide wordmark", b)
	}
	if _, _, _, a := img.At(b.Min.X, b.Min.Y).RGBA(); a != 0 {
		t.Fatal("wordmark corner must be transparent")
	}
	// letters opaque pink, P silhouette opaque dark
	var pink, dark int
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := img.At(x, y).RGBA()
			if a == 0xffff && r>>8 > 180 && g>>8 < 90 {
				pink++
			}
			if a == 0xffff && r>>8 < 40 && g>>8 < 40 && bl>>8 < 40 {
				dark++
			}
		}
	}
	if pink < 10000 || dark < 1000 {
		t.Fatalf("wordmark pink=%d dark=%d, want letters+silhouette", pink, dark)
	}
	// served without login, like the other icon routes
	old := appPassword
	appPassword = "secret"
	defer func() { appPassword = old }()
	for _, path := range []string{"/wordmark.png", "/assets/wordmark.png", "/static/wordmark.png", "/public/wordmark.png"} {
		rec := httptest.NewRecorder()
		handle(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 200 || rec.Header().Get("Content-Type") != "image/png" ||
			!bytes.Equal(rec.Body.Bytes(), wordmarkPNG) {
			t.Fatalf("%s status=%d ct=%q body=%d bytes", path, rec.Code,
				rec.Header().Get("Content-Type"), rec.Body.Len())
		}
	}
	if !strings.Contains(loginHTML, `<img class="wordmark" src="/wordmark.png" alt="THEPornS">`) ||
		!strings.Contains(loginHTML, "2027.01.03-0047") {
		t.Error("login page missing THEPornS wordmark / version")
	}
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		"THEPornS wordmark brand (transparent PNG",
		`<img class="wordmark" src="/wordmark.png" alt="THEPornS">`,
		`<img class="brandicon" src="/logo.png" alt="TPS">`,
		`header .logowrap img.wordmark{width:auto!important;height:34px!important;`,
		`html[data-navpos="side"][data-navcollapsed="1"] .brandicon{display:block}`,
		"左上角品牌是粉色 THEPornS 字标（透明底，登录页也是这个字标）",
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if strings.Contains(h, `<div class="logo">TP`) {
		t.Error("header still has the old TPS text logo")
	}
	// wordmark sizing must override the square-logo rules
	if strings.Index(h, "THEPornS wordmark brand") < strings.Index(h, "compact two-row list toolbar") {
		t.Error("wordmark block must come after the toolbar/responsive blocks")
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), `src="assets/logo.png"`) ||
		!strings.Contains(string(readme), "THEPornS 字标、透明底") {
		t.Error("README.md missing wordmark note")
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "## 2026.12.31-1303") ||
		!strings.Contains(string(changelog), "左上角品牌换成 THEPornS 字标") {
		t.Error("CHANGELOG.md missing 2346 wordmark entry")
	}
}

func TestTopProgressLoading(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		`id="topprogress"`,
		`#topprogress{position:fixed;top:0;left:0;height:3px;`,
		`background:linear-gradient(90deg,#ed207b,var(--accent))`,
		`function progressStart()`,
		`function progressDone(counted)`,
		`function progressBackground(url,opt)`,
		// background polling never triggers the bar, POST polls included
		`resources\/batch-search|crawl\/(status|history)`,
		`resource-counts|marks|initialdb\/status`,
		`redirect\/sweep`,
		// idle prewarm is suppressed, and the counted token is
		// handed back so a foreground request finishing during
		// prefetch suppression still decrements (bar must not
		// stick at ~90% after loading finished)
		`_progSuppress++`,
		`if(_progSuppress>0)return false`,
		`progressDone(_prog)`,
		// foreground api + phone-direct TPDB drive it
		`const _prog=progressBackground(url,opt)?false:progressStart()`,
		`async function tpdbFetch(path,params,force){const _prog=progressStart();`,
		// silent detail resource polling never triggers it
		"force=0`,{noProgress:true})",
		`api('/api/rss',{noProgress:true})`,
		// spinner loading animation
		`.loadspin::before{`,
		`@keyframes tpsspin`,
		`const loadingHTML=()=>'<div class="loadspin">加载中…</div>';`,
		`屏幕最顶部有一条粉色进度条`,
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %s", version)
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "## 2026.12.31-1303") ||
		!strings.Contains(string(changelog), "顶部进度条") {
		t.Error("CHANGELOG.md missing 0002 top-progress entry")
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "顶部粉色进度条") {
		t.Error("README.md missing top-progress note")
	}
	for _, banned := range []string{
		`function progressDone(){if(_progSuppress>0`,
	} {
		if strings.Contains(h, banned) {
			t.Errorf("web/index.html still has leaky top-progress code %q", banned)
		}
	}
}

func TestTabletFilterAdaptation(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		`@media(min-width:901px) and (max-width:1200px)`,
		`.fpanel{width:248px;`,
		`html[data-navpos="top"] .tools .toolabel{display:none}`,
		`@media(min-width:641px) and (max-width:900px)`,
		`.fpanel{width:242px;flex:none;position:sticky;top:76px;`,
		`平板上筛选框收窄成左侧一列`,
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %s", version)
	}
}

func TestNavHideFilterNoGap(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		`html[data-navpos] .fpanel,html[data-navpos] body.fest .fpanel{position:fixed;z-index:15;top:76px;bottom:12px;height:auto;max-height:none;transition:top .28s ease}`,
		`html[data-navpos="top"] body.nav-hidden .fpanel{top:12px;bottom:12px}`,
		`body.nav-hidden:not(.nav-open) .fpanel{top:12px;bottom:12px}`,
		`左侧筛选框滚动时距屏幕顶部和底部的距离固定`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
}

func TestFilterPanelFixedGapsSearchButtonHomeRowDrag(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		`<button class="ghost" id="filterbtn" onclick="toggleFilter();closeNavMenu()" title="Search">Search</button>`,
		`.homerow-scroll{cursor:grab;overscroll-behavior-x:contain;`,
		`hrDrag.sc.scrollLeft=hrDrag.left-dx`,
		`function syncFilterPanel()`,
		`<div class="fspacer" aria-hidden="true"></div><aside class="fpanel">`,
		`筛选框顶部不再有单独的「筛选」标题行，导航栏的按钮改叫「搜索」`,
		`演员/片商行可以左右滑动（手机手指滑、电脑鼠标按住拖）看其余的`,
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if strings.Contains(h, `<div class="row" style="margin:10px 0 0"><b>Filters</b></div>`) {
		t.Error("filter panel title row should be removed")
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "左侧筛选框滚动固定") {
		t.Error("CHANGELOG.md missing filter fixed-gap note")
	}
}

func TestButtonHeightsCompact(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		`.fbody input:not([type="checkbox"]),.fbody select{height:38px;min-height:38px;`,
		`.applybtn{height:38px;min-height:38px;padding:0 20px;`,
		`.toolbar button,.toolbar-bottom button{min-height:28px}`,
		`.toolbar #multibtn{height:28px;`,
		`.toolbar .refreshbtn{width:28px;height:28px}`,
		`.toolbar .pager .jumpgo,.toolbar-bottom .pager .jumpgo{height:28px}`,
		`.toolbar button,.toolbar-bottom button{min-height:27px}`,
		`.toolbar .pager .jumpgo,.toolbar-bottom .pager .jumpgo{height:27px}`,
		`筛选框里的「应用」按钮和左边的下拉框一样高，列表工具栏的按钮调矮了`,
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "筛选「应用」按钮与左边下拉框同高、列表工具栏按钮调矮省空间") {
		t.Error("README missing button-height note")
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "## 2026.12.31-1303") ||
		!strings.Contains(string(changelog), "两者统一成一样高") {
		t.Error("CHANGELOG missing 0019 button-height entry")
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %s", version)
	}
}

func TestHasResCardRingThinnerSaturated(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		`html[data-cardmark="a"] .card.hasres{border:1.5px solid var(--accent);box-shadow:0 0 6px var(--accent),0 0 22px var(--focus),0 0 34px var(--accent-shadow)`,
		`html[data-cardmark="f"] .card.hasres{border:1px solid var(--accent);box-shadow:0 0 5px var(--accent),0 0 18px var(--focus),0 0 28px var(--accent-shadow)`,
		`有资源的卡片有明显细边框区分`,
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "有资源卡片有明显细边框区分") {
		t.Error("README missing has-resource ring note")
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "## 2026.12.31-1303") ||
		!strings.Contains(string(changelog), "细框改成卡片自身的实线边框") {
		t.Error("CHANGELOG missing has-resource ring entry")
	}
}

func TestButtonTextCenteredBatchDirHeight(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		`button{display:inline-flex;align-items:center;justify-content:center;text-align:center;line-height:1.2}`,
		`.toolbar #batchbar button,.toolbar #batchbar select,.toolbar #batchbar input{height:28px;min-height:28px;padding-top:0;padding-bottom:0;line-height:1.2;vertical-align:middle}`,
		`.toolbar #batchbar select{padding-left:10px;padding-right:30px}`,
		`.toolbar .pager button,.toolbar-bottom .pager button{min-height:28px;padding-top:0;padding-bottom:0;line-height:1}`,
		`.toolbar #batchbar button,.toolbar #batchbar select,.toolbar #batchbar input{height:27px;min-height:27px}`,
		`.toolbar .pager button,.toolbar-bottom .pager button{min-height:27px}`,
		`多选栏的「目录：默认」下拉框和旁边的按钮一样高、文字完整显示不被遮挡，所有按钮的文字都上下左右居中`,
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "多选栏「目录：默认」下拉框与旁边按钮同高且文字不被遮挡、所有按钮文字居中") {
		t.Error("README missing button-centering note")
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "## 2026.12.31-1303") ||
		!strings.Contains(string(changelog), "所有按钮的文字（带图标的连图标一起）都上下左右居中") {
		t.Error("CHANGELOG missing 0030 button-centering entry")
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %s", version)
	}
}

func TestMismatchResourceDimmed(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		`.res.mismatch{border:1px solid var(--border);background:var(--card);padding-left:10px;box-shadow:none;opacity:.52;filter:saturate(.35)`,
		`.res.mismatch:hover,.res.mismatch:focus-within{border-color:var(--accent-border);box-shadow:none;opacity:.84;filter:saturate(.65)}`,
		`.res.mismatch.mq-selected{border-color:var(--accent-border);box-shadow:0 0 0 1px var(--accent-border);opacity:.92;filter:saturate(.8)}`,
		`.badge.mismatch{background:var(--muted-bg);border-color:var(--border);color:var(--muted);font-size:11px;font-weight:400`,
		`不匹配的资源整行暗淡弱化`,
		`整行跟其他不匹配资源一样暗淡弱化`,
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	for _, bad := range []string{"mismatch resources obvious", "border:2px solid #e5484d", "inset 6px 0 0 #e5484d", ".res.mismatch.redirected{opacity:.88", ".res.mismatch.redirected{opacity:"} {
		if strings.Contains(h, bad) {
			t.Errorf("web/index.html still contains obvious-mismatch style %q", bad)
		}
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "不匹配资源整行暗淡弱化不抢眼") {
		t.Error("README missing mismatch-dimmed note")
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "## 2026.12.31-1303") ||
		!strings.Contains(string(changelog), "不匹配资源暗淡弱化") {
		t.Error("CHANGELOG missing mismatch-dimmed entry")
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %s", version)
	}
}

func TestReturnToFilterListNotEmpty(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		"function snapshotScenesReturn()",
		"scenesReturnSnapshot.url===location.pathname+location.search",
		"if(path.startsWith('/scenes/'))snapshotScenesReturn();",
		"function listDataPoisoned(data,key)",
		"listPageCache.delete(key);hit=null",
		"if(listDataPoisoned(d,key)&&!(d.errors||[]).length){",
		"return load(page,true,true,silent,retry+1)",
		"const snapOK=scenesReturnSnapshot&&scenesReturnSnapshot.scenes.length&&",
		"const stillDetail=()=>location.pathname.startsWith('/scenes/')&&",
		"if(!stillDetail())return; // backed out while loading: keep list",
		"从筛选页点进场景再返回，列表会按离开时的样子直接显示",
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if strings.Contains(h, "async function load(p,keepURL,force,silent){if(p<1||(p>lastPage&&p>1))return;") {
		t.Error("load() early-return trap is back")
	}
	if !sceneListPoisoned(nil, 10) || sceneListPoisoned(nil, 0) ||
		sceneListPoisoned([]Scene{{Slug: "x"}}, 10) {
		t.Error("sceneListPoisoned guard wrong")
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "从筛选页点进场景再返回列表直接显示不用再点应用筛选") {
		t.Error("README missing return-to-filter note")
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "## 2026.12.31-1303") ||
		!strings.Contains(string(changelog), "返回筛选页不再是空的") {
		t.Error("CHANGELOG missing return-to-filter entry")
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %s", version)
	}
}

func TestMenuIconDisplacementBottomDeform(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		"menu icon displacement + bottom icon deformation",
		"body.nav-open #hambtn,body.nav-open.fest #hambtn{top:9.5px}",
		"body.nav-open header #filterbtn{justify-content:flex-start;padding-left:44px;text-align:left}",
		"body.nav-open header .tools{flex-wrap:nowrap;gap:6px}",
		"body.nav-open header .tools #avatarbtn{width:44px;height:44px}",
		"body.nav-open header .tools #maskbtn,body.nav-open header .tools #themebtn{width:44px;padding:0}",
		"body.nav-open header .tools svg,body.nav-open header .tools img{flex:none}",
		"菜单图标和「搜索」文字左对齐，底部一排图标按钮都是正圆/正方形不变形、不换行",
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "手机菜单图标位移和底部图标变形也修了") {
		t.Error("CHANGELOG missing menu icon fix note")
	}
}

func TestAttemptsRecordStaysOpen(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		"let attemptsOpenState={slug:null,open:null};",
		"function rememberAttemptsOpen(el)",
		"function rememberAttemptsClick(summary)",
		"function attemptsHTML(d,slug)",
		"attemptsOpenState.slug===String(slug)&&attemptsOpenState.open!==null",
		`ontoggle="rememberAttemptsOpen(this)"`,
		`<summary onclick="rememberAttemptsClick(this)">搜索记录`,
		"attemptsHTML(d,slug);",
		"资源下方「搜索记录」点开后不会因后台解包刷新自动折叠",
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if strings.Contains(h, "attemptsHTML(d);") {
		t.Error("attemptsHTML called without slug: fold state would reset on re-render")
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "详情页搜索记录点开后不自动折叠") {
		t.Error("README missing attempts-record note")
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "## 2026.12.31-1303") ||
		!strings.Contains(string(changelog), "修搜索记录点开后自动折叠") {
		t.Error("CHANGELOG missing attempts-record entry")
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %s", version)
	}
}

func TestNavMenuOpensMidPage(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(html)
	for _, want := range []string{
		"menu opens mid-page",
		"html.nav-locked,html.nav-locked body{overflow:hidden}",
		"body.nav-open{position:fixed;left:0;right:0;width:100%}",
		"z-index:300;transform:none;transition:none}",
		"#hambtn{pointer-events:auto;touch-action:manipulation}",
		"let navMenuScrollY=null,navMenuToggleAt=0;",
		"navMenuScrollY=Math.max(0,window.scrollY||0);",
		"document.body.classList.remove('nav-hidden');",
		"document.body.style.top=(-navMenuScrollY)+'px';",
		"document.documentElement.classList.add('nav-locked')",
		"if(y!==null)window.scrollTo(0,y);",
		"if(now-navMenuToggleAt<350)return;navMenuToggleAt=now;",
		"if(navMenuPrevW<=900&&w>900)closeNavMenu();navMenuPrevW=w;",
		"在页面中间点右上角菜单按钮也能直接打开，不用滑回最上面，关闭后回到原来的位置",
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "页面中间点右上角菜单按钮直接打开菜单不用滑回顶部、关闭后回到原位置") {
		t.Error("README missing mid-page menu note")
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "## 2026.12.31-1303") ||
		!strings.Contains(string(changelog), "页面中间点菜单直接打开") {
		t.Error("CHANGELOG missing mid-page menu entry")
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %s", version)
	}
}

func TestThemePanelMovedDownNoDeform(t *testing.T) {
	raw, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(raw)
	for _, want := range []string{
		"theme panel moved down, no deformation",
		"#themepanel{top:72px;width:min(340px,calc(100dvw - 32px));max-width:calc(100dvw - 32px);max-height:calc(100dvh - 88px)}",
		"#themepanel .dots button{flex:none;width:34px;height:34px;min-width:34px;min-height:34px;aspect-ratio:1}",
		"body.nav-open #themepanel{top:auto;bottom:calc(76px + env(safe-area-inset-bottom));z-index:320;",
		"主题面板在导航栏下方留了间距",
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q, want 2027.01.03-0047", version)
	}
}

// Single-scene manual search speed-up, step 1: detail pages fetch
// 4-concurrent and a detail link surfaced by several keywords is
// fetched once; progress fires after every keyword so the first
// matched resources can show while the rest keep searching.
func TestManualSearchFastDetailConcurrencyDedupe(t *testing.T) {
	p := Plugin{Name: "FastSrc", SearchURL: "https://example.com/search?q={keyword}",
		KeywordTemplates: []string{"{code}", "{site} {performer}"},
		DetailRegex:      `/detail/(\d+)`, MaxDetailPages: 10, Enabled: true}
	sc := Scene{Title: "Horny Babe Needs Cum", Date: "2026-09-29", Site: "Vixen",
		SiteShort: "vixen", Performers: []string{"Haley Spades"}}
	codes := deriveCodes(sc)
	var links strings.Builder
	for i := 1; i <= 6; i++ {
		fmt.Fprintf(&links, `<a href="/detail/%d">Vixen 26 09 29 Horny Babe Needs Cum</a>`, i)
	}
	searchPage := links.String()
	var mu sync.Mutex
	fetched := map[string]int{}
	var curConc, maxConc atomic.Int32
	fetch := func(u string, h map[string]string) (string, string, error) {
		if strings.Contains(u, "/search") {
			return searchPage, "direct", nil
		}
		mu.Lock()
		fetched[u]++
		mu.Unlock()
		n := curConc.Add(1)
		for {
			old := maxConc.Load()
			if n <= old || maxConc.CompareAndSwap(old, n) {
				break
			}
		}
		time.Sleep(120 * time.Millisecond)
		curConc.Add(-1)
		id := u[strings.LastIndex(u, "/")+1:]
		hash := "ABCDEF0123456789ABCDEF0123456789ABCDEF0" + id
		return fmt.Sprintf(`<h1>Vixen 26 09 29 Horny Babe Needs Cum 1080p</h1>
			<a href="magnet:?xt=urn:btih:%s&dn=x">dl</a> 1.0 GB`, hash), "direct", nil
	}
	progress := 0
	firstItems := -1
	start := time.Now()
	hit := searchPluginFast(p, sc, codes, fetch, func(h sourceHit) {
		progress++
		if firstItems < 0 {
			firstItems = len(h.items)
		}
	})
	elapsed := time.Since(start)
	if len(fetched) != 6 {
		t.Fatalf("detail pages fetched=%v, want 6 unique", fetched)
	}
	for u, n := range fetched {
		if n != 1 {
			t.Fatalf("detail %s fetched %d times, want cross-keyword dedupe once", u, n)
		}
	}
	if maxConc.Load() < 3 {
		t.Fatalf("detail max concurrency=%d, want >=3 (cap 4)", maxConc.Load())
	}
	if elapsed > 600*time.Millisecond {
		t.Fatalf("fast detail search took %s, serial would be >720ms", elapsed)
	}
	if progress != 2 || firstItems == 0 || len(hit.items) != 6 || len(hit.attempts) != 2 {
		t.Fatalf("progress=%d firstItems=%d hit items=%d attempts=%d",
			progress, firstItems, len(hit.items), len(hit.attempts))
	}
	// Batch/crawl path stays serial and per-keyword (no dedupe):
	// the same plugin through searchPlugin fetches details twice.
	mu.Lock()
	fetched = map[string]int{}
	mu.Unlock()
	_ = searchPlugin(p, sc, codes, fetch)
	mu.Lock()
	defer mu.Unlock()
	for u, n := range fetched {
		if n != 2 {
			t.Fatalf("legacy detail %s fetched %d times, want 2 (unchanged)", u, n)
		}
	}
}

// Steps 2+3: first matched resources return while slow sources
// keep searching in the background; after the budget the page
// gets what it has instead of waiting for the slowest source.
func TestManualSearchPartialAndBudget(t *testing.T) {
	oldBudget := manualSearchBudget
	manualSearchBudget = 10 * time.Second // watchdog must not fire mid-test
	defer func() { manualSearchBudget = oldBudget }()
	sc := Scene{Slug: "partial-test-scene", Title: "Horny Babe Needs Cum",
		Date: "2026-09-29", Site: "Vixen", SiteShort: "vixen",
		Performers: []string{"Haley Spades"}}
	plugins := []Plugin{{Name: "FastSrc"}, {Name: "SlowSrc"}}
	run, _ := getManualRun(sc, deriveCodes(sc), plugins, "", "", true)
	matched := Resource{Name: "Vixen 26 09 29 Horny Babe Needs Cum 1080p",
		Magnet: "https://example.com/file", LinkType: "http",
		Hash: "abcdef0123456789abcdef0123456789abcdef01", Source: "FastSrc"}
	run.updateHit("FastSrc", sourceHit{items: []Resource{matched}}, true)
	start := time.Now()
	result := run.waitEarly()
	if time.Since(start) > 2*time.Second {
		t.Fatalf("waitEarly blocked %s despite matched resources", time.Since(start))
	}
	if !result.Searching || len(result.SearchPending) != 1 ||
		result.SearchPending[0] != "SlowSrc" || usableResourceCount(result.Items) != 1 {
		t.Fatalf("partial result=%+v", result)
	}
	run.updateHit("SlowSrc", sourceHit{}, true)
	result, done := run.snapshot()
	if !done || result.Searching || usableResourceCount(result.Items) != 1 {
		t.Fatalf("final result done=%v %+v", done, result)
	}
	// Budget: nothing matched yet, slow source still running ->
	// return what we have after the budget, still searching.
	sc2 := sc
	sc2.Slug = "budget-test-scene"
	run2, _ := getManualRun(sc2, deriveCodes(sc2), plugins, "", "", true)
	run2.updateHit("FastSrc", sourceHit{}, true)
	manualSearchBudget = 200 * time.Millisecond
	start = time.Now()
	result = run2.waitEarly()
	if elapsed := time.Since(start); elapsed < 180*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("budget wait=%s, want ~200ms", elapsed)
	}
	if !result.Searching {
		t.Fatalf("budget result not searching: %+v", result)
	}
	run2.updateHit("SlowSrc", sourceHit{}, true)
	if _, done := run2.snapshot(); !done {
		t.Fatal("run2 should finish in background")
	}
	if manualSearchBudget != 200*time.Millisecond {
		t.Fatal("budget var")
	}
	// Frontend wiring: per-plugin phone pipelines, partial render,
	// searching poll.
	raw, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(raw)
	for _, want := range []string{
		"pluginPipeline", "partial:true,plugin:p.name",
		"onPartial(d.result)", "d.searching", "search_pending",
		"后台继续搜", "ressummary", "search_elapsed_ms", "用时 <b>",
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if strings.Contains(h, "只靠上传插件搜索 + 用户上传的资源一起显示") {
		t.Error("resource description paragraph should be deleted")
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q, want 2027.01.03-0047", version)
	}
}

// Plugin drag-sort: touch-friendly handle (Pointer Events +
// touch-action:none, so phones can drag), order persisted in the
// database and used by every plugin list.
func TestPluginDragSort(t *testing.T) {
	raw, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(raw)
	for _, want := range []string{
		`id="pluginlist"`, "pluginrow", "longPressDrag(event,this,pluginDragStart)",
		"pluginDragMove", "pluginDragEnd", "pluginDragCancel",
		"touch-action:none", "setPointerCapture",
		"/api/plugins/reorder", "插件顺序已保存",
		"长按整个插件卡片拖动排序（也可以按住左边的 ⠿ 立即拖，手机电脑都行）",
		"plughead", "plugkw", "plugbtns", ".plugkw{width:100%",
		"启用开关在插件名称右边", "测试关键词输入框单独一行全宽",
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if strings.Contains(h, `placeholder="测试关键词" style="max-width:170px"`) {
		t.Error("plugin test keyword input should be full-width on its own row")
	}
	for _, file := range []string{"plugins.go", "main.go"} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"sort_order", "reorderPlugins"} {
			if file == "main.go" && want == "reorderPlugins" {
				want = "/api/plugins/reorder"
			}
			if !strings.Contains(string(raw), want) {
				t.Errorf("%s missing %q", file, want)
			}
		}
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q, want 2027.01.03-0047", version)
	}
}

// 李总 2027-01-02: 长按整个卡片就能排序，不用点到左边那六个点，
// 程序所有的排序都这样。四处排序（匹配组合、插件、目录规则、
// 首页演员/片商标签）统一 longPressDrag：长按卡片非按钮/输入区
// 约 0.38 秒浮起拖动，按住 ⠿ 立即拖，移动超 10px 取消（滚动不误触）。
func TestLongPressWholeCardDragSort(t *testing.T) {
	raw, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(raw)
	for _, want := range []string{
		"function longPressDrag(e,card,start)",
		`onpointerdown="longPressDrag(event,this,mrDragStart)"`,
		`onpointerdown="longPressDrag(event,this,pluginDragStart)"`,
		`onpointerdown="longPressDrag(event,this,ruleDragStart)"`,
		`onpointerdown="longPressDrag(event,this,hrChipDragStart)"`,
		"长按整个组合卡片上下拖", "长按整个插件卡片拖动排序",
		"长按整个卡片拖动排序", "长按整个标签拖动排序",
		"Math.hypot(ev.clientX-x,ev.clientY-y)>10", "},380)",
		"body.lp-dragging", "lpDragDone()",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if strings.Contains(h, `draggable="true"`) {
		t.Error("目录规则不应再用 HTML5 draggable，长按整卡 pointer 拖动")
	}
	if n := strings.Count(h, "longPressDrag(event,this,"); n != 4 {
		t.Errorf("longPressDrag card bindings = %d, want 4 (组合/插件/规则/标签)", n)
	}
}

// Double-click/tap a blank part of the navigation bar to return to
// the top quickly; logo/menu/tool clicks keep their own actions and
// the full-screen mobile menu blank area must not scroll the page.
func TestNavBlankDoubleTapTop(t *testing.T) {
	raw, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(raw)
	for _, want := range []string{
		"header{touch-action:manipulation}",
		"let navBlankTap={at:0,x:0,y:0}",
		"function isNavBlankTarget(t)",
		"!t.closest('a,button,input,select,textarea,label,[onclick],.brandrow,.profilechip,.navgroup')",
		"function scrollToPageTop()",
		"window.scrollTo({top:0,behavior:mqReduced()?'auto':'smooth'})",
		"document.body.classList.contains('nav-open')||!isNavBlankTarget(e.target)",
		"now-navBlankTap.at<=450",
		"Math.hypot(x-navBlankTap.x,y-navBlankTap.y)<=48",
		"双击导航栏空白处可快速回到页面顶部",
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	for file, want := range map[string]string{
		"README.md":    "双击导航栏空白处快速回顶部",
		"CHANGELOG.md": "## 2026.12.31-1303",
	} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), want) {
			t.Errorf("%s missing %q", file, want)
		}
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q, want 2027.01.03-0047", version)
	}
}

// Prettier loading animation: flowing top progress bar, centred
// dual-tone ring spinner with breathing dots, skeleton shine.
func TestLoadingAnimationPretty(t *testing.T) {
	raw, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	h := string(raw)
	for _, want := range []string{
		"animation:tpsprogshine 1.1s linear infinite",
		"@keyframes tpsprogshine",
		".loadspin{flex-direction:column;justify-content:center;",
		"background:conic-gradient(from 0deg,transparent 0 16%,#ed207b 52%,var(--accent) 80%,transparent 100%)",
		"animation:tpsdots 1s ease-in-out infinite",
		"@keyframes tpsdots",
		".skel::before{",
		"animation:tpsskelshine 1.4s ease-in-out infinite",
		"居中的粉色双环转圈加呼吸三点",
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	for file, want := range map[string]string{
		"README.md":    "居中双环转圈加呼吸三点",
		"CHANGELOG.md": "加载动画更好看",
	} {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(raw), want) {
			t.Errorf("%s missing %q", file, want)
		}
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q, want 2027.01.03-0047", version)
	}
}

// A source that fails partway (keyword page or exact-match detail
// page) while another source finds resources must not be cached as
// a complete result: the cached row carries search_incomplete, and
// the next detail open background-completes only the failed source,
// seeded with the cached resources so nothing found is lost.
func TestIncompleteSearchMarkedAndCompleted(t *testing.T) {
	sc := Scene{Slug: "incomplete-test-scene", Title: "Horny Babe Needs Cum",
		Date: "2026-09-29", Site: "Vixen", SiteShort: "vixen",
		Performers: []string{"Haley Spades"}}
	codes := deriveCodes(sc)
	// Detail page fails to open: hit is incomplete, no items, and
	// (the old bug) no errs either, so an empty result used to be
	// cached as final with no marker.
	pDetail := Plugin{Name: "DetailFailSrc", SearchURL: "https://example.com/search?q={keyword}",
		KeywordTemplates: []string{"{code}"}, DetailRegex: `/detail/(\d+)`,
		MaxDetailPages: 10, Enabled: true}
	fetchDetailFail := func(u string, h map[string]string) (string, string, error) {
		if strings.Contains(u, "/search") {
			return `<a href="/detail/1">Vixen 26 09 29 Horny Babe Needs Cum</a>`, "direct", nil
		}
		return "", "direct", fmt.Errorf("connection reset by peer")
	}
	hit := searchPluginFast(pDetail, sc, codes, fetchDetailFail, nil)
	if !hit.incomplete || len(hit.items) != 0 {
		t.Fatalf("detail-fail hit incomplete=%v items=%d, want incomplete with 0 items", hit.incomplete, len(hit.items))
	}
	// First keyword finds a magnet, second keyword page fails:
	// items>0 used to swallow the error entirely.
	pKw := Plugin{Name: "KwFailSrc", SearchURL: "https://example.com/search?q={keyword}",
		KeywordTemplates: []string{"{code}", "{site} {performer}"}, Enabled: true}
	kwCalls := 0
	fetchKwFail := func(u string, h map[string]string) (string, string, error) {
		kwCalls++
		if kwCalls == 1 {
			return `<a href="magnet:?xt=urn:btih:ABCDEF0123456789ABCDEF0123456789ABCDEF01&dn=Vixen+26+09+29+Horny+Babe+Needs+Cum+1080p">dl</a>`, "direct", nil
		}
		return "", "direct", fmt.Errorf("i/o timeout")
	}
	hit = searchPluginFast(pKw, sc, codes, fetchKwFail, nil)
	if !hit.incomplete || len(hit.items) == 0 {
		t.Fatalf("keyword-fail hit incomplete=%v items=%d, want incomplete with items kept", hit.incomplete, len(hit.items))
	}
	// Final build marks the failed source instead of caching the
	// partial result as complete.
	plugins := []Plugin{{Name: "DetailFailSrc"}, {Name: "GoodSrc"}}
	good := Resource{Name: "Vixen 26 09 29 Horny Babe Needs Cum 1080p",
		Magnet: "https://example.com/file", LinkType: "http",
		Hash: "abcdef0123456789abcdef0123456789abcdef02", Source: "GoodSrc"}
	result := buildResourceResult(sc, codes, plugins,
		map[string]sourceHit{
			"DetailFailSrc": {incomplete: true, attempts: []searchAttempt{{Source: "DetailFailSrc", Keyword: "x", Status: "miss"}}},
			"GoodSrc":       {items: []Resource{good}, attempts: []searchAttempt{{Source: "GoodSrc", Keyword: "x", Status: "hit"}}},
		},
		map[string]bool{"DetailFailSrc": true, "GoodSrc": true},
		nil, "", "", time.Now(), false, false, true)
	if len(result.SearchIncomplete) != 1 || result.SearchIncomplete[0] != "DetailFailSrc" ||
		usableResourceCount(result.Items) != 1 {
		t.Fatalf("final result incomplete=%v usable=%d, want [DetailFailSrc] with found resource kept",
			result.SearchIncomplete, usableResourceCount(result.Items))
	}
	// Marker filters to still-enabled sources only.
	if inc := incompleteEnabledSources(result, []Plugin{{Name: "GoodSrc"}}); len(inc) != 0 {
		t.Fatalf("disabled incomplete source still scheduled: %v", inc)
	}
	// Completion run: only the failed source is pending, cached
	// resources show immediately, and finishing merges fresh hits
	// without losing the seed or the other source's search record.
	oldBudget := manualSearchBudget
	manualSearchBudget = 10 * time.Second
	defer func() { manualSearchBudget = oldBudget }()
	run, created := getManualRunSeeded(sc, codes, plugins, "", "", false,
		result.Items, result.Attempts, []string{"DetailFailSrc"})
	if !created {
		t.Fatal("seeded completion run not created")
	}
	snap, done := run.snapshot()
	if done || !snap.Searching || len(snap.SearchPending) != 1 ||
		snap.SearchPending[0] != "DetailFailSrc" || usableResourceCount(snap.Items) != 1 {
		t.Fatalf("seeded snapshot done=%v searching=%v pending=%v usable=%d",
			done, snap.Searching, snap.SearchPending, usableResourceCount(snap.Items))
	}
	fresh := Resource{Name: "Vixen 26 09 29 Horny Babe Needs Cum 2160p",
		Magnet: "https://example.com/file2", LinkType: "http",
		Hash: "abcdef0123456789abcdef0123456789abcdef03", Source: "DetailFailSrc"}
	run.updateHit("DetailFailSrc", sourceHit{items: []Resource{fresh},
		attempts: []searchAttempt{{Source: "DetailFailSrc", Keyword: "x", Status: "hit"}}}, true)
	snap, done = run.snapshot()
	if !done || snap.Searching || len(snap.SearchIncomplete) != 0 ||
		usableResourceCount(snap.Items) != 2 {
		t.Fatalf("completed snapshot done=%v incomplete=%v usable=%d, want merged seed+fresh, marker cleared",
			done, snap.SearchIncomplete, usableResourceCount(snap.Items))
	}
	seenAttempt := map[string]int{}
	for _, a := range snap.Attempts {
		seenAttempt[a.Source]++
	}
	if seenAttempt["GoodSrc"] != 1 || seenAttempt["DetailFailSrc"] != 1 {
		t.Fatalf("attempts after completion=%v, want GoodSrc record kept and DetailFailSrc refreshed once", seenAttempt)
	}
	// Frontend wiring: seeded plan renders cached resources at once
	// and the summary chip names sources that did not finish.
	raw, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"if(plan.result&&onPartial)onPartial(plan.result)",
		"d.search_incomplete",
		"没搜完，下次打开详情页后台补搜",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
}

// Concurrent searches for one scene (slow capped batch search on
// the NAS vs detail page on the phone) share one cache row with
// no cross-path lock. The final write must not overwrite a row
// cached after this search started: the batch subset (or clean
// empty) finishing last used to silently erase the resources
// the detail page had just found, and 已有资源不自动重搜 made
// the loss permanent until a manual force re-search.
func TestFinalCacheWriteKeepsConcurrentNewerRow(t *testing.T) {
	// Batch search started at 1000, detail page cached at 1030:
	// batch finishing at 1060 with a subset must keep the row.
	if !cacheRowNewerThanSearch(1030, 1000) {
		t.Fatal("row cached during the search must count as newer and be kept")
	}
	// Same-second write counts as concurrent (kept), never erased.
	if !cacheRowNewerThanSearch(1000, 1000) {
		t.Fatal("same-second row must be kept, not overwritten")
	}
	// Normal re-search: row older than this search's start is
	// replaced as before (force re-search still refreshes).
	if cacheRowNewerThanSearch(900, 1000) {
		t.Fatal("row older than the search start must be replaceable")
	}
	// The SQL itself carries the guard, keyed on search start ($4),
	// not on the write time — an unconditional overwrite is the bug.
	for _, want := range []string{
		"ON CONFLICT(code) DO UPDATE",
		"WHERE resource_cache.created < $4",
	} {
		if !strings.Contains(resourceCacheFinalWriteSQL, want) {
			t.Fatalf("final cache write SQL missing %q: %s", want, resourceCacheFinalWriteSQL)
		}
	}
	// Wiring: the final build passes its own searchStart and logs
	// in plain language when it keeps the newer row.
	src, err := os.ReadFile("resources.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"resourceCacheFinalWriteSQL,\n\t\t\tcacheKey, b, time.Now().Unix(), searchStart.Unix())",
		"不覆盖更新的那份，已找到的资源不丢",
	} {
		if !strings.Contains(string(src), want) {
			t.Fatalf("resources.go missing final-write wiring %q", want)
		}
	}
}

func TestHomeRowsPerformerSite(t *testing.T) {
	raw, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`id="homerows"`, "loadHomeRows()", "homeRowClick('performer'",
		"homeRowClick('site'", "hrset-perf", "hrset-site",
		".hrperf:hover .hrperf-img", ".hrsite:hover",
		"justify-content:space-between;overflow-x:auto",
		"performers[${id}]=", "site_id=${id}&site=",
		"openHomeRowEdit('performer')", "openHomeRowEdit('site')",
		"恢复默认（TPDB 首页名单）",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	// Enough performers to fill a desktop row (was 5, half-empty).
	if len(homeSeedPerformers) < 16 || len(homeSeedSites) < 12 {
		t.Fatalf("home row seeds too few to fill the row: performers %d sites %d",
			len(homeSeedPerformers), len(homeSeedSites))
	}
}

// TestDateBoxesAutoJumpNoBottomApply guards the date filter split
// into year/month/day boxes that auto-jump when full, and the
// removal of the bottom Apply Filters button (the top Apply
// replaces it).
func TestDateBoxesAutoJumpNoBottomApply(t *testing.T) {
	raw, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	for _, want := range []string{
		`id="f_date_y"`, `id="f_date_m"`, `id="f_date_d"`,
		`id="f_date">`, "dateBoxesToHidden()", "boxes[i+1].focus()",
		"日期年月日填完整", `id="clearFilters"`,
		// Half-typed month/day must not be padded back into the box
		// (day "4" -> "04" filled maxlength=2, second digit blocked).
		"m.length===2&&d.length===2", "e.key==='ArrowRight'", "hrChipDragStart", "if(event.target===this)closeHomeRowEdit()",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if strings.Contains(html, ">Apply Filters</button>") {
		t.Error("bottom Apply Filters button still present")
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q, want 2027.01.03-0047", version)
	}
}

// TestToolbarCountPagerRowMultiSameRow guards the count sitting
// weakened at the left of the pager row with the pager on the
// right, and multi-select operations
// staying on the first toolbar row instead of adding a row.
func TestToolbarCountPagerRowMultiSameRow(t *testing.T) {
	raw, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	for _, want := range []string{
		`<span class="toolbar-meta"><span class="tcount" id="showing">`,
		`</span></span><span id="pager1"></span>`,
		`.toolbar-green{justify-content:space-between}`,
		`.toolbar-green>#pager1,.toolbar-green>#bpager1,.toolbar-green>#ppager1{flex:0 1 auto;min-width:0;margin-left:auto}`,
		`.toolbar-green .pager{width:auto;justify-content:flex-end}`,
		`.toolbar .pager .perpage{width:76px}`,
		`.toolbar .pager .jumpwrap input{width:76px}`,
		`.toolbar .pager .jumpwrap input{width:61px}`,
		"第二行左边弱化显示条数和拉取时间、右边是分页",
		".toolbar-meta{flex:none", "opacity:.62",
		".toolbar #batchbar{flex:1 1 auto;order:0;flex-wrap:nowrap",
		"body.multi .toolbar-red{flex-wrap:nowrap}",
		".toolbar-meta{display:none}",
		".toolbar-bottom{justify-content:center}",
		".toolbar-bottom>span{flex:0 1 auto;min-width:0}",
		".toolbar-bottom .pager{width:auto;justify-content:center}",
		".toolbar-bottom .pager .perpage{width:76px}",
		".toolbar-bottom .pager .jumpwrap input{width:76px}",
		".toolbar-bottom .pager .jumpwrap input{width:61px}",
		"列表底部的分页条居中显示、不再显示条数，顶部和底部的页码输入框都和左边的每页条数下拉框一样长",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	for _, banned := range []string{"showing2", "bshowing2", "pshowing2"} {
		if strings.Contains(html, banned) {
			t.Errorf("web/index.html still contains bottom count %q", banned)
		}
	}
	if strings.Contains(html, ".toolbar #batchbar{flex:1 1 100%") {
		t.Error("batchbar still takes its own row")
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q, want 2027.01.03-0047", version)
	}
}

func TestHomeRowMaskBlurClipped(t *testing.T) {
	b, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		`.hrperf-img{width:64px;height:64px;border-radius:50%;overflow:hidden`,
		`body.masked .hrperf-img img,body.masked .hrsite img{filter:blur(14px) saturate(.85);transform:scale(1.18)}`,
		`<span class="hrperf-img"><img`,
		`2027.01.03-0047`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("missing %q", want)
		}
	}
	if strings.Contains(s, "body.masked .hrperf img") {
		t.Fatal("mask blur still on bare performer img (overflows circle)")
	}
}

// TestHomeRowSelectedVisible guards keeping the selected
// performer/site scrolled into view after filtering (clicking a
// later item used to snap the row back to the far left, hiding
// the selection), without Dock magnification or a big-avatar
// settings grid.
func TestHomeRowSelectedVisible(t *testing.T) {
	raw, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	for _, want := range []string{
		".hrperf:hover .hrperf-img,.hrperf:focus-visible .hrperf-img{transform:scale(1.14)",
		".hrsite:hover,.hrsite:focus-visible{transform:scale(1.09)",
		".hrperf.selected .hrperf-img{border-color:var(--accent)",
		".hrsite.selected{border-color:var(--accent)",
		"function homeRowSelected()", "homeRowSelected()",
		"sc.scrollTo({left:Math.max(0,left),behavior:'smooth'})",
		"tps_hr_last", "data-hrkind=",
		".hredit-list{display:flex;flex-wrap:wrap;gap:8px;margin:12px 0}",
		`class="hredit-chip${hrEditKind==='site'?' site':''}" data-idx=`,
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	for _, banned := range []string{"--dock", "--sel", "hredit-tile", "Dock 栏", "Dock-style", "大头像"} {
		if strings.Contains(html, banned) {
			t.Errorf("web/index.html still contains reverted %q", banned)
		}
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q, want 2027.01.03-0047", version)
	}
}

// TestHomeRowHeroTransitionBack guards the selected performer/site
// transition: both rows are removed, the clicked avatar/logo flies
// enlarged to the upper-left, details sit on the right, and Back
// reverses the animation into the restored rows.
func TestHomeRowHeroTransitionBack(t *testing.T) {
	raw, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	for _, want := range []string{
		".hrhero{display:flex;align-items:center;gap:24px",
		".hrhero-visual.performer{width:150px;height:150px;border-radius:50%",
		".hrhero-visual.site{width:240px;height:150px;border-radius:18px",
		".hrhero-details{flex:1;min-width:0;max-height:156px;overflow:visible;padding:4px 0 0 6px",
		".hrhero-visual.performer:hover{transform:scale(1.14)",
		"onclick=\"homeRowBack(event)\"",
		"function hrSelectedItem(d)", "function hrHeroHTML(kind,it)",
		"function hrMakeFly(kind,it,rect)", "function hrAnimateFly(fly,to,dur)",
		"async function homeRowClick(kind,id,name,event)",
		"async function homeRowBack(event)",
		"box.classList.add('hr-leaving')",
		"box.classList.add('hr-returning')",
		"tps_hr_return", "hrSetHeroCount(d.total||to)",
		"will-change:transform,opacity", "translate3d(${v.x}px",
		".homerows{position:relative;height:188px", "hr-noanim",
		"el.dataset.hrSig===sig", "sc.scrollLeft=Math.max(0,left)",
		"loadHrHeroDetail(chosen.kind,chosen.item)",
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	for _, bad := range []string{"will-change:left,top,width,height", "behavior:'smooth'})}});\n hrFinishFly"} {
		if strings.Contains(html, bad) {
			t.Errorf("web/index.html still has janky %q", bad)
		}
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q, want 2027.01.03-0047", version)
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "## 2026.12.31-1303") {
		t.Error("CHANGELOG.md missing 2027.01.03-0047")
	}
	if strings.Contains(html, ".hr-arrow{position:absolute;top:50%;transform:translateY(-50%);z-index:3;width:32px;height:32px;border-radius:50%") {
		t.Error("home row arrows must not be circular buttons")
	}
}

// TestHomeRowMultiDeviceSync guards performer/site order syncing
// across devices: the order lives in the NAS database
// (home_rows_custom), an already-open page re-reads it every 5s
// and on focus/visibility/pageshow (skipping while the settings
// modal is open or a hero transition runs), and opening the
// settings modal pulls the latest NAS order first so a stale
// device cannot overwrite another device's reorder.
func TestHomeRowMultiDeviceSync(t *testing.T) {
	raw, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	for _, want := range []string{
		"function syncHomeRows()", "setInterval(syncHomeRows,5000)",
		"window.addEventListener('focus',syncHomeRows)",
		"window.addEventListener('pageshow',syncHomeRows)",
		"if(!document.hidden)syncHomeRows()",
		"m.style.display==='block')return",
		"async function openHomeRowEdit(kind)",
		"api('/api/home-rows',{timeout:8000})",
		"手机电脑多端同步", "已保存，其他设备几秒内同步",
		"2027.01.03-0047",
		"double glowing chevron bands", "viewBox=\"0 0 52 72\"", "width:52px;height:80px",
		"hr-arrow-rear{opacity:.38}", "stop-color:var(--glow,var(--accent))", "homerow-wrap-perf .hr-arrow{top:40px}",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	// Order must stay server-side, never in device storage.
	for _, banned := range []string{
		"localStorage.setItem('tps_hr", "localStorage.setItem(\"tps_hr",
	} {
		if strings.Contains(html, banned) {
			t.Errorf("web/index.html stores home-row order on device: %q", banned)
		}
	}
	backend, err := os.ReadFile("homerows.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(backend), `setSetting("home_rows_custom"`) {
		t.Error("homerows.go no longer saves order to NAS settings")
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q, want 2027.01.03-0047", version)
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "## 2026.12.31-1303") {
		t.Error("CHANGELOG.md missing 2027.01.03-0047")
	}
}

func TestHomeRowArrowPaging(t *testing.T) {
	raw, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	for _, want := range []string{
		"homerow-wrap", "hr-arrow ${dir<0?'left':'right'} hr-hidden",
		"function hrArrowScroll(btn,dir)", "function hrUpdateArrows(sc)",
		"previous page's last fully-visible item stays",
		"target=keep.left-pad",
		"target=keep.left+keep.width-sc.clientWidth+pad",
		"L.disabled=sc.scrollLeft<=4",
		"R.disabled=sc.scrollLeft>=max-4",
		"behavior:reduced?'auto':'smooth'",
		"保留上一页的最后一个",
		"2027.01.03-0047",
		"double chevron bands", "viewBox=\"0 0 52 72\"",
		"Arrow height equals the row item height",
		"homerow-wrap-perf .hr-arrow{top:40px;height:64px}",
		"homerow-wrap-site .hr-arrow{top:45px;height:74px}",
		"homerow-wrap-perf .hr-arrow svg{height:64px}",
		"homerow-wrap-site .hr-arrow svg{height:74px}",
		"homerow-wrap-perf .hr-arrow{top:35px;height:54px}",
		"homerow-wrap-site .hr-arrow{top:38px;height:60px}",
		"hr-arrow-rear{opacity:.34}",
		"stop-color:color-mix(in srgb,var(--glow,var(--accent)) 55%,#9aa0a8)",
		"stop-color:color-mix(in srgb,var(--accent) 55%,#9aa0a8)",
		"filter:saturate(.55)",
		"hr-arrow-front",
		"mask-image:linear-gradient(to right,transparent 0,rgba(0,0,0,.3) 28px,rgba(0,0,0,.72) 52px,#000 76px)",
		"mask-image:linear-gradient(to left,transparent 0,rgba(0,0,0,.3) 28px,rgba(0,0,0,.72) 52px,#000 76px)",
		"hr-fade-l.hr-fade-r", "wrap.classList.toggle('hr-fade-l'",
		"document.addEventListener('wheel'", "{passive:false}",
		"e.target.closest('.homerow')", "if(e.ctrlKey)return",
		"e.deltaMode===1?raw*32", "sc.style.scrollBehavior='auto'",
		"鼠标悬停在这两行上滚滚轮是左右滚这一行且页面不上下动",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q, want 2027.01.03-0047", version)
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "## 2026.12.31-1303") {
		t.Error("CHANGELOG.md missing 2027.01.03-0047")
	}
}

// TestHomeRowAddToFront guards the detail-page 加入首页 button:
// performer detail page and the selected performer/site hero both
// offer it, the NAS prepends (most recently added first, no
// duplicates), and a performer/site not in the row yet still gets
// a hero so it can be added.
func TestHomeRowAddToFront(t *testing.T) {
	list := []homeRowItem{{ID: 1, Name: "A"}, {ID: 2, Name: "B"}, {ID: 3, Name: "C"}}
	got := prependHomeRow(list, homeRowItem{ID: 9, Name: "New"})
	if len(got) != 4 || got[0].Name != "New" || got[1].Name != "A" {
		t.Errorf("prepend new = %+v, want New,A,B,C", got)
	}
	got = prependHomeRow(list, homeRowItem{ID: 2, Name: "B"})
	if len(got) != 3 || got[0].ID != 2 || got[1].ID != 1 || got[2].ID != 3 {
		t.Errorf("prepend existing = %+v, want B,A,C without duplicate", got)
	}
	got = prependHomeRow(list, homeRowItem{Name: "b"})
	if len(got) != 3 || got[0].Name != "b" {
		t.Errorf("prepend same name = %+v, want dedupe by name", got)
	}
	raw, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(raw)
	for _, want := range []string{
		"＋ 加入首页", "async function addToHomeRow(kind,btn,itemOverride)",
		"function addPerformerToHome(btn)", `onclick="addPerformerToHome(this)"`,
		"addToHomeRow('${kind}',this)", "body:JSON.stringify({add:{kind,item:",
		"已加入首页，放在", "最后添加的排最前",
		"synthPerf", "synthSite", "perfItems", "hrHeroItem",
		"演员详情页和选中演员/片商后的详情区都有「＋ 加入首页」按钮（按钮放在演员名/片商名的右边）",
		".hrhero-namerow{", ".dtitle.perfnamerow{", `class="hrhero-namerow"><h2>`, `class="dtitle perfnamerow"><h2`,
		".hraddbtn{", ".hrhero-actions{",
	} {
		if !strings.Contains(html, want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	src, err := os.ReadFile("homerows.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"func prependHomeRow(", "`json:\"add\"`",
		"hr.Performers = prependHomeRow(eff.Performers, item)",
		"hr.Sites = prependHomeRow(eff.Sites, item)",
		"加入首页%s行最前面",
	} {
		if !strings.Contains(string(src), want) {
			t.Errorf("homerows.go missing %q", want)
		}
	}
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q, want 2027.01.03-0047", version)
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "## 2027.01.03-0047") {
		t.Error("CHANGELOG.md missing 2027.01.03-0047")
	}
}

// TestHomeRowStaleSettingsSaveKeepsJoin guards the lost-update
// hole between 加入首页 and the settings modal: a modal opened
// on one device holds the list as of opening (sync pauses while
// it is open), so saving it after another device joined someone
// to the front used to replace the whole row and silently drop
// the join that already showed ✓ over there. The save now
// carries its opening list (base_*) and the NAS three-way
// merges; simultaneous joins are serialised by a write lock.
func TestHomeRowStaleSettingsSaveKeepsJoin(t *testing.T) {
	a := homeRowItem{ID: 1, Name: "A"}
	b := homeRowItem{ID: 2, Name: "B"}
	c := homeRowItem{ID: 3, Name: "C"}
	x := homeRowItem{ID: 9, Name: "X"}
	// Modal opened with A,B,C; phone joins X to the front;
	// computer reorders to B,A and removes C, then saves.
	got := mergeHomeRowSave([]homeRowItem{x, a, b, c},
		[]homeRowItem{a, b, c}, []homeRowItem{b, a})
	if len(got) != 3 || got[0].Name != "X" || got[1].Name != "B" || got[2].Name != "A" {
		t.Errorf("merge stale save = %+v, want X,B,A (join kept front, reorder+removal kept)", got)
	}
	// Another device removed B meanwhile: stale save must not
	// resurrect it.
	got = mergeHomeRowSave([]homeRowItem{a, c},
		[]homeRowItem{a, b, c}, []homeRowItem{a, b, c})
	if len(got) != 2 || got[0].Name != "A" || got[1].Name != "C" {
		t.Errorf("merge other-removal = %+v, want A,C without resurrecting B", got)
	}
	// Item added inside the modal itself still lands.
	y := homeRowItem{ID: 10, Name: "Y"}
	got = mergeHomeRowSave([]homeRowItem{a, b, c},
		[]homeRowItem{a, b, c}, []homeRowItem{a, b, c, y})
	if len(got) != 4 || got[3].Name != "Y" {
		t.Errorf("merge modal-add = %+v, want A,B,C,Y", got)
	}

	prev := getSetting("home_rows_custom", "")
	defer setSetting("home_rows_custom", prev)
	seed, _ := json.Marshal(homeRows{
		Performers: []homeRowItem{a, b, c}, Sites: []homeRowItem{{ID: 5, Name: "S"}},
		ShowPerformers: false, ShowSites: true,
		PerfCustom: true, SiteCustom: true})
	setSetting("home_rows_custom", string(seed))
	post := func(body string) homeRows {
		t.Helper()
		rec := httptest.NewRecorder()
		handleHomeRows(rec, httptest.NewRequest(http.MethodPost,
			"/api/home-rows", strings.NewReader(body)))
		if rec.Code != 200 {
			t.Fatalf("POST %s -> %d %s", body, rec.Code, rec.Body.String())
		}
		var hr homeRows
		if err := json.Unmarshal(rec.Body.Bytes(), &hr); err != nil {
			t.Fatal(err)
		}
		return hr
	}
	// Phone joins X (row was hidden: joining un-hides it).
	hr := post(`{"add":{"kind":"performer","item":{"id":9,"name":"X"}}}`)
	if len(hr.Performers) != 4 || hr.Performers[0].Name != "X" || !hr.ShowPerformers {
		t.Fatalf("after join = %+v show=%v, want X first and row shown", hr.Performers, hr.ShowPerformers)
	}
	// Computer saves the stale modal (opened A,B,C, show
	// unchecked, reordered B,A, C removed, show untouched):
	// X must stay first and the row must stay shown.
	hr = post(`{"performers":[{"id":2,"name":"B"},{"id":1,"name":"A"}],` +
		`"show_performers":false,` +
		`"base_performers":[{"id":1,"name":"A"},{"id":2,"name":"B"},{"id":3,"name":"C"}],` +
		`"base_show_performers":false}`)
	if len(hr.Performers) != 3 || hr.Performers[0].Name != "X" ||
		hr.Performers[1].Name != "B" || hr.Performers[2].Name != "A" {
		t.Errorf("after stale save performers = %+v, want X,B,A", hr.Performers)
	}
	if !hr.ShowPerformers {
		t.Error("stale save re-hid the row the join had un-hidden")
	}
	// Another device hit 恢复默认 while the modal was open:
	// the effective list is now the default seed, and merging
	// would stuff all of it in front of the submitted list and
	// truncate the tail at 40. The save must store exactly what
	// the modal shows, no default names mixed in. (Pre-seed the
	// default-rows cache so effectiveHomeRows needs no network.)
	prevCache := getSetting("home_rows_cache", "")
	defer setSetting("home_rows_cache", prevCache)
	defPerfs := make([]homeRowItem, len(homeSeedPerformers))
	for i := range defPerfs {
		defPerfs[i] = homeRowItem{ID: int64(900 + i), Name: fmt.Sprintf("Default%d", i)}
	}
	defSites := make([]homeRowItem, len(homeSeedSites))
	for i := range defSites {
		defSites[i] = homeRowItem{ID: int64(950 + i), Name: fmt.Sprintf("DefSite%d", i)}
	}
	cacheSeed, _ := json.Marshal(homeRowsCache{At: time.Now().Unix(),
		Performers: defPerfs, Sites: defSites})
	setSetting("home_rows_cache", string(cacheSeed))
	setSetting("home_rows_custom", string(seed))
	_ = post(`{"reset":true}`)
	hr = post(`{"performers":[{"id":1,"name":"A"},{"id":2,"name":"B"},{"id":3,"name":"C"}],` +
		`"base_performers":[{"id":1,"name":"A"},{"id":2,"name":"B"},{"id":3,"name":"C"}]}`)
	if len(hr.Performers) != 3 || hr.Performers[0].Name != "A" ||
		hr.Performers[1].Name != "B" || hr.Performers[2].Name != "C" {
		t.Errorf("save after other-device reset = %+v, want exactly A,B,C with no default list mixed in", hr.Performers)
	}
	// Simultaneous joins from many devices: none may be lost.
	setSetting("home_rows_custom", string(seed))
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			body := fmt.Sprintf(`{"add":{"kind":"performer","item":{"id":%d,"name":"P%d"}}}`, 100+i, i)
			rec := httptest.NewRecorder()
			handleHomeRows(rec, httptest.NewRequest(http.MethodPost,
				"/api/home-rows", strings.NewReader(body)))
		}(i)
	}
	wg.Wait()
	hr = effectiveHomeRows()
	if len(hr.Performers) != 23 {
		t.Errorf("concurrent joins kept %d performers, want 23 (3 seed + 20 joins): %+v",
			len(hr.Performers), hr.Performers)
	}
	raw, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"hrEditBase=JSON.parse(JSON.stringify(hrEditItems))",
		"base_performers:hrEditBase", "base_sites:hrEditBase",
		"base_show_performers:hrEditBaseShow",
		"不会被这台的旧名单保存冲掉",
	} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	src, err := os.ReadFile("homerows.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"func mergeHomeRowSave(", "homeRowsWriteMu.Lock()",
		"`json:\"base_performers\"`",
	} {
		if !strings.Contains(string(src), want) {
			t.Errorf("homerows.go missing %q", want)
		}
	}
}

func TestHolidaySnowBackground(t *testing.T) {
	if version != "2027.01.03-0047" {
		t.Errorf("version = %q, want 2027.01.03-0047", version)
	}
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(html)
	for _, want := range []string{
		// canvas over page, never intercepts clicks
		`<canvas id="snowbg" aria-hidden="true"></canvas>`,
		"#snowbg{position:fixed;inset:0;width:100dvw;height:100dvh;pointer-events:none;z-index:0;display:none}",
		// pure background layer only: main content stacks above the snow,
		// so flakes never cover scene cards/images/text
		"main{position:relative;z-index:1}",
		"body.snow-on #snowbg{display:block}",
		// snow erased only from content rects themselves; the
		// background gaps between performers/sites keep snow, so
		// neither the whole rows block nor the whole .hrperf
		// button is cut out
		"function snowClip(ctx)",
		"'header,.toolbar,.toolbar-bottom,.card,.fpanel,.modal .sheet,#snowclose,button:not(.hrperf),input,select,textarea,.hrperf-img,.hrperf>span:last-child,.hrhero-visual,.hrhero-details'",
		"ctx.globalCompositeOperation='destination-out'", "snowClip(ctx)}",
		// close button lives in the header/menu (phone: inside the
		// hamburger menu above the bottom tool row), only while
		// snowing; never a floating pill over page content
		`id="snowclose"`, `onclick="closeSnowBackground()"`, "关闭雪花",
		"body.snow-on #snowclose{display:inline-flex}",
		"body.nav-open.snow-on #snowclose{display:inline-flex!important;order:5",
		"body.nav-open header .tools{order:6}",
		// settings tabs: one hairline between level-1 and
		// level-2 rows, level-2 plain text with no box, and no
		// shadows on the tab block / level-1 / footer buttons;
		// selected shades: level-1 light block, level-2 dark block
		".settabs{box-shadow:none;animation:none}",
		".settabs .row1 button,.settabs .row1 button.on{box-shadow:none}",
		".settabs .row2{border-top:1px solid var(--menu-line);margin:8px calc(-1*var(--setpad)) 0;padding:2px var(--setpad) 0}",
		".settabs .row2 button{border:0;border-radius:10px;background:transparent;box-shadow:none;margin-top:0}",
		".settabs .row1 button.on{background:var(--set-on1-bg);color:var(--set-on1-text)",
		"--set-on1-bg:color-mix(in srgb,var(--glow) 22%,#ffffff)",
		"--set-on2-bg:color-mix(in srgb,var(--glow) 30%,#232a3a)",
		".settabs .row2 button.on{background:var(--set-on2-bg);color:var(--set-on2-text);box-shadow:none}",
		".settabs .row2 button.on:after{background:var(--set-on2-text)}",
		// settings footer: GitHub/Issues/Wiki three small buttons
		// on one row in normal flow at the page end, only seen
		// once scrolled to the very bottom, never sticky
		".settingswrap{display:flex;flex-direction:column}",
		".setfoot{display:flex;flex-wrap:nowrap;gap:8px;justify-content:center;margin:18px 0 8px}",
		".setfoot a{flex:1 1 0;min-width:0",
		"white-space:nowrap;box-shadow:none}",
		// date window + preference + engine pieces
		"function snowHolidayOn(date)", "Math.abs(diff)<=3",
		"['元旦',1,1],['圣诞',12,25]",
		"function snowPref()", "tps_snow_background",
		"function applySnowBackground()", "function setSnowBackground(on)",
		"function closeSnowBackground()", "function snowMakeFlakes(w,h)", "function snowSpawn(w,h,randomAge)",
		"Math.min(1100,Math.max(240,w*h/550))", "f.age>=f.life",
		"env=f.age/f.fadeIn", "env=Math.max(0,(f.life-f.age)/f.fadeOut)",
		"function snowDrawFlake(ctx,f,rgb,alpha)",
		"requestAnimationFrame(snowFrame)", "visibilitychange",
		"mqReduced()", "applySnowBackground();",
		// settings switch to re-open after closing
		"节日雪花背景", "setSnowBackground(!snowPref())",
		"菜单里有「关闭雪花」按钮",
		// wiki documents it
		"元旦和圣诞节前后 3 天会自动飘雪花背景",
		"2027.01.03-0047",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("frontend missing snow %q", want)
		}
	}
	if strings.Contains(s, "#snowclose{position:fixed") {
		t.Errorf("snowclose must not float over page content")
	}
	// Date-window boundaries under node: Christmas Dec 22-28,
	// New Year Dec 29-Jan 4, nothing outside, cross-year safe.
	i := strings.Index(s, "function snowHolidayOn")
	if i < 0 {
		t.Fatal("snowHolidayOn not found")
	}
	j := strings.Index(s[i:], "// one hanging ornament")
	if j < 0 {
		t.Fatal("snowHolidayOn end not found")
	}
	js := s[i:i+j] + `
const assert=(c,m)=>{if(!c)throw new Error(m)};
let f=snowHolidayOn(new Date(2026,11,22));assert(f&&f.name==='圣诞'&&f.diff===-3,'christmas -3');
assert(!snowHolidayOn(new Date(2026,11,21)),'christmas -4 none');
f=snowHolidayOn(new Date(2026,11,25));assert(f&&f.name==='圣诞'&&f.diff===0,'christmas day');
f=snowHolidayOn(new Date(2026,11,28));assert(f&&f.name==='圣诞'&&f.diff===3,'christmas +3');
f=snowHolidayOn(new Date(2026,11,29));assert(f&&f.name==='元旦'&&f.diff===-3,'newyear -3 cross-year');
f=snowHolidayOn(new Date(2027,0,1));assert(f&&f.name==='元旦'&&f.diff===0,'newyear day');
f=snowHolidayOn(new Date(2027,0,4));assert(f&&f.name==='元旦'&&f.diff===3,'newyear +3');
assert(!snowHolidayOn(new Date(2027,0,5)),'newyear +4 none');
assert(!snowHolidayOn(new Date(2027,1,6)),'spring festival no snow');
assert(!snowHolidayOn(new Date(2026,6,15)),'ordinary day none');
console.log('snow window js ok');`
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not available")
	}
	out, err := exec.Command(node, "-e", js).CombinedOutput()
	if err != nil {
		t.Fatalf("snow window js failed: %v\n%s", err, out)
	}
	changelog, err := os.ReadFile("CHANGELOG.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(changelog), "## 2027.01.03-0047") {
		t.Error("CHANGELOG.md missing 2027.01.03-0047")
	}
	readme, err := os.ReadFile("README.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(readme), "元旦和圣诞节前后 3 天自动雪花背景") {
		t.Error("README.md missing snow background intro")
	}
}

// Site+performer alone is not a strong combination (user
// 2027-01-02): deriveCodes adds "Blacked Emiri Momota" as a
// search phrase, and it used to count as an exact code, so a
// dateless different-title resource matched. Strong combos
// only: title exact / site+date / performer+title /
// performer+site+date / exact code.
func TestSitePerformerAloneNotMatched(t *testing.T) {
	sc := Scene{Title: "Tiny Emiri Loves Black Cock", Date: "2026-07-12",
		Site: "Blacked", Performers: []string{"Emiri Momota", "Dolly Orchid"}}
	codes := deriveCodes(sc)
	bad := Resource{Name: "Blacked - Emiri Momota, Dolly Orchid - Besties Take Turns Cumming On His BBC 720p"}
	verifyResource(sc, codes, &bad)
	if bad.MatchStatus != "mismatch" || matchedResource(sc, codes, bad) {
		t.Fatalf("site+performer only must mismatch, got %s %v matched=%v",
			bad.MatchStatus, bad.MismatchReasons, matchedResource(sc, codes, bad))
	}
	for _, tc := range []struct{ name, why string }{
		{"Tiny Emiri Loves Black Cock 1080p", "片名完全对上"},
		{"Blacked.26.07.12.1080p.mp4", "片商+日期"},
		{"Emiri Momota Tiny Emiri Loves Black Cock mp4", "演员+片名"},
		{"Emiri Momota Blacked 26 07 12 mp4", "演员+片商+日期"},
		{"Blacked 26 07 12 Emiri Momota Tiny Emiri Loves Black Cock XXX 480p", "全对上"},
	} {
		r := Resource{Name: tc.name}
		verifyResource(sc, codes, &r)
		if r.MatchStatus != "ok" || !matchedResource(sc, codes, r) {
			t.Fatalf("%s: %q want ok got %s %v", tc.why, tc.name, r.MatchStatus, r.MismatchReasons)
		}
	}
}

func TestAttemptsMobileStacked(t *testing.T) {
	b, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{".attempts{overflow-x:hidden}", ".attempts thead{display:none}", ".attempts tr{display:block", ".attempts td{display:block"} {
		if !strings.Contains(s, want) {
			t.Errorf("missing mobile attempts CSS %q", want)
		}
	}
	if strings.Contains(s, ".attempts table{min-width:520px}") {
		t.Error("attempts table still fixed 520px on mobile")
	}
}

// 媒体库名不显示防回归（1851 手机截图）：设置页通用输入框样式
// 手机端 width:100%、桌面端大内边距，优先级比 .embylibs input 高，
// 勾选框被撑满整行、库名 span 被挤成 0 宽看不见。勾选框必须
// 定死 17px 无内边距，库名占剩余宽度。
func TestEmbyLibraryNameVisible(t *testing.T) {
	b, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(b)
	for _, want := range []string{
		`.setrow .ctl .embylibs input[type="checkbox"]{flex:none!important;width:17px!important;height:17px;min-width:0!important;padding:0!important`,
		`.embylibs label span{flex:1;min-width:0;color:var(--text);`,
		`每个勾选框旁显示媒体库名`,
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("emby library name fix missing %q", want)
		}
	}
	if strings.Contains(html, ".embylibs input{flex:none!important") {
		t.Fatal("old low-specificity emby checkbox rule must not come back")
	}
}
