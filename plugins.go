package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ---------- declarative resource-site plugins ----------
// A plugin is a JSON file describing how to search one resource site:
// a search URL template, keyword templates and regexes to pull magnet
// links out of the result page. No code is ever executed; the worst a
// plugin can do is make TPS fetch the URL it declares. See PLUGIN.md.

const maxPluginBytes = 256 << 10 // 256KB

type Plugin struct {
	ID               int64             `json:"id,omitempty"`
	Name             string            `json:"name"`
	Version          string            `json:"version"`
	Description      string            `json:"description,omitempty"`
	Type             string            `json:"type,omitempty"` // must be "resource" when present
	SearchURL        string            `json:"search_url"`
	KeywordTemplates []string          `json:"keyword_templates"`
	ResultRegex      string            `json:"result_regex,omitempty"`
	MagnetRegex      string            `json:"magnet_regex,omitempty"`
	TitleRegex       string            `json:"title_regex,omitempty"`
	SizeRegex        string            `json:"size_regex,omitempty"`
	DetailRegex      string            `json:"detail_regex,omitempty"`
	MaxDetailPages   int               `json:"max_detail_pages,omitempty"`
	Headers          map[string]string `json:"headers,omitempty"`
	UseBypass        bool              `json:"use_bypass,omitempty"`
	Enabled          bool              `json:"enabled"`
	// SortOrder is the user drag-sorted position (settings page,
	// touch-friendly handle). It decides plugin list order,
	// search-record grouping and batch-search source order.
	// Not part of the plugin JSON format: exports omit it.
	SortOrder int64 `json:"sort_order,omitempty"`
}

// pluginVars are the variables usable in keyword_templates.
func pluginVars(sc Scene, codes []string) map[string]string {
	code, codeSpace, codeDash := "", "", ""
	if jp := jpCodes(codes); len(jp) > 0 {
		code, codeDash = jp[0], jp[0]
		codeSpace = strings.Replace(jp[0], "-", " ", 1)
	} else {
		code = findCode(codes, dotCodeRe)
		codeSpace = findCode(codes, spaceCodeRe)
		codeDash = strings.ReplaceAll(code, ".", "-")
	}
	if code == "" && len(codes) > 0 {
		code = codes[0]
	}
	date, dateCompact, year := dateOnly(sc.Date), "", ""
	if dv := dateVariants(sc.Date); len(dv) > 0 {
		dateCompact = dv[0]
	}
	if m := isoDateRe.FindStringSubmatch(sc.Date); m != nil {
		year = m[1]
	}
	site := siteDisplay(sc)
	perf := firstPerformer(sc)
	// Conditional variants render empty for the other scene kind, so
	// one template list can serve western and JP scenes: empty
	// renders are skipped and never consume a keyword slot.
	jp := jpCodes(codes)
	western := len(jp) == 0
	cond := func(on bool, s string) string {
		if on {
			return s
		}
		return ""
	}
	jpCode, jpCompact, jpUnderscore, jpSpace := "", "", "", ""
	if len(jp) > 0 {
		jpCode = jp[0]
		jpCompact = strings.ToUpper(normKey(jp[0]))
		jpUnderscore = strings.Replace(jp[0], "-", "_", 1)
		jpSpace = strings.Replace(jp[0], "-", " ", 1)
	}
	dateDotted := ""
	if m := isoDateRe.FindStringSubmatch(sc.Date); m != nil {
		dateDotted = m[1][2:] + "." + m[2] + "." + m[3]
	}
	join := func(a, b string) string {
		if a == "" || b == "" {
			return ""
		}
		return a + " " + b
	}
	return map[string]string{
		"code": code, "code_space": codeSpace, "code_dash": codeDash,
		"code_compact": normKey(code),
		"site":         site, "site_compact": normKey(site),
		"title": sc.Title, "title_keywords": titleKeywords(sc.Title, 4),
		"title_keywords2": titleKeywords(sc.Title, 2),
		"title_keywords3": titleKeywords(sc.Title, 3),
		"performer":       perf, "date": date,
		"date_compact": dateCompact, "date_dotted": dateDotted, "year": year,
		"western_code_dot":   cond(western, findCode(codes, dotCodeRe)),
		"western_code_space": cond(western, findCode(codes, spaceCodeRe)),
		"jp_code":            jpCode, "jp_compact": jpCompact,
		"jp_underscore": jpUnderscore, "jp_space": jpSpace,
		"western_site_title":          cond(western, join(site, sc.Title)),
		"western_performer_site":      cond(western, join(perf, site)),
		"western_site_performer":      cond(western, join(site, perf)),
		"western_site_title_keywords": cond(western, join(site, titleKeywords(sc.Title, 4))),
		"jp_site_title_keywords3":     cond(!western, join(site, titleKeywords(sc.Title, 3))),
	}
}

var pluginVarRe = regexp.MustCompile(`\{([a-z0-9_]+)\}`)

func knownPluginVar(name string) bool {
	_, ok := pluginVars(Scene{}, nil)[name]
	return ok
}

