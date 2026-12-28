package main

import (
	"context"
	"sync"
	"encoding/json"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

type Resource struct {
	Magnet     string `json:"magnet"`
	Hash       string `json:"hash"`
	Name       string `json:"name"`
	Source     string `json:"source"`
	Page       string `json:"page"`
	Context    string `json:"context,omitempty"`
	SizeBytes  int64  `json:"size_bytes"`
	Resolution string `json:"resolution"`
	Subtitle   bool   `json:"subtitle"`
	Rank       int    `json:"rank"`
	Score      int    `json:"score,omitempty"` // match score vs scene
}

var sizeRe = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(TB|GB|MB|G|M)\b`)

func parseSize(text string) int64 {
	m := sizeRe.FindStringSubmatch(text)
	if m == nil {
		return 0
	}
	n, _ := strconv.ParseFloat(m[1], 64)
	mult := map[string]int64{"TB": 1 << 40, "GB": 1 << 30, "G": 1 << 30, "MB": 1 << 20, "M": 1 << 20}
	return int64(n * float64(mult[strings.ToUpper(m[2])]))
}

var (
	subRe    = regexp.MustCompile(`中字|中文字幕|中文|字幕|(?i:chinese\s*sub)|(?i:-c\b|_c\b|\[c\]|chs|cht)`)
	r4kRe    = regexp.MustCompile(`(?i)2160|4k|uhd`)
	r1080    = regexp.MustCompile(`(?i)1080|fhd|full\s*hd`)
	r720     = regexp.MustCompile(`(?i)720|(?:^|[^a-z])hd(?:[^a-z]|$)`)
	magnetRe = regexp.MustCompile(`(?i)magnet:\?xt=urn:btih:([A-Za-z0-9]{32,40})[^\s"'<>]*`)
	tagRe    = regexp.MustCompile(`<[^>]+>`)
	anchorRe = regexp.MustCompile(`(?is)<a[^>]+href=["']([^"']+)["'][^>]*>(.*?)</a>`)
	spaceRe  = regexp.MustCompile(`\s+`)
)

// rankResource: 4K中字>4K>1080p中字>1080p>720p>未知中字>未知, same tier size desc.
func rankResource(r *Resource) {
	t := strings.ToLower(r.Name + " " + r.Context)
	r.Subtitle = subRe.MatchString(t)
	res := 0
	switch {
	case r4kRe.MatchString(t):
		res, r.Resolution = 2160, "4K"
	case r1080.MatchString(t):
		res, r.Resolution = 1080, "1080p"
	case r720.MatchString(t):
		res, r.Resolution = 720, "720p"
	default:
		r.Resolution = "未知"
	}
	switch {
	case res == 2160 && r.Subtitle:
		r.Rank = 0
	case res == 2160:
		r.Rank = 1
	case res == 1080 && r.Subtitle:
		r.Rank = 2
	case res == 1080:
		r.Rank = 3
	case res == 720:
		r.Rank = 4
	case r.Subtitle:
		r.Rank = 5
	default:
		r.Rank = 6
	}
}

func sortResources(items []Resource) {
	for i := range items {
		rankResource(&items[i])
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Rank != items[j].Rank {
			return items[i].Rank < items[j].Rank
		}
		return items[i].SizeBytes > items[j].SizeBytes
	})
}

