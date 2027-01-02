package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Emby integration: settings -> EMBY (first-level category).
// The user fills the Emby server address + API key (like Yori's
// media-server page); TPS (on the NAS, LAN traffic) pulls the
// Emby library item list, builds an in-memory index, and marks
// scene cards: exactly two marker sets, settings picks one
// (frosted-glass circle check left of the title, or a
// black-gold bookmark ribbon on the cover; never both on one
// card), only when Emby has the scene (nothing when not), and
// has-resources keeps the pink frame + top-right count badge
// (no resources, no badge). The API key is stored in the
// settings table, never echoed back to the browser (only
// emby_key_set), and never logged.

type embyConfig struct {
	Enabled     bool
	URL         string
	APIKey      string
	UserID      string   // optional; empty = first Emby user
	LibraryIDs  []string // selected media libraries; empty = all
	MarkerStyle string   // check | ribbon; exactly two sets
}

// embyLibrary is one Emby media library (View) the user can
// tick in settings -> EMBY -> 媒体库选择. Only selected
// libraries are synced and count as Emby有.
type embyLibrary struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type,omitempty"` // CollectionType
}

func parseEmbyLibraryIDs(raw string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, id := range strings.Split(raw, ",") {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] || len(id) > 128 {
			continue
		}
		seen[id] = true
		out = append(out, id)
		if len(out) >= 200 {
			break
		}
	}
	return out
}

func formatEmbyLibraryIDs(ids []string) string {
	return strings.Join(parseEmbyLibraryIDs(strings.Join(ids, ",")), ",")
}

// embyLibraryCatalog is the last fetched library list, kept in
// settings so the selection checkboxes render before the next
// fetch. IDs/names only, no key.
func loadEmbyLibraryCatalog() []embyLibrary {
	raw := getSetting("emby_libraries_json", "")
	if raw == "" {
		return []embyLibrary{}
	}
	var libs []embyLibrary
	if err := json.Unmarshal([]byte(raw), &libs); err != nil || libs == nil {
		return []embyLibrary{}
	}
	return libs
}

func saveEmbyLibraryCatalog(libs []embyLibrary) {
	if b, err := json.Marshal(libs); err == nil {
		setSetting("emby_libraries_json", string(b))
	}
}

// selectEmbyLibraries resolves the ticked libraries: empty
// selection means all libraries (including ones added later).
func selectEmbyLibraries(all []embyLibrary, ids []string) (selected []embyLibrary, missing []string) {
	if len(ids) == 0 {
		return all, nil
	}
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	for _, lib := range all {
		if want[lib.ID] {
			selected = append(selected, lib)
			delete(want, lib.ID)
		}
	}
	for id := range want {
		missing = append(missing, id)
	}
	sort.Strings(missing)
	return selected, missing
}

func loadEmbyConfig() embyConfig {
	return embyConfig{
		Enabled:     getSetting("emby_enabled", "") == "1",
		URL:         strings.TrimRight(strings.TrimSpace(getSetting("emby_url", "")), "/"),
		APIKey:      strings.TrimSpace(getSetting("emby_api_key", "")),
		UserID:      strings.TrimSpace(getSetting("emby_user_id", "")),
		LibraryIDs:  parseEmbyLibraryIDs(getSetting("emby_library_ids", "")),
		MarkerStyle: normalizeEmbyMarkerStyle(getSetting("emby_marker_style", "check")),
	}
}

func normalizeEmbyMarkerStyle(v string) string {
	if strings.TrimSpace(v) == "ribbon" {
		return "ribbon"
	}
	return "check"
}

