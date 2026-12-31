package main

// TPDB mirror browsing: filter-index suggest (sites/performers/tags/
// directors) and browse pages (performers/sites/tags/performer-sites),
// pulled straight from the TPDB API on every request (no cache).

import (
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// IndexItem is one suggest/browse entry. ID is the TPDB numeric id
// (performers and performer-sites use their internal _id).
type IndexItem struct {
	ID         int64  `json:"id"`
	Slug       string `json:"slug,omitempty"`
	ParentSlug string `json:"parent_slug,omitempty"`
	Name       string `json:"name"`
	Image      string `json:"image,omitempty"`
	Sub        string `json:"sub,omitempty"`
	Gender     string `json:"gender,omitempty"`
	ParentID   int64  `json:"parent_id,omitempty"`
	// Logo/Face: home-row custom picker prefers the site logo
	// and performer face crop over the browse-card poster/image.
	Logo string `json:"logo,omitempty"`
	Face string `json:"face,omitempty"`
}

var suggestPaths = map[string]string{
	"site":      "sites",
	"performer": "performers",
	"tag":       "tags",
	"director":  "directors",
}

var browsePaths = map[string]string{
	"performers":      "performers",
	"sites":           "sites",
	"tags":            "tags",
	"performer-sites": "performer-sites",
}

// tpdbGET calls one TPDB list endpoint and returns data rows + meta.
func tpdbGET(path string, params url.Values, timeout time.Duration) ([]map[string]any, int, int, error) {
	return tpdbGETMode(path, params, timeout, true, "")
}

// tpdbGETMode with logSuccess=false is the filter-suggest path:
// typing in a filter box fires a query every few keystrokes, and
// logging every success flooded the ring and pushed real task
// lines out. Suggest failures still log, with the reason. List
// and detail loads keep their success lines.
func tpdbGETMode(path string, params url.Values, timeout time.Duration, logSuccess bool, label string) ([]map[string]any, int, int, error) {
	key := getSetting("tpdb_key", "TPDB_API_KEY")
	if key == "" {
		return nil, 1, 0, fmt.Errorf("未设置 ThePornDB API Key（设置页或 TPDB_API_KEY）")
	}
	var d struct {
		Data []map[string]any `json:"data"`
		Meta struct {
			LastPage int `json:"last_page"`
			Total    int `json:"total"`
		} `json:"meta"`
	}
	start := time.Now()
	hdr, err := tpdbJSON(func() string {
		return "https://api.theporndb.net/" + path + "?" + cacheBust(params).Encode()
	}, key, &d, timeout)
	kindName := map[string]string{"sites": "网站", "performers": "表演者", "tags": "标签", "directors": "导演", "performer-sites": "表演者网站"}[path]
	if kindName == "" {
		kindName = path
	}
	if label != "" {
		kindName = label + "·" + kindName
	}
	if err != nil {
		logWarn("TPDB %s列表读取失败：第 %s 页，每页 %s 条，搜索词《%s》，耗时 %s，原因 %v", kindName, params.Get("page"), params.Get("per_page"), truncate(params.Get("q"), 60), fmtElapsed(time.Since(start)), err)
		return nil, 1, 0, err
	}
	cacheNote := upstreamCacheNote(hdr)
	if cacheNote != "" {
		cacheNote = "，" + cacheNote
	}
	if logSuccess {
		logInfo("TPDB %s列表读取成功：第 %s 页，每页 %s 条，本页 %d 条，总共 %d 条、%d 页，搜索词《%s》，			耗时 %s%s，走 NAS 流量", kindName, params.Get("page"), params.Get("per_page"), len(d.Data), d.Meta.Total, d.Meta.LastPage, truncate(params.Get("q"), 60), fmtElapsed(time.Since(start)), cacheNote)
	}
	last := d.Meta.LastPage
	if last < 1 {
		last = 1
	}
	return d.Data, last, d.Meta.Total, nil
}

func numID(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case string:
		id, _ := strconv.ParseInt(n, 10, 64)
		return id
	}
	return 0
}

func strField(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, _ := m[k].(string); v != "" {
			return v
		}
	}
	return ""
}

