package main

// Home rows above the scenes toolbar: one row of performers
// (round avatar + name), one row of sites (logo block only).
// TPDB's API has no homepage "top performers / trending sites"
// list (orderBy has no rating/trending, GraphQL has no ranking
// fields, /home is 404) and theporndb.net homepage is a JS shell
// whose HTML carries no data, so the default rows are seeded
// with the names at the top of the TPDB homepage (2026-12-31
// screenshot) and resolved through the API by name (id + avatar /
// logo), cached in settings for 24h. A custom list saved from
// the row's settings button overrides the default per row.

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

type homeRowItem struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	Image string `json:"image,omitempty"`
	Slug  string `json:"slug,omitempty"`
}

type homeRows struct {
	Performers     []homeRowItem `json:"performers"`
	Sites          []homeRowItem `json:"sites"`
	ShowPerformers bool          `json:"show_performers"`
	ShowSites      bool          `json:"show_sites"`
	Custom         bool          `json:"custom"`
	PerfCustom     bool          `json:"perf_custom,omitempty"`
	SiteCustom     bool          `json:"site_custom,omitempty"`
}

// 16 performers so the row fills a desktop-width line (and
// scrolls for the rest) instead of stopping halfway; the first
// five are the TPDB homepage top row from the 2026-12-31
// screenshot, the rest are well-known names verified to resolve
// exactly with a face image through the API.
var homeSeedPerformers = []string{
	"Amber Faye", "Lula Stocch", "Mia Melano", "Giselle Rivera",
	"Valentina Nappi", "Angela White", "Riley Reid", "Mia Malkova",
	"Abella Danger", "Adriana Chechik", "Lana Rhoades",
	"Violet Myers", "Emily Willis", "Sky Bri", "Blake Blossom",
	"Elsa Jean",
}

var homeSeedSites = []string{
	"TagTeamPOV", "STASYQ", "X-Art", "MrLuckyPOV", "Hunt4K",
	"DickDrainers", "MrLuckyVIP", "BangVan", "PlumperPass",
	"MyPervyFamily", "ShareMyBF", "SweetSinner",
}

var homeRowsMu sync.Mutex

// homeRowsWriteMu serialises every read-modify-write of
// home_rows_custom (加入首页 prepend, settings save, reset).
// Without it two devices adding at the same moment both read
// the old list and the later write silently drops the earlier
// add, even though both pages showed ✓ 已加入首页最前.
var homeRowsWriteMu sync.Mutex

// resolveHomeSeed turns one seed name into id+image straight
// from the TPDB list endpoint: performers prefer the face crop
// (round avatar), sites prefer the logo (poster only as
// fallback) — the generic index item prefers poster/full image,
// which is right for browse cards but wrong for these rows.
// Exact name first, then first hit. Unresolved seeds keep the
// name only (the row still renders; clicking falls back to a
// name filter).
func resolveHomeSeed(kind, name string) homeRowItem {
	path := "performers"
	if kind == "site" {
		path = "sites"
	}
	rows, _, _, err := tpdbGETMode(path,
		url.Values{"q": {name}, "per_page": {"20"}}, 8*time.Second, false, "首页行")
	if err != nil || len(rows) == 0 {
		return homeRowItem{Name: name}
	}
	pick := rows[0]
	for _, r := range rows {
		if strings.EqualFold(strField(r, "name"), name) {
			pick = r
			break
		}
	}
	it := homeRowItem{Name: strField(pick, "name"), Slug: strField(pick, "slug")}
	if it.Name == "" {
		it.Name = name
	}
	if kind == "site" {
		it.ID = numID(pick["id"])
		if it.ID == 0 {
			it.ID = numID(pick["_id"])
		}
		it.Image = strField(pick, "logo", "poster", "favicon", "image")
		if it.Image == "" {
			for _, k := range []string{"parent", "network"} {
				if pm, ok := pick[k].(map[string]any); ok {
					if it.Image = strField(pm, "logo", "favicon", "poster"); it.Image != "" {
						break
					}
				}
			}
		}
	} else {
		it.ID = numID(pick["_id"])
		if it.ID == 0 {
			it.ID = numID(pick["id"])
		}
		it.Image = strField(pick, "face", "thumbnail", "image")
	}
	return it
}