// parsePlugin validates raw plugin JSON. Every problem is reported
// with the field name so the settings page can show it verbatim.
func parsePlugin(raw []byte) (Plugin, error) {
	var p Plugin
	if len(raw) > maxPluginBytes {
		return p, fmt.Errorf("插件文件超过 256KB 上限（%d 字节）", len(raw))
	}
	// enabled defaults to true when omitted
	var probe struct {
		Enabled *bool `json:"enabled"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return p, fmt.Errorf("JSON 解析失败: %v", err)
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, fmt.Errorf("JSON 解析失败: %v", err)
	}
	if probe.Enabled == nil {
		p.Enabled = true
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return p, fmt.Errorf("name 必填（插件/资源站名称）")
	}
	if len([]rune(p.Name)) > 64 {
		return p, fmt.Errorf("name 太长（最多 64 字）")
	}
	if p.Type != "" && p.Type != "resource" {
		return p, fmt.Errorf("type 只能是 \"resource\"，当前是 %q", p.Type)
	}
	if strings.TrimSpace(p.Version) == "" {
		p.Version = "1.0.0"
	}
	p.SearchURL = strings.TrimSpace(p.SearchURL)
	if p.SearchURL == "" {
		return p, fmt.Errorf("search_url 必填，如 https://example.com/search?q={keyword}")
	}
	if !strings.Contains(p.SearchURL, "{keyword}") {
		return p, fmt.Errorf("search_url 必须包含 {keyword} 占位符")
	}
	u, err := url.Parse(strings.ReplaceAll(p.SearchURL, "{keyword}", "test"))
	if err != nil || u.Host == "" {
		return p, fmt.Errorf("search_url 不是合法网址: %s", p.SearchURL)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return p, fmt.Errorf("search_url 必须是 http/https，当前是 %s", u.Scheme)
	}
	if len(p.KeywordTemplates) == 0 {
		return p, fmt.Errorf("keyword_templates 必填，至少一个，如 [\"{code}\", \"{site} {performer}\"]")
	}
	if len(p.KeywordTemplates) > 12 {
		return p, fmt.Errorf("keyword_templates 最多 12 个（实际搜索取渲染后前 5 个，空渲染不占位）")
	}
	for _, t := range p.KeywordTemplates {
		if strings.TrimSpace(t) == "" || len(t) > 200 {
			return p, fmt.Errorf("keyword_templates 有空项或超过 200 字: %q", t)
		}
		for _, m := range pluginVarRe.FindAllStringSubmatch(t, -1) {
			if !knownPluginVar(m[1]) {
				return p, fmt.Errorf("keyword_templates 用了未知变量 {%s}，可用: {code} {code_space} {code_dash} {code_compact} {western_code_dot} {western_code_space} {jp_code} {jp_compact} {jp_underscore} {jp_space} {site} {site_compact} {title} {title_keywords} {title_keywords2} {title_keywords3} {performer} {date} {date_compact} {date_dotted} {year} {western_site_title} {western_performer_site} {western_site_performer} {western_site_title_keywords} {jp_site_title_keywords3}", m[1])
			}
		}
	}
	for field, pattern := range map[string]string{
		"result_regex": p.ResultRegex, "magnet_regex": p.MagnetRegex,
		"title_regex": p.TitleRegex, "size_regex": p.SizeRegex,
		"detail_regex": p.DetailRegex,
	} {
		if pattern != "" {
			if _, err := regexp.Compile(pattern); err != nil {
				return p, fmt.Errorf("%s 正则不合法: %v", field, err)
			}
		}
	}
	if p.MaxDetailPages < 0 || p.MaxDetailPages > maxExactDetailPages {
		return p, fmt.Errorf("max_detail_pages 只能是 1-%d（不填默认 %d），当前是 %d",
			maxExactDetailPages, maxExactDetailPages, p.MaxDetailPages)
	}
	if p.DetailRegex != "" && p.MaxDetailPages == 0 {
		p.MaxDetailPages = maxExactDetailPages
	}
	if len(p.Headers) > 20 {
		return p, fmt.Errorf("headers 最多 20 个")
	}
	for k, v := range p.Headers {
		if !regexp.MustCompile(`^[A-Za-z0-9-]+$`).MatchString(k) {
			return p, fmt.Errorf("headers 字段名不合法: %q", k)
		}
		if len(v) > 512 || strings.ContainsAny(v, "\r\n") {
			return p, fmt.Errorf("headers[%s] 太长或含换行", k)
		}
	}
	return p, nil
}

// ---------- storage (Postgres plugins table) ----------
func savePlugin(p Plugin) (Plugin, error) {
	data, _ := json.Marshal(p)
	var id int64
	err := pool.QueryRow(context.Background(),
		`INSERT INTO plugins(name,version,description,data,enabled,created,updated,sort_order)
		 VALUES($1,$2,$3,$4,$5,$6,$6,
		   (SELECT COALESCE(MAX(sort_order),0)+1 FROM plugins))
		 ON CONFLICT(name) DO UPDATE SET version=excluded.version,
		   description=excluded.description, data=excluded.data,
		   enabled=excluded.enabled, updated=excluded.updated
		 RETURNING id`,
		p.Name, p.Version, p.Description, data, p.Enabled, time.Now().Unix()).Scan(&id)
	p.ID = id
	return p, err
}

func listPlugins(enabledOnly bool) []Plugin {
	out := []Plugin{}
	if pool == nil {
		return out
	}
	q := `SELECT id,data,enabled,sort_order FROM plugins ORDER BY sort_order ASC, name ASC`
	if enabledOnly {
		q = `SELECT id,data,enabled,sort_order FROM plugins WHERE enabled=TRUE ORDER BY sort_order ASC, name ASC`
	}
	rows, err := pool.Query(context.Background(), q)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var data []byte
		var enabled bool
		var sortOrder int64
		if rows.Scan(&id, &data, &enabled, &sortOrder) != nil {
			continue
		}
		var p Plugin
		if json.Unmarshal(data, &p) == nil {
			p.ID, p.Enabled, p.SortOrder = id, enabled, sortOrder
			out = append(out, p)
		}
	}
	return out
}

// reorderPlugins saves the drag-sorted plugin order. ids must be
// exactly the current plugin set (no duplicates, none missing),
// so a stale page can never half-apply an old order.
func reorderPlugins(ids []int64) error {
	if pool == nil {
		return fmt.Errorf("数据库未连接")
	}
	current := listPlugins(false)
	if len(ids) != len(current) {
		return fmt.Errorf("插件顺序已变化，请刷新页面再拖")
	}
	known := map[int64]bool{}
	for _, p := range current {
		known[p.ID] = true
	}
	seen := map[int64]bool{}
	for _, id := range ids {
		if !known[id] || seen[id] {
			return fmt.Errorf("插件顺序已变化，请刷新页面再拖")
		}
		seen[id] = true
	}
	tx, err := pool.Begin(context.Background())
	if err != nil {
		return err
	}
	defer tx.Rollback(context.Background())
	for i, id := range ids {
		if _, err := tx.Exec(context.Background(),
			`UPDATE plugins SET sort_order=$1 WHERE id=$2`, i+1, id); err != nil {
			return err
		}
	}
	return tx.Commit(context.Background())
}

// ---------- plugin export ----------
// exportPluginJSON renders one plugin as a standalone .json file
// (same format as upload/paste, minus the local id) so it can be
// backed up, shared, and re-imported on another TPS.
func exportPluginJSON(p Plugin) []byte {
	p.ID = 0
	p.SortOrder = 0
	data, _ := json.MarshalIndent(p, "", "  ")
	return append(data, '\n')
}

func pluginExportFilename(p Plugin) string {
	name := strings.TrimSpace(p.Name)
	if name == "" {
		name = "plugin"
	}
	name = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9',
			r == '-', r == '_', r == '.', r > 127:
			return r
		}
		return '-'
	}, name)
	if v := strings.TrimSpace(p.Version); v != "" {
		name += "-v" + v
	}
	return name + ".json"
}

func pluginAttachment(w http.ResponseWriter, filename, contentType string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition",
		"attachment; filename*=UTF-8''"+url.PathEscape(filename))
}

// servePluginExport downloads one plugin (?id=) as .json, or all
// plugins as a .zip of .json files when no id is given.
func servePluginExport(w http.ResponseWriter, id int64) {
	if id > 0 {
		p, ok := getPlugin(id)
		if !ok {
			sendJSON(w, 404, map[string]any{"error": "插件不存在"})
			return
		}
		pluginAttachment(w, pluginExportFilename(p), "application/json")
		data := exportPluginJSON(p)
		_, _ = w.Write(data)
		logInfo("插件已导出：%s v%s，文件 %s，大小 %s；导出的 JSON 可重新上传导入", p.Name, p.Version, pluginExportFilename(p), humanSize(int64(len(data))))
		return
	}
	plugins := listPlugins(false)
	if len(plugins) == 0 {
		sendJSON(w, 404, map[string]any{"error": "暂无插件可导出"})
		return
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	used := map[string]int{}
	for _, p := range plugins {
		name := pluginExportFilename(p)
		used[name]++
		if used[name] > 1 {
			name = strings.TrimSuffix(name, ".json") + "-" + fmt.Sprint(used[name]) + ".json"
		}
		fw, err := zw.Create(name)
		if err != nil {
			sendErr(w, err)
			return
		}
		_, _ = fw.Write(exportPluginJSON(p))
	}
	if err := zw.Close(); err != nil {
		sendErr(w, err)
		return
	}
	pluginAttachment(w, "tps-plugins-"+time.Now().Format("20060102-150405")+".zip", "application/zip")
	_, _ = w.Write(buf.Bytes())
	names := []string{}
	for _, p := range plugins {
		names = append(names, p.Name+" v"+p.Version)
	}
	logInfo("插件已全部导出：共 %d 个（%s），zip 大小 %s；解压后每个 JSON 都可重新上传导入", len(plugins), strings.Join(names, "、"), humanSize(int64(buf.Len())))
}

func getPlugin(id int64) (Plugin, bool) {
	for _, p := range listPlugins(false) {
		if p.ID == id {
			return p, true
		}
	}
	return Plugin{}, false
}

// pluginFingerprint changes whenever the enabled plugin set changes,
// so cached resource results never hide a newly added plugin.
func pluginFingerprint(plugins []Plugin) string {
	if len(plugins) == 0 {
		return ""
	}
	parts := []string{}
	for _, p := range plugins {
		parts = append(parts, fmt.Sprintf("%s@%s:%s:%s:%d:%s", p.Name, p.Version, p.SearchURL, p.DetailRegex, p.MaxDetailPages, strings.Join(p.KeywordTemplates, "|")))
	}
	sort.Strings(parts)
	sum := sha256.Sum256([]byte(strings.Join(parts, ",")))
	return ":" + hex.EncodeToString(sum[:4])
}

// ---------- plugin search ----------
func renderKeyword(tmpl string, vars map[string]string) string {
	out := pluginVarRe.ReplaceAllStringFunc(tmpl, func(m string) string {
		name := pluginVarRe.FindStringSubmatch(m)[1]
		return vars[name]
	})
	return spaceRe.ReplaceAllString(strings.TrimSpace(out), " ")
}

// pluginKeywords renders a plugin's keyword_templates exactly as
// declared: the plugin alone controls how its source searches.
// Templates rendering empty (conditional western/JP variants) are
// skipped, duplicates removed, at most 5 keywords searched.
func pluginKeywords(p Plugin, sc Scene, codes []string) []string {
	vars := pluginVars(sc, codes)
	var b termBuilder
	for _, t := range p.KeywordTemplates {
		b.add(renderKeyword(t, vars))
	}
	return b.cap(5)
}

func pluginSearchURL(p Plugin, keyword string) string {
	return strings.ReplaceAll(p.SearchURL, "{keyword}", url.QueryEscape(keyword))
}

var hashOnlyRe = regexp.MustCompile(`(?i)^[a-f0-9]{40}$|^[a-z2-7]{32}$`)

// extractPluginMagnets pulls magnets from a result page. With a custom
// result/magnet regex, capture group 1 (or the whole match) may be a
// magnet link or a bare btih hash; title/size regexes are applied to
// the text around each match. Without a regex, plain magnet scanning.
func extractPluginMagnets(p Plugin, page, pageURL string) []Resource {
	// AvGood magnet-item markup: class-exact parse (name/size/date)
	// beats custom title/size regexes over a ±400 window, which can
	// pick a neighbouring row's size or miss it entirely.
	if magnetItemRe.MatchString(page) {
		items := extractMagnets(page, p.Name, pageURL)
		for i := range items {
			items[i].Source = p.Name
		}
		return items
	}
	pattern := p.MagnetRegex
	if pattern == "" {
		pattern = p.ResultRegex
	}
	if p.TitleRegex == "" && p.SizeRegex == "" && strings.Contains(pattern, "magnet") {
		// No custom name/size extraction: generic row parsing picks
		// the real name/size and rejects generic title hints.
		items := extractMagnets(page, p.Name, pageURL)
		for i := range items {
			items[i].Source = p.Name
		}
		return items
	}
	if pattern == "" {
		items := extractMagnets(page, p.Name, pageURL)
		for i := range items {
			items[i].Source = p.Name
		}
		return items
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return nil
	}
	var titleRe, sizeRe2 *regexp.Regexp
	if p.TitleRegex != "" {
		titleRe, _ = regexp.Compile(p.TitleRegex)
	}
	if p.SizeRegex != "" {
		sizeRe2, _ = regexp.Compile(p.SizeRegex)
	}
	text := html.UnescapeString(spaceRe.ReplaceAllString(tagRe.ReplaceAllString(page, " "), " "))
	out := []Resource{}
	seen := map[string]bool{}
	for _, loc := range re.FindAllStringSubmatchIndex(page, -1) {
		raw := page[loc[0]:loc[1]]
		if len(loc) >= 4 && loc[2] >= 0 {
			raw = page[loc[2]:loc[3]]
		}
		raw = html.UnescapeString(strings.TrimSpace(raw))
		magnet, hash := "", ""
		if m := magnetRe.FindStringSubmatch(raw); m != nil {
			magnet, hash = strings.TrimRight(m[0], ").,"), strings.ToLower(m[1])
		} else if hashOnlyRe.MatchString(raw) {
			hash = strings.ToLower(raw)
			magnet = "magnet:?xt=urn:btih:" + hash
		} else {
			continue
		}
		if !validBtihHash(hash) || seen[hash] {
			continue
		}
		seen[hash] = true
		ctx := page[max(0, loc[0]-400):min(len(page), loc[1]+400)]
		ctxText := html.UnescapeString(spaceRe.ReplaceAllString(tagRe.ReplaceAllString(ctx, " "), " "))
		name := ""
		if u, err := url.Parse(magnet); err == nil {
			name = cleanResourceName(u.Query().Get("dn"), hash)
		}
		if titleRe != nil {
			if m := titleRe.FindStringSubmatch(ctx); m != nil {
				if len(m) > 1 && m[1] != "" {
					name = strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(m[1], " ")))
				} else if m[0] != "" {
					name = strings.TrimSpace(html.UnescapeString(tagRe.ReplaceAllString(m[0], " ")))
				}
			}
		}
		size := parseSize(ctxText + " " + name)
		if sizeRe2 != nil {
			if m := sizeRe2.FindStringSubmatch(ctx); m != nil {
				probe := m[0]
				if len(m) > 1 && m[1] != "" {
					probe = m[1]
				}
				if s := parseSize(probe); s > 0 {
					size = s
				}
			}
		}
		_ = text
		name = cleanResourceName(name, hash)
		if name == "" {
			name = nameFromWindow(ctx, hash)
		}
		if name == "" {
			name = cleanResourceName(pageHeading(page), hash)
		}
		if name == "" {
			name = unnamedResource(hash)
		}
		if isPlaceholderResourceName(name) {
			continue
		}
		out = append(out, Resource{Magnet: magnet, Hash: hash,
			Name: name, Source: p.Name, Page: pageURL, PageURL: pageURL,
			Context: strings.TrimSpace(ctxText), SizeBytes: size})
	}
	return out
}

// pluginDetailLinks extracts detail-page links from a search page via
// the plugin's detail_regex (capture group 1, or the whole match, is
// the href; relative links resolve against the search URL). Links are
// restricted to the search_url host and entered only when the result
// name matches this scene exactly (exactDetailMatch): every exact
// match is entered, up to max_detail_pages (default/cap 10);
// non-exact results are never entered. The second return is the
// total exact count, for the 搜索记录 overflow note.
func pluginDetailLinks(p Plugin, sc Scene, codes []string, page, searchURL string) ([]string, int) {
	if p.DetailRegex == "" {
		return nil, 0
	}
	re, err := regexp.Compile(p.DetailRegex)
	if err != nil {
		return nil, 0
	}
	maxPages := p.MaxDetailPages
	if maxPages <= 0 || maxPages > maxExactDetailPages {
		maxPages = maxExactDetailPages
	}
	base, err := url.Parse(searchURL)
	if err != nil {
		return nil, 0
	}
	// Anchor text by resolved URL, for exact matching like pickDetailLinks.
	textByURL := map[string]string{}
	for _, a := range anchors(page, searchURL) {
		if _, ok := textByURL[a.URL]; !ok {
			textByURL[a.URL] = a.Text
		}
	}
	out := []string{}
	seen := map[string]bool{}
	total := 0
	for _, loc := range re.FindAllStringSubmatchIndex(page, -1) {
		raw := page[loc[0]:loc[1]]
		if len(loc) >= 4 && loc[2] >= 0 {
			raw = page[loc[2]:loc[3]]
		}
		// A detail_regex like /c/\d+\.html also matches inside an
		// absolute href on another host; recover the full href so
		// the same-host check and anchor text use the real link.
		if href := enclosingHref(page, loc[0]); href != "" {
			raw = href
		}
		raw = strings.Trim(html.UnescapeString(strings.TrimSpace(raw)), `"'`)
		if raw == "" || strings.HasPrefix(raw, "magnet:") ||
			strings.HasPrefix(raw, "javascript:") || strings.HasPrefix(raw, "#") {
			continue
		}
		ref, err := url.Parse(raw)
		if err != nil {
			continue
		}
		u := base.ResolveReference(ref)
		if (u.Scheme != "http" && u.Scheme != "https") ||
			!strings.EqualFold(u.Host, base.Host) {
			continue
		}
		link := u.String()
		if seen[link] || link == searchURL {
			continue
		}
		seen[link] = true
		text := textByURL[link]
		if text == "" {
			ctx := page[max(0, loc[0]-200):min(len(page), loc[1]+200)]
			text = strings.TrimSpace(html.UnescapeString(
				spaceRe.ReplaceAllString(tagRe.ReplaceAllString(ctx, " "), " ")))
		}
		if !exactDetailMatch(sc, codes, text) {
			continue
		}
		total++
		if len(out) < maxPages {
			out = append(out, link)
		}
	}
	return out, total
}