func extractMagnets(pageHTML, source, pageURL string) []Resource {
	out := []Resource{}
	seen := map[string]bool{}
	text := html.UnescapeString(spaceRe.ReplaceAllString(tagRe.ReplaceAllString(pageHTML, " "), " "))
	for _, m := range magnetRe.FindAllStringSubmatch(html.UnescapeString(pageHTML), -1) {
		magnet := strings.TrimRight(m[0], ").,")
		h := strings.ToLower(m[1])
		if h == "" || seen[h] {
			continue
		}
		seen[h] = true
		dn := ""
		if u, err := url.Parse(magnet); err == nil {
			dn = u.Query().Get("dn")
		}
		ctx := ""
		lower := strings.ToLower(text)
		if idx := strings.Index(lower, h[:16]); idx >= 0 {
			ctx = text[max(0, idx-160):min(len(text), idx+220)]
		}
		if dn != "" {
			probe := strings.ToLower(dn)
			if len(probe) > 20 {
				probe = probe[:20]
			}
			if i2 := strings.Index(lower, probe); i2 >= 0 {
				ctx = text[max(0, i2-80):min(len(text), i2+260)]
			}
		}
		out = append(out, Resource{Magnet: magnet, Hash: h, Name: firstNonEmpty(dn, h),
			Source: source, Page: pageURL, Context: strings.TrimSpace(ctx),
			SizeBytes: parseSize(ctx + " " + dn)})
	}
	return out
}

type anchor struct{ URL, Text string }

func anchors(pageHTML, base string) []anchor {
	res := []anchor{}
	baseURL, _ := url.Parse(base)
	for _, m := range anchorRe.FindAllStringSubmatch(pageHTML, -1) {
		href := html.UnescapeString(m[1])
		txt := spaceRe.ReplaceAllString(html.UnescapeString(tagRe.ReplaceAllString(m[2], " ")), " ")
		u := href
		if baseURL != nil {
			if ref, err := url.Parse(href); err == nil {
				u = baseURL.ResolveReference(ref).String()
			}
		}
		res = append(res, anchor{u, strings.TrimSpace(txt)})
	}
	return res
}

type resourceResult struct {
	Codes  []string   `json:"codes"`
	Items  []Resource `json:"items"`
	Errors []string   `json:"errors"`
	Cached bool       `json:"cached"`
}

// resourceCacheFresh: resource cache is permanent (user requirement);
// use the force-refresh button to re-search.
func resourceCacheFresh(itemCount int, created, now int64) bool {
	return true
}

// ---------- match scoring ----------
// scoreResource: code exact hit > title token overlap > performer/date hit.
func scoreResource(sc Scene, codes []string, r Resource) int {
	hay := normKey(r.Name + " " + r.Context)
	score := 0
	for _, c := range codes {
		if k := normKey(c); len(k) >= 6 && strings.Contains(hay, k) {
			score += 100
			break
		}
	}
	tokens := titleTokens(sc.Title)
	if len(tokens) > 0 {
		hit := 0
		for _, t := range tokens {
			if strings.Contains(hay, t) {
				hit++
			}
		}
		score += hit * 60 / len(tokens)
	}
	for _, p := range sc.Performers {
		if k := normKey(p); len(k) >= 4 && strings.Contains(hay, k) {
			score += 25
			break
		}
	}
	if m := isoDateRe.FindStringSubmatch(sc.Date); m != nil {
		if strings.Contains(hay, m[1][2:]+m[2]+m[3]) {
			score += 20
		}
	}
	if site := normKey(firstNonEmpty(sc.SiteShort, sc.Site)); len(site) >= 4 && strings.Contains(hay, site) {
		score += 15
	}
	return score
}

var stopTokens = map[string]bool{"the": true, "and": true, "with": true, "for": true,
	"her": true, "his": true, "she": true, "xxx": true, "mp4": true}

func titleTokens(title string) []string {
	out := []string{}
	for _, w := range strings.FieldsFunc(strings.ToLower(title), func(r rune) bool {
		return (r < 'a' || r > 'z') && (r < '0' || r > '9')
	}) {
		if len(w) >= 3 && !stopTokens[w] {
			out = append(out, w)
		}
	}
	return out
}

// keepResource drops clearly unrelated hits (no code hit and weak title
// overlap). Detail-page magnets from JavDB/AvGood carry context, SkrBT
// search hits especially need this filter.
func keepResource(score int) bool { return score >= 40 }

// ---------- three-source concurrent search ----------
type sourceHit struct {
	items []Resource
	errs  []string
}

