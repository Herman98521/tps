package main

import (
	"os"
	"strings"
	"testing"
)

// Tag combinations are auto-generated and sorted; the user can
// reorder, toggle and add his own (2027-01-02).
func TestMatchRulesAutoCombosAndDefaults(t *testing.T) {
	combos := allTagCombos()
	if len(combos) != 15 {
		t.Fatalf("allTagCombos = %d, want 15 (4 tags, no 番号）", len(combos))
	}
	if comboKey(combos[0]) != "site+date+performers+title" {
		t.Errorf("first combo = %s, want all four tags", comboKey(combos[0]))
	}
	for i := 1; i < len(combos); i++ {
		if len(combos[i]) > len(combos[i-1]) {
			t.Fatalf("combos not sorted by tag count at %d: %v after %v", i, combos[i], combos[i-1])
		}
	}
	cfg := defaultMatchRules()
	// Only enabled combinations are listed （删未启用组合）: his
	// agreed 11 in his order, no disabled tail, no 番号， and
	// old combination 11 （片商+全部演员） is not in the ordering.
	if len(cfg.Rules) != 11 {
		t.Fatalf("default rules = %d, want 11 enabled only", len(cfg.Rules))
	}
	wantFirst := []string{
		"site+date+performers+title", "site+date+title",
		"site+date+performers", "site+date", "title",
		"site+performers+title", "date+performers+title",
		"site+title", "date+title", "performers+title",
		"date+performers",
	}
	for i, want := range wantFirst {
		r := cfg.Rules[i]
		if comboKey(r.Tags) != want || !r.Enabled {
			t.Errorf("default rule %d = %s enabled=%v, want %s enabled", i+1, comboKey(r.Tags), r.Enabled, want)
		}
	}
	if !cfg.siteCastUniqueOn() {
		t.Error("片商+全部演员只有一部 weak switch not on by default")
	}
	if !cfg.SwappedDate || !cfg.Aux || !cfg.missingDateOn() || !cfg.missingTitleOn() ||
		!cfg.dateDiffOn() || !cfg.performerIncompleteOn() ||
		!cfg.siteMismatchOn() || !cfg.siteIncompleteOn() {
		t.Errorf("default weak switches not all on: %+v", cfg)
	}
}

func TestEvalMatchRules(t *testing.T) {
	cfg := defaultMatchRules()
	cases := []struct {
		name     string
		sig      matchSignals
		conflict bool
		want     bool
	}{
		{"site+date", matchSignals{Site: true, Date: true}, false, true},
		{"title exact alone", matchSignals{TitleExact: true}, false, true},
		{"site alone never", matchSignals{Site: true}, false, false},
		{"date alone never", matchSignals{Date: true}, false, false},
		{"performers alone never", matchSignals{Performers: true}, false, false},
		{"site+performers weak only, not in ordering", matchSignals{Site: true, Performers: true}, false, false},
		{"performers+title half", matchSignals{Performers: true, TitleHalf: true}, false, true},
		{"site+title half not exact", matchSignals{Site: true, TitleHalf: true}, false, false},
		// Same-title conflict: 片商+标题 must not override a
		// performer segment naming somebody else.
		{"site+title with conflict", matchSignals{Site: true, TitleExact: true}, true, false},
		{"site+date+title with conflict corroborates", matchSignals{Site: true, Date: true, TitleExact: true}, true, true},
		{"performers+title with conflict corroborates", matchSignals{Performers: true, TitleExact: true}, true, true},
	}
	for _, c := range cases {
		strong, _ := evalMatchRules(cfg, c.sig, c.conflict)
		if strong != c.want {
			t.Errorf("%s: strong=%v, want %v", c.name, strong, c.want)
		}
	}
	// Migration: disabled combinations are deleted, 番号
	// combinations dropped whole, and old combination 11
	// （片商+全部演员） leaves the ordering for the weak switch.
	custom := normalizeMatchRules(matchRuleConfig{Rules: []matchComboRule{
		{Tags: []string{"code", "date"}, Enabled: true},  // 番号 field gone
		{Tags: []string{"site", "date"}, Enabled: false}, // disabled: deleted
		{Tags: []string{"site", "performers"}, Enabled: true, Mode: "candidate"},
		{Tags: []string{"performers", "title"}, Enabled: true},
		{Tags: []string{"title", "performers"}, Enabled: true}, // duplicate, dropped
		{Tags: []string{"bogus"}, Enabled: true},               // unknown tag, dropped
	}})
	if len(custom.Rules) != 1 || comboKey(custom.Rules[0].Tags) != "performers+title" {
		t.Fatalf("custom rules = %+v, want [performers+title] only", custom.Rules)
	}
	if !custom.siteCastUniqueOn() {
		t.Error("old enabled 片商+全部演员 did not migrate to weak switch on")
	}
	if strong, _ := evalMatchRules(custom, matchSignals{Site: true, Date: true}, false); strong {
		t.Error("deleted disabled 片商+日期 still matched")
	}
	// Old combination 11 disabled/deleted migrates to switch off.
	offCfg := normalizeMatchRules(matchRuleConfig{Rules: []matchComboRule{
		{Tags: []string{"site", "performers"}, Enabled: false},
		{Tags: []string{"site", "date"}, Enabled: true},
	}})
	if offCfg.siteCastUniqueOn() {
		t.Error("old disabled 片商+全部演员 migrated to weak switch on")
	}
}

