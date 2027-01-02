package main

import (
	"encoding/json"
	"sort"
	"strings"
	"sync"
)

// Customizable matching combination rules (user, 2027-01-02:
// 按照标签自动排列组合的方式排序，可以自定义排序和匹配组合规则).
//
// A rule is a combination of identity tags. The tags are the
// fields a TPDB scene is pinned down by: 片商 / 日期 / 全部演员 /
// 标题 (番号 is not a matching field, user 2027-01-02: 去番号
// 字段). Only enabled combinations are kept (删未启用组合):
// the defaults are his agreed 11 combinations in his order;
// combination 11 of the old list, 片商+全部演员, lives in the
// weak-match exceptions instead and does not take part in the
// priority ordering (第11放弱相关不参与排序). He can drag
// rules into his own order, switch a rule between 认 (a hit
// means match) and 只找候选 (candidate retrieval only), add
// his own combination from the tag picker, delete a
// combination, and restore defaults. The saved order is the
// priority order verifyMatch walks.

var matchTagOrder = []string{"site", "date", "performers", "title"}

var matchTagLabels = map[string]string{
	"site": "片商", "date": "日期", "performers": "全部演员",
	"title": "标题",
}

type matchComboRule struct {
	Tags    []string `json:"tags"`
	Enabled bool     `json:"enabled"`
	// Mode "" = a hit matches; "candidate" = only finds
	// candidates, date/title must still pin the scene down.
	Mode string `json:"mode,omitempty"`
}

type matchRuleConfig struct {
	Rules []matchComboRule `json:"rules"`
	// Weak matches each have their own switch (user,
	// 2027-01-02: 日期差、月日写反、演员名不全、片商不全，
	// 每一个单独一个开关). Pointer bools so a config saved
	// before a switch existed (field absent) defaults to on,
	// matching the behaviour it was saved under; only an
	// explicit false turns that weak match off.
	MissingDate         *bool `json:"missing_date,omitempty"`
	MissingTitle        *bool `json:"missing_title,omitempty"`
	DateDiff            *bool `json:"date_diff,omitempty"`
	PerformerIncomplete *bool `json:"performer_incomplete,omitempty"`
	SiteMismatch        *bool `json:"site_mismatch,omitempty"`
	SiteIncomplete      *bool `json:"site_incomplete,omitempty"`
	// SiteCastUnique: old combination 11, 片商+全部演员, as a
	// weak match outside the priority ordering (user,
	// 2027-01-02: 第11片商全部演员只有一部就是他，多部看片名
	// 日期对不上不匹配；第11放弱相关不参与排序). Only one
	// scene under that site with all named performers means
	// it is that scene; several means title/date must pin
	// one down, and if neither fits it does not match.
	SiteCastUnique *bool `json:"site_cast_unique,omitempty"`
	// SwappedDate: 月日写反但片商+标题+演员全对时按写错日期认.
	// Its own switch, separate from 日期差 (early/late/far).
	SwappedDate bool `json:"swapped_date"`
	// Aux: 导演/时长/文件结构等辅助信号帮忙确认.
	Aux bool `json:"aux"`
}

func boolPtr(v bool) *bool { return &v }

// weakOn: absent (old config) means on.
func weakOn(p *bool) bool { return p == nil || *p }

func (c matchRuleConfig) missingDateOn() bool         { return weakOn(c.MissingDate) }
func (c matchRuleConfig) missingTitleOn() bool        { return weakOn(c.MissingTitle) }
func (c matchRuleConfig) dateDiffOn() bool            { return weakOn(c.DateDiff) }
func (c matchRuleConfig) performerIncompleteOn() bool { return weakOn(c.PerformerIncomplete) }
func (c matchRuleConfig) siteMismatchOn() bool        { return weakOn(c.SiteMismatch) }
func (c matchRuleConfig) siteIncompleteOn() bool      { return weakOn(c.SiteIncomplete) }
func (c matchRuleConfig) siteCastUniqueOn() bool      { return weakOn(c.SiteCastUnique) }

// cloneWeakSwitches copies the weak-match switches, filling
// absent ones with explicit true so the settings page and the
// saved JSON always carry every switch.
func cloneWeakSwitches(cfg matchRuleConfig) matchRuleConfig {
	fill := func(p *bool) *bool { return boolPtr(weakOn(p)) }
	cfg.MissingDate = fill(cfg.MissingDate)
	cfg.MissingTitle = fill(cfg.MissingTitle)
	cfg.DateDiff = fill(cfg.DateDiff)
	cfg.PerformerIncomplete = fill(cfg.PerformerIncomplete)
	cfg.SiteMismatch = fill(cfg.SiteMismatch)
	cfg.SiteIncomplete = fill(cfg.SiteIncomplete)
	cfg.SiteCastUnique = fill(cfg.SiteCastUnique)
	return cfg
}