func normalizeEmbyBase(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", nil
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("Emby 服务器地址不对，应如 http://10.10.10.10:18303")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

// embyItem is one library item reduced to matching fields.
// hay/studioKeys/peopleKeys are precomputed once by
// buildEmbyIndex (compactKey does regex tokenising, so it must
// not run per scene per library item when a page is marked);
// sceneInEmby only reads them.
type embyItem struct {
	ID        string
	Name      string
	Path      string
	Date      string // PremiereDate date part, YYYY-MM-DD
	Year      int
	Studios   []string
	People    []string
	LibraryID string

	hay        string          // compactKey(Name + " " + fileBaseNoExt(Path))
	dupKey     string          // Name + file base: same film copied into two libraries counts once
	studioKeys map[string]bool // compactKey of each Studios entry
	peopleKeys map[string]bool // compactKey of each People entry
}

// embyIndex is the AVDB-style local lookup set: everything is
// indexed once at sync time so marking a scene is a few map
// lookups plus verifying a handful of candidates, never a scan
// of the whole library. byDate keys premiere dates and dates
// written in the name/path (YYMMDD / YYYYMMDD); byGram is a
// trigram inverted index over hay for title-substring
// candidates. Both only generate candidates — sceneInEmby
// verifies each with the exact same rules as the old full scan.
type embyIndex struct {
	items   []embyItem
	byTitle map[string][]int // compact title -> item indexes
	byDate  map[string][]int // YYYY-MM-DD -> item indexes
	byGram  map[string][]int // hay trigram -> item indexes
	builtAt time.Time
	count   int
}

var (
	embyMu       sync.Mutex
	embyIdx      *embyIndex
	embyLastSync string
	embySyncing  bool
)

func embyHTTPClient() *http.Client {
	// LAN address: direct, never via the NAS proxy.
	return &http.Client{Timeout: 30 * time.Second, Transport: &http.Transport{Proxy: nil}}
}

func embyGet(cfg embyConfig, apiPath string, q url.Values) (map[string]any, error) {
	if q == nil {
		q = url.Values{}
	}
	q.Set("api_key", cfg.APIKey)
	u := cfg.URL + apiPath + "?" + q.Encode()
	req, err := http.NewRequestWithContext(context.Background(), "GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := embyHTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("连不上 Emby 服务器（%s）：%v，检查地址和端口、Emby 是否在运行", logHostPath(cfg.URL), err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return nil, fmt.Errorf("Emby 拒绝访问（HTTP %d）：API 密钥不对或已被删除，去 Emby 设置 → API 密钥重新生成一个", resp.StatusCode)
	}
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("Emby 返回 HTTP %d：%s", resp.StatusCode, truncate(string(body), 160))
	}
	var m map[string]any
	if err := json.Unmarshal(body, &m); err != nil {
		// /Users returns a bare array; wrap it.
		var arr []any
		if err2 := json.Unmarshal(body, &arr); err2 == nil {
			return map[string]any{"Items": arr}, nil
		}
		return nil, fmt.Errorf("Emby 返回的不是 JSON，地址可能填错了（应是 Emby 服务器地址，如 http://10.10.10.10:18303）")
	}
	return m, nil
}

func embyStr(m map[string]any, k string) string {
	v, _ := m[k].(string)
	return v
}

// embyResolveUser picks the configured user or the first one.
func embyResolveUser(cfg embyConfig) (id, name string, err error) {
	if cfg.UserID != "" {
		return cfg.UserID, "", nil
	}
	m, err := embyGet(cfg, "/Users", nil)
	if err != nil {
		return "", "", err
	}
	items, _ := m["Items"].([]any)
	for _, it := range items {
		u, _ := it.(map[string]any)
		if u == nil {
			continue
		}
		if id := embyStr(u, "Id"); id != "" {
			return id, embyStr(u, "Name"), nil
		}
	}
	return "", "", fmt.Errorf("Emby 里没有可用用户，先在 Emby 里建一个用户")
}

func embyLibraries(cfg embyConfig, userID string) ([]embyLibrary, error) {
	m, err := embyGet(cfg, "/Users/"+url.PathEscape(userID)+"/Views", nil)
	if err != nil {
		return nil, err
	}
	out := []embyLibrary{}
	items, _ := m["Items"].([]any)
	for _, it := range items {
		v, ok := it.(map[string]any)
		if !ok || embyStr(v, "Id") == "" {
			continue
		}
		out = append(out, embyLibrary{
			ID:   embyStr(v, "Id"),
			Name: firstNonEmpty(embyStr(v, "Name"), embyStr(v, "Id")),
			Type: embyStr(v, "CollectionType"),
		})
	}
	return out, nil
}

