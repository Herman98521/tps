package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Scene struct {
	Source        string      `json:"source"`
	ID            string      `json:"id"`
	Slug          string      `json:"slug"`
	Title         string      `json:"title"`
	Date          string      `json:"date"`
	Duration      int         `json:"duration"` // seconds, 0 = unknown
	Poster        string      `json:"poster"`
	Site          string      `json:"site"`
	SiteShort     string      `json:"site_short"`
	Code          string      `json:"code"`
	Description   string      `json:"description"`
	URL           string      `json:"url"`
	Director      string      `json:"director"`
	Hash          string      `json:"hash"`
	Performers    []string    `json:"performers"`
	Genders       []string    `json:"genders"`
	PerformerList []Performer `json:"performer_list"`
	SiteLogo      string      `json:"site_logo"`
	Tags          []string    `json:"tags"`
	Favourite     bool        `json:"favourite"`
	Collected     bool        `json:"collected"`
}

type Performer struct {
	Name   string `json:"name"`
	Gender string `json:"gender"` // FEMALE / MALE / ... , "" = unknown
}

// formatDate renders yyyy.mm.dd from an ISO-ish date string.
func formatDate(s string) string {
	m := regexp.MustCompile(`(\d{4})-(\d{2})-(\d{2})`).FindStringSubmatch(s)
	if m == nil {
		return s
	}
	return m[1] + "." + m[2] + "." + m[3]
}

// formatDuration renders hh:mm:ss.
func formatDuration(sec int) string {
	if sec <= 0 {
		return ""
	}
	return fmt.Sprintf("%02d:%02d:%02d", sec/3600, (sec%3600)/60, sec%60)
}

var nonAlnum = regexp.MustCompile(`[^a-z0-9]+`)

func normKey(s string) string {
	return nonAlnum.ReplaceAllString(strings.ToLower(s), "")
}

// dedupeKeys: identity keys for a scene (code-based and title+date).
func dedupeKeys(sc Scene) []string {
	keys := []string{}
	for _, c := range deriveCodes(sc) {
		if k := normKey(c); k != "" {
			keys = append(keys, "code:"+k)
		}
	}
	if t := normKey(sc.Title); t != "" {
		keys = append(keys, "title:"+t+"|"+dateOnly(sc.Date))
	}
	return keys
}

func dateOnly(s string) string {
	m := regexp.MustCompile(`\d{4}-\d{2}-\d{2}`).FindString(s)
	return m
}

func markKey(sc Scene) string {
	if t := normKey(sc.Title); t != "" {
		return "title:" + t + "|" + dateOnly(sc.Date)
	}
	return sc.Source + ":" + sc.ID
}