const sourceTimeout = 12 * time.Second

func searchJavDB(base, cookie string, terms []string) sourceHit {
	h := map[string]string{"Referer": base + "/"}
	if cookie != "" {
		h["Cookie"] = cookie
	}
	hit := sourceHit{}
	for _, term := range terms {
		searchURL := base + "/search?q=" + url.QueryEscape(term) + "&f=all"
		page, err := httpTextTimeout(searchURL, h, sourceTimeout)
		if err != nil {
			hit.errs = append(hit.errs, fmt.Sprintf("JavDB(%s): %v", term, err))
			continue
		}
		hit.items = append(hit.items, extractMagnets(page, "javdb", searchURL)...)
		detail, seenU := []string{}, map[string]bool{}
		for _, a := range anchors(page, base) {
			if strings.Contains(a.URL, "/v/") && !seenU[a.URL] {
				seenU[a.URL] = true
				detail = append(detail, a.URL)
			}
		}
		for _, u := range firstN(detail, 3) {
			dp, err := httpTextTimeout(u, h, sourceTimeout)
			if err != nil {
				continue
			}
			ms := extractMagnets(dp, "javdb", u)
			hit.items = append(hit.items, ms...)
			if len(ms) > 0 {
				break
			}
		}
		if len(hit.items) > 0 {
			break
		}
	}
	return hit
}

func searchAvGood(base string, terms []string) sourceHit {
	hit := sourceHit{}
	for _, term := range terms {
		cands := []string{
			base + "/search?q=" + url.QueryEscape(term),
			base + "/search/?q=" + url.QueryEscape(term),
			base + "/search/?keyword=" + url.QueryEscape(term),
			base + "/c/513/?q=" + url.QueryEscape(term),
		}
		got := false
		for _, u := range cands {
			page, err := httpTextTimeout(u, map[string]string{"Referer": base + "/c/513/"}, sourceTimeout)
			if err != nil {
				continue
			}
			ms := extractMagnets(page, "avgood", u)
			hit.items = append(hit.items, ms...)
			if len(ms) > 0 {
				got = true
				break
			}
			links := []string{}
			for _, a := range anchors(page, base) {
				if normKey(term) != "" && strings.Contains(normKey(a.Text+a.URL), normKey(term)) &&
					strings.HasPrefix(a.URL, base) && !strings.Contains(a.URL, "/c/") {
					links = append(links, a.URL)
				}
			}
			for _, link := range firstN(links, 3) {
				dp, err := httpTextTimeout(link, map[string]string{"Referer": u}, sourceTimeout)
				if err != nil {
					continue
				}
				ms := extractMagnets(dp, "avgood", link)
				hit.items = append(hit.items, ms...)
				if len(ms) > 0 {
					got = true
				}
			}
			if got {
				break
			}
		}
		if len(hit.items) > 0 {
			break
		}
		hit.errs = append(hit.errs, fmt.Sprintf("AvGood(%s): 未找到匹配详情页", term))
	}
	return hit
}