// embyListLibraries fetches the library list for the settings
// selection checkboxes (unsaved address/key allowed) and
// remembers it as the catalog.
func embyListLibraries(cfg embyConfig) ([]embyLibrary, error) {
	if cfg.URL == "" {
		return nil, fmt.Errorf("先填 Emby 服务器地址")
	}
	if cfg.APIKey == "" {
		return nil, fmt.Errorf("先填 Emby API 密钥（Emby 设置 → API 密钥里生成）")
	}
	userID, _, err := embyResolveUser(cfg)
	if err != nil {
		return nil, err
	}
	libs, err := embyLibraries(cfg, userID)
	if err != nil {
		return nil, err
	}
	saveEmbyLibraryCatalog(libs)
	return libs, nil
}

// embyFetchItems pages through movie/episode/video items in
// the selected libraries only (ParentId per library), deduped
// by item id. No libraries (Views empty) falls back to one
// unscoped pull so marking still works.
func embyFetchItems(cfg embyConfig, userID string, libs []embyLibrary) ([]embyItem, error) {
	var out []embyItem
	seen := map[string]bool{}
	const pageSize = 500
	targets := libs
	if len(targets) == 0 {
		targets = []embyLibrary{{}}
	}
	for _, lib := range targets {
		libCount := 0
		for start := 0; ; start += pageSize {
			q := url.Values{
				"Recursive":        {"true"},
				"IncludeItemTypes": {"Movie,Episode,Video"},
				"Fields":           {"Path,PremiereDate,ProductionYear,Studios,People"},
				"StartIndex":       {strconv.Itoa(start)},
				"Limit":            {strconv.Itoa(pageSize)},
				"SortBy":           {"SortName"},
			}
			if lib.ID != "" {
				q.Set("ParentId", lib.ID)
			}
			m, err := embyGet(cfg, "/Users/"+url.PathEscape(userID)+"/Items", q)
			if err != nil {
				return nil, err
			}
			items, _ := m["Items"].([]any)
			for _, raw := range items {
				it, _ := raw.(map[string]any)
				if it == nil {
					continue
				}
				ei := embyItem{
					ID:        embyStr(it, "Id"),
					Name:      embyStr(it, "Name"),
					Path:      embyStr(it, "Path"),
					LibraryID: lib.ID,
				}
				key := ei.ID
				if key == "" {
					key = ei.Name + "|" + ei.Path
				}
				if seen[key] {
					continue
				}
				seen[key] = true
				if d := embyStr(it, "PremiereDate"); len(d) >= 10 {
					ei.Date = d[:10]
				}
				if y, ok := it["ProductionYear"].(float64); ok {
					ei.Year = int(y)
				}
				if studios, ok := it["Studios"].([]any); ok {
					for _, s := range studios {
						if sm, ok := s.(map[string]any); ok && embyStr(sm, "Name") != "" {
							ei.Studios = append(ei.Studios, embyStr(sm, "Name"))
						}
					}
				}
				if people, ok := it["People"].([]any); ok {
					for _, p := range people {
						if pm, ok := p.(map[string]any); ok && embyStr(pm, "Name") != "" {
							ei.People = append(ei.People, embyStr(pm, "Name"))
						}
					}
				}
				out = append(out, ei)
				libCount++
			}
			total := 0
			if t, ok := m["TotalRecordCount"].(float64); ok {
				total = int(t)
			}
			if len(items) < pageSize || (total > 0 && libCount >= total) {
				break
			}
		}
	}
	return out, nil
}

// compactKey: separator-free lowercase form for title/studio compare.
func compactKey(s string) string {
	return strings.Join(normTokens(s), "")
}

