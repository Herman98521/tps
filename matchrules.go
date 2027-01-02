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
// 标题 / 番号. Every non-empty combination of the five tags is
// generated automatically (31 combinations) and sorted by tag
// count, then by tag strength. The defaults keep the user's
// agreed 12-rule priority enabled in his order; the remaining
// combinations are listed disabled so he can switch any of them
// on. He can drag rules into his own order, toggle each rule,
// switch a rule between 认 (a hit means match) and 只找候选
// (candidate retrieval only, never a match by itself), add his
// own combination from the tag picker, and restore defaults.
// The saved order is the priority order verifyMatch walks.

var matchTagOrder = []string{"site", "date", "performers", "title", "code"}

var matchTagLabels = map[string]string{
	"site": "片商", "date": "日期", "performers": "全部演员",
	"title": "标题", "code": "番号",
}

type matchComboRule struct {
	Tags    []string `json:"tags"`
	Enabled bool     `json:"enabled"`
	// Mode "" = a hit matches; "candidate" = only finds
	// candidates, date/title must still pin the scene down
	// (片商+全部演员 by default).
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
	return cfg
}

// allTagCombos generates every non-empty combination of the
// identity tags, sorted the automatic way: more tags first,
// then by tag strength （片商 > 日期 > 全部演员 > 标题 > 番号）.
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

// defaultMatchRules: the user's 12 agreed combinations enabled
// in his priority order (2027-01-02), then every remaining
// auto-generated combination disabled in automatic sort order.
func defaultMatchRules() matchRuleConfig {
	agreed := []matchComboRule{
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
		{Tags: []string{"site", "performers"}, Enabled: true, Mode: "candidate"},
		{Tags: []string{"performers", "date"}, Enabled: true},
	}
	seen := map[string]bool{}
	rules := []matchComboRule{}
	for _, r := range agreed {
		seen[comboKey(r.Tags)] = true
		rules = append(rules, r)
	}
	for _, tags := range allTagCombos() {
		if seen[comboKey(tags)] {
			continue
		}
		rules = append(rules, matchComboRule{Tags: tags, Enabled: false})
	}
	return cloneWeakSwitches(matchRuleConfig{Rules: rules, SwappedDate: true, Aux: true})
}

// normalizeMatchRules validates a saved/posted config: known
// tags only, canonical tag order inside a rule, duplicate
// combinations dropped (first wins, it has the higher
// priority), unknown modes treated as 认.
func normalizeMatchRules(cfg matchRuleConfig) matchRuleConfig {
	out := cloneWeakSwitches(matchRuleConfig{
		MissingDate: cfg.MissingDate, MissingTitle: cfg.MissingTitle,
		DateDiff: cfg.DateDiff, PerformerIncomplete: cfg.PerformerIncomplete,
		SiteMismatch: cfg.SiteMismatch, SiteIncomplete: cfg.SiteIncomplete,
		SwappedDate: cfg.SwappedDate, Aux: cfg.Aux,
	})
	seen := map[string]bool{}
	for _, r := range cfg.Rules {
		set := map[string]bool{}
		for _, t := range r.Tags {
			if _, ok := matchTagLabels[t]; ok {
				set[t] = true
			}
		}
		if len(set) == 0 {
			continue
		}
		tags := []string{}
		for _, t := range matchTagOrder {
			if set[t] {
				tags = append(tags, t)
			}
		}
		key := comboKey(tags)
		if seen[key] {
			continue
		}
		seen[key] = true
		mode := ""
		if r.Mode == "candidate" {
			mode = "candidate"
		}
		out.Rules = append(out.Rules, matchComboRule{Tags: tags, Enabled: r.Enabled, Mode: mode})
	}
	if len(out.Rules) == 0 {
		return defaultMatchRules()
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
	Site, Date, Performers, TitleExact, TitleHalf, Code bool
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
	case "code":
		return s.Code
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
	for _, r := range cfg.Rules {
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
			return true, r.Tags
		}
	}
	return false, nil
}