func genderOf(m map[string]any) string {
	for _, k := range []string{"extras", "extra"} {
		if ex, ok := m[k].(map[string]any); ok {
			if g, _ := ex["gender"].(string); g != "" {
				return g
			}
		}
	}
	return strField(m, "gender")
}

// normIndexItem maps one TPDB row of the given kind onto IndexItem.
// kind: site|performer|tag|director|performer-site
func normIndexItem(kind string, m map[string]any) IndexItem {
	it := IndexItem{Name: strField(m, "name"), Slug: strField(m, "slug")}
	switch kind {
	case "performer":
		it.ID = numID(m["_id"])
		if it.ID == 0 {
			it.ID = numID(m["id"])
		}
		it.Image = strField(m, "image", "thumbnail", "face")
		it.Face = strField(m, "face", "thumbnail")
		it.Gender = genderOf(m)
		it.Sub = it.Gender
	case "performer-site":
		it.ID = numID(m["_id"])
		if it.ID == 0 {
			it.ID = numID(m["id"])
		}
		it.Image = strField(m, "image", "thumbnail", "face")
		it.Gender = genderOf(m)
		if parent, ok := m["parent"].(map[string]any); ok {
			it.ParentID = numID(parent["_id"])
			it.ParentSlug, _ = parent["slug"].(string)
			it.Sub, _ = parent["name"].(string)
		}
		if it.Sub == "" {
			if sid := numID(m["site_id"]); sid != 0 {
				it.Sub = "site_id " + strconv.FormatInt(sid, 10)
			}
		}
	case "site":
		it.ID = numID(m["id"])
		if it.ID == 0 {
			it.ID = numID(m["_id"])
		}
		it.Image = strField(m, "poster", "logo", "image", "icon", "favicon")
		it.Logo = strField(m, "logo", "favicon")
		if it.Image == "" {
			for _, k := range []string{"parent", "network"} {
				if pm, ok := m[k].(map[string]any); ok {
					if it.Image = strField(pm, "logo", "favicon", "poster"); it.Image != "" {
						break
					}
				}
			}
		}
		it.Sub = strField(m, "short_name", "url")
	default: // tag, director
		it.ID = numID(m["id"])
		if it.ID == 0 {
			it.ID = numID(m["_id"])
		}
	}
	return it
}

// tpdbIndexSearch runs a q search on a suggest endpoint, straight
// against the TPDB API (frontend debounces 300ms).
func tpdbIndexSearch(kind, q string) ([]IndexItem, error) {
	path, ok := suggestPaths[kind]
	if !ok {
		return nil, fmt.Errorf("未知索引类型 %s", kind)
	}
	q = strings.TrimSpace(q)
	if q == "" {
		return []IndexItem{}, nil
	}
	rows, _, _, err := tpdbGETMode(path, url.Values{"q": {q}, "per_page": {"20"}}, 8*time.Second, false, "筛选联想")
	if err != nil {
		return nil, err
	}
	items := []IndexItem{}
	for _, r := range rows {
		if it := normIndexItem(kind, r); it.Name != "" {
			items = append(items, it)
		}
	}
	return items, nil
}