func buildEmbyIndex(items []embyItem) *embyIndex {
	// Copy so precomputing hay/keys never mutates the caller's
	// slice. All compactKey work for library items happens
	// here, once per sync; marking a page of scenes then only
	// does substring/map lookups against these values, however
	// large the library is.
	items = append([]embyItem(nil), items...)
	idx := &embyIndex{items: items, byTitle: map[string][]int{},
		byDate: map[string][]int{}, byGram: map[string][]int{},
		builtAt: time.Now(), count: len(items)}
	for i := range items {
		it := &items[i]
		it.hay = compactKey(it.Name + " " + fileBaseNoExt(it.Path))
		it.dupKey = it.Name + "\x00" + fileBaseNoExt(it.Path)
		it.studioKeys = make(map[string]bool, len(it.Studios))
		for _, s := range it.Studios {
			it.studioKeys[compactKey(s)] = true
		}
		it.peopleKeys = make(map[string]bool, len(it.People))
		for _, p := range it.People {
			it.peopleKeys[compactKey(p)] = true
		}
		for _, name := range []string{it.Name, fileBaseNoExt(it.Path)} {
			if k := compactKey(name); k != "" {
				idx.byTitle[k] = append(idx.byTitle[k], i)
			}
		}
		for _, d := range embyItemDates(it) {
			idx.byDate[d] = append(idx.byDate[d], i)
		}
		seenGram := map[string]bool{}
		for g := 0; g+3 <= len(it.hay); g++ {
			gram := it.hay[g : g+3]
			if !seenGram[gram] {
				seenGram[gram] = true
				idx.byGram[gram] = append(idx.byGram[gram], i)
			}
		}
	}
	return idx
}

// embyItemDates lists every YYYY-MM-DD an item can be found
// by: its premiere date plus dates written in the name/path
// hay as YYMMDD or YYYYMMDD digit runs ("Slayed.22.03.08 …"
// compacts to slayed220308…). Digit runs can be longer than
// the date itself ("…2203081080p"), so every 6/8-digit window
// that forms a real date is indexed; sceneInEmby verifies
// candidates with formHit, so extra windows only cost a
// check, never a wrong mark.
func embyItemDates(it *embyItem) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(d string) {
		if d != "" && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	if len(it.Date) == 10 {
		add(it.Date)
	}
	hay := it.hay
	for i := 0; i < len(hay); {
		if hay[i] < '0' || hay[i] > '9' {
			i++
			continue
		}
		j := i
		for j < len(hay) && hay[j] >= '0' && hay[j] <= '9' {
			j++
		}
		run := hay[i:j]
		for w := 0; w+6 <= len(run); w++ {
			s := run[w : w+6]
			if validMonthDay(s[2:4], s[4:6]) {
				add("20" + s[0:2] + "-" + s[2:4] + "-" + s[4:6])
			}
		}
		for w := 0; w+8 <= len(run); w++ {
			s := run[w : w+8]
			if (s[0:2] == "19" || s[0:2] == "20") && validMonthDay(s[4:6], s[6:8]) {
				add(s[0:4] + "-" + s[4:6] + "-" + s[6:8])
			}
		}
		i = j
	}
	return out
}

func validMonthDay(mm, dd string) bool {
	m := int(mm[0]-'0')*10 + int(mm[1]-'0')
	d := int(dd[0]-'0')*10 + int(dd[1]-'0')
	return m >= 1 && m <= 12 && d >= 1 && d <= 31
}

// embyGramCandidates returns the smallest candidate list for
// a needle that must appear in hay: the rarest trigram of the
// needle. Any hay containing the needle contains all its
// trigrams, so this is a superset of the true matches.
func (idx *embyIndex) embyGramCandidates(needle string) []int {
	var best []int
	for g := 0; g+3 <= len(needle); g++ {
		list := idx.byGram[needle[g:g+3]]
		if len(list) == 0 {
			return nil
		}
		if best == nil || len(list) < len(best) {
			best = list
		}
	}
	return best
}