// enclosingHref returns the href attribute value containing byte
// offset pos in page, or "" when pos is not inside an href value.
func enclosingHref(page string, pos int) string {
	head := strings.ToLower(page[:pos])
	i := strings.LastIndex(head, "href=")
	if i < 0 || pos-i > 512 {
		return ""
	}
	j := i + len("href=")
	for j < len(page) && (page[j] == ' ' || page[j] == '\t') {
		j++
	}
	if j >= len(page) || (page[j] != '"' && page[j] != '\'') {
		return ""
	}
	quote := page[j]
	valueStart := j + 1
	end := strings.IndexByte(page[valueStart:], quote)
	if end < 0 || pos >= valueStart+end {
		return ""
	}
	return page[valueStart : valueStart+end]
}

type pluginPageResult struct {
	items       []Resource
	detailCount int // detail pages entered
	detailTotal int // exact-match detail pages found (may exceed entered)
	via         string
	blockedErr  error
	detailErr   string
}

// pluginPageItems extracts magnets from a search page and, when the
// plugin declares detail_regex, from the best-scoring detail pages
// too. Detail fetches use the same fetcher, so use_bypass plugins get
// trawl/FlareSolverr retries on detail pages as well.
func pluginPageItems(p Plugin, sc Scene, codes []string, page, searchURL string,
	headers map[string]string, fetch pageFetcher) pluginPageResult {
	return pluginPageItemsOpts(p, sc, codes, page, searchURL, headers, fetch, 1, nil)
}