type homeRowsCache struct {
	At         int64         `json:"at"`
	Performers []homeRowItem `json:"performers"`
	Sites      []homeRowItem `json:"sites"`
}

// defaultHomeRows returns the seeded rows, resolving through the
// API at most once a day (sooner when the seed list changed
// size) and falling back to the stale cache (or
// bare seed names) when TPDB is unreachable.
func defaultHomeRows() ([]homeRowItem, []homeRowItem) {
	var cache homeRowsCache
	_ = json.Unmarshal([]byte(getSetting("home_rows_cache", "")), &cache)
	if len(cache.Performers) == len(homeSeedPerformers) && len(cache.Sites) == len(homeSeedSites) && time.Since(time.Unix(cache.At, 0)) < 24*time.Hour {
		return cache.Performers, cache.Sites
	}
	homeRowsMu.Lock()
	defer homeRowsMu.Unlock()
	// Re-check under the lock: a concurrent request may have
	// just refreshed the cache.
	_ = json.Unmarshal([]byte(getSetting("home_rows_cache", "")), &cache)
	if len(cache.Performers) == len(homeSeedPerformers) && len(cache.Sites) == len(homeSeedSites) && time.Since(time.Unix(cache.At, 0)) < 24*time.Hour {
		return cache.Performers, cache.Sites
	}
	resolve := func(kind string, seeds []string) []homeRowItem {
		out := make([]homeRowItem, len(seeds))
		var wg sync.WaitGroup
		for i, name := range seeds {
			wg.Add(1)
			go func(i int, name string) {
				defer wg.Done()
				out[i] = resolveHomeSeed(kind, name)
			}(i, name)
		}
		wg.Wait()
		return out
	}
	perfs := resolve("performer", homeSeedPerformers)
	sites := resolve("site", homeSeedSites)
	resolved := 0
	for _, it := range append(append([]homeRowItem{}, perfs...), sites...) {
		if it.ID != 0 {
			resolved++
		}
	}
	if resolved == 0 && len(cache.Performers) > 0 {
		return cache.Performers, cache.Sites // stale beats bare names
	}
	if resolved > 0 {
		b, _ := json.Marshal(homeRowsCache{At: time.Now().Unix(),
			Performers: perfs, Sites: sites})
		setSetting("home_rows_cache", string(b))
		logInfo("首页演员/片商行已按 TPDB 首页名单解析：演员 %d 个、片商 %d 个，缓存 24 小时，走 NAS 流量",
			len(perfs), len(sites))
	}
	return perfs, sites
}

// customHomeRows reads the saved custom rows; nil when none.
func customHomeRows() *homeRows {
	raw := getSetting("home_rows_custom", "")
	if raw == "" {
		return nil
	}
	var hr homeRows
	if json.Unmarshal([]byte(raw), &hr) != nil {
		return nil
	}
	return &hr
}

func effectiveHomeRows() homeRows {
	c := customHomeRows()
	if c == nil {
		perfs, sites := defaultHomeRows()
		return homeRows{Performers: perfs, Sites: sites,
			ShowPerformers: true, ShowSites: true}
	}
	// Per-kind: a kind never customised keeps following the
	// default list instead of a frozen copy.
	out := homeRows{ShowPerformers: c.ShowPerformers, ShowSites: c.ShowSites,
		Custom: true, PerfCustom: c.PerfCustom, SiteCustom: c.SiteCustom,
		Performers: c.Performers, Sites: c.Sites}
	if !c.PerfCustom || !c.SiteCustom {
		perfs, sites := defaultHomeRows()
		if !c.PerfCustom {
			out.Performers = perfs
		}
		if !c.SiteCustom {
			out.Sites = sites
		}
	}
	if out.Performers == nil {
		out.Performers = []homeRowItem{}
	}
	if out.Sites == nil {
		out.Sites = []homeRowItem{}
	}
	return out
}


