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
	if len(combos) != 31 {
		t.Fatalf("allTagCombos = %d, want 31 (5 tags, non-empty)", len(combos))
	}
	if comboKey(combos[0]) != "site+date+performers+title+code" {
		t.Errorf("first combo = %s, want all five tags", comboKey(combos[0]))
	}
	for i := 1; i < len(combos); i++ {
		if len(combos[i]) > len(combos[i-1]) {
			t.Fatalf("combos not sorted by tag count at %d: %v after %v", i, combos[i], combos[i-1])
		}
	}
	cfg := defaultMatchRules()
	if len(cfg.Rules) != 31 {
		t.Fatalf("default rules = %d, want all 31 listed", len(cfg.Rules))
	}
	// His agreed 12 first, in his order; 11th is candidate-only.
	wantFirst := []string{
		"site+date+performers+title", "site+date+title",
		"site+date+performers", "site+date", "title",
		"site+performers+title", "date+performers+title",
		"site+title", "date+title", "performers+title",
		"site+performers", "date+performers",
	}
	for i, want := range wantFirst {
		r := cfg.Rules[i]
		if comboKey(r.Tags) != want || !r.Enabled {
			t.Errorf("default rule %d = %s enabled=%v, want %s enabled", i+1, comboKey(r.Tags), r.Enabled, want)
		}
	}
	if cfg.Rules[10].Mode != "candidate" {
		t.Errorf("片商+全部演员 mode = %q, want candidate （只找候选）", cfg.Rules[10].Mode)
	}
	for _, r := range cfg.Rules[12:] {
		if r.Enabled {
			t.Errorf("auto combo %s enabled by default, want disabled", comboKey(r.Tags))
		}
	}
	if !cfg.SwappedDate || !cfg.Aux {
		t.Errorf("default exceptions swapped=%v aux=%v, want both on", cfg.SwappedDate, cfg.Aux)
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
		{"code alone never", matchSignals{Code: true}, false, false},
		{"site+performers candidate only", matchSignals{Site: true, Performers: true}, false, false},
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
	// Custom rule: enabling 番号+日期 makes it match; disabling
	// 片商+日期 removes that path.
	custom := normalizeMatchRules(matchRuleConfig{Rules: []matchComboRule{
		{Tags: []string{"code", "date"}, Enabled: true},
		{Tags: []string{"site", "date"}, Enabled: false},
		{Tags: []string{"date", "code"}, Enabled: true}, // duplicate, dropped
		{Tags: []string{"bogus"}, Enabled: true},         // unknown tag, dropped
	}})
	if len(custom.Rules) != 2 || comboKey(custom.Rules[0].Tags) != "date+code" {
		t.Fatalf("custom rules = %+v, want [date+code site+date]", custom.Rules)
	}
	if strong, _ := evalMatchRules(custom, matchSignals{Code: true, Date: true}, false); !strong {
		t.Error("custom 番号+日期 enabled but did not match")
	}
	if strong, _ := evalMatchRules(custom, matchSignals{Site: true, Date: true}, false); strong {
		t.Error("disabled 片商+日期 still matched")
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