// pluginPageItemsOpts is pluginPageItems with a detail-page
// concurrency cap and an optional cross-keyword detail-link dedupe
// set. Only the single-scene manual search passes concurrency > 1
// (detail pages 4 at a time, same host) and a shared seen set, so a
// detail page surfaced by several keywords is fetched once. Batch
// search and auto-crawl keep the serial, per-keyword behaviour.
// A 403/429 (or CF block) stops starting any further detail fetch
// for this source immediately; fetches already in flight finish
// but their magnets are still merged before the stop is reported.
func pluginPageItemsOpts(p Plugin, sc Scene, codes []string, page, searchURL string,
	headers map[string]string, fetch pageFetcher, detailConcurrency int,
	seenDetail map[string]bool) pluginPageResult {
	res := pluginPageResult{items: extractPluginMagnets(p, page, searchURL)}
	links, total := pluginDetailLinks(p, sc, codes, page, searchURL)
	res.detailTotal = total
	if seenDetail != nil && detailConcurrency > 1 {
		uniq := links[:0]
		for _, link := range links {
			if seenDetail[link] {
				continue
			}
			seenDetail[link] = true
			uniq = append(uniq, link)
		}
		links = uniq
	}
	seen := map[string]bool{}
	for _, r := range res.items {
		seen[r.Hash] = true
	}
	type detailFetch struct {
		page string
		via  string
		err  error
		skip bool
	}
	fetched := make([]detailFetch, len(links))
	if detailConcurrency <= 1 {
		for i, link := range links {
			if res.blockedErr != nil {
				fetched[i].skip = true
				continue
			}
			h := map[string]string{}
			for k, v := range headers {
				h[k] = v
			}
			h["Referer"] = searchURL
			dp, dvia, err := fetch(link, h)
			fetched[i] = detailFetch{page: dp, via: dvia, err: err}
			if err != nil || isBlocked(err, dp) {
				if _, _, rateLimited := rateLimitInfo(err, dp); rateLimited {
					res.blockedErr = err
					if res.blockedErr == nil {
						res.blockedErr = fmt.Errorf("HTTP 403")
					}
				}
			}
		}
	} else {
		var stopped atomic.Bool
		sem := make(chan struct{}, detailConcurrency)
		var wg sync.WaitGroup
		for i, link := range links {
			wg.Add(1)
			go func(i int, link string) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				if stopped.Load() {
					fetched[i].skip = true
					return
				}
				h := map[string]string{}
				for k, v := range headers {
					h[k] = v
				}
				h["Referer"] = searchURL
				dp, dvia, err := fetch(link, h)
				fetched[i] = detailFetch{page: dp, via: dvia, err: err}
				if err != nil || isBlocked(err, dp) {
					if _, _, rateLimited := rateLimitInfo(err, dp); rateLimited {
						stopped.Store(true)
					}
				}
			}(i, link)
		}
		wg.Wait()
	}
	for i, link := range links {
		df := fetched[i]
		if df.skip {
			continue
		}
		res.detailCount++
		if df.via == "trawl" || df.via == "flaresolverr" {
			res.via = df.via
		}
		if df.err != nil || isBlocked(df.err, df.page) {
			if _, _, rateLimited := rateLimitInfo(df.err, df.page); rateLimited {
				if res.blockedErr == nil {
					res.blockedErr = df.err
					if res.blockedErr == nil {
						res.blockedErr = fmt.Errorf("HTTP 403")
					}
				}
				continue
			}
			if res.detailErr == "" {
				res.detailErr = strings.TrimPrefix(shortSourceError(p.Name, df.err), p.Name+": ")
			}
			continue
		}
		for _, r := range markDetail(extractPluginMagnets(p, df.page, link)) {
			if seen[r.Hash] {
				// Same hash already found on the search page: upgrade
				// it to detail-kept with the detail row's name/size.
				for i := range res.items {
					if res.items[i].Hash == r.Hash {
						res.items[i].Detail = true
						if r.SizeBytes > 0 {
							res.items[i].SizeBytes = r.SizeBytes
						}
						if !strings.HasPrefix(r.Name, "未命名资源") {
							res.items[i].Name = r.Name
						}
					}
				}
				continue
			}
			seen[r.Hash] = true
			res.items = append(res.items, r)
		}
	}
	return res
}