func TestDateNearEuroAndSpelling(t *testing.T) {
	id := guessRSSIdentity("EvilAngel - Lucy Lotus, Vince Karter (21.11.2025)")
	if id.Date != "2025-11-21" || id.Site != "EvilAngel" {
		t.Fatalf("euro date parse: %+v", id)
	}
	if !dateOffByOne("2025-11-21", "2025-11-22") || dateOffByOne("2025-11-21", "2025-11-23") {
		t.Fatal("dateOffByOne wrong")
	}
	if !performerNameMatches("Charlie Phoenix", "Charli Phoenix") {
		t.Fatal("Charlie/Charli variant not matched")
	}
	if !performerNameMatches("Rachael Cavalli", "Rachel Cavalli") {
		t.Fatal("Rachael/Rachel variant not matched")
	}
	sc := Scene{Title: "Busty Cougar Loves Deep Anal", Date: "2024-12-12",
		Performers: []string{"Silvia Saige", "Dante Colle"}}
	sc.Site = "MILFY"
	// date one day off, site+title+performer all match
	st, _ := verifyMatch(sc, nil, []string{"Milfy 24 12 11 Silvia Saige Busty Cougar Loves Deep Anal"})
	if st != "ok" {
		t.Fatalf("date off by one should match, got %s", st)
	}
}

func TestDateOffByOneNoteAndSortLastOfMatched(t *testing.T) {
	sc := Scene{Title: "Busty Cougar Loves Deep Anal", Date: "2024-12-12", Site: "MILFY",
		Performers: []string{"Silvia Saige", "Dante Colle"}}
	r := Resource{Name: "Milfy 24 12 11 Silvia Saige Busty Cougar Loves Deep Anal"}
	verifyResource(sc, nil, &r)
	if r.MatchStatus != "ok" || r.DateNote != "日期早一天" {
		t.Fatalf("early: status=%s note=%q", r.MatchStatus, r.DateNote)
	}
	r2 := Resource{Name: "Milfy 24 12 13 Silvia Saige Busty Cougar Loves Deep Anal"}
	verifyResource(sc, nil, &r2)
	if r2.DateNote != "日期晚一天" {
		t.Fatalf("late: note=%q", r2.DateNote)
	}
	// Date-off-by-one is last of the MATCHED, before mismatch
	// (user, 2027-01-02: 不是未匹配的最后面).
	items := []Resource{{Name: "x", MatchStatus: "mismatch"}, r, {Name: "y", MatchStatus: "ok", Unpacked: true}}
	sortResources(items)
	if items[0].Name != "y" || items[1].DateNote == "" || items[2].MatchStatus != "mismatch" {
		t.Fatalf("want ok, date-off, mismatch; got %+v", items)
	}
	// The date-note badge must render once, in the tags row — never
	// inside the row's class attribute, where its markup leaked as
	// visible text (user screenshot, 2027-01-02).
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(html), `<span class="badge datenote">`); n != 1 {
		t.Fatalf("date-note badge rendered %d times, want 1", n)
	}
	if strings.Contains(string(html), `class="res${r.match_status==='mismatch'?' mismatch':''}${r.date_note?`+"`"+`<span`) {
		t.Fatal("date-note badge markup inside class attribute")
	}
}