// searchSkrBT: SkrBT magnet search. Path confirmed from the site's own
// homepage form: GET /search?keyword=<term>. Cloudflare may block some
// networks; failure is isolated and logged, other sources still return.
func searchSkrBT(base string, terms []string) sourceHit {
	hit := sourceHit{}
	for _, term := range terms {
		u := base + "/search?keyword=" + url.QueryEscape(term)
		page, err := httpTextTimeout(u, map[string]string{"Referer": base + "/"}, sourceTimeout)
		if err != nil {
			msg := err.Error()
			if strings.Contains(msg, "403") || strings.Contains(msg, "503") {
				msg += "（疑似 Cloudflare 拦截）"
			}
			hit.errs = append(hit.errs, fmt.Sprintf("SkrBT(%s): %s", term, msg))
			logWarn("SkrBT 搜索失败 term=%s: %v", term, err)
			continue
		}
		if strings.Contains(page, "Just a moment") || strings.Contains(page, "cf-chl") {
			hit.errs = append(hit.errs, fmt.Sprintf("SkrBT(%s): 被 Cloudflare 拦截", term))
			logWarn("SkrBT 被 Cloudflare 拦截 term=%s", term)
			continue
		}
		ms := extractMagnets(page, "skrbt", u)
		hit.items = append(hit.items, ms...)
		// follow detail links whose text matches the term
		if len(ms) == 0 {
			links := []string{}
			for _, a := range anchors(page, base) {
				if normKey(term) != "" && strings.Contains(normKey(a.Text), normKey(term)) &&
					strings.HasPrefix(a.URL, base) && !strings.Contains(a.URL, "/search") {
					links = append(links, a.URL)
				}
			}
			for _, link := range firstN(links, 3) {
				dp, err := httpTextTimeout(link, map[string]string{"Referer": u}, sourceTimeout)
				if err != nil {
					continue
				}
				hit.items = append(hit.items, extractMagnets(dp, "skrbt", link)...)
			}
		}
		if len(hit.items) > 0 {
			break
		}
	}
	return hit
}

func fetchResources(sc Scene, force bool) resourceResult {
	codes := deriveCodes(sc)
	// v3: three sources incl. SkrBT; old cache (AvGood/JavDB only) misses.
	cacheKey := "v3:" + normKey(sc.Title)
	if len(codes) > 0 {
		cacheKey = "v3:" + normKey(codes[0])
	}
	if !force && cacheKey != "" {
		var b []byte
		var created int64
		err := pool.QueryRow(context.Background(),
			`SELECT data,created FROM resource_cache WHERE code=$1`, cacheKey).Scan(&b, &created)
		if err == nil {
			var d resourceResult
			if json.Unmarshal(b, &d) == nil && resourceCacheFresh(len(d.Items), created, time.Now().Unix()) {
				d.Cached = true
				logInfo("磁力资源命中缓存 code=%s 条数=%d", cacheKey, len(d.Items))
				return d
			}
		}
	}
	avgood := strings.TrimRight(settingOr("avgood_base", "AVGOOD_BASE", "https://avgood.com"), "/")
	javdb := strings.TrimRight(settingOr("javdb_base", "JAVDB_BASE", "https://javdb.com"), "/")
	skrbt := strings.TrimRight(settingOr("skrbt_base", "SKRBT_BASE", "https://skrbtso.cc"), "/")
	javdbCookie := getSetting("javdb_cookie", "JAVDB_COOKIE")
	terms := codes
	if len(terms) > 4 {
		terms = terms[:4]
	}
	if len(terms) == 0 && sc.Title != "" {
		terms = []string{sc.Title}
	}
	// three sources concurrently, failure-isolated
	var wg sync.WaitGroup
	hits := make([]sourceHit, 3)
	jobs := []func() sourceHit{
		func() sourceHit { return searchJavDB(javdb, javdbCookie, terms) },
		func() sourceHit { return searchAvGood(avgood, terms) },
		func() sourceHit { return searchSkrBT(skrbt, terms) },
	}
	for i, job := range jobs {
		wg.Add(1)
		go func(i int, job func() sourceHit) {
			defer wg.Done()
			hits[i] = job()
		}(i, job)
	}
	wg.Wait()
	found := map[string]Resource{}
	errors := []string{}
	for _, h := range hits {
		errors = append(errors, h.errs...)
		for _, r := range h.items {
			r.Score = scoreResource(sc, codes, r)
			if !keepResource(r.Score) {
				continue
			}
			if old, ok := found[r.Hash]; !ok || r.Score > old.Score {
				found[r.Hash] = r // dedupe by btih hash, keep best match
			}
		}
	}
	items := []Resource{}
	for _, r := range found {
		if len(r.Context) > 300 {
			r.Context = ""
		}
		items = append(items, r)
	}
	sortResources(items)
	if len(errors) > 0 {
		logWarn("资源搜索 %v: 找到 %d 条，错误: %s", codes, len(items), strings.Join(errors, "；"))
	} else {
		logInfo("资源搜索 %v: 找到 %d 条", codes, len(items))
	}
	result := resourceResult{Codes: codes, Items: items, Errors: errors, Cached: false}
	if result.Items == nil {
		result.Items = []Resource{}
	}
	if result.Errors == nil {
		result.Errors = []string{}
	}
	if cacheKey != "" {
		b, _ := json.Marshal(result)
		_, _ = pool.Exec(context.Background(),
			`INSERT INTO resource_cache(code,data,created) VALUES($1,$2,$3)
			 ON CONFLICT(code) DO UPDATE SET data=excluded.data,created=excluded.created`,
			cacheKey, b, time.Now().Unix())
	}
	return result
}