// rateLimitNote / rateLimitErrText render the stop-now reason,
// keeping Cloudflare bypass channel detail when present.
func rateLimitNote(p Plugin, err error, page string, status int) string {
	note := fmt.Sprintf("源站返回 HTTP %d，已立刻停止该源，不再试剩余关键词", status)
	if err != nil && strings.Contains(err.Error(), "过墙失败") {
		note += "（Cloudflare 拦截，" + err.Error() + "）"
	} else if isBlocked(err, page) {
		note += "（Cloudflare 拦截）"
	}
	if !p.UseBypass && isBlocked(err, page) {
		note += "（插件未开 use_bypass，未走 trawl/FlareSolverr）"
	}
	return note
}

func rateLimitErrText(p Plugin, err error, page string, status int, paused *batchPausedError) string {
	if paused != nil {
		return fmt.Sprintf("%s: 源站暂停中（上次 HTTP %d），%s 后再试，已立刻停止", p.Name, status, paused.Until.Format("15:04"))
	}
	if isBlocked(err, page) {
		return shortSourceError(p.Name, err) + "，已立刻停止该源并延长间隔"
	}
	return fmt.Sprintf("%s: 源站返回 HTTP %d，已立刻停止该源并延长间隔", p.Name, status)
}

// pluginSearchOptions controls the single-scene manual fast path:
// detail pages fetched detailConcurrency at a time with cross-
// keyword detail dedupe, and onProgress called with a snapshot of
// the hit after every keyword (exact template first, as declared)
// so the detail page can show the first matched resources while
// the remaining keywords keep searching in the background.
type pluginSearchOptions struct {
	keywordCap        int
	detailConcurrency int
	onProgress        func(sourceHit)
}