// resolveEntityNames turns typed entity names (no id selected) into TPDB
// ids via exact-match index search, so "Vixen" typed by hand filters the
// same as picking it from the dropdown. Unresolved names stay name-only
// and fall back to local matching in Filters.match.
func resolveEntityNames(f *Filters) {
	resolve := func(kind, name string, id *int64) {
		if *id != 0 || strings.TrimSpace(name) == "" {
			return
		}
		items, err := tpdbIndexSearch(kind, name)
		if err != nil {
			logWarn("筛选名字解析失败：类型 %s，名字《%s》，原因 %v；这一项先按名字本地匹配，筛选结果可能不完整", map[string]string{"site": "网站", "performer": "表演者", "tag": "标签", "director": "导演"}[kind], name, err)
			return
		}
		for _, it := range items {
			if strings.EqualFold(it.Name, strings.TrimSpace(name)) && it.ID != 0 {
				*id = it.ID
				return
			}
		}
		if len(items) > 0 && items[0].ID != 0 &&
			(f.SearchType == kind || (kind == "site" && f.SearchType == "site")) {
			*id = items[0].ID
		}
	}
	// Search box with type Performer/Site/Tag: resolve the typed name
	// into the entity filter (exact match, else first index hit).
	if f.Q != "" {
		switch f.SearchType {
		case "performer":
			if f.Performer == "" {
				f.Performer = f.Q
			}
		case "site":
			if f.Site == "" {
				f.Site = f.Q
			}
		case "tag":
			if f.Tag == "" {
				f.Tag = f.Q
			}
		}
	}
	// The four name resolves are independent TPDB round
	// trips; run them in parallel instead of one after another.
	var wg sync.WaitGroup
	for _, job := range []struct {
		kind, name string
		id         *int64
	}{
		{"site", f.Site, &f.SiteID},
		{"performer", f.Performer, &f.PerformerID},
		{"tag", f.Tag, &f.TagID},
		{"director", f.Director, &f.DirectorID},
	} {
		wg.Add(1)
		go func(kind, name string, id *int64) {
			defer wg.Done()
			resolve(kind, name, id)
		}(job.kind, job.name, job.id)
	}
	wg.Wait()
}

// ---------- browse pages ----------
type browseResult struct {
	Items     []IndexItem `json:"items"`
	LastPage  int         `json:"last_page"`
	Total     int         `json:"total"`
	Page      int         `json:"page"`
	PerPage   int         `json:"per_page"`
	Warning   string      `json:"warning,omitempty"`
	FetchedAt string      `json:"fetched_at"`
}

func fetchBrowse(kind string, page, perPage int, q, gender, letter, sort string) (browseResult, error) {
	path, ok := browsePaths[kind]
	if !ok {
		return browseResult{}, fmt.Errorf("未知浏览类型 %s", kind)
	}
	perPage = normalizePerPage(perPage)
	singular := strings.TrimSuffix(kind, "s") // performers->performer, sites->site, tags->tag
	if kind == "performer-sites" {
		singular = "performer-site"
	}
	// Stitch upstream pages of 25 (TPDB max) into one 25/50/100 page;
	// q/gender/letter/sort params are identical for every chunk and
	// tpdbGET cache-busts each request.
	key := func(it IndexItem) string {
		if it.ID != 0 {
			return kind + ":" + strconv.FormatInt(it.ID, 10)
		}
		return kind + ":" + it.Slug + "|" + it.Name
	}
	items, last, total, warning, err := stitchPages(page, perPage, key,
		func(up, upp int) ([]IndexItem, int, string, error) {
			params := url.Values{"page": {strconv.Itoa(up)}, "per_page": {strconv.Itoa(upp)}}
			if strings.TrimSpace(q) != "" {
				params.Set("q", strings.TrimSpace(q))
			}
			if sort != "" {
				params.Set("orderBy", sort)
			}
			if kind == "performers" {
				if gender != "" {
					params.Set("gender", gender) // FEMALE / MALE / ... enum
				}
				if letter != "" {
					params.Set("letter", letter)
				}
			}
			rows, _, tot, err := tpdbGET(path, params, 8*time.Second)
			if err != nil {
				return nil, 0, "", err
			}
			out := []IndexItem{}
			for _, r := range rows {
				if it := normIndexItem(singular, r); it.Name != "" {
					out = append(out, it)
				}
			}
			return out, tot, "", nil
		})
	if err != nil {
		return browseResult{}, err
	}
	if items == nil {
		items = []IndexItem{}
	}
	return browseResult{Items: items, LastPage: last, Total: total, Page: page,
		PerPage: perPage, Warning: warning, FetchedAt: time.Now().Format("15:04:05")}, nil
}

// browsePage pulls one browse page straight from TPDB (no cache),
// stitching upstream 25-item pages for 50/100 page sizes.
func browsePage(kind string, page, perPage int, q, gender, letter, sort string) (browseResult, error) {
	return fetchBrowse(kind, page, perPage, q, gender, letter, sort)
}

// ---------- performer detail page (/performers/<slug>) ----------
type SitePerformerRef struct {
	Name   string `json:"name"`
	Slug   string `json:"slug,omitempty"`
	SiteID int64  `json:"site_id,omitempty"`
	Image  string `json:"image,omitempty"`
}