func fileBaseNoExt(p string) string {
	if p == "" {
		return ""
	}
	b := path.Base(strings.ReplaceAll(p, "\\", "/"))
	if ext := path.Ext(b); ext != "" {
		b = strings.TrimSuffix(b, ext)
	}
	return b
}

// embySync pulls the library and rebuilds the index. Returns a
// plain-language summary for the settings page and the log.
func embySync(cfg embyConfig) (string, error) {
	if cfg.URL == "" {
		return "", fmt.Errorf("先填 Emby 服务器地址")
	}
	if cfg.APIKey == "" {
		return "", fmt.Errorf("先填 Emby API 密钥（Emby 设置 → API 密钥里生成）")
	}
	info, err := embyGet(cfg, "/System/Info", nil)
	if err != nil {
		return "", err
	}
	serverName := firstNonEmpty(embyStr(info, "ServerName"), "Emby")
	userID, userName, err := embyResolveUser(cfg)
	if err != nil {
		return "", err
	}
	libs, err := embyLibraries(cfg, userID)
	if err != nil {
		return "", err
	}
	saveEmbyLibraryCatalog(libs)
	selected, missing := selectEmbyLibraries(libs, cfg.LibraryIDs)
	if len(cfg.LibraryIDs) > 0 && len(selected) == 0 {
		return "", fmt.Errorf("选中的媒体库找不到了，点「获取媒体库」重新勾选后再保存")
	}
	items, err := embyFetchItems(cfg, userID, selected)
	if err != nil {
		return "", err
	}
	embyMu.Lock()
	embyIdx = buildEmbyIndex(items)
	embyLastSync = time.Now().Format("2006-01-02 15:04:05")
	embyMu.Unlock()
	libNote := fmt.Sprintf("全部 %d 个媒体库", len(libs))
	if len(cfg.LibraryIDs) > 0 {
		names := []string{}
		for _, lib := range selected {
			names = append(names, lib.Name)
		}
		libNote = fmt.Sprintf("已选 %d/%d 个媒体库（%s）", len(selected), len(libs), strings.Join(names, "、"))
		if len(missing) > 0 {
			libNote += fmt.Sprintf("，另有 %d 个选中的库已不存在", len(missing))
		}
	}
	go rebuildSceneIndexEmby()
	msg := fmt.Sprintf("已连接 %s%s，%s，共 %d 部已入库，主页卡片会按设置里选的那一套给已入库的显示标记（标题旁圆勾或封面黑金书签，二选一）",
		serverName, map[bool]string{true: "（用户 " + userName + "）", false: ""}[userName != ""], libNote, len(items))
	logInfo("Emby 同步完成：%s；走 NAS 局域网流量", msg)
	return msg, nil
}

func embySyncAsync() {
	embyMu.Lock()
	if embySyncing {
		embyMu.Unlock()
		return
	}
	embySyncing = true
	embyMu.Unlock()
	go func() {
		defer func() {
			embyMu.Lock()
			embySyncing = false
			embyMu.Unlock()
		}()
		cfg := loadEmbyConfig()
		if !cfg.Enabled || cfg.URL == "" || cfg.APIKey == "" {
			return
		}
		if _, err := embySync(cfg); err != nil {
			logInfo("Emby 同步失败：%s；主页暂时不标记 Emby 已有，检查设置 → EMBY 的地址和 API 密钥", err.Error())
		}
	}()
}

func embyStatus() (enabled bool, count int, lastSync string) {
	cfg := loadEmbyConfig()
	embyMu.Lock()
	defer embyMu.Unlock()
	if embyIdx != nil {
		count = embyIdx.count
	}
	return cfg.Enabled, count, embyLastSync
}