// prependHomeRow puts item at the very front of list (the most
// recently added performer/site shows first), dropping any older
// copy of the same id/name and capping the row at 40.
func prependHomeRow(list []homeRowItem, item homeRowItem) []homeRowItem {
	out := []homeRowItem{item}
	for _, it := range list {
		if len(out) >= 40 {
			break
		}
		if item.ID != 0 && it.ID == item.ID {
			continue
		}
		if strings.EqualFold(it.Name, item.Name) {
			continue
		}
		out = append(out, it)
	}
	return out
}

func sameHomeRowItem(a, b homeRowItem) bool {
	if a.ID != 0 && b.ID != 0 && a.ID == b.ID {
		return true
	}
	return strings.EqualFold(a.Name, b.Name)
}

func containsHomeRow(list []homeRowItem, item homeRowItem) bool {
	for _, it := range list {
		if sameHomeRowItem(it, item) {
			return true
		}
	}
	return false
}

// mergeHomeRowSave three-way merges a settings-modal save:
// base is the list the modal opened with, submitted is what the
// user saved, current is what the NAS holds now. An item added
// on another device while the modal was open (in current, in
// neither base nor submitted — the user never saw it, so they
// cannot have meant to remove it) stays, at the front in its
// current order, so a stale modal save cannot silently undo a
// 加入首页 that already showed ✓ on the other device. The
// user's own reorder/removal/addition in the modal still
// applies, and an item another device removed meanwhile (in
// base and submitted, gone from current) is not resurrected.
func mergeHomeRowSave(current, base, submitted []homeRowItem) []homeRowItem {
	out := []homeRowItem{}
	for _, it := range current {
		if !containsHomeRow(base, it) && !containsHomeRow(submitted, it) &&
			!containsHomeRow(out, it) {
			out = append(out, it)
		}
	}
	for _, it := range submitted {
		if containsHomeRow(base, it) && !containsHomeRow(current, it) {
			continue
		}
		if !containsHomeRow(out, it) {
			out = append(out, it)
		}
	}
	if len(out) > 40 {
		out = out[:40]
	}
	return out
}