// allTagCombos generates every non-empty combination of the
// identity tags, sorted the automatic way: more tags first,
// then by tag strength （片商 > 日期 > 全部演员 > 标题）.
func allTagCombos() [][]string {
	combos := [][]string{}
	n := len(matchTagOrder)
	for mask := 1; mask < (1 << n); mask++ {
		tags := []string{}
		for i, t := range matchTagOrder {
			if mask&(1<<i) != 0 {
				tags = append(tags, t)
			}
		}
		combos = append(combos, tags)
	}
	sort.SliceStable(combos, func(i, j int) bool {
		if len(combos[i]) != len(combos[j]) {
			return len(combos[i]) > len(combos[j])
		}
		return comboSortKey(combos[i]) < comboSortKey(combos[j])
	})
	return combos
}

func comboSortKey(tags []string) string {
	// Earlier (stronger) tags sort first: invert presence so a
	// combo holding 片商 sorts before one without it.
	var b strings.Builder
	set := map[string]bool{}
	for _, t := range tags {
		set[t] = true
	}
	for _, t := range matchTagOrder {
		if set[t] {
			b.WriteByte('0')
		} else {
			b.WriteByte('1')
		}
	}
	return b.String()
}

func comboKey(tags []string) string {
	set := map[string]bool{}
	for _, t := range tags {
		set[t] = true
	}
	parts := []string{}
	for _, t := range matchTagOrder {
		if set[t] {
			parts = append(parts, t)
		}
	}
	return strings.Join(parts, "+")
}

// defaultMatchRules: the user's 11 agreed combinations in his
// priority order (2027-01-02). Disabled combinations are not
// listed at all, and old combination 11 （片商+全部演员） is the
// SiteCastUnique weak match, outside this ordering.
func defaultMatchRules() matchRuleConfig {
	rules := []matchComboRule{
		{Tags: []string{"site", "date", "performers", "title"}, Enabled: true},
		{Tags: []string{"site", "date", "title"}, Enabled: true},
		{Tags: []string{"site", "date", "performers"}, Enabled: true},
		{Tags: []string{"site", "date"}, Enabled: true},
		{Tags: []string{"title"}, Enabled: true},
		{Tags: []string{"site", "performers", "title"}, Enabled: true},
		{Tags: []string{"date", "performers", "title"}, Enabled: true},
		{Tags: []string{"site", "title"}, Enabled: true},
		{Tags: []string{"date", "title"}, Enabled: true},
		{Tags: []string{"performers", "title"}, Enabled: true},
		{Tags: []string{"performers", "date"}, Enabled: true},
	}
	return cloneWeakSwitches(matchRuleConfig{Rules: rules, SwappedDate: true, Aux: true})
}