// Weak matches each have their own switch (user, 2027-01-02:
// 日期差、月日写反、演员名不全、片商不全，每一个单独一个
// 开关；缺日期、缺标题、片商不一致同样各一个）. Defaults all
// on, old configs without the new fields default on, and
// turning one off rejects only that weak match.
func TestWeakMatchSwitchesEachOwn(t *testing.T) {
	defer saveMatchRules(defaultMatchRules())
	set := func(mut func(*matchRuleConfig)) {
		cfg := defaultMatchRules()
		mut(&cfg)
		saveMatchRules(cfg)
	}
	off := func(p **bool) { *p = boolPtr(false) }

	// Old config (new fields absent) defaults every weak
	// switch on; explicit false survives normalize.
	old := normalizeMatchRules(matchRuleConfig{Rules: defaultMatchRules().Rules, SwappedDate: true, Aux: true})
	if !old.missingDateOn() || !old.missingTitleOn() || !old.dateDiffOn() ||
		!old.performerIncompleteOn() || !old.siteMismatchOn() || !old.siteIncompleteOn() {
		t.Fatalf("old config weak switches not defaulted on: %+v", old)
	}

	near := Scene{Site: "MILFY", Date: "2024-12-12", Title: "Busty Cougar Loves Deep Anal",
		Performers: []string{"Silvia Saige", "Dante Colle"}}
	nearName := "Milfy 24 12 11 Silvia Saige Busty Cougar Loves Deep Anal"
	swapped := Scene{Site: "MILFY", Date: "2024-12-11", Title: "Busty Cougar Loves Deep Anal",
		Performers: []string{"Silvia Saige", "Dante Colle"}}
	swappedName := "Milfy 24 11 12 Silvia Saige Busty Cougar Loves Deep Anal"
	far := Scene{Site: "MILFY", Date: "2023-05-31", Title: "Anal Obsessed Housewife Has A Taste For BBC",
		Performers: []string{"Lauren Phillips", "Isiah Maxwell"}}
	farName := "Milfy.23.05.22.Lauren.Phillips.Anal.Obsessed.Housewife.Has.A.Tas"
	variant := Scene{Site: "MILFY", Date: "2023-11-15", Title: "Sexy MILF Models Charli and Rachael Share Fans BBC",
		Performers: []string{"Charli Phoenix", "Rachael Cavalli", "Anton Harden"}}
	variantName := "Milfy 23 11 15 Charlie Phoenix And Rachael Cavalli XXX 480p MP4"
	siteBad := Scene{Site: "Ricky's Room", Date: "2026-09-10", Title: "Roxie Sinner Episode",
		Performers: []string{"Princess Emily", "Roxie Sinner", "Chocolate God", "Ricky Johnson"}}
	siteBadName := "RickysResort 26 09 10 Roxie Sinner Episode XXX 1080p MP4-P2P"
	siteShort := Scene{Site: "Bellesa Blind Date", Date: "2026-10-23", Title: "Episode 211: Sky & Joey",
		Performers: []string{"Sky Pierce", "Joey Avalon"}}
	siteShortName := "[Bellesa] Sky Pierce Episode 211 (26.10.23) [720p][x264][xFans].mp4"

	check := func(sc Scene, name, want string) {
		t.Helper()
		st, reasons := verifyMatch(sc, deriveCodes(sc), []string{name})
		if want == "ok" && st != "ok" {
			t.Fatalf("%q: status=%s reasons=%v, want ok", name, st, reasons)
		}
		if want != "ok" && st == "ok" {
			t.Fatalf("%q: status=ok reasons=%v, want not ok", name, reasons)
		}
	}

	set(func(c *matchRuleConfig) {})
	check(near, nearName, "ok")
	check(swapped, swappedName, "ok")
	check(far, farName, "ok")
	check(variant, variantName, "ok")
	check(siteBad, siteBadName, "ok")
	check(siteShort, siteShortName, "ok")

	// 日期差 off: near + far rejected, 月日写反 still works.
	set(func(c *matchRuleConfig) { off(&c.DateDiff) })
	check(near, nearName, "mismatch")
	check(far, farName, "mismatch")
	check(swapped, swappedName, "ok")
	// 月日写反 off: swapped rejected, 日期差 still works.
	set(func(c *matchRuleConfig) { c.SwappedDate = false })
	check(swapped, swappedName, "mismatch")
	check(near, nearName, "ok")
	// Each remaining switch rejects only its own weak match.
	set(func(c *matchRuleConfig) { off(&c.PerformerIncomplete) })
	check(variant, variantName, "mismatch")
	check(near, nearName, "ok")
	set(func(c *matchRuleConfig) { off(&c.SiteMismatch) })
	check(siteBad, siteBadName, "mismatch")
	check(siteShort, siteShortName, "ok")
	set(func(c *matchRuleConfig) { off(&c.SiteIncomplete) })
	check(siteShort, siteShortName, "mismatch")
	check(siteBad, siteBadName, "ok")

	// 缺日期 / 缺标题 gate the site+cast-unique weak match.
	cast := []string{"Maitland Ward", "Phoenix Marie", "Brandi Love",
		"Christy Canyon", "Serenity Cox"}
	name := "Milfy - Maitland Ward, Phoenix Marie, Brandi Love, Christy Canyon, Serenity Cox"
	id := guessRSSIdentity(name)
	sc := Scene{Site: "MILFY", Date: "2024-09-18", Title: "American MILF Episode 5",
		Performers: append(append([]string{}, cast...), "Jason Luv")}
	set(func(c *matchRuleConfig) {})
	if _, ok := weakSiteCastNote(sc, []rssIdentity{id}, nil, []string{name}); !ok {
		t.Fatal("missing date+title weak match rejected with switches on")
	}
	set(func(c *matchRuleConfig) { off(&c.MissingDate) })
	if _, ok := weakSiteCastNote(sc, []rssIdentity{id}, nil, []string{name}); ok {
		t.Fatal("缺日期 switch off but weak match accepted")
	}
	dated := id
	dated.Date = "2024-09-18"
	if _, ok := weakSiteCastNote(sc, []rssIdentity{dated}, nil, []string{name}); !ok {
		t.Fatal("缺标题-only weak match rejected by 缺日期 switch")
	}
	set(func(c *matchRuleConfig) { off(&c.MissingTitle) })
	if _, ok := weakSiteCastNote(sc, []rssIdentity{dated}, nil, []string{name}); ok {
		t.Fatal("缺标题 switch off but weak match accepted")
	}
	// 片商+全部演员只有一部 switch off: the whole weak rule is off.
	set(func(c *matchRuleConfig) { off(&c.SiteCastUnique) })
	if _, ok := weakSiteCastNote(sc, []rssIdentity{id}, nil, []string{name}); ok {
		t.Fatal("片商+全部演员只有一部 switch off but weak match accepted")
	}
	set(func(c *matchRuleConfig) {})
	// Settings page lists every weak switch separately.
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"片商+全部演员只有一部也认", "缺日期也认", "缺标题也认", "日期差也认", "月日写反也认",
		"演员名不全也认", "片商不一致也认", "片商不全也认",
		"每一个单独一个开关",
	} {
		if !strings.Contains(string(html), want) {
			t.Errorf("web/index.html missing weak switch %q", want)
		}
	}
}