func cloneSourceHit(h sourceHit) sourceHit {
	out := h
	out.items = append([]Resource(nil), h.items...)
	out.errs = append([]string(nil), h.errs...)
	out.notes = append([]string(nil), h.notes...)
	out.attempts = append([]searchAttempt(nil), h.attempts...)
	return out
}

// searchPlugin runs one plugin like a built-in source: every keyword
// tried, attempts recorded line by line; a 403/429 (or CF block)
// stops the source immediately instead of trying the next keyword.
func searchPlugin(p Plugin, sc Scene, codes []string, fetch pageFetcher) sourceHit {
	return searchPluginCaps(p, sc, codes, fetch, 0)
}

// searchPluginCaps additionally caps how many keywords are tried
// (batch search uses a smaller cap to keep request volume low).
func searchPluginCaps(p Plugin, sc Scene, codes []string, fetch pageFetcher, keywordCap int) sourceHit {
	return searchPluginOpts(p, sc, codes, fetch, pluginSearchOptions{keywordCap: keywordCap})
}

// searchPluginFast is the single-scene manual search: detail pages
// 4-concurrent with cross-keyword dedupe, progress after each
// keyword. Batch search / auto-crawl never use it (their low-
// frequency limits are unchanged).
func searchPluginFast(p Plugin, sc Scene, codes []string, fetch pageFetcher,
	onProgress func(sourceHit)) sourceHit {
	return searchPluginOpts(p, sc, codes, fetch, pluginSearchOptions{
		detailConcurrency: 4, onProgress: onProgress})
}