// ---------- 115 ----------
func cookie115() string {
	return strings.TrimRight(strings.TrimSpace(getSetting("cookie115", "COOKIE_115")), ";")
}

func uid115(cookie string) string {
	m := regexp.MustCompile(`UID=([^;]+)`).FindStringSubmatch(cookie)
	if m == nil {
		return ""
	}
	return strings.Split(m[1], "_")[0]
}

func headers115(cookie string) map[string]string {
	return map[string]string{"Cookie": cookie,
		"Referer": "https://115.com/?cid=0&offset=0&mode=wangpan", "Origin": "https://115.com"}
}

func list115Folders(cid string) ([]map[string]string, error) {
	cookie := cookie115()
	if cookie == "" {
		return nil, fmt.Errorf("未登录 115（设置页填 Cookie 或扫码）")
	}
	if cid == "" {
		cid = "0"
	}
	q := url.Values{"aid": {"1"}, "cid": {cid}, "o": {"user_ptime"}, "asc": {"1"},
		"offset": {"0"}, "show_dir": {"1"}, "limit": {"200"}, "format": {"json"}, "natsort": {"1"}}
	var d struct {
		State bool             `json:"state"`
		Error any              `json:"error"`
		Msg   string           `json:"msg"`
		Data  []map[string]any `json:"data"`
	}
	if err := httpJSON("GET", "https://webapi.115.com/files?"+q.Encode(), nil, headers115(cookie), &d); err != nil {
		return nil, err
	}
	if !d.State {
		return nil, fmt.Errorf("115 目录读取失败: %v %s", d.Error, d.Msg)
	}
	folders := []map[string]string{}
	for _, it := range d.Data {
		if it["fid"] == nil || fmt.Sprint(it["fid"]) == "" || fmt.Sprint(it["fid"]) == "0" {
			name, _ := it["n"].(string)
			folders = append(folders, map[string]string{"id": fmt.Sprint(it["cid"]), "name": name})
		}
	}
	return folders, nil
}

func add115Task(magnet, pathID string) (map[string]any, error) {
	cookie := cookie115()
	if cookie == "" {
		return nil, fmt.Errorf("未登录 115（设置页填 Cookie 或扫码）")
	}
	var space struct {
		Sign string `json:"sign"`
		Time any    `json:"time"`
	}
	if err := httpJSON("GET", "https://115.com/?ct=offline&ac=space", nil, headers115(cookie), &space); err != nil {
		return nil, err
	}
	if space.Sign == "" {
		return nil, fmt.Errorf("115 Cookie 可能已失效（拿不到离线 sign），请重新扫码/填 Cookie")
	}
	if pathID == "" {
		pathID = "0"
	}
	form := url.Values{"url": {magnet}, "savepath": {""}, "wp_path_id": {pathID},
		"uid": {uid115(cookie)}, "sign": {space.Sign}, "time": {fmt.Sprint(space.Time)}}
	h := headers115(cookie)
	h["Content-Type"] = "application/x-www-form-urlencoded"
	var last any
	for _, u := range []string{"https://115.com/web/lixian/?ct=lixian&ac=add_task_url",
		"https://webapi.115.com/offline/add_task_url"} {
		var d map[string]any
		err := httpJSON("POST", u, strings.NewReader(form.Encode()), h, &d)
		if err != nil {
			last = map[string]any{"error": err.Error()}
			continue
		}
		last = d
		if state, _ := d["state"].(bool); state {
			return d, nil
		}
		msg := fmt.Sprint(d["error_msg"], d["msg"], d["error"])
		if strings.Contains(msg, "验证码") || strings.Contains(strings.ToLower(msg), "captcha") {
			return nil, fmt.Errorf("115 触发验证码，请先在 115 网页端手动添加一次离线任务过验证后再试")
		}
	}
	b, _ := json.Marshal(last)
	return nil, fmt.Errorf("115 离线添加失败: %s", truncate(string(b), 300))
}