// sceneInEmby decides whether a TPDB scene already exists in the
// Emby library. Strong combinations only (same spirit as resource
// matching): exact compact title corroborated by date/studio/
// performer; title words in the item name/path with the scene
// date; or studio+date, where the date may be the premiere date
// or written in the name/path as YY.MM.DD / YYYY.MM.DD (the
// library naming "Slayed.22.03.08 <Chinese title>" carries no
// English title and no performer names, so studio+date alone
// must mark when exactly one library item fits it; several
// same-studio same-date items need performer/title to tell
// apart, never a guess). Title alone with a conflicting
// structured field does not mark.
func sceneInEmby(idx *embyIndex, sc Scene) bool {
	if idx == nil || len(idx.items) == 0 {
		return false
	}
	titleKey := compactKey(sc.Title)
	siteKey := compactKey(sc.Site)
	// Scene-side performer keys once per scene, not once per
	// candidate / fallback item.
	perfKeys := make([]string, 0, len(sc.Performers))
	for _, p := range sc.Performers {
		perfKeys = append(perfKeys, compactKey(p))
	}
	sceneDate := sc.Date
	if len(sceneDate) > 10 {
		sceneDate = sceneDate[:10]
	}
	// Digit forms of the scene date as written in library
	// names/paths: YYMMDD ("Slayed.22.03.08 ...") and YYYYMMDD.
	var dateForms []string
	if len(sceneDate) == 10 {
		dateForms = []string{
			sceneDate[2:4] + sceneDate[5:7] + sceneDate[8:10],
			strings.ReplaceAll(sceneDate, "-", ""),
		}
	}
	formHit := func(hay string) bool {
		for _, f := range dateForms {
			if strings.Contains(hay, f) {
				return true
			}
		}
		return false
	}
	exact := map[int]bool{}
	if titleKey != "" {
		for _, i := range idx.byTitle[titleKey] {
			exact[i] = true
		}
	}
	for i := range exact {
		it := idx.items[i]
		hay := it.hay
		// Date conflict veto: item has a premiere date and it is
		// a different day than the scene -> not this scene,
		// unless studio+title plus performer or the written
		// scene date also line up exactly.
		dateOK := it.Date == "" || sceneDate == "" || it.Date == sceneDate
		studioOK := siteKey == "" || strings.Contains(hay, siteKey) || studioListed(it, siteKey)
		perfOK := performerListed(it, perfKeys, hay)
		if dateOK && (studioOK || perfOK || it.Date == sceneDate) {
			return true
		}
		if !dateOK && studioOK && titleKey != "" && strings.Contains(hay, titleKey) && (perfOK || formHit(hay)) {
			// Same studio+title, premiere date differs by the
			// usual release-vs-premiere drift: still the same film.
			return true
		}
	}
	// Items whose name/path contains the whole title token set
	// (file names like "Vixen 26 01 01 Title 2160p"), or a
	// one-word title as a whole compact key ("Slayed Subbing").
	// Substring title alone is weaker than an exact title, so
	// it needs the scene date, or studio+performer, alongside.
	titleToks := titleTokens(sc.Title)
	// Candidates only, via the trigram index (AVDB-style set
	// lookup): a hay holding every title token — or the whole
	// one-word title key — holds that needle's trigrams too.
	var titleCands []int
	if len(titleToks) >= 2 {
		for _, t := range titleToks {
			list := idx.embyGramCandidates(t)
			if len(list) == 0 {
				titleCands = nil
				break
			}
			if titleCands == nil || len(list) < len(titleCands) {
				titleCands = list
			}
		}
	} else if len(titleKey) >= 4 {
		titleCands = idx.embyGramCandidates(titleKey)
	}
	for _, ci := range titleCands {
		it := idx.items[ci]
		hay := it.hay // precomputed in buildEmbyIndex
		titleIn := false
		if len(titleToks) >= 2 {
			titleIn = true
			for _, t := range titleToks {
				if !strings.Contains(hay, t) {
					titleIn = false
					break
				}
			}
		} else if len(titleKey) >= 4 && strings.Contains(hay, titleKey) {
			titleIn = true
		}
		if !titleIn {
			continue
		}
		studioOK := siteKey != "" && (strings.Contains(hay, siteKey) || studioListed(it, siteKey))
		perfOK := performerListed(it, perfKeys, hay)
		dateHit := (sceneDate != "" && it.Date == sceneDate) || formHit(hay)
		if dateHit && (studioOK || perfOK) {
			return true
		}
		if studioOK && perfOK {
			return true
		}
	}
	// Studio+date: the library naming "Studio.YY.MM.DD
	// <Chinese title>" has neither the English title nor
	// performer names to compare, so this combination marks
	// on its own when exactly one distinct library item fits
	// it (the same film copied into two selected libraries
	// counts once). Several distinct same-studio same-date
	// items are told apart by performer/title only.
	if siteKey != "" && sceneDate != "" {
		type cand struct{ form, listed, peopleConflict bool }
		distinct := map[string]cand{}
		// Candidates only, via the date index: an item fits
		// only when its premiere date is the scene date or
		// the written YYMMDD/YYYYMMDD form sits in its hay,
		// and both are indexed under the scene date.
		for _, ci := range idx.byDate[sceneDate] {
			it := idx.items[ci]
			hay := it.hay
			listed := studioListed(it, siteKey)
			if !listed && !strings.Contains(hay, siteKey) {
				continue
			}
			form := formHit(hay)
			if !form && it.Date != sceneDate {
				continue
			}
			perfOK := performerListed(it, perfKeys, hay)
			if perfOK || (titleKey != "" && strings.Contains(hay, titleKey)) {
				return true
			}
			c := cand{form: form, listed: listed,
				peopleConflict: len(perfKeys) > 0 && len(it.peopleKeys) > 0 && !perfOK}
			if prev, ok := distinct[it.dupKey]; ok {
				c.form = c.form || prev.form
				c.listed = c.listed || prev.listed
				c.peopleConflict = c.peopleConflict && prev.peopleConflict
			}
			distinct[it.dupKey] = c
		}
		if len(distinct) == 1 {
			for _, c := range distinct {
				// Written studio+date in the name/path marks
				// even without performer metadata; premiere
				// date + listed studio marks only when the
				// item's people do not contradict the scene.
				if c.form || (c.listed && !c.peopleConflict) {
					return true
				}
			}
		}
	}
	return false
}