func handleHomeRows(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		var in struct {
			Reset          bool           `json:"reset"`
			Performers     *[]homeRowItem `json:"performers"`
			Sites          *[]homeRowItem `json:"sites"`
			ShowPerformers *bool          `json:"show_performers"`
			ShowSites      *bool          `json:"show_sites"`
			// Add is the detail-page "加入首页" button: prepend one
			// performer/site to its home row, most recent first.
			// Merged here on the NAS against the effective list so
			// a stale page on another device cannot overwrite the
			// order, and adding to one row does not freeze the
			// other row's default list.
			Add *struct {
				Kind string      `json:"kind"`
				Item homeRowItem `json:"item"`
			} `json:"add"`
			// Base* is the list/show flag the settings modal opened
			// with, so a save can tell "user removed this" apart
			// from "another device added this while the modal was
			// open" (see mergeHomeRowSave). Absent (old cached
			// page) keeps the plain replace behaviour.
			BasePerformers     *[]homeRowItem `json:"base_performers"`
			BaseSites          *[]homeRowItem `json:"base_sites"`
			BaseShowPerformers *bool          `json:"base_show_performers"`
			BaseShowSites      *bool          `json:"base_show_sites"`
		}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&in); err != nil {
			sendErr(w, err)
			return
		}
		homeRowsWriteMu.Lock()
		defer homeRowsWriteMu.Unlock()
		if in.Add != nil && (in.Add.Kind == "performer" || in.Add.Kind == "site") &&
			strings.TrimSpace(in.Add.Item.Name) != "" {
			item := in.Add.Item
			item.Name = strings.TrimSpace(item.Name)
			eff := effectiveHomeRows()
			hr := homeRows{ShowPerformers: true, ShowSites: true}
			if c := customHomeRows(); c != nil {
				hr = *c
			}
			hr.Custom = false
			if in.Add.Kind == "performer" {
				hr.Performers = prependHomeRow(eff.Performers, item)
				hr.PerfCustom = true
				hr.ShowPerformers = true
			} else {
				hr.Sites = prependHomeRow(eff.Sites, item)
				hr.SiteCustom = true
				hr.ShowSites = true
			}
			b, _ := json.Marshal(hr)
			setSetting("home_rows_custom", string(b))
			logInfo("已把%s「%s」加入首页%s行最前面（最后添加的排最前），其他设备几秒内同步",
				map[string]string{"performer": "演员", "site": "片商"}[in.Add.Kind], item.Name,
				map[string]string{"performer": "演员", "site": "片商"}[in.Add.Kind])
		} else if in.Reset {
			setSetting("home_rows_custom", "")
			logInfo("首页演员/片商行已恢复默认（TPDB 首页名单）")
		} else {
			clean := func(items []homeRowItem) []homeRowItem {
				out := []homeRowItem{}
				seen := map[int64]bool{}
				for _, it := range items {
					it.Name = strings.TrimSpace(it.Name)
					if it.Name == "" || len(out) >= 40 {
						continue
					}
					if it.ID != 0 && seen[it.ID] {
						continue
					}
					seen[it.ID] = true
					out = append(out, it)
				}
				return out
			}
			// Per-kind merge: saving one row must not freeze the
			// other row's default list into the custom copy.
			hr := homeRows{ShowPerformers: true, ShowSites: true}
			if c := customHomeRows(); c != nil {
				hr = *c
			}
			hr.Custom = false
			// Current effective lists, for the three-way merge
			// against what the modal opened with: an item joined
			// from another device while this modal was open must
			// survive this save (it already showed ✓ over there).
			// Merge only when the row is currently custom: a join
			// marks it custom, so unseen items are real joins.
			// When it is not custom, the effective list is the
			// default seed — either never customised, or another
			// device just hit 恢复默认 while this modal was open —
			// and merging would stuff the whole default list in
			// front of the submitted list and truncate its tail
			// at 40. Plain replace is right there: the user is
			// explicitly saving the list in front of them.
			eff := effectiveHomeRows()
			if in.Performers != nil {
				submitted := clean(*in.Performers)
				if in.BasePerformers != nil && hr.PerfCustom {
					hr.Performers = mergeHomeRowSave(eff.Performers,
						clean(*in.BasePerformers), submitted)
				} else {
					hr.Performers = submitted
				}
				hr.PerfCustom = true
			}
			if in.Sites != nil {
				submitted := clean(*in.Sites)
				if in.BaseSites != nil && hr.SiteCustom {
					hr.Sites = mergeHomeRowSave(eff.Sites,
						clean(*in.BaseSites), submitted)
				} else {
					hr.Sites = submitted
				}
				hr.SiteCustom = true
			}
			// Show flag: only apply when the user actually toggled
			// it in the modal. Untouched, keep the current value —
			// a 加入首页 on another device may have just un-hidden
			// this row, and the stale checkbox must not re-hide it.
			if in.ShowPerformers != nil &&
				(in.BaseShowPerformers == nil || *in.ShowPerformers != *in.BaseShowPerformers) {
				hr.ShowPerformers = *in.ShowPerformers
			}
			if in.ShowSites != nil &&
				(in.BaseShowSites == nil || *in.ShowSites != *in.BaseShowSites) {
				hr.ShowSites = *in.ShowSites
			}
			b, _ := json.Marshal(hr)
			setSetting("home_rows_custom", string(b))
			logInfo("首页演员/片商行已保存自定义：演员 %d 个（%s）、片商 %d 个（%s）",
				len(hr.Performers), map[bool]string{true: "显示", false: "隐藏"}[hr.ShowPerformers],
				len(hr.Sites), map[bool]string{true: "显示", false: "隐藏"}[hr.ShowSites])
		}
	}
	sendJSON(w, 200, effectiveHomeRows())
}
