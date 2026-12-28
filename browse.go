package main

// TPDB mirror browsing: filter-index suggest (sites/performers/tags/
// directors) and browse pages (performers/sites/tags/performer-sites),
// all pulled from the TPDB API and cached in Postgres index_cache.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// IndexItem is one suggest/browse entry. ID is the TPDB numeric id
// (performers and performer-sites use their internal _id).
type IndexItem struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Image    string `json:"image,omitempty"`
	Sub      string `json:"sub,omitempty"`
	Gender   string `json:"gender,omitempty"`
	ParentID int64  `json:"parent_id,omitempty"`
}

var suggestPaths = map[string]string{
	"site":      "sites",
	"performer": "performers",
	"tag":       "tags",
	"director":  "directors",
}

var browsePaths = map[string]string{
	"performers":     "performers",
	"sites":          "sites",
	"tags":           "tags",
	"performer-sites": "performer-sites",
}

// tpdbGET calls one TPDB list endpoint and returns data rows + meta.
func tpdbGET(path string, params url.Values, timeout time.Duration) ([]map[string]any, int, int, error) {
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
	err := httpJSONTimeout("GET", "https://api.theporndb.net/"+path+"?"+params.Encode(), nil,
		map[string]string{"Authorization": "Bearer " + key}, &d, timeout)
	if err != nil {
		return nil, 1, 0, err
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
	it := IndexItem{Name: strField(m, "name")}
	switch kind {
	case "performer":
		it.ID = numID(m["_id"])
		if it.ID == 0 {
			it.ID = numID(m["id"])
		}
		it.Image = strField(m, "image", "thumbnail", "face")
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
		it.Sub = strField(m, "short_name", "url")
	default: // tag, director
		it.ID = numID(m["id"])
		if it.ID == 0 {
			it.ID = numID(m["_id"])
		}
	}
	return it
}

// ---------- index_cache (Postgres, permanent for suggest) ----------
func saveIndexCache(k string, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	_, _ = pool.Exec(context.Background(),
		`INSERT INTO index_cache(k,data,created) VALUES($1,$2,$3)
		 ON CONFLICT(k) DO UPDATE SET data=excluded.data, created=excluded.created`,
		k, b, time.Now().Unix())
}

func loadIndexCache(k string, out any) (int64, bool) {
	var b []byte
	var created int64
	err := pool.QueryRow(context.Background(),
		`SELECT data, created FROM index_cache WHERE k=$1`, k).Scan(&b, &created)
	if err != nil {
		return 0, false
	}
	if json.Unmarshal(b, out) != nil {
		return 0, false
	}
	return time.Now().Unix() - created, true
}

// tpdbIndexSearch runs a q search on a suggest endpoint, cached forever
// in index_cache (names/ids do not change).
func tpdbIndexSearch(kind, q string) ([]IndexItem, error) {
	path, ok := suggestPaths[kind]
	if !ok {
		return nil, fmt.Errorf("未知索引类型 %s", kind)
	}
	q = strings.TrimSpace(q)
	if q == "" {
		return []IndexItem{}, nil
	}
	key := "suggest|" + kind + "|" + strings.ToLower(q)
	var cached []IndexItem
	if _, ok := loadIndexCache(key, &cached); ok {
		if cached == nil {
			cached = []IndexItem{}
		}
		return cached, nil
	}
	rows, _, _, err := tpdbGET(path, url.Values{"q": {q}, "per_page": {"20"}}, 10*time.Second)
	if err != nil {
		return nil, err
	}
	items := []IndexItem{}
	for _, r := range rows {
		if it := normIndexItem(kind, r); it.Name != "" {
			items = append(items, it)
		}
	}
	saveIndexCache(key, items)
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
			logWarn("筛选名字解析失败 kind=%s name=%s: %v", kind, name, err)
			return
		}
		for _, it := range items {
			if strings.EqualFold(it.Name, strings.TrimSpace(name)) && it.ID != 0 {
				*id = it.ID
				return
			}
		}
	}
	resolve("site", f.Site, &f.SiteID)
	resolve("performer", f.Performer, &f.PerformerID)
	resolve("tag", f.Tag, &f.TagID)
	resolve("director", f.Director, &f.DirectorID)
}

// ---------- browse pages ----------
type browseResult struct {
	Items    []IndexItem `json:"items"`
	LastPage int         `json:"last_page"`
	Total    int         `json:"total"`
	Page     int         `json:"page"`
	Cached   bool        `json:"cached,omitempty"`
}

func fetchBrowse(kind string, page int, q, gender, letter string) (browseResult, error) {
	path, ok := browsePaths[kind]
	if !ok {
		return browseResult{}, fmt.Errorf("未知浏览类型 %s", kind)
	}
	params := url.Values{"page": {strconv.Itoa(page)}, "per_page": {"20"}}
	if strings.TrimSpace(q) != "" {
		params.Set("q", strings.TrimSpace(q))
	}
	if kind == "performers" {
		if gender != "" {
			params.Set("gender", gender) // FEMALE / MALE / ... enum
		}
		if letter != "" {
			params.Set("letter", letter)
		}
	}
	rows, last, total, err := tpdbGET(path, params, 12*time.Second)
	if err != nil {
		return browseResult{}, err
	}
	singular := strings.TrimSuffix(kind, "s") // performers->performer, sites->site, tags->tag
	if kind == "performer-sites" {
		singular = "performer-site"
	}
	items := []IndexItem{}
	for _, r := range rows {
		if it := normIndexItem(singular, r); it.Name != "" {
			items = append(items, it)
		}
	}
	return browseResult{Items: items, LastPage: last, Total: total, Page: page}, nil
}

// browsePage is cache-first like the scene list: answer from index_cache
// instantly, refresh in the background when older than a minute.
func browsePage(kind string, page int, q, gender, letter string) (browseResult, error) {
	if _, ok := browsePaths[kind]; !ok {
		return browseResult{}, fmt.Errorf("未知浏览类型 %s", kind)
	}
	key := "browse|" + kind + "|" + strconv.Itoa(page) + "|" + strings.ToLower(strings.TrimSpace(q)) + "|" + gender + "|" + letter
	var cached browseResult
	if age, ok := loadIndexCache(key, &cached); ok && len(cached.Items) > 0 {
		if age > 60 {
			refreshMu.Lock()
			if !refreshing[key] {
				refreshing[key] = true
				go func() {
					defer func() {
						refreshMu.Lock()
						delete(refreshing, key)
						refreshMu.Unlock()
					}()
					if res, err := fetchBrowse(kind, page, q, gender, letter); err == nil && len(res.Items) > 0 {
						saveIndexCache(key, res)
					}
				}()
			}
			refreshMu.Unlock()
			cached.Cached = true
		}
		cached.Page = page
		return cached, nil
	}
	res, err := fetchBrowse(kind, page, q, gender, letter)
	if err != nil {
		return browseResult{}, err
	}
	if len(res.Items) > 0 {
		saveIndexCache(key, res)
	}
	return res, nil
}