func searchPluginOpts(p Plugin, sc Scene, codes []string, fetch pageFetcher, opts pluginSearchOptions) sourceHit {
	if fetch == nil {
		if p.UseBypass {
			fetch = cfBypassFetcher(p.Name, false, nil)
		} else {
			fetch = defaultFetcher
		}
	}
	hit := sourceHit{}
	firstErr := ""
	keywords := pluginKeywords(p, sc, codes)
	if opts.keywordCap > 0 && len(keywords) > opts.keywordCap {
		keywords = keywords[:opts.keywordCap]
	}
	seenDetail := map[string]bool{}
	progress := func() {
		if opts.onProgress != nil {
			opts.onProgress(cloneSourceHit(hit))
		}
	}
	for _, term := range keywords {
		termStart := time.Now()
		u := pluginSearchURL(p, term)
		headers := map[string]string{}
		for k, v := range p.Headers {
			headers[k] = v
		}
		page, via, err := fetch(u, headers)
		if err != nil || isBlocked(err, page) {
			if status, _, rateLimited := rateLimitInfo(err, page); rateLimited {
				recordAttempt(&hit, p.Name, term, "blocked", rateLimitNote(p, err, page, status), 0, 0, err, via, time.Since(termStart))
				hit.rateLimited = true
				hit.pauseStatus = status
				var paused *batchPausedError
				if errors.As(err, &paused) {
					hit.pauseUntil = paused.Until
				}
				hit.errs = []string{rateLimitErrText(p, err, page, status, paused)}
				return hit
			}
			recordAttempt(&hit, p.Name, term, "error", "", 0, 0, err, via, time.Since(termStart))
			hit.incomplete = true
			if firstErr == "" {
				firstErr = shortSourceError(p.Name, err)
			}
			progress()
			continue
		}
		pr := pluginPageItemsOpts(p, sc, codes, page, u, headers, fetch,
			opts.detailConcurrency, seenDetail)
		if pr.detailErr != "" {
			// An exact-match detail page could not be opened: its
			// magnets are missing from this hit even when the
			// search page itself had some.
			hit.incomplete = true
		}
		items := pr.items
		if pr.via != "" {
			via = pr.via
		}
		detailNote := ""
		if p.DetailRegex != "" {
			detailNote = fmt.Sprintf("（进详情页 %d 个）", pr.detailCount)
			if note := detailOverflowNote(pr.detailCount, pr.detailTotal); note != "" {
				detailNote = note
			}
		}
		if pr.blockedErr != nil {
			status, _, _ := rateLimitInfo(pr.blockedErr, "")
			if status == 0 {
				status = 403
			}
			recordAttempt(&hit, p.Name, term, "blocked", rateLimitNote(p, pr.blockedErr, "", status), 0, 0, pr.blockedErr, via, time.Since(termStart))
			if detailNote != "" && len(hit.attempts) > 0 {
				hit.attempts[len(hit.attempts)-1].Reason += detailNote
			}
			hit.items = append(hit.items, items...)
			hit.rateLimited = true
			hit.pauseStatus = status
			var paused *batchPausedError
			if errors.As(pr.blockedErr, &paused) {
				hit.pauseUntil = paused.Until
			}
			hit.errs = []string{rateLimitErrText(p, pr.blockedErr, "", status, paused)}
			progress()
			return hit
		}
		kept := keptCount(sc, codes, items)
		status := "miss"
		if kept > 0 {
			status = "hit"
		}
		miss := "无结果"
		if pr.detailCount > 0 && len(items) == 0 {
			miss = "详情页无磁力链接"
		}
		if pr.detailErr != "" && len(items) == 0 {
			miss = "详情页打开失败：" + pr.detailErr
		}
		recordAttempt(&hit, p.Name, term, status, miss, kept, len(items), nil, via, time.Since(termStart))
		if detailNote != "" && len(hit.attempts) > 0 {
			hit.attempts[len(hit.attempts)-1].Reason += detailNote
		}
		hit.items = append(hit.items, items...)
		progress()
	}
	if len(hit.items) == 0 {
		if firstErr != "" {
			hit.errs = []string{firstErr}
		} else {
			hit.notes = []string{p.Name + ": 无结果"}
		}
	}
	return hit
}

// testPluginSearch runs one keyword for the settings-page test button.
func testPluginSearch(p Plugin, keyword string, fetch pageFetcher) map[string]any {
	keyword = strings.TrimSpace(keyword)
	if keyword == "" {
		return map[string]any{"ok": false, "message": "请输入测试关键词"}
	}
	if fetch == nil {
		if p.UseBypass {
			fetch = cfBypassFetcher(p.Name, false, nil)
		} else {
			fetch = defaultFetcher
		}
	}
	u := pluginSearchURL(p, keyword)
	headers := map[string]string{}
	for k, v := range p.Headers {
		headers[k] = v
	}
	page, via, err := fetch(u, headers)
	if err != nil || isBlocked(err, page) {
		// shortSourceError keeps the per-channel bypass detail
		// (trawl result + FlareSolverr result) when present.
		msg := shortSourceError(p.Name, err)
		if page != "" && !strings.Contains(msg, "返回页标题") {
			msg += "（" + pageDiag(page) + "）"
		}
		if isBlocked(err, page) && !p.UseBypass {
			msg += "（插件未开 use_bypass，未走 trawl/FlareSolverr）"
		}
		logWarn("插件测试搜索失败：%s v%s，测试词《%s》，搜索地址 %s，原因 %s", p.Name, p.Version, truncate(keyword, 80), logHostPath(u), msg)
		return map[string]any{"ok": false, "message": msg, "via": via, "url": u}
	}
	// The test keyword itself is the exact-match target: detail
	// pages whose result name contains it exactly are all entered.
	pr := pluginPageItems(p, Scene{Title: keyword}, []string{keyword}, page, u, headers, fetch)
	// No-result placeholder rows / items without a valid hash are
	// not hits, even if a plugin regex captured them.
	items := filterValidResources(pr.items)
	if pr.via != "" {
		via = pr.via
	}
	if pr.blockedErr != nil {
		msg := shortSourceError(p.Name, pr.blockedErr)
		msg = strings.Replace(msg, ": 被 Cloudflare 拦截", ": 详情页被 Cloudflare 拦截", 1)
		if !p.UseBypass {
			msg += "（插件未开 use_bypass，未走 trawl/FlareSolverr）"
		}
		logWarn("插件测试搜索失败：%s v%s，测试词《%s》，搜索地址 %s，原因 %s", p.Name, p.Version, truncate(keyword, 80), logHostPath(u), msg)
		return map[string]any{"ok": false, "message": msg, "via": via, "url": u,
			"detail_pages": pr.detailCount}
	}
	// A test hit is a real collection, not just a test: match
	// the found magnets to a TPDB scene with the same strong
	// combinations RSS uses, cache the matched ones into that
	// scene (source 插件测试 · name, background-unpacked), and
	// put the scene on the 最近 page.
	collectedScene, collectedCount, collectNote := "", 0, ""
	if len(items) > 0 {
		sc, matched, reason := matchRSSScene(rssEntry{Title: keyword}, items)
		if len(matched) > 0 {
			source := "插件测试 · " + p.Name
			if err := storeMatchedMagnets(sc, matched, source, u); err != nil {
				logWarn("插件测试收录写入失败：%s，测试词《%s》，%s，原因 %v", p.Name, truncate(keyword, 80), sceneLogLabel(sc), err)
				collectNote = "匹配到场景但缓存写入失败，原因看日志"
			} else {
				recordCollectedScene(sc, source)
				collectedScene, collectedCount = sc.Title, len(matched)
				collectNote = fmt.Sprintf("已匹配缓存进场景《%s》%d 条（详情页可见，也在「最近」页）", sc.Title, len(matched))
				logInfo("插件测试收录：%s，测试词《%s》匹配到 %s，磁力 %d 条已缓存进场景详情页，来源标插件测试", p.Name, truncate(keyword, 80), sceneLogLabel(sc), len(matched))
			}
		} else {
			collectNote = "没匹配到对应场景，未缓存（" + reason + "）"
			logInfo("插件测试未收录：%s，测试词《%s》命中 %d 条磁力但没匹配到场景，%s", p.Name, truncate(keyword, 80), len(items), reason)
		}
	}
	samples := []map[string]any{}
	for i, r := range items {
		if i >= 5 {
			break
		}
		samples = append(samples, map[string]any{
			"name": r.Name, "hash": r.Hash, "size_bytes": r.SizeBytes})
	}
	logInfo("插件测试搜索完成：%s v%s，测试词《%s》，经 %s，进详情页 %d 个，命中 %d 条有效磁力", p.Name, p.Version, truncate(keyword, 80), map[string]string{"direct": "NAS 直连", "proxy": "NAS 代理", "client": "手机网络", "trawl": "trawl 过墙", "flaresolverr": "FlareSolverr 过墙"}[via], pr.detailCount, len(items))
	msg := fmt.Sprintf("命中 %d 条磁力（经 %s）", len(items), via)
	if len(items) == 0 {
		msg = fmt.Sprintf("未命中：没有有效磁力（经 %s）", via)
	}
	if p.DetailRegex != "" {
		msg += fmt.Sprintf("，进详情页 %d 个", pr.detailCount)
		if note := detailOverflowNote(pr.detailCount, pr.detailTotal); note != "" {
			msg += note
		}
	}
	if len(items) == 0 {
		msg += "（" + pageDiag(page) + "）"
	}
	if collectNote != "" {
		msg += "；" + collectNote
	}
	return map[string]any{"ok": true, "count": len(items), "samples": samples,
		"via": via, "url": u, "detail_pages": pr.detailCount,
		"collected_scene": collectedScene, "collected_count": collectedCount,
		"message": msg}
}

