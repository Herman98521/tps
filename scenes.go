package main

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Scene struct {
	Source        string      `json:"source"`
	ID            string      `json:"id"` // TPDB uuid
	NumericID     int64       `json:"numeric_id"`
	Slug          string      `json:"slug"`
	Title         string      `json:"title"`
	Date          string      `json:"date"`
	Duration      int         `json:"duration"`
	Poster        string      `json:"poster"`
	Site          string      `json:"site"`
	SiteShort     string      `json:"site_short"`
	SiteID        int64       `json:"site_id"`
	SiteLogo      string      `json:"site_logo"`
	SiteFavicon   string      `json:"site_favicon"`
	Code          string      `json:"code"` // sku / Studio Code
	ExternalID    string      `json:"external_id"`
	Rating        float64     `json:"rating"`
	Created       string      `json:"created"`
	Description   string      `json:"description"`
	URL           string      `json:"url"`
	Director      string      `json:"director"`
	Directors     []string    `json:"directors"`
	Hash          string      `json:"hash"`
	Hashes        []string    `json:"hashes"`
	Performers    []string    `json:"performers"`
	Genders       []string    `json:"genders"`
	PerformerList []Performer `json:"performer_list"`
	Tags          []string    `json:"tags"`
	TagList       []TagRef    `json:"tag_list"`
	Favourite     bool        `json:"favourite"`
	Collected     bool        `json:"collected"`
	// ResourceCount: cached resources the detail page would
	// serve without searching (0 = nothing cached yet); drives
	// the scene-card mark template. Filled by applyResourceCounts.
	ResourceCount int `json:"resource_count,omitempty"`
	// InEmby/EmbyKnown: Emby library state for the card's
	// four-way distinction (has/no resources x in/not in
	// Emby). EmbyKnown is true only after a successful Emby
	// sync, so "Emby没有" is never shown before TPS actually
	// knows the library contents. Filled by applyEmbyMarks.
	InEmby    bool `json:"in_emby,omitempty"`
	EmbyKnown bool `json:"emby_known,omitempty"`
	// CollectedAt/CollectSource: 最近 page only — when this
	// scene's resources were collected (RSS / manual search)
	// and from where. Transient, filled by latestCollectedScenes.
	CollectedAt   int64   `json:"collected_at,omitempty"`
	CollectSource string  `json:"collect_source,omitempty"`
	Similar       []Scene `json:"similar,omitempty"`
}

type TagRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type Performer struct {
	ID         int64  `json:"id"`
	Slug       string `json:"slug"`
	Name       string `json:"name"`
	ParentName string `json:"parent_name,omitempty"`
	Gender     string `json:"gender"`
	Image      string `json:"image"`
	Birthday   string `json:"birthday"`
	Age        int    `json:"age"` // age at scene date, 0 unknown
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
		add(fmt.Sprintf("%s-%s-%s-%s", site, m[1][2:], m[2], m[3]))
		add(fmt.Sprintf("%s%s%s%s", site, m[1][2:], m[2], m[3]))
	}
	if len(sc.Performers) > 0 && site != "" {
		add(site + " " + sc.Performers[0])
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
	if len(codes) > 8 {
		codes = codes[:8]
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
	Q, SearchType, Exclude, Hash string
	Sort                         string // TPDB orderBy, default most_relevant
	// Multi-select entity filters (TPDB: tags[id]=name, performers[id]=name,
	// directors[], performer_genders[Gender]=Gender).
	Tags         []TagRef
	Performers   []TagRef
	Directors    []string
	DirectorRefs []TagRef
	Genders      []string
	TagAnd       bool
	PerformerAnd bool
	DirectorAnd  bool
	// Single-date filter like TPDB: date + date_operation.
	Date, DateOp string
	// Duration filter: minutes + duration_operation (sent as seconds).
	DurationMin int
	DurationOp  string
	Site        string
	SiteID      int64
	// Legacy single-value fields (old URLs / similar scenes / name resolve).
	Tag, Performer, Gender, Director string
	PerformerID, TagID, DirectorID   int64
	DateFrom, DateTo                 string // legacy range, converted in parseFilters
	DurMin, DurMax                   int    // legacy local minutes range
	Favourite, Collected             string // "", "1", "0"
	// Global (cross-page) local criteria: Resource/Emby are
	// "", "has" or "none". Unlike favourite/collected (current
	// page only), these scan every page under the other filters
	// and paginate only the matches (listScenesGlobal).
	Resource, Emby string
}

var sortOrders = map[string]bool{
	"most_relevant": true, "recently_created": true, "former_created": true,
	"recently_updated": true, "former_updated": true,
	"recently_released": true, "former_released": true,
	"duration_desc": true, "duration_asc": true,
}

func (f Filters) sortOrder() string {
	if sortOrders[f.Sort] {
		return f.Sort
	}
	return "most_relevant"
}

func (f Filters) hasEntityFilter() bool {
	return f.SiteID != 0 || f.PerformerID != 0 || f.TagID != 0 || f.DirectorID != 0 ||
		f.Site != "" || f.Performer != "" || f.Tag != "" || f.Director != "" ||
		len(f.Tags) > 0 || len(f.Performers) > 0 || len(f.Directors) > 0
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

// buildTPDBParams maps Filters onto TPDB /scenes query params, mirroring
// the TPDB filter panel. orderBy is always sent explicitly (default
// most_relevant = TPDB homepage order).
func buildTPDBParams(f Filters, page, perPage int) url.Values {
	v := url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(perPage)},
		"orderBy": {f.sortOrder()}}
	if f.Q != "" {
		switch f.SearchType {
		case "title":
			v.Set("title", f.Q)
		case "code":
			v.Set("sku", f.Q)
		case "performer", "site", "tag":
			// resolved into entity ids by resolveEntityNames; if that
			// failed, fall back to plain q so the user still gets hits
			if !f.hasEntityFilter() {
				v.Set("q", f.Q)
			}
		default:
			v.Set("q", f.Q)
		}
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
	tags := f.Tags
	if f.TagID != 0 {
		tags = append([]TagRef{{ID: f.TagID, Name: f.Tag}}, tags...)
	}
	for _, t := range tags {
		if t.ID != 0 {
			v.Set(fmt.Sprintf("tags[%d]", t.ID), firstNonEmpty(t.Name, "tag"))
		}
	}
	if len(tags) > 1 {
		v.Set("tag_and", strconv.FormatBool(f.TagAnd))
	}
	perfs := f.Performers
	if f.PerformerID != 0 {
		perfs = append([]TagRef{{ID: f.PerformerID, Name: f.Performer}}, perfs...)
	}
	for _, p := range perfs {
		if p.ID != 0 {
			v.Set(fmt.Sprintf("performers[%d]", p.ID), firstNonEmpty(p.Name, "performer"))
		}
	}
	if len(perfs) > 1 {
		v.Set("performer_and", strconv.FormatBool(f.PerformerAnd))
	}
	dirs := f.Directors
	for _, d := range f.DirectorRefs {
		if d.Name != "" {
			dirs = append(dirs, d.Name)
		}
	}
	if f.Director != "" {
		dirs = append([]string{f.Director}, dirs...)
	}
	for _, d := range dirs {
		if d != "" {
			v.Add("directors[]", d)
		}
	}
	if len(dirs) > 1 {
		v.Set("director_and", strconv.FormatBool(f.DirectorAnd))
	}
	if len(dirs) == 0 && f.DirectorID != 0 {
		v.Set("director_id", strconv.FormatInt(f.DirectorID, 10))
	}
	genders := f.Genders
	if f.Gender != "" {
		genders = append([]string{f.Gender}, genders...)
	}
	for _, g0 := range genders {
		if g := genderTitle(g0); g != "" {
			v.Set("performer_genders["+g+"]", g)
		}
	}
	if f.Date != "" {
		op := f.DateOp
		if op != "=" && op != ">=" && op != "<=" && op != ">" && op != "<" {
			op = "="
		}
		v.Set("date", f.Date)
		v.Set("date_operation", op)
	}
	if f.DurationMin > 0 {
		op := f.DurationOp
		if op != "=" && op != ">=" && op != "<=" && op != ">" && op != "<" {
			op = ">="
		}
		v.Set("duration", strconv.Itoa(f.DurationMin*60))
		v.Set("duration_operation", op)
	}
	return v
}

func truthy(v string) bool { return v == "1" || strings.EqualFold(v, "true") }

func parseFilters(q url.Values) Filters {
	atoi := func(k string) int { n, _ := strconv.Atoi(q.Get(k)); return n }
	atoi64 := func(k string) int64 { n, _ := strconv.ParseInt(q.Get(k), 10, 64); return n }
	f := Filters{
		Q: q.Get("q"), SearchType: q.Get("search_type"), Exclude: q.Get("exclude"),
		Hash: q.Get("hash"), Sort: firstNonEmpty(q.Get("orderBy"), q.Get("sort")),
		Tag: q.Get("tag"), Performer: q.Get("performer"),
		Gender: q.Get("gender"), Director: q.Get("director"),
		Site: q.Get("site"), SiteID: atoi64("site_id"),
		PerformerID: atoi64("performer_id"), TagID: atoi64("tag_id"),
		DirectorID: atoi64("director_id"),
		Date:       q.Get("date"), DateOp: q.Get("date_operation"),
		DurationMin: atoi("duration"), DurationOp: q.Get("duration_operation"),
		TagAnd: truthy(q.Get("tag_and")), PerformerAnd: truthy(q.Get("performer_and")), DirectorAnd: truthy(q.Get("director_and")),
		DurMin: atoi("dur_min"), DurMax: atoi("dur_max"),
		Favourite: q.Get("favourite"), Collected: q.Get("collected"),
		Resource: globalFilterValue(q.Get("resource")),
		Emby:     globalFilterValue(q.Get("emby")),
	}
	// multi-select: tag_ids=70,29&tags=Anal,Blowjob (names parallel to ids)
	parseRefs := func(idsKey, namesKey string) []TagRef {
		ids := strings.Split(q.Get(idsKey), ",")
		names := strings.Split(q.Get(namesKey), ",")
		out := []TagRef{}
		for i, idStr := range ids {
			id, _ := strconv.ParseInt(strings.TrimSpace(idStr), 10, 64)
			if id == 0 {
				continue
			}
			name := ""
			if i < len(names) {
				name = names[i]
			}
			out = append(out, TagRef{ID: id, Name: name})
		}
		return out
	}
	f.Tags = parseRefs("tag_ids", "tags")
	f.Performers = parseRefs("performer_ids", "performers")
	for _, d := range strings.Split(q.Get("directors"), ",") {
		if d = strings.TrimSpace(d); d != "" {
			f.Directors = append(f.Directors, d)
		}
	}
	for _, g := range strings.Split(q.Get("genders"), ",") {
		if g = strings.TrimSpace(g); g != "" {
			f.Genders = append(f.Genders, g)
		}
	}
	// TPDB URL format (copied from theporndb.net filter URLs):
	//   tags[222]=Rimming&performers[84060]=Mia+Malkova
	//   directors[]=Bob / directors[12]=Bob
	//   performer_genders[]=Female / performer_genders[Female]=Female
	//   site_id=3372&site=Vixen&date=..&date_operation==&orderBy=..
	// Parsed alongside (and deduped against) the legacy formats above.
	refKey := regexp.MustCompile(`^(tags|performers|directors)\[(\d+)\]$`)
	seenTag := map[int64]bool{}
	for _, t := range f.Tags {
		seenTag[t.ID] = true
	}
	seenPerf := map[int64]bool{}
	for _, t := range f.Performers {
		seenPerf[t.ID] = true
	}
	for key, vals := range q {
		if m := refKey.FindStringSubmatch(key); m != nil {
			id, _ := strconv.ParseInt(m[2], 10, 64)
			name := ""
			if len(vals) > 0 {
				name = vals[0]
			}
			switch m[1] {
			case "tags":
				if id != 0 && !seenTag[id] {
					seenTag[id] = true
					f.Tags = append(f.Tags, TagRef{ID: id, Name: name})
				}
			case "performers":
				if id != 0 && !seenPerf[id] {
					seenPerf[id] = true
					f.Performers = append(f.Performers, TagRef{ID: id, Name: name})
				}
			case "directors":
				f.DirectorRefs = append(f.DirectorRefs, TagRef{ID: id, Name: name})
			}
			continue
		}
		if key == "directors[]" {
			for _, d := range vals {
				if d = strings.TrimSpace(d); d != "" {
					f.Directors = append(f.Directors, d)
				}
			}
		}
		if key == "performer_genders[]" || strings.HasPrefix(key, "performer_genders[") {
			for _, g := range vals {
				if g = strings.TrimSpace(g); g != "" {
					f.Genders = append(f.Genders, g)
				}
			}
		}
	}
	// dedupe genders/directors (legacy + TPDB formats may overlap)
	dedupe := func(in []string) []string {
		seen := map[string]bool{}
		out := []string{}
		for _, v := range in {
			if k := strings.ToLower(v); !seen[k] {
				seen[k] = true
				out = append(out, v)
			}
		}
		return out
	}
	f.Genders = dedupe(f.Genders)
	f.Directors = dedupe(f.Directors)
	// legacy date_from/date_to (old URLs): convert to single date+operator.
	// Same-day From/To was the "0 results" bug: it must become date = day.
	if f.Date == "" {
		from, to := q.Get("date_from"), q.Get("date_to")
		switch {
		case from != "" && from == to:
			f.Date, f.DateOp = from, "="
		case from != "" && to != "":
			f.Date, f.DateOp, f.DateTo = from, ">=", to // range end local
		case from != "":
			f.Date, f.DateOp = from, ">="
		case to != "":
			f.Date, f.DateOp = to, "<="
		}
	}
	return f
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

// globalFilterValue normalizes a global-filter select value:
// only "has"/"none" count, anything else means no filtering.
func globalFilterValue(v string) string {
	if v == "has" || v == "none" {
		return v
	}
	return ""
}

// globalFilterMatch is the cross-page 资源/Emby predicate. It
// needs ResourceCount/InEmby/EmbyKnown already applied.
// Emby没有 only matches after a successful Emby sync
// (EmbyKnown), never before TPS knows the library contents;
// 无资源 means no cached resources yet, not a guarantee the
// scene has none anywhere.
func globalFilterMatch(sc Scene, f Filters) bool {
	if f.Resource == "has" && sc.ResourceCount <= 0 {
		return false
	}
	if f.Resource == "none" && sc.ResourceCount > 0 {
		return false
	}
	if f.Emby == "has" && !(sc.EmbyKnown && sc.InEmby) {
		return false
	}
	if f.Emby == "none" && !(sc.EmbyKnown && !sc.InEmby) {
		return false
	}
	return true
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
	if f.DateTo != "" && (d == "" || d > f.DateTo) {
		return false // legacy range end only; date+operator is upstream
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
	return globalFilterMatch(sc, f)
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

func applyMarks(items []Scene) {
	if len(items) == 0 || pool == nil {
		return
	}
	// Only this page's marks, not the whole table on every list load.
	keys := make([]string, 0, len(items))
	for _, it := range items {
		keys = append(keys, markKey(it))
	}
	rows, err := pool.Query(context.Background(),
		`SELECT k,favourite,collected FROM marks WHERE k = ANY($1)`, keys)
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

// ---------- ThePornDB ----------
func numVal(v any) int64 {
	switch n := v.(type) {
	case float64:
		return int64(n)
	case string:
		id, _ := strconv.ParseInt(n, 10, 64)
		return id
	}
	return 0
}

func ageAt(birthday, date string) int {
	b := isoDateRe.FindStringSubmatch(birthday)
	d := isoDateRe.FindStringSubmatch(date)
	if b == nil || d == nil {
		return 0
	}
	by, _ := strconv.Atoi(b[1])
	bm, _ := strconv.Atoi(b[2])
	bd, _ := strconv.Atoi(b[3])
	dy, _ := strconv.Atoi(d[1])
	dm, _ := strconv.Atoi(d[2])
	dd, _ := strconv.Atoi(d[3])
	age := dy - by
	if dm < bm || (dm == bm && dd < bd) {
		age--
	}
	if age < 0 || age > 120 {
		return 0
	}
	return age
}

func normTPDB(s map[string]any) Scene {
	get := func(k string) string { v, _ := s[k].(string); return v }
	site, _ := s["site"].(map[string]any)
	// TPDB cards use the landscape background image; "poster" is a portrait
	// thumb. Prefer TPDB CDN images (cdn/thumb.theporndb.net); the browser
	// loads them directly (no local image cache).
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
		Code: get("sku"), Description: get("description"), URL: get("url"), Director: get("director"),
		NumericID: numVal(s["_id"]), Created: firstNonEmpty(get("created"), get("created_at"))}
	sc.ID = fmt.Sprint(s["id"])
	if s["id"] == nil {
		sc.ID = get("slug")
	}
	if sc.Code == "" {
		sc.Code = get("code")
	}
	sc.ExternalID = firstNonEmpty(get("external_id"), fmt.Sprint(s["external_id"]))
	if sc.ExternalID == "<nil>" {
		sc.ExternalID = ""
	}
	if r, ok := s["rating"].(float64); ok {
		sc.Rating = r
	}
	if d, ok := s["duration"].(float64); ok {
		sc.Duration = int(d)
	}
	if site != nil {
		sc.Site, _ = site["name"].(string)
		sc.SiteShort, _ = site["short_name"].(string)
		sc.SiteID = numVal(site["id"])
		if sc.SiteID == 0 {
			sc.SiteID = numVal(s["site_id"])
		}
		// Card/detail small icon prefers the square favicon (site logo is
		// often a wide banner squeezed into a white block). Manyvids
		// sub-sites have logo=null but favicon set, and parent/network
		// carry both: fall back to them.
		parent, _ := site["parent"].(map[string]any)
		network, _ := site["network"].(map[string]any)
		pick := func(keys ...string) string {
			for _, m := range []map[string]any{site, parent, network} {
				if m == nil {
					continue
				}
				for _, k := range keys {
					if v, _ := m[k].(string); v != "" {
						return v
					}
				}
			}
			return ""
		}
		sc.SiteFavicon = pick("favicon")
		sc.SiteLogo = pick("logo", "logo_url", "image", "icon")
		if sc.SiteLogo == "" {
			sc.SiteLogo = sc.SiteFavicon
		}
		if sc.SiteFavicon == "" {
			sc.SiteFavicon = sc.SiteLogo
		}
	}
	for _, p := range anyList(s["performers"]) {
		pm, ok := p.(map[string]any)
		if !ok {
			continue
		}
		n, _ := pm["name"].(string)
		if n == "" {
			continue
		}
		g, _ := pm["gender"].(string)
		birthday, image := "", ""
		for _, ek := range []string{"extra", "extras"} {
			if ex, ok := pm[ek].(map[string]any); ok {
				if g == "" {
					g, _ = ex["gender"].(string)
				}
				if birthday == "" {
					birthday, _ = ex["birthday"].(string)
				}
			}
		}
		parent, _ := pm["parent"].(map[string]any)
		pid := numVal(pm["_id"])
		slug, _ := pm["slug"].(string)
		parentName := ""
		if parent != nil {
			if v := numVal(parent["_id"]); v != 0 {
				pid = v // canonical performer id for performer_id filter
			}
			for _, ek := range []string{"extras", "extra"} {
				if ex, ok := parent[ek].(map[string]any); ok {
					if g == "" {
						g, _ = ex["gender"].(string)
					}
					if birthday == "" {
						birthday, _ = ex["birthday"].(string)
					}
				}
			}
			image = firstNonEmpty(str(parent["image"]), str(parent["face"]))
			// canonical performer page slug lives on the parent
			if v, _ := parent["slug"].(string); v != "" {
				slug = v
			}
			parentName, _ = parent["name"].(string)
		}
		if image == "" {
			image = firstNonEmpty(str(pm["image"]), firstNonEmpty(str(pm["face"]), str(pm["thumbnail"])))
		}
		g = strings.ToUpper(strings.ReplaceAll(g, " ", "_"))
		sc.Performers = append(sc.Performers, n)
		sc.PerformerList = append(sc.PerformerList, Performer{
			ID: pid, Slug: slug, Name: n, ParentName: parentName, Gender: g, Image: image, Birthday: birthday,
			Age: ageAt(birthday, sc.Date)})
		if g != "" {
			sc.Genders = append(sc.Genders, g)
		}
	}
	for _, t := range anyList(s["tags"]) {
		switch tv := t.(type) {
		case map[string]any:
			if n, _ := tv["name"].(string); n != "" {
				sc.Tags = append(sc.Tags, n)
				sc.TagList = append(sc.TagList, TagRef{ID: numVal(tv["id"]), Name: n})
			}
		case string:
			if tv != "" {
				sc.Tags = append(sc.Tags, tv)
				sc.TagList = append(sc.TagList, TagRef{Name: tv})
			}
		}
	}
	for _, d := range anyList(s["directors"]) {
		switch dv := d.(type) {
		case map[string]any:
			if n, _ := dv["name"].(string); n != "" {
				sc.Directors = append(sc.Directors, n)
			}
		case string:
			if dv != "" {
				sc.Directors = append(sc.Directors, dv)
			}
		}
	}
	if sc.Director == "" && len(sc.Directors) > 0 {
		sc.Director = strings.Join(sc.Directors, ", ")
	}
	if len(sc.Directors) == 0 && sc.Director != "" {
		sc.Directors = []string{sc.Director}
	}
	for _, h := range anyList(s["hashes"]) {
		switch hv := h.(type) {
		case string:
			if hv != "" {
				sc.Hashes = append(sc.Hashes, hv)
			}
		case map[string]any:
			for _, k := range []string{"hash", "oshash", "phash", "value"} {
				if v, _ := hv[k].(string); v != "" {
					sc.Hashes = append(sc.Hashes, v)
					break
				}
			}
		}
	}
	if len(sc.Hashes) > 0 {
		sc.Hash = sc.Hashes[0]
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
	}
	if sc.TagList == nil {
		sc.TagList = []TagRef{}
	}
	if sc.Directors == nil {
		sc.Directors = []string{}
	}
	if sc.Hashes == nil {
		sc.Hashes = []string{}
	}
}

// tpdbScenesChunk pulls one upstream /scenes page (<=25 items) with all
// filters applied upstream. Degradation: read-only tokens 401 on
// q/filter params, so retry with progressively simpler params (same
// page/per_page, so stitching stays aligned). Returns warning when
// degraded. Every attempt cache-busts (TPDB CDN caches by exact URL).
func tpdbScenesChunk(f Filters, page, perPage int, force bool) (items []Scene, total int, warning string, err error) {
	key := getSetting("tpdb_key", "TPDB_API_KEY")
	if key == "" {
		return nil, 0, "", fmt.Errorf("未设置 ThePornDB API Key（设置页或 TPDB_API_KEY）")
	}
	full := buildTPDBParams(f, page, perPage)
	noSort := buildTPDBParams(f, page, perPage)
	noSort.Del("orderBy")
	attempts := []url.Values{
		full, noSort,
		url.Values{"page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(perPage)}},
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
		// Always cache-bust: TPDB CDN caches by exact URL (see cacheBust).
		start := time.Now()
		hdr, herr := tpdbJSON(func() string {
			return "https://api.theporndb.net/scenes?" + cacheBustForce(params, force).Encode()
		}, key, &d, 8*time.Second)
		err = herr
		if err == nil {
			for _, s := range d.Data {
				sc := normTPDB(s)
				items = append(items, sc)
			}
			first := ""
			if len(items) > 0 {
				first = fmt.Sprintf("，首条 %s", sceneLogLabel(items[0]))
			}
			cacheNote := upstreamCacheNote(hdr)
			if cacheNote != "" {
				cacheNote = "，" + cacheNote
			}
			logInfo("TPDB 场景列表读取成功：第 %d 页，每页 %d 条，本页 %d 条，总共 %d 条；排序 %s，搜索词《%s》，网站《%s》，表演者《%s》，标签《%s》；第 %d 种参数成功，%s，耗时 %s%s%s，走 NAS 流量",
				page, perPage, len(items), d.Meta.Total, f.sortOrder(), truncate(f.Q, 60), f.Site, f.Performer, f.Tag, i+1,
				map[bool]string{true: "强制刷新最新数据", false: "允许 30 秒 CDN 缓存"}[force], fmtElapsed(time.Since(start)), cacheNote, first)
			if i == 1 {
				warning = "ThePornDB 只读 Token 不支持 orderBy 排序参数，已按默认排序"
			} else if i > 1 {
				warning = "ThePornDB 只读 Token 不支持搜索/筛选参数，已降级为基础列表"
			}
			return items, d.Meta.Total, warning, nil
		}
		lastErr = err
		if he, ok := err.(*httpError); ok && (he.Status == 401 || he.Status == 403) {
			logWarn("TPDB 场景列表请求被拒：HTTP %d，第 %d 种参数被拒，耗时 %s；自动去掉一部分筛选/排序参数降级重试，列表可能不完全按原筛选显示", he.Status, i+1, fmtElapsed(time.Since(start)))
			continue // degrade
		}
		logError("TPDB 场景列表读取失败：第 %d 页，每页 %d 条，搜索词《%s》，耗时 %s，原因 %v；页面会显示错误，可点刷新重试", page, perPage, truncate(f.Q, 60), fmtElapsed(time.Since(start)), err)
		break
	}
	return nil, 0, "", fmt.Errorf("ThePornDB 请求失败: %w", lastErr)
}

// tpdbScenes assembles one UI page (25/50/100) by stitching upstream
// pages of 25 with identical filter/sort params. Entity names are
// resolved once so every chunk filters the same way.
func tpdbScenes(f Filters, page, perPage int, force bool) ([]Scene, int, int, string, error) {
	resolveEntityNames(&f)
	key := func(sc Scene) string {
		if sc.ID != "" {
			return "id:" + sc.ID
		}
		return "slug:" + sc.Slug
	}
	return stitchPages(page, perPage, key, func(up, upp int) ([]Scene, int, string, error) {
		return tpdbScenesChunk(f, up, upp, force)
	})
}

// sceneDetailCache: the detail page polls /api/resources every
// 1.5s while unpacks land (real-time match/sort); without this
// every poll would re-fetch the scene from TPDB. 60s is well
// within the 30s CDN bucket the upstream response already has.
var (
	sceneDetailMu    sync.Mutex
	sceneDetailCache = map[string]struct {
		sc Scene
		at time.Time
	}{}
)

// sceneDetail serves the permanent NAS cache first: 打开旧场景先秒显缓存，
// an old scene opens at once from Postgres while a background refresh
// pulls the latest TPDB copy for the next open. Only a scene
// never cached (or force) waits on TPDB. Similar scenes are
// attached by the handler.
func sceneDetail(slug string) (Scene, error) {
	return sceneDetailMode(slug, false)
}

func sceneDetailMode(slug string, force bool) (Scene, error) {
	if !force {
		sceneDetailMu.Lock()
		if hit, ok := sceneDetailCache[slug]; ok && time.Since(hit.at) < time.Minute {
			sceneDetailMu.Unlock()
			return hit.sc, nil
		}
		sceneDetailMu.Unlock()
		if sc, updated, complete, ok := loadSceneDetail(slug); ok {
			if !complete || time.Since(time.Unix(updated, 0)) > sceneDetailRefreshAfter {
				refreshSceneDetailAsync(sc.Slug)
			}
			return sc, nil
		}
	}
	return fetchSceneDetailUpstream(slug)
}

// fetchSceneDetailUpstream pulls one scene from TPDB
// (GET /scenes/<slug>) and permanently caches it on the NAS.
func fetchSceneDetailUpstream(slug string) (Scene, error) {
	key := getSetting("tpdb_key", "TPDB_API_KEY")
	if key == "" {
		return Scene{}, fmt.Errorf("未设置 ThePornDB API Key（设置页或 TPDB_API_KEY）")
	}
	var d struct {
		Data map[string]any `json:"data"`
	}
	start := time.Now()
	_, err := tpdbJSON(func() string {
		return "https://api.theporndb.net/scenes/" + url.PathEscape(slug) + "?" + cacheBust(url.Values{}).Encode()
	}, key, &d, 8*time.Second)
	if err != nil {
		logWarn("TPDB 影片详情读取失败：%s，耗时 %s，原因 %v", slug, fmtElapsed(time.Since(start)), err)
		return Scene{}, fmt.Errorf("ThePornDB 详情请求失败: %w", err)
	}
	if d.Data == nil {
		logWarn("TPDB 影片详情没找到：%s，耗时 %s；链接里的影片编号可能已失效", slug, fmtElapsed(time.Since(start)))
		return Scene{}, fmt.Errorf("找不到该影片")
	}
	sc := normTPDB(d.Data)
	logInfo("TPDB 影片详情读取成功：%s，表演者 %d 位，标签 %d 个，耗时 %s；已永久缓存到 NAS，旧详情打开先秒显、后台再拉新，走 NAS 流量", sceneLogLabel(sc), len(sc.PerformerList), len(sc.TagList), fmtElapsed(time.Since(start)))
	sceneDetailMu.Lock()
	if len(sceneDetailCache) > 512 {
		sceneDetailCache = map[string]struct {
			sc Scene
			at time.Time
		}{}
	}
	sceneDetailCache[slug] = struct {
		sc Scene
		at time.Time
	}{sc, time.Now()}
	if sc.Slug != "" {
		sceneDetailCache[sc.Slug] = sceneDetailCache[slug]
	}
	sceneDetailMu.Unlock()
	storeSceneDetail(sc, true)
	return sc, nil
}

// similarScenes: same performer first, else same site; 8 items, excluding self.
func similarScenes(sc Scene) []Scene {
	f := Filters{}
	if len(sc.PerformerList) > 0 && sc.PerformerList[0].ID != 0 {
		f.PerformerID = sc.PerformerList[0].ID
		f.Performer = sc.PerformerList[0].Name
	} else if sc.SiteID != 0 {
		f.SiteID = sc.SiteID
		f.Site = sc.Site
	} else {
		return []Scene{}
	}
	entry, err := sceneListEntry(f, 1, 25, false)
	if err != nil {
		logWarn("类似场景读取失败：%s，原因 %v；影片详情本身不受影响，只是类似场景区为空", sceneLogLabel(sc), err)
		return []Scene{}
	}
	items := entry.Items
	out := []Scene{}
	for _, it := range items {
		if it.ID == sc.ID || (sc.Slug != "" && it.Slug == sc.Slug) {
			continue
		}
		out = append(out, it)
		if len(out) >= 8 {
			break
		}
	}
	applyMarks(out)
	applyResourceCounts(out)
	applyEmbyMarks(out)
	return out
}

// formatCreated renders a TPDB created timestamp in local time so the
// user can tell how fresh the first row is.
func formatCreated(s string) string {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02 15:04:05"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Local().Format("2006-01-02 15:04")
		}
	}
	return s
}

// sceneListEntry returns one list page from the permanent NAS
// cache when present (stale copies refresh in the background),
// otherwise pulls TPDB once and caches it permanently. Force
// always pulls fresh and replaces the cached page.
func sceneListEntry(f Filters, page, perPage int, force bool) (cachedSceneList, error) {
	return sceneListEntryMode(f, page, perPage, force, true)
}

// sceneListEntryMode with refreshStale=false serves cached
// pages without spawning a background refresh per page: the
// global scan reads up to 100 cached pages at once, and 100
// simultaneous refreshes would storm TPDB into 429s.
func sceneListEntryMode(f Filters, page, perPage int, force, refreshStale bool) (cachedSceneList, error) {
	perPage = normalizePerPage(perPage)
	if !force {
		if entry, ok := loadSceneList(f, page, perPage); ok {
			if refreshStale && time.Since(time.Unix(entry.Updated, 0)) > sceneListRefreshAfter {
				refreshSceneListAsync(f, page, perPage)
			}
			return entry, nil
		}
	}
	entry, err := fetchAndStoreSceneList(f, page, perPage, force)
	if err != nil && !force {
		// Upstream down but a cached page exists (e.g. stored by
		// the phone network meanwhile): serve it, never blank.
		if cached, ok := loadSceneList(f, page, perPage); ok {
			return cached, nil
		}
	}
	return entry, err
}

// listScenes serves the page from the permanent NAS scene cache
// (background pull-new keeps it current; force pulls TPDB now).
// Local-only criteria (duration, favourite/collected, date-range
// end) filter the returned page; marks/counts are always live.
func listScenes(page, perPage int, f Filters, force bool) map[string]any {
	perPage = normalizePerPage(perPage)
	if f.Resource != "" || f.Emby != "" {
		return listScenesGlobal(page, perPage, f, force)
	}
	entry, err := sceneListEntry(f, page, perPage, force)
	items, lastPage, total := entry.Items, entry.LastPage, entry.Total
	errors := []string{}
	if err != nil {
		errors = append(errors, err.Error())
		items = []Scene{}
	} else if entry.Warning != "" {
		errors = append(errors, entry.Warning)
	}
	if items == nil {
		items = []Scene{}
	}
	var marksWG sync.WaitGroup
	marksWG.Add(1)
	go func() { defer marksWG.Done(); applyResourceCounts(items) }()
	applyMarks(items)
	applyEmbyMarks(items)
	marksWG.Wait()
	filtered := applyFilters(items, f)
	firstCreated := ""
	if len(items) > 0 {
		firstCreated = formatCreated(items[0].Created)
	}
	fetchedAt := entry.FetchedAt
	if fetchedAt == "" {
		fetchedAt = time.Now().Format("15:04:05")
	}
	return map[string]any{
		"items": filtered, "last_page": lastPage, "total": total,
		"errors": errors, "page": page, "per_page": perPage, "unfiltered": len(items),
		"sort": f.sortOrder(), "fetched_at": fetchedAt,
		"first_created": firstCreated, "from_nas_cache": entry.FromCache,
	}
}

// ---------- global (cross-page) 资源/Emby filter ----------
//
// The per-page 全选本页 menu only picks from the page on screen.
// The global filter in the left filter panel instead scans every
// page under the other filters (site/performer/date/...), keeps
// only scenes matching 资源 (has/none) and/or Emby (has/none),
// and paginates just those matches — so "Slayed + 有资源 +
// Emby已有" shows all such scenes across the site's 186, not
// only the ones that happen to sit on page 2. Both selects set
// means both must hold.
//
// Speed follows AVDB's 已入库 filter: everything local. Pages
// come from the permanent NAS list cache (uncached pages are
// pulled once, in parallel, then cached forever), Emby state
// is an in-memory index lookup per scene, and resource counts
// / marks are applied once for the whole scan. The scan covers
// the whole filtered set (TPDB itself caps totals at 10000);
// past the cap the result says so instead of pretending to be
// complete. Results are cached in memory briefly so paging
// through matches does not rescan; force refresh rescans.
const globalScanCap = 10000

// Pages pulled at once on a cold scan. Cached pages return
// instantly; uncached ones share TPDB's rate limit, so this
// stays small (the phone prefetch storm that drew 429s was
// far wider).
const globalScanWorkers = 4

type globalScanResult struct {
	items   []Scene
	scanned int
	total   int // upstream total under the other filters
	warning string
	at      time.Time
}

var (
	globalScanMu    sync.Mutex
	globalScanCache = map[string]globalScanResult{}
)

func globalScanKey(f Filters) string {
	return fmt.Sprintf("%+v|resource=%s|emby=%s|fav=%s|col=%s",
		canonicalSceneFilters(f), f.Resource, f.Emby, f.Favourite, f.Collected)
}

func scanGlobalMatches(f Filters, force bool) globalScanResult {
	key := globalScanKey(f)
	if !force {
		globalScanMu.Lock()
		hit, ok := globalScanCache[key]
		globalScanMu.Unlock()
		if ok && time.Since(hit.at) < time.Minute {
			return hit
		}
	}
	started := time.Now()
	res := globalScanResult{items: []Scene{}, at: time.Now()}
	first, err := sceneListEntryMode(f, 1, 100, force, false)
	if err != nil {
		res.warning = err.Error()
		logInfo("全局筛选：资源=%s Emby=%s，第一页就拉取失败（%v），走 NAS 流量", f.Resource, f.Emby, err)
		return res
	}
	res.total = first.Total
	pages := []cachedSceneList{first}
	if res.total > len(first.Items) && len(first.Items) > 0 {
		want := res.total
		if want > globalScanCap {
			want = globalScanCap
		}
		pageCount := (want + 99) / 100
		rest := make([]cachedSceneList, pageCount-1)
		errs := make([]error, pageCount-1)
		sem := make(chan struct{}, globalScanWorkers)
		var wg sync.WaitGroup
		for p := 2; p <= pageCount; p++ {
			wg.Add(1)
			go func(p int) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				rest[p-2], errs[p-2] = sceneListEntryMode(f, p, 100, false, false)
			}(p)
		}
		wg.Wait()
		for i := range rest {
			if errs[i] != nil {
				if res.warning == "" {
					res.warning = fmt.Sprintf("全局筛选第 %d 页拉取失败（%v），先显示已扫到的符合项", i+2, errs[i])
				}
				continue
			}
			pages = append(pages, rest[i])
		}
	}
	all := []Scene{}
	seen := map[string]bool{}
	for _, entry := range pages {
		for _, sc := range entry.Items {
			k := sc.Slug
			if k == "" {
				k = sc.ID
			}
			if k != "" && seen[k] {
				continue
			}
			seen[k] = true
			all = append(all, sc)
		}
	}
	if len(all) > globalScanCap {
		all = all[:globalScanCap]
	}
	res.scanned = len(all)
	var marksWG sync.WaitGroup
	marksWG.Add(1)
	go func() { defer marksWG.Done(); applyResourceCounts(all) }()
	applyMarks(all)
	applyEmbyMarks(all)
	marksWG.Wait()
	embyKnownAny := false
	for _, sc := range all {
		embyKnownAny = embyKnownAny || sc.EmbyKnown
		if f.match(sc) {
			res.items = append(res.items, sc)
		}
	}
	if res.total > res.scanned && res.warning == "" {
		res.warning = fmt.Sprintf("全局筛选只扫了前 %d 部（当前筛选共 %d 部），再缩小片商/演员/日期范围就能扫全", res.scanned, res.total)
	}
	if f.Emby != "" && res.scanned > 0 && !embyKnownAny {
		// Before a successful Emby sync nothing counts as
		// Emby已有 or Emby没有; say so instead of a bare empty list.
		warn := "Emby 还没同步成功，先去设置 → EMBY 点测试连接同步，再用全局筛选 Emby已有/没有"
		if res.warning != "" {
			res.warning += "；" + warn
		} else {
			res.warning = warn
		}
	}
	globalScanMu.Lock()
	if len(globalScanCache) > 32 {
		globalScanCache = map[string]globalScanResult{}
	}
	globalScanCache[key] = res
	globalScanMu.Unlock()
	logInfo("全局筛选：资源=%s Emby=%s，当前筛选共 %d 部，扫了 %d 部，符合 %d 部，耗时 %s，走 NAS 本机缓存扫描（未缓存页并行拉取后永久缓存）",
		f.Resource, f.Emby, res.total, res.scanned, len(res.items), fmtElapsed(time.Since(started)))
	return res
}

func listScenesGlobal(page, perPage int, f Filters, force bool) map[string]any {
	if page < 1 {
		page = 1
	}
	// 初始数据库完整时全局筛选走本地查表（AVDB 已入库式），
	// 不完整时回退逐页扫描，绝不拿半截索引冒充全量。
	if !force {
		if res, ok := localListScenesGlobal(page, perPage, f); ok {
			return res
		}
	}
	res := scanGlobalMatches(f, force)
	total := len(res.items)
	lastPage := lastPageFor(total, perPage)
	if page > lastPage {
		page = lastPage
	}
	start := (page - 1) * perPage
	end := start + perPage
	if start > total {
		start = total
	}
	if end > total {
		end = total
	}
	items := res.items[start:end]
	if items == nil {
		items = []Scene{}
	}
	errors := []string{}
	if res.warning != "" {
		errors = append(errors, res.warning)
	}
	firstCreated := ""
	if len(items) > 0 {
		firstCreated = formatCreated(items[0].Created)
	}
	return map[string]any{
		"items": items, "last_page": lastPage, "total": total,
		"errors": errors, "page": page, "per_page": perPage,
		"unfiltered": res.scanned, "sort": f.sortOrder(),
		"fetched_at":    time.Now().Format("15:04:05"),
		"first_created": firstCreated, "from_nas_cache": true,
		"global_scanned": res.scanned, "global_total": res.total,
	}
}