var qrApps = map[string]bool{"web": true, "android": true, "ios": true, "ipad": true,
	"tv": true, "os_windows": true, "os_mac": true}

func qrApp(app string) string {
	if qrApps[app] {
		return app
	}
	return "web"
}

func qrStart(app string) (map[string]any, error) {
	app = qrApp(app)
	var d struct {
		Data map[string]any `json:"data"`
	}
	if err := httpJSON("GET", "https://qrcodeapi.115.com/api/1.0/"+app+"/1.0/token", nil, nil, &d); err != nil {
		return nil, err
	}
	if d.Data == nil || d.Data["uid"] == nil {
		return nil, fmt.Errorf("115 二维码获取失败")
	}
	return map[string]any{"app": app, "uid": d.Data["uid"], "time": d.Data["time"],
		"sign":  d.Data["sign"],
		"image": "/api/115/qr/image?uid=" + url.QueryEscape(fmt.Sprint(d.Data["uid"]))}, nil
}

func qrStatus(uid, t, sign string) (any, error) {
	q := url.Values{"uid": {uid}, "time": {t}, "sign": {sign},
		"_": {strconv.FormatInt(time.Now().UnixMilli(), 10)}}
	var d struct {
		Data map[string]any `json:"data"`
	}
	if err := httpJSON("GET", "https://qrcodeapi.115.com/get/status/?"+q.Encode(), nil, nil, &d); err != nil {
		return nil, err
	}
	return d.Data["status"], nil
}

func qrFinish(uid, app string) (map[string]any, error) {
	app = qrApp(app)
	form := url.Values{"account": {uid}, "app": {app}}
	var d map[string]any
	err := httpJSON("POST", "https://passportapi.115.com/app/1.0/"+app+"/1.0/login/qrcode",
		strings.NewReader(form.Encode()),
		map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, &d)
	if err != nil {
		return nil, err
	}
	ck, _ := d["cookie"].(map[string]any)
	userName, _ := d["user_name"].(string)
	if ck == nil {
		if data, ok := d["data"].(map[string]any); ok {
			ck, _ = data["cookie"].(map[string]any)
			userName, _ = data["user_name"].(string)
		}
	}
	if ck == nil || ck["UID"] == nil {
		b, _ := json.Marshal(d)
		return nil, fmt.Errorf("扫码换取 Cookie 失败: %s", truncate(string(b), 200))
	}
	parts := []string{}
	for _, k := range []string{"UID", "CID", "SEID", "KID"} {
		if v, ok := ck[k]; ok {
			parts = append(parts, k+"="+fmt.Sprint(v))
		}
	}
	cookie := strings.Join(parts, "; ")
	setSetting("cookie115", cookie)
	logInfo("115 扫码登录成功 app=%s uid=%s", app, uid115(cookie))
	return map[string]any{"user_name": userName, "uid": uid115(cookie)}, nil
}