// mergeScenes: TPDB primary, Stash supplements only scenes TPDB doesn't have.
// Order follows the TPDB /scenes default order exactly (no orderBy param,
// no local re-sort); Stash-only scenes follow in their returned order.
func mergeScenes(tpdb, stash []Scene) []Scene {
	seen := map[string]bool{}
	out := []Scene{}
	for _, sc := range tpdb {
		out = append(out, sc)
		for _, k := range dedupeKeys(sc) {
			seen[k] = true
		}
	}
	for _, sc := range stash {
		dup := false
		for _, k := range dedupeKeys(sc) {
			if seen[k] {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		out = append(out, sc)
		for _, k := range dedupeKeys(sc) {
			seen[k] = true
		}
	}
	return out
}

var jpCodeRe = regexp.MustCompile(`(?i)\b([A-Za-z]{2,10})[-_ ]?(\d{2,5})\b`)
var isoDateRe = regexp.MustCompile(`^(\d{4})-(\d{2})-(\d{2})`)

// deriveCodes builds search codes: existing code, western Site.YY.MM.DD, JP-style codes.
func deriveCodes(sc Scene) []string {
	codes := []string{}
	add := func(x string) {
		x = strings.TrimSpace(x)
		if x == "" {
			return
		}
		for _, c := range codes {
			if strings.EqualFold(c, x) {
				return
			}
		}
		codes = append(codes, x)
	}
	add(sc.Code)
	site := regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(firstNonEmpty(sc.SiteShort, sc.Site), "")
	if m := isoDateRe.FindStringSubmatch(sc.Date); site != "" && m != nil {
		add(fmt.Sprintf("%s.%s.%s.%s", site, m[1][2:], m[2], m[3]))
		add(fmt.Sprintf("%s %s %s %s", site, m[1][2:], m[2], m[3]))
	}
	for _, text := range []string{sc.Title, sc.Code} {
		for _, m := range jpCodeRe.FindAllStringSubmatch(text, -1) {
			if a := strings.ToLower(m[1]); a != "mp4" && a != "xxx" && a != "hd" && a != "4k" {
				add(strings.ToUpper(m[1]) + "-" + m[2])
			}
		}
	}
	if site != "" && sc.Title != "" {
		add(site + " " + sc.Title)
	}
	if len(codes) > 6 {
		codes = codes[:6]
	}
	return codes
}

func str(v any) string { s, _ := v.(string); return s }

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// ---------- filters ----------
type Filters struct {
	Q, SearchType, Exclude, Hash, Tag, Performer, Gender string
	DateFrom, DateTo, Site, Director                     string
	// TPDB entity ids (site_id / performer_id / tags[id] / director_id).
	// When an id is set the filter is applied upstream and must not be
	// re-applied locally (that was the "Vixen finds nothing" bug).
	SiteID, PerformerID, TagID, DirectorID int64
	DurMin, DurMax                         int    // minutes, 0 = unset
	Favourite, Collected                   string // "", "1", "0"
}

// hasEntityFilter: any site/performer/tag/director selection (id or name).
// Such filters are TPDB-only; Stash supplement is skipped to avoid
// polluting the result set.
func (f Filters) hasEntityFilter() bool {
	return f.SiteID != 0 || f.PerformerID != 0 || f.TagID != 0 || f.DirectorID != 0 ||
		f.Site != "" || f.Performer != "" || f.Tag != "" || f.Director != ""
}

// cacheKey covers every filter field so different filters never share a
// cached page.
func (f Filters) cacheKey(source string, page int) string {
	v := url.Values{}
	set := func(k, val string) {
		if val != "" {
			v.Set(k, val)
		}
	}
	set("q", f.Q)
	set("search_type", f.SearchType)
	set("exclude", f.Exclude)
	set("hash", f.Hash)
	set("tag", f.Tag)
	set("performer", f.Performer)
	set("gender", f.Gender)
	set("date_from", f.DateFrom)
	set("date_to", f.DateTo)
	set("site", f.Site)
	set("director", f.Director)
	set("favourite", f.Favourite)
	set("collected", f.Collected)
	if f.SiteID != 0 {
		v.Set("site_id", strconv.FormatInt(f.SiteID, 10))
	}
	if f.PerformerID != 0 {
		v.Set("performer_id", strconv.FormatInt(f.PerformerID, 10))
	}
	if f.TagID != 0 {
		v.Set("tag_id", strconv.FormatInt(f.TagID, 10))
	}
	if f.DirectorID != 0 {
		v.Set("director_id", strconv.FormatInt(f.DirectorID, 10))
	}
	if f.DurMin != 0 {
		v.Set("dur_min", strconv.Itoa(f.DurMin))
	}
	if f.DurMax != 0 {
		v.Set("dur_max", strconv.Itoa(f.DurMax))
	}
	return source + "|" + strconv.Itoa(page) + "|" + v.Encode()
}

// genderTitle renders a gender filter the way TPDB expects it in
// performer_genders[<Gender>]=<Gender> (e.g. FEMALE -> Female,
// TRANSGENDER_FEMALE -> Transgender Female, NON_BINARY -> Non-Binary).
func genderTitle(g string) string {
	g = strings.TrimSpace(strings.ReplaceAll(g, "_", " "))
	if g == "" {
		return ""
	}
	words := strings.Fields(strings.ToLower(g))
	for i, w := range words {
		if w == "non" && i+1 < len(words) {
			words[i] = "Non-" + strings.ToUpper(words[i+1][:1]) + words[i+1][1:]
			words = append(words[:i+1], words[i+2:]...)
			break
		}
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

// buildTPDBParams maps Filters onto TPDB /scenes query params. No orderBy
// is sent: TPDB's default (most_relevant) order is the homepage order.
func buildTPDBParams(f Filters, page int) url.Values {
	v := url.Values{"page": {strconv.Itoa(page)}, "per_page": {"20"}}
	if f.Q != "" {
		v.Set("q", f.Q)
	}
	if f.Exclude != "" {
		v.Set("exclude", f.Exclude)
	}
	if f.Hash != "" {
		v.Set("hash", f.Hash)
	}
	if f.SiteID != 0 {
		v.Set("site_id", strconv.FormatInt(f.SiteID, 10))
	}
	if f.PerformerID != 0 {
		v.Set("performer_id", strconv.FormatInt(f.PerformerID, 10))
	}
	if f.TagID != 0 {
		name := f.Tag
		if name == "" {
			name = "tag"
		}
		v.Set(fmt.Sprintf("tags[%d]", f.TagID), name)
	}
	if f.Director != "" {
		v.Add("directors[]", f.Director)
	} else if f.DirectorID != 0 {
		v.Set("director_id", strconv.FormatInt(f.DirectorID, 10))
	}
	if g := genderTitle(f.Gender); g != "" {
		v.Set("performer_genders["+g+"]", g)
	}
	// One date bound goes upstream; the other (range end) is enforced
	// locally in match().
	if f.DateFrom != "" {
		v.Set("date", f.DateFrom)
		v.Set("date_operation", ">=")
	} else if f.DateTo != "" {
		v.Set("date", f.DateTo)
		v.Set("date_operation", "<=")
	}
	return v
}

func parseFilters(q url.Values) Filters {
	atoi := func(k string) int { n, _ := strconv.Atoi(q.Get(k)); return n }
	atoi64 := func(k string) int64 { n, _ := strconv.ParseInt(q.Get(k), 10, 64); return n }
	return Filters{
		Q: q.Get("q"), SearchType: q.Get("search_type"), Exclude: q.Get("exclude"),
		Hash: q.Get("hash"), Tag: q.Get("tag"), Performer: q.Get("performer"),
		Gender: q.Get("gender"), DateFrom: q.Get("date_from"), DateTo: q.Get("date_to"),
		Site: q.Get("site"), Director: q.Get("director"),
		SiteID: atoi64("site_id"), PerformerID: atoi64("performer_id"),
		TagID: atoi64("tag_id"), DirectorID: atoi64("director_id"),
		DurMin: atoi("dur_min"), DurMax: atoi("dur_max"),
		Favourite: q.Get("favourite"), Collected: q.Get("collected"),
	}
}

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}

func anyContains(list []string, sub string) bool {
	for _, s := range list {
		if containsFold(s, sub) {
			return true
		}
	}
	return false
}

// match applies only the criteria TPDB cannot (duration, favourite,
// collected, date-range end) plus name-only entity fallbacks when no id
// was resolved. q/exclude/hash/gender and id-based entity filters are
// applied upstream and deliberately not re-checked here.
func (f Filters) match(sc Scene) bool {
	if f.TagID == 0 && f.Tag != "" && !anyContains(sc.Tags, f.Tag) {
		return false
	}
	if f.PerformerID == 0 && f.Performer != "" && !anyContains(sc.Performers, f.Performer) {
		return false
	}
	if f.SiteID == 0 && f.Site != "" && !containsFold(sc.Site, f.Site) {
		return false
	}
	if f.DirectorID == 0 && f.Director != "" && !containsFold(sc.Director, f.Director) {
		return false
	}
	d := dateOnly(sc.Date)
	if f.DateFrom != "" && (d == "" || d < f.DateFrom) {
		return false
	}
	if f.DateTo != "" && (d == "" || d > f.DateTo) {
		return false
	}
	if f.DurMin > 0 && sc.Duration < f.DurMin*60 {
		return false
	}
	if f.DurMax > 0 && (sc.Duration == 0 || sc.Duration > f.DurMax*60) {
		return false
	}
	if f.Favourite == "1" && !sc.Favourite {
		return false
	}
	if f.Favourite == "0" && sc.Favourite {
		return false
	}
	if f.Collected == "1" && !sc.Collected {
		return false
	}
	if f.Collected == "0" && sc.Collected {
		return false
	}
	return true
}

func applyFilters(items []Scene, f Filters) []Scene {
	out := []Scene{}
	for _, sc := range items {
		if f.match(sc) {
			out = append(out, sc)
		}
	}
	return out
}

func facets(items []Scene) map[string][]string {
	collect := func(get func(Scene) []string) []string {
		count := map[string]int{}
		for _, sc := range items {
			for _, v := range get(sc) {
				if v != "" {
					count[v]++
				}
			}
		}
		vals := make([]string, 0, len(count))
		for v := range count {
			vals = append(vals, v)
		}
		sort.Slice(vals, func(i, j int) bool {
			if count[vals[i]] != count[vals[j]] {
				return count[vals[i]] > count[vals[j]]
			}
			return vals[i] < vals[j]
		})
		if len(vals) > 60 {
			vals = vals[:60]
		}
		return vals
	}
	return map[string][]string{
		"tags":       collect(func(s Scene) []string { return s.Tags }),
		"performers": collect(func(s Scene) []string { return s.Performers }),
		"sites":      collect(func(s Scene) []string { return []string{s.Site} }),
		"directors":  collect(func(s Scene) []string { return []string{s.Director} }),
		"genders":    collect(func(s Scene) []string { return s.Genders }),
	}
}

func applyMarks(items []Scene) {
	if len(items) == 0 {
		return
	}
	rows, err := pool.Query(context.Background(), `SELECT k,favourite,collected FROM marks`)
	if err != nil {
		return
	}
	defer rows.Close()
	marks := map[string][2]bool{}
	for rows.Next() {
		var k string
		var fav, col bool
		_ = rows.Scan(&k, &fav, &col)
		marks[k] = [2]bool{fav, col}
	}
	for i := range items {
		if m, ok := marks[markKey(items[i])]; ok {
			items[i].Favourite, items[i].Collected = m[0], m[1]
		}
	}
}

// ---------- scene cache ----------
func cacheScene(sc Scene) {
	b, _ := json.Marshal(sc)
	_, _ = pool.Exec(context.Background(),
		`INSERT INTO scene_cache(source,sid,data) VALUES($1,$2,$3)
		 ON CONFLICT(source,sid) DO UPDATE SET data=excluded.data`, sc.Source, sc.ID, b)
}

func cachedScene(source, sid string) (Scene, bool) {
	var b []byte
	err := pool.QueryRow(context.Background(),
		`SELECT data FROM scene_cache WHERE source=$1 AND sid=$2`, source, sid).Scan(&b)
	if err != nil {
		return Scene{}, false
	}
	var sc Scene
	if json.Unmarshal(b, &sc) != nil {
		return Scene{}, false
	}
	return sc, true
}

// ---------- ThePornDB ----------
func normTPDB(s map[string]any) Scene {
	get := func(k string) string { v, _ := s[k].(string); return v }
	site, _ := s["site"].(map[string]any)
	// TPDB cards use the landscape background image; "poster" is a portrait
	// 800x1200 thumb, so it is only the last fallback.
	// Prefer TPDB CDN images (cdn/thumb.theporndb.net) over the original
	// site's image URLs; /img then caches them locally permanently.
	poster := ""
	if bg, ok := s["background"].(map[string]any); ok {
		poster = firstNonEmpty(str(bg["large"]), firstNonEmpty(str(bg["medium"]), str(bg["small"])))
	}
	if poster == "" {
		if ps, ok := s["posters"].(map[string]any); ok {
			poster = firstNonEmpty(str(ps["large"]), firstNonEmpty(str(ps["medium"]), str(ps["full"])))
		}
	}
	poster = firstNonEmpty(poster, firstNonEmpty(get("poster"),
		firstNonEmpty(get("image"), firstNonEmpty(get("back_image"), get("poster_image")))))
	sc := Scene{Source: "tpdb", Slug: get("slug"), Title: get("title"), Date: get("date"), Poster: poster,
		Code: get("sku"), Description: get("description"), URL: get("url"), Director: get("director")}
	sc.ID = fmt.Sprint(s["id"])
	if s["id"] == nil {
		sc.ID = get("slug")
	}
	if d, ok := s["duration"].(float64); ok {
		sc.Duration = int(d)
	}
	if site != nil {
		sc.Site, _ = site["name"].(string)
		sc.SiteShort, _ = site["short_name"].(string)
		for _, k := range []string{"logo", "logo_url", "image", "icon", "favicon"} {
			if v, _ := site[k].(string); v != "" {
				sc.SiteLogo = v
				break
			}
		}
	}
	for _, p := range anyList(s["performers"]) {
		if pm, ok := p.(map[string]any); ok {
			n, _ := pm["name"].(string)
			g, _ := pm["gender"].(string)
			if g == "" {
				if ex, ok := pm["extra"].(map[string]any); ok {
					g, _ = ex["gender"].(string)
				}
			}
			g = strings.ToUpper(strings.ReplaceAll(g, " ", "_"))
			if n != "" {
				sc.Performers = append(sc.Performers, n)
				sc.PerformerList = append(sc.PerformerList, Performer{Name: n, Gender: g})
			}
			if g != "" {
				sc.Genders = append(sc.Genders, g)
			}
		}
	}
	for _, t := range anyList(s["tags"]) {
		if tm, ok := t.(map[string]any); ok {
			if n, _ := tm["name"].(string); n != "" {
				sc.Tags = append(sc.Tags, n)
			}
		}
	}
	if sc.Director == "" {
		names := []string{}
		for _, d := range anyList(s["directors"]) {
			switch dv := d.(type) {
			case map[string]any:
				if n, _ := dv["name"].(string); n != "" {
					names = append(names, n)
				}
			case string:
				if dv != "" {
					names = append(names, dv)
				}
			}
		}
		sc.Director = strings.Join(names, ", ")
	}
	ensureSlices(&sc)
	return sc
}

func anyList(v any) []any {
	l, _ := v.([]any)
	return l
}

func ensureSlices(sc *Scene) {
	if sc.Performers == nil {
		sc.Performers = []string{}
	}
	if sc.Genders == nil {
		sc.Genders = []string{}
	}
	if sc.Tags == nil {
		sc.Tags = []string{}
	}
	if sc.PerformerList == nil {
		sc.PerformerList = []Performer{}
		for i, n := range sc.Performers {
			g := ""
			if i < len(sc.Genders) {
				g = sc.Genders[i]
			}
			sc.PerformerList = append(sc.PerformerList, Performer{Name: n, Gender: g})
		}
	}
}

// tpdbScenes pulls one /scenes page with all filters applied upstream.
// Degradation: read-only tokens 401 on q/filter params, so retry with
// progressively simpler params. Returns warning when degraded.
func tpdbScenes(f Filters, page int) (items []Scene, lastPage, total int, warning string, err error) {
	key := getSetting("tpdb_key", "TPDB_API_KEY")
	if key == "" {
		return nil, 1, 0, "", fmt.Errorf("未设置 ThePornDB API Key（设置页或 TPDB_API_KEY）")
	}
	resolveEntityNames(&f)
	attempts := []url.Values{
		buildTPDBParams(f, page),
		url.Values{"page": {strconv.Itoa(page)}, "per_page": {"20"}},
		url.Values{"page": {strconv.Itoa(page)}},
	}
	var lastErr error
	for i, params := range attempts {
		var d struct {
			Data []map[string]any `json:"data"`
			Meta struct {
				LastPage int `json:"last_page"`
				Total    int `json:"total"`
			} `json:"meta"`
		}
		err = httpJSONTimeout("GET", "https://api.theporndb.net/scenes?"+params.Encode(), nil,
			map[string]string{"Authorization": "Bearer " + key}, &d, 15*time.Second)
		if err == nil {
			for _, s := range d.Data {
				sc := normTPDB(s)
				items = append(items, sc)
				cacheScene(sc)
			}
			lastPage = d.Meta.LastPage
			if lastPage == 0 {
				lastPage = page
			}
			logInfo("TPDB 列表成功 page=%d 条数=%d 尝试=%d", page, len(items), i+1)
			if i > 0 {
				warning = "ThePornDB 只读 Token 不支持搜索/筛选参数，已降级为基础列表"
			}
			return items, lastPage, d.Meta.Total, warning, nil
		}
		lastErr = err
		if he, ok := err.(*httpError); ok && (he.Status == 401 || he.Status == 403) {
			logWarn("TPDB 请求被拒 HTTP %d（尝试 %d），降级重试更简参数", he.Status, i+1)
			continue // degrade
		}
		logError("TPDB 请求失败: %v", err)
		break
	}
	return nil, 1, 0, "", fmt.Errorf("ThePornDB 请求失败: %w", lastErr)
}

// ---------- StashDB ----------
const stashFields = `id title details release_date duration code director urls{url} images{url}
studio{id name} performers{performer{id name gender}} tags{id name} fingerprints{hash}`

func stashGraphQL(query string, variables map[string]any) (map[string]any, error) {
	return stashGraphQLTimeout(query, variables, 0)
}

func stashGraphQLTimeout(query string, variables map[string]any, timeout time.Duration) (map[string]any, error) {
	key := getSetting("stashdb_key", "STASHDB_API_KEY")
	if key == "" {
		return nil, fmt.Errorf("未设置 StashDB API Key（设置页或 STASHDB_API_KEY）")
	}
	payload, _ := json.Marshal(map[string]any{"query": query, "variables": variables})
	var d struct {
		Data   map[string]any `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	err := httpJSONTimeout("POST", "https://stashdb.org/graphql", bytes.NewReader(payload),
		map[string]string{"ApiKey": key, "Content-Type": "application/json"}, &d, timeout)
	if err != nil {
		return nil, fmt.Errorf("StashDB 请求失败: %w", err)
	}
	if len(d.Errors) > 0 {
		return nil, fmt.Errorf("StashDB: %s", d.Errors[0].Message)
	}
	return d.Data, nil
}

func normStash(s map[string]any) Scene {
	get := func(k string) string { v, _ := s[k].(string); return v }
	sc := Scene{Source: "stash", ID: get("id"), Slug: get("id"), Title: get("title"), Date: get("release_date"),
		Code: get("code"), Description: get("details"), Director: get("director")}
	if d, ok := s["duration"].(float64); ok {
		sc.Duration = int(d)
	}
	if imgs := anyList(s["images"]); len(imgs) > 0 {
		if im, ok := imgs[0].(map[string]any); ok {
			sc.Poster, _ = im["url"].(string)
		}
	}
	if urls := anyList(s["urls"]); len(urls) > 0 {
		if um, ok := urls[0].(map[string]any); ok {
			sc.URL, _ = um["url"].(string)
		}
	}
	if studio, ok := s["studio"].(map[string]any); ok {
		sc.Site, _ = studio["name"].(string)
		sc.SiteShort = regexp.MustCompile(`[^A-Za-z0-9]`).ReplaceAllString(sc.Site, "")
	}
	for _, p := range anyList(s["performers"]) {
		pm, _ := p.(map[string]any)
		perf, _ := pm["performer"].(map[string]any)
		if perf == nil {
			continue
		}
		n, _ := perf["name"].(string)
		g, _ := perf["gender"].(string)
		if n != "" {
			sc.Performers = append(sc.Performers, n)
			sc.PerformerList = append(sc.PerformerList, Performer{Name: n, Gender: g})
		}
		if g != "" {
			sc.Genders = append(sc.Genders, g)
		}
	}
	for _, t := range anyList(s["tags"]) {
		if tm, ok := t.(map[string]any); ok {
			if n, _ := tm["name"].(string); n != "" {
				sc.Tags = append(sc.Tags, n)
			}
		}
	}
	if fps := anyList(s["fingerprints"]); len(fps) > 0 {
		if fm, ok := fps[0].(map[string]any); ok {
			sc.Hash, _ = fm["hash"].(string)
		}
	}
	ensureSlices(&sc)
	return sc
}

func stashScenes(q string, page int) (items []Scene, lastPage, total int, err error) {
	inp := map[string]any{"page": page, "per_page": 20, "sort": "DATE", "direction": "DESC"}
	if q != "" {
		inp["text"] = q
	}
	data, err := stashGraphQLTimeout(
		`query($input:SceneQueryInput!){queryScenes(input:$input){count scenes{`+stashFields+`}}}`,
		map[string]any{"input": inp}, 12*time.Second)
	if err != nil {
		return nil, 1, 0, err
	}
	qs, _ := data["queryScenes"].(map[string]any)
	if qs == nil {
		return nil, 1, 0, fmt.Errorf("StashDB 返回异常")
	}
	if c, ok := qs["count"].(float64); ok {
		total = int(c)
	}
	for _, s := range anyList(qs["scenes"]) {
		if sm, ok := s.(map[string]any); ok {
			sc := normStash(sm)
			items = append(items, sc)
			cacheScene(sc)
		}
	}
	logInfo("StashDB 列表成功 page=%d 条数=%d 总数=%d", page, len(items), total)
	lastPage = (total + 19) / 20
	if lastPage < 1 {
		lastPage = 1
	}
	return items, lastPage, total, nil
}

func cachedSceneBySlug(slug string) (Scene, bool) {
	var b []byte
	err := pool.QueryRow(context.Background(),
		`SELECT data FROM scene_cache WHERE data->>'slug'=$1 OR sid=$1 LIMIT 1`, slug).Scan(&b)
	if err != nil {
		return Scene{}, false
	}
	var sc Scene
	if json.Unmarshal(b, &sc) != nil || sc.Title == "" {
		return Scene{}, false
	}
	return sc, true
}

// sceneDetailBySlug resolves a /scenes/<slug> detail URL: DB cache first,
// then TPDB GET /scenes/<slug>, then Stash by id.
func sceneDetailBySlug(slug string) (Scene, error) {
	if sc, ok := cachedSceneBySlug(slug); ok {
		return sc, nil
	}
	if sc, err := sceneDetail("tpdb", slug); err == nil {
		return sc, nil
	}
	return sceneDetail("stash", slug)
}

func sceneDetail(source, sid string) (Scene, error) {
	// DB cache first: list pages already cached every scene, so opening a
	// detail / searching resources does not re-hit the upstream API.
	if sc, ok := cachedScene(source, sid); ok && sc.Title != "" {
		return sc, nil
	}
	if sc, ok := cachedSceneBySlug(sid); ok && sc.Source == source {
		return sc, nil
	}
	if source == "tpdb" {
		if key := getSetting("tpdb_key", "TPDB_API_KEY"); key != "" {
			var d struct {
				Data map[string]any `json:"data"`
			}
			if httpJSON("GET", "https://api.theporndb.net/scenes/"+url.PathEscape(sid), nil,
				map[string]string{"Authorization": "Bearer " + key}, &d) == nil && d.Data != nil {
				sc := normTPDB(d.Data)
				cacheScene(sc)
				return sc, nil
			}
		}
	} else if source == "stash" {
		if data, err := stashGraphQL(`query($id:ID!){findScene(id:$id){`+stashFields+`}}`,
			map[string]any{"id": sid}); err == nil {
			if sm, ok := data["findScene"].(map[string]any); ok && sm != nil {
				sc := normStash(sm)
				cacheScene(sc)
				return sc, nil
			}
		}
	}
	if sc, ok := cachedScene(source, sid); ok {
		return sc, nil
	}
	return Scene{}, fmt.Errorf("找不到该影片（缓存已失效，请从首页重新进入）")
}

// fetchList pulls one page from upstream: TPDB primary + Stash supplement
// (default), or single source. Partial failures go in errors, never blank.
func fetchList(source string, page int, f Filters) (items []Scene, lastPage, total int, errors []string) {
	errors = []string{}
	lastPage, total = 1, 0
	if f.hasEntityFilter() {
		source = "tpdb" // entity ids are TPDB ids; Stash would pollute results
	}
	switch source {
	case "tpdb":
		it, lp, tot, warn, err := tpdbScenes(f, page)
		if err != nil {
			errors = append(errors, err.Error())
		} else {
			items, lastPage, total = it, lp, tot
			if warn != "" {
				errors = append(errors, warn)
			}
		}
	case "stash":
		it, lp, tot, err := stashScenes(f.Q, page)
		if err != nil {
			errors = append(errors, err.Error())
		} else {
			items, lastPage, total = it, lp, tot
		}
	default: // merged: TPDB 主 + Stash 补充去重，两边并发拉，避免串行超时 504
		type tpRes struct {
			it       []Scene
			lp, tot  int
			warn     string
			err      error
		}
		type stRes struct {
			it      []Scene
			lp, tot int
			err     error
		}
		tpCh := make(chan tpRes, 1)
		stCh := make(chan stRes, 1)
		go func() { it, lp, tot, warn, err := tpdbScenes(f, page); tpCh <- tpRes{it, lp, tot, warn, err} }()
		go func() { it, lp, tot, err := stashScenes(f.Q, page); stCh <- stRes{it, lp, tot, err} }()
		tr, sr := <-tpCh, <-stCh
		tp, lp, tot, warn, terr := tr.it, tr.lp, tr.tot, tr.warn, tr.err
		if terr != nil {
			errors = append(errors, terr.Error())
		} else if warn != "" {
			errors = append(errors, warn)
		}
		st, slp, serr := sr.it, sr.lp, sr.err
		if serr != nil {
			errors = append(errors, serr.Error())
		}
		items = mergeScenes(tp, st)
		lastPage, total = lp, tot
		if slp > lastPage && terr != nil {
			lastPage = slp
		}
	}
	return items, lastPage, total, errors
}

var (
	refreshMu  sync.Mutex
	refreshing = map[string]bool{}
)

// refreshListAsync re-pulls a page in the background and updates the DB
// cache, so the homepage can answer from cache instantly (stale-while-
// revalidate). One in-flight refresh per cache key.
func refreshListAsync(key, source string, page int, f Filters) {
	refreshMu.Lock()
	if refreshing[key] {
		refreshMu.Unlock()
		return
	}
	refreshing[key] = true
	refreshMu.Unlock()
	go func() {
		defer func() {
			refreshMu.Lock()
			delete(refreshing, key)
			refreshMu.Unlock()
		}()
		items, lastPage, total, _ := fetchList(source, page, f)
		if len(items) > 0 {
			saveListCache(key, items, lastPage, total)
			logInfo("列表缓存已后台更新 key=%s 条数=%d", key, len(items))
		}
	}()
}

// listScenes answers from the Postgres list cache first (instant homepage),
// refreshing in the background when the cache is over a minute old. Only a
// cold cache (first visit / new search) waits for the upstream APIs.
func listScenes(source string, page int, f Filters) map[string]any {
	cacheKey := f.cacheKey(source, page)
	if cached, clp, ctot, age, ok := loadListCache(cacheKey); ok {
		if age > 60 {
			refreshListAsync(cacheKey, source, page, f)
			return buildListResult(cached, clp, ctot, []string{}, page, f, true)
		}
		return buildListResult(cached, clp, ctot, []string{}, page, f, false)
	}
	items, lastPage, total, errors := fetchList(source, page, f)
	if len(items) > 0 {
		saveListCache(cacheKey, items, lastPage, total)
	}
	return buildListResult(items, lastPage, total, errors, page, f, false)
}

func buildListResult(items []Scene, lastPage, total int, errors []string, page int, f Filters, cached bool) map[string]any {
	if items == nil {
		items = []Scene{}
	}
	if errors == nil {
		errors = []string{}
	}
	applyMarks(items)
	fac := facets(items)
	filtered := applyFilters(items, f)
	return map[string]any{
		"items": filtered, "last_page": lastPage, "total": total,
		"errors": errors, "facets": fac, "page": page,
		"unfiltered": len(items), "cached": cached,
	}
}


// ---------- list cache (fallback when upstream times out) ----------
type listCacheData struct {
	Items    []Scene `json:"items"`
	LastPage int     `json:"last_page"`
	Total    int     `json:"total"`
}

func saveListCache(k string, items []Scene, lastPage, total int) {
	b, err := json.Marshal(listCacheData{Items: items, LastPage: lastPage, Total: total})
	if err != nil {
		return
	}
	_, _ = pool.Exec(context.Background(),
		`INSERT INTO list_cache(k,data,created) VALUES($1,$2,$3)
		 ON CONFLICT(k) DO UPDATE SET data=excluded.data, created=excluded.created`,
		k, b, time.Now().Unix())
}

func loadListCache(k string) ([]Scene, int, int, int64, bool) {
	var b []byte
	var created int64
	err := pool.QueryRow(context.Background(),
		`SELECT data, created FROM list_cache WHERE k=$1`, k).Scan(&b, &created)
	if err != nil {
		return nil, 1, 0, 0, false
	}
	var d listCacheData
	if json.Unmarshal(b, &d) != nil || len(d.Items) == 0 {
		return nil, 1, 0, 0, false
	}
	return d.Items, d.LastPage, d.Total, time.Now().Unix() - created, true
}