type PerformerDetail struct {
	ID             int64              `json:"id"` // internal _id, for performer_id scene filter
	UUID           string             `json:"uuid,omitempty"`
	Slug           string             `json:"slug"`
	Name           string             `json:"name"`
	FullName       string             `json:"full_name,omitempty"`
	Disambiguation string             `json:"disambiguation,omitempty"`
	Bio            string             `json:"bio,omitempty"`
	Rating         float64            `json:"rating,omitempty"`
	Image          string             `json:"image,omitempty"`
	Face           string             `json:"face,omitempty"`
	Aliases        []string           `json:"aliases"`
	Extras         map[string]any     `json:"extras"`
	SitePerformers []SitePerformerRef `json:"site_performers"`
}

// performerDetail pulls GET /performers/<slug> straight from TPDB
// (falls back to treating the value as an id, same endpoint).
func performerDetail(slug string) (PerformerDetail, error) {
	key := getSetting("tpdb_key", "TPDB_API_KEY")
	if key == "" {
		return PerformerDetail{}, fmt.Errorf("未设置 ThePornDB API Key（设置页或 TPDB_API_KEY）")
	}
	var d struct {
		Data map[string]any `json:"data"`
	}
	start := time.Now()
	_, err := tpdbJSON(func() string {
		return "https://api.theporndb.net/performers/" + url.PathEscape(slug) + "?" + cacheBust(url.Values{}).Encode()
	}, key, &d, 8*time.Second)
	if err != nil {
		logWarn("TPDB 表演者详情读取失败：%s，耗时 %s，原因 %v", slug, fmtElapsed(time.Since(start)), err)
		return PerformerDetail{}, fmt.Errorf("ThePornDB 演员请求失败: %w", err)
	}
	if d.Data == nil {
		logWarn("TPDB 表演者详情没找到：%s，耗时 %s；链接里的表演者编号可能已失效", slug, fmtElapsed(time.Since(start)))
		return PerformerDetail{}, fmt.Errorf("找不到该演员")
	}
	pd := normPerformerDetail(d.Data)
	logInfo("TPDB 表演者详情读取成功：%s，别名 %d 个，关联网站表演者 %d 个，耗时 %s，走 NAS 流量", pd.Name, len(pd.Aliases), len(pd.SitePerformers), fmtElapsed(time.Since(start)))
	return pd, nil
}

func normPerformerDetail(m map[string]any) PerformerDetail {
	pd := PerformerDetail{
		ID: numID(m["_id"]), Slug: strField(m, "slug"), Name: strField(m, "name"),
		FullName: strField(m, "full_name"), Disambiguation: strField(m, "disambiguation"),
		Bio: strField(m, "bio"), Image: strField(m, "image", "thumbnail"),
		Face: strField(m, "face"), Aliases: []string{}, Extras: map[string]any{},
		SitePerformers: []SitePerformerRef{},
	}
	if u, ok := m["id"].(string); ok {
		pd.UUID = u
	}
	if pd.ID == 0 {
		pd.ID = numID(m["id"])
	}
	if r, ok := m["rating"].(float64); ok {
		pd.Rating = r
	}
	for _, a := range anyList(m["aliases"]) {
		if v, ok := a.(string); ok && v != "" {
			pd.Aliases = append(pd.Aliases, v)
		}
	}
	for _, k := range []string{"extras", "extra"} {
		if ex, ok := m[k].(map[string]any); ok {
			for ek, ev := range ex {
				if ev != nil && ev != "" {
					pd.Extras[ek] = ev
				}
			}
		}
	}
	for _, sp := range anyList(m["site_performers"]) {
		sm, ok := sp.(map[string]any)
		if !ok {
			continue
		}
		ref := SitePerformerRef{Name: strField(sm, "name"), Slug: strField(sm, "slug"),
			SiteID: numID(sm["site_id"]), Image: strField(sm, "image", "thumbnail", "face")}
		if ref.Name != "" {
			pd.SitePerformers = append(pd.SitePerformers, ref)
		}
	}
	return pd
}