// ---------- dirs & rules ----------
type Dir struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	PathID    string `json:"path_id"`
	PathName  string `json:"path_name"`
	IsDefault bool   `json:"is_default"`
}

type Rule struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Field    string `json:"field"`
	Operator string `json:"operator"`
	Value    string `json:"value"`
	DirID    int64  `json:"dir_id"`
	Priority int    `json:"priority"`
}

func listDirs() []Dir {
	dirs := []Dir{}
	rows, err := pool.Query(context.Background(),
		`SELECT id,name,path_id,path_name,is_default FROM dirs ORDER BY is_default DESC,id`)
	if err != nil {
		return dirs
	}
	defer rows.Close()
	for rows.Next() {
		var d Dir
		_ = rows.Scan(&d.ID, &d.Name, &d.PathID, &d.PathName, &d.IsDefault)
		dirs = append(dirs, d)
	}
	return dirs
}

func listRules() []Rule {
	rules := []Rule{}
	rows, err := pool.Query(context.Background(),
		`SELECT id,name,field,operator,value,dir_id,priority FROM rules ORDER BY priority,id`)
	if err != nil {
		return rules
	}
	defer rows.Close()
	for rows.Next() {
		var r Rule
		_ = rows.Scan(&r.ID, &r.Name, &r.Field, &r.Operator, &r.Value, &r.DirID, &r.Priority)
		rules = append(rules, r)
	}
	return rules
}

func defaultDir() Dir {
	ds := listDirs()
	for _, d := range ds {
		if d.IsDefault {
			return d
		}
	}
	if len(ds) > 0 {
		return ds[0]
	}
	return Dir{Name: "115 根目录", PathID: "0", PathName: "/"}
}

func matchRule(sc Scene, resource *Resource) (Dir, *Rule, bool) {
	sub := ""
	res := ""
	if resource != nil {
		res = resource.Resolution
		if resource.Subtitle {
			sub = "中字"
		}
	}
	fields := map[string]string{
		"site": sc.Site, "title": sc.Title, "code": strings.Join(deriveCodes(sc), " "),
		"tag": strings.Join(sc.Tags, " "), "performer": strings.Join(sc.Performers, " "),
		"resolution": res, "subtitle": sub, "source": sc.Source,
	}
	dirs := listDirs()
	for _, r := range listRules() {
		val := fields[r.Field]
		ok := false
		if r.Operator == "equals" {
			ok = strings.EqualFold(val, r.Value)
		} else {
			ok = containsFold(val, r.Value)
		}
		if ok {
			for _, d := range dirs {
				if d.ID == r.DirID {
					rr := r
					return d, &rr, true
				}
			}
		}
	}
	return Dir{}, nil, false
}

func doDownload(sc Scene, magnet string, dirID *int64, resource *Resource) map[string]any {
	var d Dir
	var rule *Rule
	if dirID != nil {
		d = defaultDir()
		for _, x := range listDirs() {
			if x.ID == *dirID {
				d = x
			}
		}
	} else if rd, rr, ok := matchRule(sc, resource); ok {
		d, rule = rd, rr
	} else {
		d = defaultDir()
	}
	status, msg := "ok", ""
	res, err := add115Task(magnet, d.PathID)
	if err != nil {
		status, msg = "error", err.Error()
		logError("115 离线失败《%s》→%s: %v", sc.Title, d.Name, err)
	} else {
		b, _ := json.Marshal(res)
		msg = truncate(string(b), 300)
		logInfo("115 离线成功《%s》→%s", sc.Title, d.Name)
	}
	_, _ = pool.Exec(context.Background(),
		`INSERT INTO tasks(created,title,magnet,dir_name,status,message) VALUES($1,$2,$3,$4,$5,$6)`,
		time.Now().Unix(), sc.Title, magnet, d.Name, status, msg)
	out := map[string]any{"status": status, "message": msg, "dir": d.Name, "title": sc.Title}
	if rule != nil {
		out["rule"] = rule.Name
	}
	return out
}