// Weak-match examples + test-match entry (user, 2027-01-02:
// 这几个都要举例，第一行资源名、第二行匹配什么；这一页加
// 测试匹配入口并内置几个测试资源名).
func TestWeakExamplesAndMatchTestEntry(t *testing.T) {
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"MR_WEAK_EXAMPLES", "mrExampleHTML(k)",
		"<b>资源名：</b>", "<b>匹配到：</b>",
		"Milfy - Maitland Ward, Phoenix Marie, Brandi Love, Christy Canyon, Serenity Cox",
		"American MILF Episode 5", "日期差9天", "月日写反",
		"Charlie Phoenix And Rachael Cavalli", "RickysResort 26 09 10 Roxie Sinner Episode",
		"[Bellesa] Sky Pierce Episode 211 (26.10.23)",
		"测试匹配", "MR_TEST_SAMPLES", "mrRunMatchTest",
		"/api/matchrules/test", "只测试，不保存资源、不进「最近」",
		"Slayed 25 04 29 Angel Youngs And Hazel Heart",
		// 资源名和匹配场景按字段分色、缺的红字，全局同字段同色
		// (2027-01-02)：片商橙/日期蓝/演员粉/片名绿，同资源名分色
		"mrDiffPair", "mrLegendHTML", "mrmiss", "缺的/不同的红字",
		"全局同字段同色", "fld-site", "fld-date", "fld-perf", "fld-title",
		"hl-site", "hl-date", "hl-perf", "hl-title",
	} {
		if !strings.Contains(string(html), want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
	main, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(main), `path == "/api/matchrules/test"`) {
		t.Error("main.go missing match test endpoint")
	}
	// Empty name is answered locally, no TPDB lookup.
	if got := testMatchResourceName("  "); got["matched"] != false ||
		got["reason"] != "先填资源名" {
		t.Errorf("empty test name = %+v", got)
	}
}