// ---------- async plugin-test jobs ----------
// A bypass test can legitimately take over a minute (trawl challenge
// ~32s, then FlareSolverr), which outlives reverse-proxy timeouts and
// used to surface as a bare 504. The test therefore runs as a
// background job: POST returns a job id immediately and the settings
// page polls for the result, so no single HTTP request stays open.

type pluginTestJob struct {
	id       string
	key      string
	started  time.Time
	finished time.Time
	done     bool
	result   map[string]any
}

var pluginTestJobs = struct {
	sync.Mutex
	seq  int64
	jobs map[string]*pluginTestJob
}{jobs: map[string]*pluginTestJob{}}

func (j *pluginTestJob) status(now time.Time) map[string]any {
	end := now
	if j.done {
		end = j.finished
	}
	out := map[string]any{
		"job_id":     j.id,
		"status":     "running",
		"elapsed_ms": end.Sub(j.started).Milliseconds(),
	}
	if j.done {
		out["status"] = "done"
		out["result"] = j.result
	}
	return out
}

// cleanupPluginTestJobsLocked drops finished jobs older than ten
// minutes (and bounds the map); caller holds the lock.
func cleanupPluginTestJobsLocked(now time.Time) {
	for id, j := range pluginTestJobs.jobs {
		if j.done && now.Sub(j.finished) > 10*time.Minute {
			delete(pluginTestJobs.jobs, id)
		}
	}
	for len(pluginTestJobs.jobs) > 100 {
		oldestID := ""
		var oldest time.Time
		for id, j := range pluginTestJobs.jobs {
			if j.done && (oldestID == "" || j.finished.Before(oldest)) {
				oldestID, oldest = id, j.finished
			}
		}
		if oldestID == "" {
			break
		}
		delete(pluginTestJobs.jobs, oldestID)
	}
}

// startPluginTest launches testPluginSearch in the background and
// returns its running status at once. Re-clicking the same plugin +
// keyword while a test is still running returns the same job.
func startPluginTest(p Plugin, keyword string, fetch pageFetcher) map[string]any {
	now := time.Now()
	key := fmt.Sprintf("%d|%s|%s", p.ID, p.Name, strings.TrimSpace(keyword))
	pluginTestJobs.Lock()
	cleanupPluginTestJobsLocked(now)
	for _, j := range pluginTestJobs.jobs {
		if j.key == key && !j.done {
			out := j.status(now)
			pluginTestJobs.Unlock()
			return out
		}
	}
	pluginTestJobs.seq++
	job := &pluginTestJob{
		id:      fmt.Sprintf("pt-%d-%d", now.UnixNano(), pluginTestJobs.seq),
		key:     key,
		started: now,
	}
	pluginTestJobs.jobs[job.id] = job
	out := job.status(now)
	pluginTestJobs.Unlock()

	go func() {
		var result map[string]any
		defer func() {
			if r := recover(); r != nil {
				result = map[string]any{"ok": false,
					"message": fmt.Sprintf("%s: 测试内部错误：%v", p.Name, r)}
				logWarn("插件测试搜索程序出错：%s v%s，测试词《%s》，原因 %v；插件配置可能有问题", p.Name, p.Version, truncate(keyword, 80), r)
			}
			finished := time.Now()
			if result == nil {
				result = map[string]any{"ok": false,
					"message": p.Name + ": 测试无结果"}
			}
			result["elapsed_ms"] = finished.Sub(job.started).Milliseconds()
			pluginTestJobs.Lock()
			job.result = result
			job.finished = finished
			job.done = true
			pluginTestJobs.Unlock()
		}()
		result = testPluginSearch(p, keyword, fetch)
	}()
	return out
}

func pluginTestJobStatus(id string) (map[string]any, bool) {
	now := time.Now()
	pluginTestJobs.Lock()
	defer pluginTestJobs.Unlock()
	cleanupPluginTestJobsLocked(now)
	job, ok := pluginTestJobs.jobs[id]
	if !ok {
		return nil, false
	}
	return job.status(now), true
}