// studioListed/performerListed read only the keys precomputed
// by buildEmbyIndex; perfKeys are the scene performers'
// compactKeys, computed once in sceneInEmby.
func studioListed(it embyItem, siteKey string) bool {
	return it.studioKeys[siteKey]
}

func performerListed(it embyItem, perfKeys []string, hay string) bool {
	if len(perfKeys) == 0 {
		return false
	}
	for _, k := range perfKeys {
		if k == "" || (!it.peopleKeys[k] && !strings.Contains(hay, k)) {
			return false
		}
	}
	return true
}

// applyEmbyMarks fills Scene.InEmby/EmbyKnown for a page of
// scenes from the in-memory index (no Emby round trip per page
// load). EmbyKnown stays false until a sync has succeeded, so
// cards never claim Emby state before the library is known. When
// Emby is enabled but the index is empty/stale, a background
// sync is kicked off and marks appear on the next load.
func applyEmbyMarks(items []Scene) {
	cfg := loadEmbyConfig()
	if !cfg.Enabled || cfg.URL == "" || cfg.APIKey == "" {
		return
	}
	embyMu.Lock()
	idx := embyIdx
	stale := idx == nil || time.Since(idx.builtAt) > 30*time.Minute
	embyMu.Unlock()
	if stale {
		embySyncAsync()
	}
	if idx == nil {
		return
	}
	for i := range items {
		items[i].EmbyKnown = true
		items[i].InEmby = sceneInEmby(idx, items[i])
	}
}

// embyLibrarySummary joins library names for summaries.
func embyLibrarySummary(libs []embyLibrary) string {
	names := []string{}
	for _, l := range libs {
		if l.Name != "" {
			names = append(names, l.Name)
		}
	}
	sort.Strings(names)
	return strings.Join(names, "、")
}