// 测试匹配要说明到第几条规则匹配成功 (user, 2027-01-02):
// combination hits are numbered as listed on the settings
// page, weak exceptions by their 例外和辅助规则 order.
func TestMatchTestNamesHitRuleNumber(t *testing.T) {
	if _, _, idx := evalMatchRulesAt(defaultMatchRules(),
		matchSignals{Site: true, Date: true}, false); idx != 3 {
		t.Fatalf("site+date hit idx=%d, want 3 （第4条）", idx)
	}
	slayed := Scene{Site: "Slayed", Date: "2025-04-29",
		Title:      "All-Natural Babe Angel Youngs Devours Hazel Hearts Tasty Pussy",
		Performers: []string{"Angel Youngs", "Hazel Heart"}}
	if got := explainMatchedRule(slayed,
		"Slayed 25 04 29 Angel Youngs And Hazel Heart", ""); !strings.Contains(got,
		"第3条组合规则「片商+日期+全部演员」匹配成功") {
		t.Errorf("slayed rule = %q", got)
	}
	lauren := Scene{Site: "MILFY", Date: "2023-05-31",
		Title:      "Anal Obsessed Housewife Has A Taste For BBC",
		Performers: []string{"Lauren Phillips", "Isiah Maxwell"}}
	if got := explainMatchedRule(lauren,
		"Milfy.23.05.22.Lauren.Phillips.Anal.Obsessed.Housewife.Has.A.Taste.For.BBC",
		"日期差9天"); !strings.Contains(got, "弱匹配第4条「日期差也认」匹配成功") {
		t.Errorf("date-diff rule = %q", got)
	}
	milf := Scene{Site: "MILFY", Date: "2024-09-18",
		Title: "American MILF Episode 5",
		Performers: []string{"Maiitland Ward", "Phoenix Marie", "Brandi Love",
			"Christy Canyon", "Serenity Cox", "Jason Luv"}}
	got := explainMatchedRule(milf,
		"Milfy - Maitland Ward, Phoenix Marie, Brandi Love, Christy Canyon, Serenity Cox",
		"缺日期、缺标题、演员名不全")
	for _, want := range []string{
		"弱匹配第1条「片商+全部演员只有一部也认」",
		"弱匹配第2条「缺日期也认」",
		"弱匹配第3条「缺标题也认」",
		"弱匹配第6条「演员名不全也认」",
		"匹配成功",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("unique-cast rule = %q, missing %q", got, want)
		}
	}
	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<b>命中规则：</b>", "r.rule",
		"结果会写明到第几条规则匹配成功"} {
		if !strings.Contains(string(html), want) {
			t.Errorf("web/index.html missing %q", want)
		}
	}
}