// normalizeMatchRules validates a saved/posted config: known
// tags only （番号 combinations are dropped whole), canonical
// tag order inside a rule, duplicate combinations dropped
// (first wins, it has the higher priority), unknown modes
// treated as 认. Disabled combinations are deleted, not kept
// (user, 2027-01-02: 删未启用组合）, and 片商+全部演员 leaves
// the ordering for the SiteCastUnique weak switch: an old
// config's enabled candidate rule migrates to switch on, a
// disabled or deleted one to switch off.
func normalizeMatchRules(cfg matchRuleConfig) matchRuleConfig {
	siteCast := cfg.SiteCastUnique
	if siteCast == nil {
		// Old config: the switch state is whatever the old
		// combination 11 said; absent means he deleted it.
		siteCast = boolPtr(false)
		for _, r := range cfg.Rules {
			if comboKey(r.Tags) == "site+performers" {
				siteCast = boolPtr(r.Enabled)
			}
		}
	}
	out := cloneWeakSwitches(matchRuleConfig{
		MissingDate: cfg.MissingDate, MissingTitle: cfg.MissingTitle,
		DateDiff: cfg.DateDiff, PerformerIncomplete: cfg.PerformerIncomplete,
		SiteMismatch: cfg.SiteMismatch, SiteIncomplete: cfg.SiteIncomplete,
		SiteCastUnique: siteCast,
		SwappedDate:    cfg.SwappedDate, Aux: cfg.Aux,
	})
	seen := map[string]bool{}
	for _, r := range cfg.Rules {
		if !r.Enabled {
			continue // 删未启用组合
		}
		set := map[string]bool{}
		hasCode := false
		for _, t := range r.Tags {
			if t == "code" {
				hasCode = true // 去番号字段
			}
			if _, ok := matchTagLabels[t]; ok {
				set[t] = true
			}
		}
		if hasCode || len(set) == 0 {
			continue
		}
		tags := []string{}
		for _, t := range matchTagOrder {
			if set[t] {
				tags = append(tags, t)
			}
		}
		key := comboKey(tags)
		if key == "site+performers" {
			continue // weak exception now, not in the ordering
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		mode := ""
		if r.Mode == "candidate" {
			mode = "candidate"
		}
		out.Rules = append(out.Rules, matchComboRule{Tags: tags, Enabled: true, Mode: mode})
	}
	if len(out.Rules) == 0 {
		def := defaultMatchRules()
		def.MissingDate, def.MissingTitle = out.MissingDate, out.MissingTitle
		def.DateDiff, def.PerformerIncomplete = out.DateDiff, out.PerformerIncomplete
		def.SiteMismatch, def.SiteIncomplete = out.SiteMismatch, out.SiteIncomplete
		def.SiteCastUnique = out.SiteCastUnique
		def.SwappedDate, def.Aux = out.SwappedDate, out.Aux
		return def
	}
	return out
}

var (
	matchRulesMu    sync.Mutex
	matchRulesRaw   string
	matchRulesCache matchRuleConfig
	matchRulesValid bool
)

// loadMatchRules reads the saved config from the settings
// table; nothing saved (or unreadable) means the defaults.
// Parsed config is cached against the raw setting value so
// verifyMatch does not re-parse JSON per resource.
func loadMatchRules() matchRuleConfig {
	raw := getSetting("match_rules", "")
	matchRulesMu.Lock()
	defer matchRulesMu.Unlock()
	if matchRulesValid && raw == matchRulesRaw {
		return matchRulesCache
	}
	cfg := defaultMatchRules()
	if strings.TrimSpace(raw) != "" {
		var parsed matchRuleConfig
		if err := json.Unmarshal([]byte(raw), &parsed); err == nil {
			cfg = normalizeMatchRules(parsed)
		}
	}
	matchRulesRaw, matchRulesCache, matchRulesValid = raw, cfg, true
	return cfg
}

func saveMatchRules(cfg matchRuleConfig) matchRuleConfig {
	cfg = normalizeMatchRules(cfg)
	b, _ := json.Marshal(cfg)
	setSetting("match_rules", string(b))
	matchRulesMu.Lock()
	matchRulesRaw, matchRulesCache, matchRulesValid = string(b), cfg, true
	matchRulesMu.Unlock()
	return cfg
}

// matchSignals are the per-tag facts verifyMatch extracts from
// a resource name against one scene.
type matchSignals struct {
	Site, Date, Performers, TitleExact, TitleHalf bool
}

func (s matchSignals) tagOK(tag string, comboHasPerformers bool) bool {
	switch tag {
	case "site":
		return s.Site
	case "date":
		return s.Date
	case "performers":
		return s.Performers
	case "title":
		// 演员+标题：标题关键词对上一大半（>=50%）就算标题
		// 对上，演员已经把人定死了；没有演员的组合里标题
		// 必须完全对上。
		if comboHasPerformers {
			return s.TitleExact || s.TitleHalf
		}
		return s.TitleExact
	}
	return false
}

// evalMatchRules walks the enabled rules in priority order and
// reports the first combination that hits. candidateOnly rules
// never match. When conflict is set (the name's structured
// site/performer segment contradicts this scene, e.g. another
// performer's same-title scene), combinations that lean on the
// title without performers or site+date corroboration do not
// count — 片商+标题 must not挂 Stefania's resource onto the
// Helina Dream scene of the same title.
func evalMatchRules(cfg matchRuleConfig, sig matchSignals, conflict bool) (strong bool, hit []string) {
	strong, hit, _ = evalMatchRulesAt(cfg, sig, conflict)
	return strong, hit
}

// evalMatchRulesAt also reports the hit rule's position in
// cfg.Rules, which is the number shown on the settings page
// （第几条规则）, so 测试匹配 can name the rule that matched
// (user, 2027-01-02: 测试匹配要说明到第几条规则匹配成功).
func evalMatchRulesAt(cfg matchRuleConfig, sig matchSignals, conflict bool) (strong bool, hit []string, hitIdx int) {
	for i, r := range cfg.Rules {
		if !r.Enabled || r.Mode == "candidate" {
			continue
		}
		hasPerf, hasSite, hasDate, hasTitle := false, false, false, false
		for _, t := range r.Tags {
			switch t {
			case "performers":
				hasPerf = true
			case "site":
				hasSite = true
			case "date":
				hasDate = true
			case "title":
				hasTitle = true
			}
		}
		if conflict && hasTitle && !hasPerf && !(hasSite && hasDate) {
			continue
		}
		ok := true
		for _, t := range r.Tags {
			if !sig.tagOK(t, hasPerf) {
				ok = false
				break
			}
		}
		if ok {
			return true, r.Tags, i
		}
	}
	return false, nil, -1
}

// comboRuleText names a hit combination by its settings-page
// number: 第3条组合规则「片商+日期+全部演员」匹配成功.
func comboRuleText(idx int, tags []string) string {
	labels := []string{}
	for _, t := range matchTagOrder {
		for _, x := range tags {
			if x == t {
				labels = append(labels, matchTagLabels[t])
			}
		}
	}
	return "第" + itoa(idx+1) + "条组合规则「" + strings.Join(labels, "+") + "」匹配成功"
}

// weakRuleText names the weak-match exception(s) behind a
// matched row label, numbered in the order they are listed
// under 例外和辅助规则 on the settings page.
func weakRuleText(label string) string {
	type weakRule struct {
		no   int
		name string
	}
	seen := map[int]bool{}
	parts := []string{}
	add := func(no int, name string) {
		if seen[no] {
			return
		}
		seen[no] = true
		parts = append(parts, "弱匹配第"+itoa(no)+"条「"+name+"」")
	}
	for _, part := range strings.Split(label, "、") {
		switch {
		case part == "片商+全部演员唯一":
			add(1, "片商+全部演员只有一部也认")
		case part == "缺日期":
			add(2, "缺日期也认")
		case part == "缺标题":
			add(3, "缺标题也认")
		case strings.HasPrefix(part, "日期早"), strings.HasPrefix(part, "日期晚"),
			strings.HasPrefix(part, "日期差"):
			add(4, "日期差也认")
		case part == "月日写反":
			add(5, "月日写反也认")
		case part == "演员名不全":
			add(6, "演员名不全也认")
		case part == "片商不一致":
			add(7, "片商不一致也认")
		case part == "片商不全":
			add(8, "片商不全也认")
		case part == "辅助信号":
			add(9, "辅助信号帮忙确认")
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, "、") + "匹配成功"
}

// explainMatchedRule says which rule matched a test name:
// the numbered combination rule when a strong combination
// hit (plus any weak exception that forgave a defect), or
// the numbered weak-match exception when only that认下 it
// （片商+全部演员唯一 path in matchRSSScene, which
// verifyMatch alone cannot re-prove).
func explainMatchedRule(sc Scene, name, label string) string {
	st, _, explain := verifyMatchDetail(sc, deriveCodes(sc), []string{name, name})
	if st == "ok" && explain != "" {
		// A label part the verdict text does not mention
		// （缺日期/缺标题 from the unique-cast path) still
		// gets its weak rule named.
		missing := []string{}
		for _, part := range strings.Split(label, "、") {
			if part != "" && !strings.Contains(explain, part) &&
				!strings.Contains(explain, strings.TrimSuffix(part, "也认")) {
				missing = append(missing, part)
			}
		}
		if extra := weakRuleText(strings.Join(missing, "、")); extra != "" {
			explain += "；" + extra
		}
		return explain
	}
	// Only the weak unique-cast rule认下 it.
	text := weakRuleText("片商+全部演员唯一")
	if extra := weakRuleText(label); extra != "" {
		// weakRuleText re-adds its own 匹配成功 suffix;
		// merge the rule names under one suffix.
		text = strings.TrimSuffix(text, "匹配成功") + "、" +
			strings.TrimSuffix(extra, "匹配成功") + "匹配成功"
	}
	return text
}

// testMatchResourceName runs one resource name through the
// same candidate lookup and verdict as RSS / redirect matching
// (user, 2027-01-02: 资源匹配逻辑页加测试匹配入口，内置几个
// 用于测试的资源名）. It stores nothing: no resource cache, no
// 最近 entry, no unpack — it only reports what the name would
// match, so the settings page can show 资源名 -> 匹配到哪一部.
func testMatchResourceName(name string) map[string]any {
	name = strings.TrimSpace(name)
	id := guessRSSIdentity(name)
	out := map[string]any{
		"name": name, "matched": false,
		"parsed": map[string]any{
			"site": id.Site, "date": id.Date, "title": id.Title,
		},
	}
	if name == "" {
		out["reason"] = "先填资源名"
		return out
	}
	sc, matched, reason := matchRSSScene(
		rssEntry{Title: name},
		[]Resource{{Name: name, Source: "测试匹配"}},
	)
	if len(matched) == 0 || sc.Slug == "" && sc.Title == "" {
		if reason == "" {
			reason = "没匹配到对应场景"
		}
		out["reason"] = reason
		return out
	}
	out["matched"] = true
	out["label"] = matched[0].DateNote
	out["rule"] = explainMatchedRule(sc, name, matched[0].DateNote)
	out["scene"] = map[string]any{
		"site":       firstNonEmpty(sc.SiteShort, sc.Site),
		"date":       dateOnly(sc.Date),
		"title":      sc.Title,
		"slug":       sc.Slug,
		"performers": sc.Performers,
	}
	return out
}
