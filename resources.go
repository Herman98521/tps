package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Resource struct {
	Magnet     string   `json:"magnet"`
	Hash       string   `json:"hash"`
	Name       string   `json:"name"`
	Source     string   `json:"source"`
	Sources    []string `json:"sources,omitempty"` // all sources that had this hash
	Page       string   `json:"page"`
	PageURL    string   `json:"page_url,omitempty"` // source page (search/detail) for 直达原站
	Context    string   `json:"context,omitempty"`
	SizeBytes  int64    `json:"size_bytes"`
	Resolution string   `json:"resolution"`
	Subtitle   bool     `json:"subtitle"`
	Rank       int      `json:"rank"`
	Score      int      `json:"score,omitempty"`  // match score vs scene
	Detail     bool     `json:"detail,omitempty"` // from an entered exact-match detail page: always kept
	// MatchStatus: ok | mismatch | unknown, verified by name (and
	// again by preview file names). Mismatch rows stay downloadable,
	// shown red with MismatchReasons, and sink to the bottom.
	MatchStatus     string   `json:"match_status,omitempty"`
	MismatchReasons []string `json:"mismatch_reasons,omitempty"`
}

var sizeRe = regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*(TB|GB|MB|KB|G|M)\b`)

func parseSize(text string) int64 {
	m := sizeRe.FindStringSubmatch(text)
	if m == nil {
		return 0
	}
	n, _ := strconv.ParseFloat(m[1], 64)
	mult := map[string]int64{"TB": 1 << 40, "GB": 1 << 30, "G": 1 << 30, "MB": 1 << 20, "M": 1 << 20, "KB": 1 << 10}
	return int64(n * float64(mult[strings.ToUpper(m[2])]))
}

var (
	subRe    = regexp.MustCompile(`中字|中文字幕|中文|字幕|(?i:chinese\s*sub)|(?i:-c\b|_c\b|\[c\]|chs|cht)`)
	r4kRe    = regexp.MustCompile(`(?i)2160|4k|uhd`)
	r1080    = regexp.MustCompile(`(?i)1080|fhd|full\s*hd`)
	r720     = regexp.MustCompile(`(?i)720|(?:^|[^a-z])hd(?:[^a-z]|$)`)
	rSD      = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(?:sd|480p?|540p?|360p?)(?:[^a-z0-9]|$)`)
	magnetRe = regexp.MustCompile(`(?i)magnet:\?xt=urn:btih:([A-Za-z0-9]{32,40})[^\s"'<>]*`)
	tagRe    = regexp.MustCompile(`<[^>]+>`)
	anchorRe = regexp.MustCompile(`(?is)<a[^>]+href=["']([^"']+)["'][^>]*>(.*?)</a>`)
	spaceRe  = regexp.MustCompile(`\s+`)
	// AvGood detail download table (real markup): div.magnet-list >
	// div.magnet-item > div.magnet-info > div.magnet-name +
	// div.magnet-meta > span.magnet-size + span.magnet-date.
	magnetItemRe = regexp.MustCompile(`(?is)<div[^>]+class=["'][^"']*\bmagnet-item\b[^"']*["'][^>]*>`)
	magnetNameRe = regexp.MustCompile(`(?is)<div[^>]+class=["'][^"']*\bmagnet-name\b[^"']*["'][^>]*>(.*?)</div>`)
	magnetSizeRe = regexp.MustCompile(`(?is)<span[^>]+class=["'][^"']*\bmagnet-size\b[^"']*["'][^>]*>(.*?)</span>`)
	magnetDateRe = regexp.MustCompile(`(?is)<span[^>]+class=["'][^"']*\bmagnet-date\b[^"']*["'][^>]*>(.*?)</span>`)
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
	case rSD.MatchString(t):
		res, r.Resolution = 480, "SD"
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
	case res == 480 && r.Subtitle:
		r.Rank = 5
	case res == 480:
		r.Rank = 6
	case r.Subtitle:
		r.Rank = 7
	default:
		r.Rank = 8
	}
}

func sortResources(items []Resource) {
	for i := range items {
		rankResource(&items[i])
	}
	sort.SliceStable(items, func(i, j int) bool {
		mi, mj := items[i].MatchStatus == "mismatch", items[j].MatchStatus == "mismatch"
		if mi != mj {
			return mj // mismatch sinks to the bottom
		}
		if items[i].Rank != items[j].Rank {
			return items[i].Rank < items[j].Rank
		}
		return items[i].SizeBytes > items[j].SizeBytes
	})
}

var (
	hashNameRe  = regexp.MustCompile(`(?i)^[a-f0-9]{32,40}$`)
	headingRe   = regexp.MustCompile(`(?is)<h[1-3][^>]*>(.*?)</h[1-3]>`)
	titleAttrRe = regexp.MustCompile(`(?is)\btitle=["']([^"']{4,})["']`)
	altAttrRe   = regexp.MustCompile(`(?is)\balt=["']([^"']{4,})["']`)
)

// cleanResourceName rejects hash-only and generic link words so a
// resource never shows a 40-char hash as its title.
func cleanResourceName(name, hash string) string {
	name = spaceRe.ReplaceAllString(html.UnescapeString(tagRe.ReplaceAllString(name, " ")), " ")
	name = strings.Trim(name, " \t\r\n|·-—_")
	if name == "" || hashNameRe.MatchString(name) || strings.EqualFold(name, hash) {
		return ""
	}
	switch strings.ToLower(name) {
	case "复制", "复制磁力", "复制磁链", "下载", "磁力", "磁力链接", "magnet",
		"download", "copy", "点击下载", "立即下载", "详情", "查看详情":
		return ""
	}
	for _, bad := range []string{"滑鼠", "鼠标", "右键", "复制连结", "复制链接", "复制連結",
		"right click", "right-click"} {
		if strings.Contains(strings.ToLower(name), bad) {
			return ""
		}
	}
	if strings.HasPrefix(strings.ToLower(name), "magnet:") ||
		strings.HasPrefix(strings.ToLower(name), "http") {
		return ""
	}
	if len([]rune(name)) < 4 {
		return ""
	}
	return name
}

// unnamedResource is the display name when no real name can be found:
// never the full hash, just its last 8 chars for identification.
func unnamedResource(hash string) string {
	if len(hash) > 8 {
		hash = hash[len(hash)-8:]
	}
	return "未命名资源 · " + hash
}

func stripTags(s string) string {
	return strings.TrimSpace(spaceRe.ReplaceAllString(
		html.UnescapeString(tagRe.ReplaceAllString(s, " ")), " "))
}

// pageHeading returns the detail page's own title (h1 first, then
// <title> minus site suffixes), used when magnets carry no dn.
func pageHeading(pageHTML string) string {
	if m := headingRe.FindStringSubmatch(pageHTML); m != nil {
		if t := cleanResourceName(m[1], ""); t != "" {
			return t
		}
	}
	if m := titleRe.FindStringSubmatch(pageHTML); m != nil {
		t := stripTags(m[1])
		for _, sep := range []string{" - ", " | ", " _ ", "—"} {
			if i := strings.Index(t, sep); i > 8 {
				t = t[:i]
				break
			}
		}
		return cleanResourceName(t, "")
	}
	return ""
}

// nameFromWindow picks a display name from the magnet's row segment:
// anchor text first (AvGood's magnet anchor text IS the resource
// name; its title attribute is the generic 滑鼠右键… hint, rejected
// by cleanResourceName), then the longest meaningful text segment
// (size/date/copy words removed). Title attributes are last resort.
func nameFromWindow(window, hash string) string {
	best := ""
	for _, m := range anchorRe.FindAllStringSubmatch(window, -1) {
		if t := cleanResourceName(m[2], hash); len([]rune(t)) > len([]rune(best)) {
			best = t
		}
	}
	if best != "" {
		return best
	}
	text := stripTags(window)
	text = sizeRe.ReplaceAllString(text, " ")
	text = regexp.MustCompile(`\b\d{4}[-/.]\d{1,2}[-/.]\d{1,2}\b`).ReplaceAllString(text, " ")
	for _, w := range []string{"复制", "下載", "下载", "磁力链接", "磁力連結", "磁力", "档案大小", "檔案大小", "文件大小", "分享日期", "磁力名称", "磁力名稱", "大小", "日期"} {
		text = strings.ReplaceAll(text, w, " ")
	}
	for _, seg := range regexp.MustCompile(`[|｜·•]+`).Split(text, -1) {
		if t := cleanResourceName(seg, hash); len([]rune(t)) > len([]rune(best)) &&
			len([]rune(t)) <= 200 {
			best = t
		}
	}
	if best != "" {
		return best
	}
	for _, m := range titleAttrRe.FindAllStringSubmatch(window, -1) {
		if t := cleanResourceName(m[1], hash); len([]rune(t)) > len([]rune(best)) {
			best = t
		}
	}
	return best
}

type magnetItemInfo struct {
	name string
	size int64
	date string
}

// parseMagnetItems parses AvGood magnet-item blocks by class: name
// from the magnet-name anchor, size from span.magnet-size, date from
// span.magnet-date. This is authoritative when present — the generic
// row segment is bounded by neighbouring magnets, and a row whose
// copy button repeats the same magnet link cuts the segment before
// the size column, losing the size.
func parseMagnetItems(page string) map[string]magnetItemInfo {
	starts := magnetItemRe.FindAllStringIndex(page, -1)
	if len(starts) == 0 {
		return nil
	}
	out := map[string]magnetItemInfo{}
	for i, st := range starts {
		end := len(page)
		if i+1 < len(starts) {
			end = starts[i+1][0]
		}
		block := page[st[0]:end]
		m := magnetRe.FindStringSubmatch(block)
		if m == nil {
			continue
		}
		h := strings.ToLower(m[1])
		info := magnetItemInfo{}
		if nm := magnetNameRe.FindStringSubmatch(block); nm != nil {
			for _, a := range anchorRe.FindAllStringSubmatch(nm[1], -1) {
				if t := cleanResourceName(a[2], h); t != "" {
					info.name = t
					break
				}
			}
			if info.name == "" {
				info.name = cleanResourceName(strings.ReplaceAll(stripTags(nm[1]), "复制", " "), h)
			}
		}
		if sm := magnetSizeRe.FindStringSubmatch(block); sm != nil {
			info.size = parseSize(stripTags(sm[1]))
		}
		if dm := magnetDateRe.FindStringSubmatch(block); dm != nil {
			info.date = strings.TrimSpace(stripTags(dm[1]))
		}
		if _, dup := out[h]; !dup {
			out[h] = info
		}
	}
	return out
}

func extractMagnets(pageHTML, source, pageURL string) []Resource {
	out := []Resource{}
	seen := map[string]bool{}
	page := html.UnescapeString(pageHTML)
	heading := pageHeading(page)
	locs := magnetRe.FindAllStringSubmatchIndex(page, -1)
	items := parseMagnetItems(page)
	for i, loc := range locs {
		magnet := strings.TrimRight(page[loc[0]:loc[1]], ").,")
		h := strings.ToLower(page[loc[2]:loc[3]])
		if h == "" || seen[h] {
			continue
		}
		seen[h] = true
		dn := ""
		if u, err := url.Parse(magnet); err == nil {
			dn = u.Query().Get("dn")
		}
		// Row segment: bounded by the neighbouring magnets, so each
		// download-table row (name | size | date, whatever the
		// container markup) is parsed on its own — AvGood detail
		// pages list 8 such rows and every row's own name/size must
		// be picked, not the previous row's.
		segLo, segHi := 0, len(page)
		if i > 0 {
			segLo = locs[i-1][1]
		}
		if i+1 < len(locs) {
			segHi = locs[i+1][0]
		}
		// Cap the segment so page chrome far from the magnet (nav,
		// headings) cannot win the longest-text name pick.
		segLo = max(segLo, loc[0]-1200)
		segHi = min(segHi, loc[1]+1200)
		window := page[segLo:segHi]
		ctx := stripTags(window)
		name := cleanResourceName(dn, h)
		if name == "" {
			name = nameFromWindow(window, h)
		}
		if name == "" {
			name = cleanResourceName(heading, h)
		}
		if name == "" {
			name = unnamedResource(h)
		}
		// Size side depends on the magnet anchor: AvGood's anchor
		// text is the name and 档案大小 follows it; a generic 复制
		// copy-link anchor has the size before it in the row.
		size := int64(0)
		anchorText := ""
		if m := anchorRe.FindStringSubmatch(page[max(segLo, loc[0]-300):segHi]); m != nil {
			anchorText = cleanResourceName(m[2], h)
		}
		if anchorText != "" {
			size = parseSize(stripTags(page[loc[1]:segHi]))
		}
		if size == 0 {
			before := stripTags(page[segLo:loc[0]])
			if all := sizeRe.FindAllString(before, -1); len(all) > 0 {
				size = parseSize(all[len(all)-1])
			}
		}
		if size == 0 {
			size = parseSize(stripTags(page[loc[1]:segHi]))
		}
		if size == 0 {
			size = parseSize(dn)
		}
		// Class-exact magnet-item data wins over generic row parsing.
		if info, ok := items[h]; ok {
			if info.name != "" {
				name = info.name
			}
			if info.size > 0 {
				size = info.size
			}
			if info.date != "" {
				ctx += " " + info.date
			}
		}
		out = append(out, Resource{Magnet: magnet, Hash: h, Name: name,
			Source: source, Page: pageURL, PageURL: pageURL,
			Context:   strings.TrimSpace(ctx + " " + heading),
			SizeBytes: size})
	}
	return out
}

// markDetail flags magnets from an entered exact-match detail page:
// the whole download table of that page is this scene's resources,
// so every row is kept (score filter applies to search pages only).
func markDetail(items []Resource) []Resource {
	for i := range items {
		items[i].Detail = true
	}
	return items
}

type anchor struct{ URL, Text string }

func anchors(pageHTML, base string) []anchor {
	res := []anchor{}
	baseURL, _ := url.Parse(base)
	for _, m := range anchorRe.FindAllStringSubmatch(pageHTML, -1) {
		href := html.UnescapeString(m[1])
		txt := spaceRe.ReplaceAllString(html.UnescapeString(tagRe.ReplaceAllString(m[2], " ")), " ")
		// image-only result links carry the name in title/alt instead
		for _, am := range titleAttrRe.FindAllStringSubmatch(m[0], -1) {
			txt += " " + html.UnescapeString(am[1])
		}
		for _, am := range altAttrRe.FindAllStringSubmatch(m[0], -1) {
			txt += " " + html.UnescapeString(am[1])
		}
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

// searchAttempt is one source x keyword try, shown line by line in
// the detail page 搜索记录 table (success and failure alike).
type searchAttempt struct {
	Source  string `json:"source"` // AvGood / JavDB / SkrBT
	Keyword string `json:"keyword"`
	Status  string `json:"status"` // hit | miss | error | blocked
	Reason  string `json:"reason"`
	Count   int    `json:"count"` // matched magnets kept from this try
	Via     string `json:"via"`   // direct | proxy | trawl | flaresolverr
	// ElapsedMs is how long this try took; bypass channels (trawl /
	// FlareSolverr) legitimately take tens of seconds, shown in 搜索记录.
	ElapsedMs int64 `json:"elapsed_ms,omitempty"`
}

type resourceResult struct {
	Codes    []string        `json:"codes"`
	Items    []Resource      `json:"items"`
	Errors   []string        `json:"errors"`
	Notes    []string        `json:"notes,omitempty"`
	Notice   string          `json:"notice,omitempty"`
	Cached   bool            `json:"cached"`
	CachedAt int64           `json:"cached_at,omitempty"`
	Attempts []searchAttempt `json:"attempts,omitempty"`
}

// resourceCacheFresh: resource cache is permanent (user requirement);
// use the force-refresh button to re-search.
func resourceCacheFresh(itemCount int, created, now int64) bool {
	return true
}

// ---------- three-source concurrent search ----------
type sourceHit struct {
	items    []Resource
	errs     []string
	notes    []string
	attempts []searchAttempt
}

// keptCount counts magnets from one try that match this scene
// (same score filter applied to the final list).
func keptCount(sc Scene, codes []string, items []Resource) int {
	n := 0
	for _, r := range items {
		if r.Detail || keepResource(scoreResource(sc, codes, r)) {
			n++
		}
	}
	return n
}

// attemptReason renders the 结果/失败原因 cell for one try.
func attemptReason(status string, kept, raw int, missReason string, err error, via string) string {
	switch status {
	case "hit":
		return fmt.Sprintf("命中 %d 条", kept)
	case "miss":
		if raw > 0 {
			return fmt.Sprintf("找到 %d 条但与本片不匹配，已过滤", raw)
		}
		return missReason
	case "blocked":
		if err != nil && strings.Contains(err.Error(), "过墙失败") {
			// per-channel detail: trawl result + FlareSolverr result
			return "Cloudflare 拦截，" + err.Error()
		}
		if missReason != "" {
			return "Cloudflare 拦截，" + missReason
		}
		return "Cloudflare 拦截"
	default: // error
		r := shortSourceError("", err)
		return strings.TrimPrefix(r, ": ")
	}
}

func recordAttempt(hit *sourceHit, source, term, status, missReason string,
	kept, raw int, err error, via string, elapsed time.Duration) {
	if via == "" {
		via = "direct"
	}
	hit.attempts = append(hit.attempts, searchAttempt{
		Source: source, Keyword: term, Status: status,
		Reason: attemptReason(status, kept, raw, missReason, err, via),
		Count:  kept, Via: via, ElapsedMs: elapsed.Milliseconds(),
	})
}

// sourceTimeout budgets one direct/proxy page fetch. Bypass fetches
// (trawl/FlareSolverr) use bypassTimeout (75s) instead, so a source
// that goes through the bypass can take far longer per keyword; the
// per-try elapsed time is recorded in 搜索记录.
const sourceTimeout = 12 * time.Second

// pageFetcher fetches one page and reports the channel used
// (direct | proxy | trawl | flaresolverr). Injectable for tests.
type pageFetcher func(url string, headers map[string]string) (page, via string, err error)

func defaultFetcher(u string, h map[string]string) (string, string, error) {
	via := "direct"
	if cfg := loadNetConfig(); cfg.ProxyURL != "" {
		if parsed, err := url.Parse(u); err == nil {
			host := strings.ToLower(parsed.Hostname())
			if !isPrivateHost(host) && !noProxyMatch(host) {
				via = "proxy"
			}
		}
	}
	page, err := httpTextTimeout(u, h, sourceTimeout)
	return page, via, err
}

func orFetcher(f pageFetcher) pageFetcher {
	if f != nil {
		return f
	}
	return defaultFetcher
}

// Strong challenge markers only. Weak markers that normal pages also
// carry (cf_clearance cookie name, challenges.cloudflare.com script
// host) must never trigger a block on their own — FlareSolverr
// returned real JavDB/SkrBT pages (Challenge not detected, 200) that
// still contained those strings and TPS misreported CF 拦截.
var cfStrongMarkers = []string{"Just a moment", "Attention Required", "cf-chl", "challenge-platform",
	"challenge-persisted", "Verifying you are human",
	"Checking your browser before accessing", "Enable JavaScript and cookies to continue"}

func hasCFMarker(s string) bool {
	for _, m := range cfStrongMarkers {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

var titleRe = regexp.MustCompile(`(?is)<title[^>]*>(.*?)</title>`)

// hasChallengeTitle: interstitial titles only (Just a moment /
// Attention Required as the page title, not a stray mention).
func hasChallengeTitle(page string) bool {
	m := titleRe.FindStringSubmatch(page)
	if m == nil {
		return false
	}
	t := strings.TrimSpace(tagRe.ReplaceAllString(m[1], " "))
	return strings.HasPrefix(t, "Just a moment") ||
		strings.HasPrefix(t, "Attention Required")
}

var detailLinkRe = regexp.MustCompile(`(?i)href=["'][^"']*(?:/v/[^"']+|/c/\d+\.html|/detail/|/torrent/)`)

// hasActualContent: magnet links or result/detail links — a real
// result page, whatever CF scripts it embeds. Ordinary navigation
// links do NOT count: a challenge/interstitial page full of nav
// links was accepted as a successful bypass page (SkrBT via trawl
// returned 0 magnets / 0 detail links yet counted as success).
func hasActualContent(page string) bool {
	return magnetRe.MatchString(page) || detailLinkRe.MatchString(page)
}

var (
	searchFormRe   = regexp.MustCompile(`(?is)<form[^>]+action=["'][^"']*search|<input[^>]+(?:name|id)=["'](?:q|keyword|query|search)["']|type=["']search["']`)
	noResultRe     = regexp.MustCompile(`(?i)无结果|没有找到|未找到|找不到|没有相关|暂无|0\s*条结果|找到约?\s*0\s*条|no results|not found|no matches`)
	resultCountRe  = regexp.MustCompile(`(?i)找到约?\s*[\d,]+\s*条|共\s*[\d,]+\s*条|条结果|[\d,]+\s*results`)
	detailPageMark = regexp.MustCompile(`(?i)文件大小|档案大小|磁力链接|番号|識別碼|识别码|演员|片商|时长|file size|magnet link`)
)

// bypassPageOK validates a page returned by a bypass channel
// (trawl / FlareSolverr): it must look like a real search/detail
// page — magnet links, detail/result links, a genuine empty-result
// page (search box + no-result / result-count wording), or a detail
// page with its usual fields. A challenge/interstitial page with
// only ordinary links is a bypass failure, so the next channel is
// tried instead of reporting a 0-magnet success.
func bypassPageOK(page string) bool {
	if page == "" || isChallengePage(page) {
		return false
	}
	if hasActualContent(page) {
		return true
	}
	if noResultRe.MatchString(page) {
		return true
	}
	if searchFormRe.MatchString(page) && resultCountRe.MatchString(page) {
		return true
	}
	// detail page without magnets: heading + detail fields
	if headingRe.MatchString(page) && detailPageMark.MatchString(page) {
		return true
	}
	return false
}

// pageDiag renders 返回页标题 + 字节数 for failure messages, so a
// bypass page that is not a result page can be identified at once.
func pageDiag(page string) string {
	title := "无标题"
	if m := titleRe.FindStringSubmatch(page); m != nil {
		if t := stripTags(m[1]); t != "" {
			if r := []rune(t); len(r) > 40 {
				t = string(r[:40]) + "…"
			}
			title = t
		}
	}
	return fmt.Sprintf("返回页标题「%s」，%d 字节", title, len(page))
}

// isChallengePage: challenge title / strong markers and no actual
// content. A page with magnets or result links is accepted even if
// it embeds CF scripts or a cf_clearance reference.
func isChallengePage(page string) bool {
	if page == "" || hasActualContent(page) {
		return false
	}
	return hasChallengeTitle(page) || hasCFMarker(page)
}

// isBlocked: a real Cloudflare interstitial — HTTP 403/503 with
// challenge features, a challenge title, or a body that is challenge
// text with no actual content. Bare 403s and weak CF markers on a
// content page are not blocks. A blocked source stops immediately
// instead of retrying every search term.
func isBlocked(err error, page string) bool {
	var be *bypassError
	if errors.As(err, &be) {
		return true
	}
	if isChallengePage(page) {
		return true
	}
	var he *httpError
	if errors.As(err, &he) {
		if (he.Status == 403 || he.Status == 503) && isChallengePage(he.Body) {
			return true
		}
		// trawl-style failure text in the body with no content page
		if (he.Status == 403 || he.Status == 503) && he.Body != "" &&
			!hasActualContent(he.Body) && hasCFMarker(he.Body) {
			return true
		}
	}
	return err != nil && (hasCFMarker(err.Error()) ||
		strings.Contains(err.Error(), "过墙失败"))
}

var urlInTextRe = regexp.MustCompile(`https?://\S+`)

// shortSourceError renders one short line per failure: no HTML, no URL.
func shortSourceError(source string, err error) string {
	var be *bypassError
	if errors.As(err, &be) {
		// keep the per-channel detail instead of a generic line
		return source + ": 被 Cloudflare 拦截，" + be.detail
	}
	if err != nil && strings.Contains(err.Error(), "过墙失败") {
		return source + ": 被 Cloudflare 拦截，" + err.Error()
	}
	if err == nil || isBlocked(err, "") {
		return source + ": 被 Cloudflare 拦截"
	}
	var he *httpError
	if errors.As(err, &he) {
		return fmt.Sprintf("%s: HTTP %d", source, he.Status)
	}
	if classified, ok := classifyNetError(err); ok {
		return source + ": " + classified
	}
	msg := err.Error()
	msg = regexp.MustCompile(`(?i)^(get|post)\s+"[^"]*":\s*`).ReplaceAllString(msg, "")
	msg = spaceRe.ReplaceAllString(tagRe.ReplaceAllString(urlInTextRe.ReplaceAllString(msg, ""), " "), " ")
	msg = strings.Trim(msg, " \"")
	msg = strings.TrimSpace(msg)
	if r := []rune(msg); len(r) > 80 {
		msg = string(r[:80]) + "…"
	}
	if msg == "" {
		msg = "请求失败"
	}
	return source + ": " + msg
}

var termParenRe = regexp.MustCompile(`\([^)]*\)`)

// dedupeErrors keeps the first of each distinct error, ignoring the
// per-term "(term)" part so one source failure logs once.
func dedupeErrors(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, e := range in {
		e = strings.TrimSpace(e)
		if e == "" {
			continue
		}
		key := strings.TrimSpace(termParenRe.ReplaceAllString(e, ""))
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, e)
	}
	return out
}

// futureNotice flags unreleased scenes; they are still searched once.
func futureNotice(sc Scene, now time.Time) string {
	if d := dateOnly(sc.Date); d != "" && d > now.Format("2006-01-02") {
		return "该场景日期为 " + d + "，未上映/预告，可能暂无资源"
	}
	return ""
}

// pickDetailLinks returns every detail link whose result name
// matches this scene exactly (exactDetailMatch), in page order, up
// to maxExactDetailPages; non-exact results are never entered. The
// second return is the total exact count, so callers can note in
// 搜索记录 when more exact pages exist than were entered.
func pickDetailLinks(sc Scene, codes []string, page, base string,
	urlOK func(string) bool) ([]string, int) {
	out := []string{}
	seen := map[string]bool{}
	total := 0
	for _, a := range anchors(page, base) {
		if seen[a.URL] || !urlOK(a.URL) {
			continue
		}
		seen[a.URL] = true
		if !exactDetailMatch(sc, codes, a.Text) {
			continue
		}
		total++
		if len(out) < maxExactDetailPages {
			out = append(out, a.URL)
		}
	}
	return out, total
}

// detailOverflowNote is appended to a 搜索记录 reason when exact
// detail pages exceeded the enter cap.
func detailOverflowNote(entered, total int) string {
	if total <= entered {
		return ""
	}
	return fmt.Sprintf("（精确匹配详情页共 %d 个，进前 %d 个，超出 %d 个未进）",
		total, entered, total-entered)
}

func appendAttemptNote(hit *sourceHit, note string) {
	if note != "" && len(hit.attempts) > 0 {
		hit.attempts[len(hit.attempts)-1].Reason += note
	}
}

func searchJavDB(base, cookie string, terms []string, sc Scene, codes []string, fetch pageFetcher) sourceHit {
	fetch = orFetcher(fetch)
	h := map[string]string{"Referer": base + "/"}
	if cookie != "" {
		h["Cookie"] = cookie
	}
	hit := sourceHit{}
	firstErr := ""
	// Every keyword is tried (max 4) so all magnets for this scene are
	// listed, not just the first keyword's hits.
	for _, term := range terms {
		termStart := time.Now()
		searchURL := base + "/search?q=" + url.QueryEscape(term) + "&f=all"
		page, via, err := fetch(searchURL, h)
		if err != nil || isBlocked(err, page) {
			if isBlocked(err, page) {
				recordAttempt(&hit, "JavDB", term, "blocked", "", 0, 0, err, via, time.Since(termStart))
				hit.errs = []string{shortSourceError("JavDB", err)}
				return hit
			}
			recordAttempt(&hit, "JavDB", term, "error", "", 0, 0, err, via, time.Since(termStart))
			if firstErr == "" {
				firstErr = shortSourceError("JavDB", err)
			}
			continue
		}
		items := extractMagnets(page, "javdb", searchURL)
		detail, detailTotal := pickDetailLinks(sc, codes, page, base,
			func(u string) bool { return strings.Contains(u, "/v/") })
		detailErr := ""
		for _, u := range detail {
			dp, dvia, err := fetch(u, h)
			if err != nil || isBlocked(err, dp) {
				if isBlocked(err, dp) {
					recordAttempt(&hit, "JavDB", term, "blocked", "", 0, 0, err, dvia, time.Since(termStart))
					hit.errs = []string{shortSourceError("JavDB", err)}
					return hit
				}
				detailErr = shortSourceError("JavDB", err)
				continue
			}
			items = append(items, markDetail(extractMagnets(dp, "javdb", u))...)
		}
		kept := keptCount(sc, codes, items)
		miss := "无结果"
		if len(detail) == 0 && len(items) == 0 {
			miss = "未找到匹配详情页"
		} else if detailErr != "" && len(items) == 0 {
			miss = "详情页打开失败：" + strings.TrimPrefix(detailErr, "JavDB: ")
		}
		status := "miss"
		if kept > 0 {
			status = "hit"
		}
		recordAttempt(&hit, "JavDB", term, status, miss, kept, len(items), nil, via, time.Since(termStart))
		appendAttemptNote(&hit, detailOverflowNote(len(detail), detailTotal))
		hit.items = append(hit.items, items...)
	}
	if len(hit.items) == 0 && firstErr != "" {
		hit.errs = []string{firstErr}
	}
	return hit
}

var avgoodDetailRe = regexp.MustCompile(`/c/\d+\.html`)

// searchAvGood uses the site's real search endpoint /c/s/?q= (from its
// homepage form; category 欧美 is /c/513/, detail pages /c/<id>.html).
func searchAvGood(base string, terms []string, sc Scene, codes []string, fetch pageFetcher) sourceHit {
	fetch = orFetcher(fetch)
	hit := sourceHit{}
	firstErr := ""
	for _, term := range terms {
		termStart := time.Now()
		urls := []string{
			base + "/c/s/?q=" + url.QueryEscape(term),
			base + "/search?q=" + url.QueryEscape(term), // mirror fallback on HTTP error
		}
		items := []Resource{}
		loaded, linksFound, linksTotal := false, 0, 0
		termVia, termErr := "direct", error(nil)
		for _, u := range urls {
			page, via, err := fetch(u, map[string]string{"Referer": base + "/c/513/"})
			termVia = via
			if err != nil || isBlocked(err, page) {
				if isBlocked(err, page) {
					recordAttempt(&hit, "AvGood", term, "blocked", "", 0, 0, err, via, time.Since(termStart))
					hit.errs = []string{shortSourceError("AvGood", err)}
					return hit
				}
				termErr = err
				if firstErr == "" {
					firstErr = shortSourceError("AvGood", err)
				}
				continue // try fallback URL
			}
			loaded = true
			items = append(items, extractMagnets(page, "avgood", u)...)
			links, total := pickDetailLinks(sc, codes, page, base, func(x string) bool {
				return strings.HasPrefix(x, base) && avgoodDetailRe.MatchString(x)
			})
			linksFound, linksTotal = len(links), total
			for _, link := range links {
				dp, dvia, err := fetch(link, map[string]string{"Referer": u})
				if err != nil || isBlocked(err, dp) {
					if isBlocked(err, dp) {
						recordAttempt(&hit, "AvGood", term, "blocked", "", 0, 0, err, dvia, time.Since(termStart))
						hit.errs = []string{shortSourceError("AvGood", err)}
						return hit
					}
					continue
				}
				items = append(items, markDetail(extractMagnets(dp, "avgood", link))...)
			}
			break // search page loaded; no need for fallback URL
		}
		if !loaded {
			recordAttempt(&hit, "AvGood", term, "error", "", 0, 0, termErr, termVia, time.Since(termStart))
			continue
		}
		kept := keptCount(sc, codes, items)
		miss := "未找到匹配详情页"
		if linksFound > 0 {
			miss = "详情页无磁力链接"
		}
		status := "miss"
		if kept > 0 {
			status = "hit"
		}
		recordAttempt(&hit, "AvGood", term, status, miss, kept, len(items), nil, termVia, time.Since(termStart))
		appendAttemptNote(&hit, detailOverflowNote(linksFound, linksTotal))
		hit.items = append(hit.items, items...)
	}
	if len(hit.items) == 0 {
		if firstErr != "" {
			hit.errs = []string{firstErr}
		} else {
			hit.notes = []string{"AvGood: 未找到匹配资源"}
		}
	}
	return hit
}

// searchSkrBT: SkrBT magnet search. Path confirmed from the site's own
// homepage form: GET /search?keyword=<term>. Cloudflare blocks some
// networks; on 403/challenge the source stops at once with one short
// error, other sources still return.
func searchSkrBT(base string, terms []string, sc Scene, codes []string, fetch pageFetcher) sourceHit {
	fetch = orFetcher(fetch)
	hit := sourceHit{}
	firstErr := ""
	for _, term := range terms {
		termStart := time.Now()
		u := base + "/search?keyword=" + url.QueryEscape(term)
		page, via, err := fetch(u, map[string]string{"Referer": base + "/"})
		if err != nil || isBlocked(err, page) {
			if isBlocked(err, page) {
				recordAttempt(&hit, "SkrBT", term, "blocked", "", 0, 0, err, via, time.Since(termStart))
				hit.errs = []string{shortSourceError("SkrBT", err)}
				logWarn("SkrBT: 被 Cloudflare 拦截，已跳过该源")
				return hit
			}
			recordAttempt(&hit, "SkrBT", term, "error", "", 0, 0, err, via, time.Since(termStart))
			if firstErr == "" {
				firstErr = shortSourceError("SkrBT", err)
			}
			continue
		}
		items := extractMagnets(page, "skrbt", u)
		links, linksTotal := pickDetailLinks(sc, codes, page, base, func(x string) bool {
			return strings.HasPrefix(x, base) && strings.Contains(x, "/detail/")
		})
		for _, link := range links {
			dp, dvia, err := fetch(link, map[string]string{"Referer": u})
			if err != nil || isBlocked(err, dp) {
				if isBlocked(err, dp) {
					recordAttempt(&hit, "SkrBT", term, "blocked", "", 0, 0, err, dvia, time.Since(termStart))
					hit.errs = []string{shortSourceError("SkrBT", err)}
					logWarn("SkrBT: 被 Cloudflare 拦截，已跳过该源")
					return hit
				}
				continue
			}
			items = append(items, markDetail(extractMagnets(dp, "skrbt", link))...)
		}
		kept := keptCount(sc, codes, items)
		status := "miss"
		if kept > 0 {
			status = "hit"
		}
		recordAttempt(&hit, "SkrBT", term, status, "无结果", kept, len(items), nil, via, time.Since(termStart))
		appendAttemptNote(&hit, detailOverflowNote(len(links), linksTotal))
		hit.items = append(hit.items, items...)
	}
	if len(hit.items) == 0 {
		if firstErr != "" {
			hit.errs = []string{firstErr}
		} else {
			hit.notes = []string{"SkrBT: 无结果"}
		}
	}
	return hit
}

// builtinSources is the on/off state of the three built-in resource
// sources. They default to enabled: settings written before these
// switches existed have no such keys, and those users must keep
// searching all three sources exactly as before. Turning a built-in
// source off is for users who installed the same-named plugin
// (plugins/avgood.json etc.) and don't want the site searched twice.
type builtinSources struct {
	AvGood bool
	JavDB  bool
	SkrBT  bool
}

// normalizeBuiltinSetting canonicalizes a switch value from the
// settings API to "1"/"0"; ok=false for anything unrecognized.
func normalizeBuiltinSetting(v string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "on", "yes":
		return "1", true
	case "0", "false", "off", "no":
		return "0", true
	}
	return "", false
}

// parseBuiltinEnabled: only an explicit off value disables a source;
// a missing/empty/unknown value (old settings) means enabled.
func parseBuiltinEnabled(v string) bool {
	n, ok := normalizeBuiltinSetting(v)
	return !ok || n == "1"
}

func builtinSourcesFrom(values map[string]string) builtinSources {
	return builtinSources{
		AvGood: parseBuiltinEnabled(values["builtin_avgood_enabled"]),
		JavDB:  parseBuiltinEnabled(values["builtin_javdb_enabled"]),
		SkrBT:  parseBuiltinEnabled(values["builtin_skrbt_enabled"]),
	}
}

func loadBuiltinSources() builtinSources {
	return builtinSourcesFrom(map[string]string{
		"builtin_avgood_enabled": getSetting("builtin_avgood_enabled", ""),
		"builtin_javdb_enabled":  getSetting("builtin_javdb_enabled", ""),
		"builtin_skrbt_enabled":  getSetting("builtin_skrbt_enabled", ""),
	})
}

func (b builtinSources) any() bool { return b.AvGood || b.JavDB || b.SkrBT }

// fingerprint identifies the switch combination for the resource
// cache key, like pluginFingerprint does for plugins: flipping a
// switch must not serve results searched with a different source
// set. All-enabled (the default) contributes nothing, so existing
// caches stay valid for users who never touch the switches; every
// other combination gets its own distinct suffix.
func (b builtinSources) fingerprint() string {
	if b.AvGood && b.JavDB && b.SkrBT {
		return ""
	}
	bit := func(on bool) byte {
		if on {
			return '1'
		}
		return '0'
	}
	return ":builtin-" + string([]byte{bit(b.AvGood), bit(b.JavDB), bit(b.SkrBT)})
}

// resourceCacheVersion is STABLE across releases: do not bump it
// just because the app version changed, or users re-search every
// scene after each update. Only bump when extraction logic truly
// changes what a cached row contains (v14 plugin-controlled search
// terms, AvGood dot-code only; v13 pure-title search terms:
// legacy EMPTY results are discarded and re-searched once, legacy
// non-empty results still migrate; v12 strong-combination
// verify; v11 match status/reasons; v10 AvGood magnet-item size;
// v9 row name/size + detail-table all-kept; v8 strict date order;
// v7 real names/sizes/page_url). Even then, legacy keys are read
// as fallback and migrated (see legacyResourceCacheKeys), with
// match status re-verified locally, so old caches keep serving.
const resourceCacheVersion = "v14"

func resourceCacheKey(sc Scene, codes []string, plugins []Plugin, builtin builtinSources) string {
	key := normKey(sc.Title)
	if len(codes) > 0 {
		key = normKey(codes[0])
	}
	return resourceCacheVersion + pluginFingerprint(plugins) + builtin.fingerprint() + ":" + key
}

// legacyResourceCacheKeys returns the same key under older cache
// versions, newest first, for fallback read + migration. The
// plugin/builtin fingerprints stay identical, so a changed source
// mix still re-searches instead of serving stale sources.
func legacyResourceCacheKeys(cacheKey string) []string {
	if !strings.HasPrefix(cacheKey, resourceCacheVersion) {
		return nil
	}
	suffix := strings.TrimPrefix(cacheKey, resourceCacheVersion)
	keys := []string{}
	for v := 13; v >= 1; v-- {
		keys = append(keys, "v"+strconv.Itoa(v)+suffix)
	}
	return keys
}

// migrateCachedResult refreshes fields newer logic can recompute
// locally (match status/reasons, ordering) on a legacy cache hit,
// so migrated rows look exactly like a fresh search result.
func migrateCachedResult(d *resourceResult, sc Scene, codes []string) {
	for i := range d.Items {
		verifyResource(sc, codes, &d.Items[i])
	}
	sortResources(d.Items)
}

// sourceJob is one resource source to search (built-in or plugin).
type sourceJob struct {
	name string
	run  func() sourceHit
}

// builtinSourceJobs returns jobs for the enabled built-in sources
// only, in the historical JavDB/AvGood/SkrBT order. A disabled
// source produces no job, so it is never searched and never shows
// up in the search record.
func builtinSourceJobs(b builtinSources, avgood, javdb, skrbt func() sourceHit) []sourceJob {
	jobs := []sourceJob{}
	if b.JavDB {
		jobs = append(jobs, sourceJob{"JavDB", javdb})
	}
	if b.AvGood {
		jobs = append(jobs, sourceJob{"AvGood", avgood})
	}
	if b.SkrBT {
		jobs = append(jobs, sourceJob{"SkrBT", skrbt})
	}
	return jobs
}

// noSourceNote is shown (not an error) when every built-in source is
// off and no plugin is enabled: there is simply nothing to search.
const noSourceNote = "未启用任何资源源：内置 AvGood / JavDB / SkrBT 已全部停用，且没有启用的插件。请在设置 → 数据源 → 资源站打开内置源，或在设置 → 插件启用插件后，点「重新搜索资源」。"

func fetchResources(sc Scene, force bool) resourceResult {
	codes := deriveCodes(sc)
	notice := futureNotice(sc, time.Now())
	plugins := listPlugins(true)
	builtin := loadBuiltinSources()
	cacheKey := resourceCacheKey(sc, codes, plugins, builtin)
	if !force && cacheKey != "" {
		// Current key first, then legacy v* keys: an app update must
		// not force a re-search when local cache already has the rows.
		for _, k := range append([]string{cacheKey}, legacyResourceCacheKeys(cacheKey)...) {
			var b []byte
			var created int64
			err := pool.QueryRow(context.Background(),
				`SELECT data,created FROM resource_cache WHERE code=$1`, k).Scan(&b, &created)
			if err != nil {
				continue
			}
			var d resourceResult
			if json.Unmarshal(b, &d) != nil || !resourceCacheFresh(len(d.Items), created, time.Now().Unix()) {
				continue
			}
			if k != cacheKey && len(d.Items) == 0 {
				// Legacy empty result was searched with older
				// search terms (pre-v14): discard and re-search
				// instead of serving "没找到" forever.
				continue
			}
			if k != cacheKey {
				// Migrate: recompute match marks locally, store under
				// the current key, keep original cached-at time.
				migrateCachedResult(&d, sc, codes)
				if mb, merr := json.Marshal(d); merr == nil {
					_, _ = pool.Exec(context.Background(),
						`INSERT INTO resource_cache(code,data,created) VALUES($1,$2,$3)
						 ON CONFLICT(code) DO UPDATE SET data=excluded.data,created=excluded.created`,
						cacheKey, mb, created)
				}
				logInfo("磁力资源旧缓存迁移 %s -> %s 条数=%d", k, cacheKey, len(d.Items))
			}
			d.Cached = true
			d.CachedAt = created
			d.Notice = notice
			logInfo("磁力资源命中缓存 code=%s 条数=%d", k, len(d.Items))
			return d
		}
	}
	avgood := strings.TrimRight(settingOr("avgood_base", "AVGOOD_BASE", "https://avgood.com"), "/")
	javdb := strings.TrimRight(settingOr("javdb_base", "JAVDB_BASE", "https://javdb.com"), "/")
	skrbt := strings.TrimRight(settingOr("skrbt_base", "SKRBT_BASE", "https://skrbtso.cc"), "/")
	javdbCookie := getSetting("javdb_cookie", "JAVDB_COOKIE")
	// Search terms come from each source's plugin definition:
	// embedded plugins/*.json for built-ins, overridden by an
	// uploaded same-named plugin (which then does not also run
	// as a duplicate standalone job).
	overrides, standalone := splitBuiltinOverrides(plugins, builtin)
	avTerms := builtinTerms("AvGood", overrides, sc, codes)
	javTerms := builtinTerms("JavDB", overrides, sc, codes)
	skrTerms := builtinTerms("SkrBT", overrides, sc, codes)
	// built-in sources + enabled plugins concurrently, failure-isolated
	var wg sync.WaitGroup
	// CF bypass: on challenge/403 retry via trawl -> FlareSolverr.
	// SkrBT is a known-CF site: with a bypass configured it goes
	// through the bypass first and skips the initial 403.
	// Only enabled built-in sources + enabled plugins are searched.
	jobs := builtinSourceJobs(builtin,
		func() sourceHit {
			return searchAvGood(avgood, avTerms, sc, codes, cfBypassFetcher("AvGood", false, nil))
		},
		func() sourceHit {
			return searchJavDB(javdb, javdbCookie, javTerms, sc, codes, cfBypassFetcher("JavDB", false, nil))
		},
		func() sourceHit {
			return searchSkrBT(skrbt, skrTerms, sc, codes, cfBypassFetcher("SkrBT", true, nil))
		})
	for _, p := range standalone {
		p := p
		jobs = append(jobs, sourceJob{p.Name, func() sourceHit {
			return searchPlugin(p, sc, codes, nil)
		}})
	}
	hits := make([]sourceHit, len(jobs))
	for i, job := range jobs {
		wg.Add(1)
		go func(i int, job sourceJob) {
			defer wg.Done()
			hits[i] = job.run()
		}(i, job)
	}
	wg.Wait()
	// JavDB no-result is expected for western codes: one short note.
	// (JavDB may be switched off, so find its hit by name, not index.)
	for i, job := range jobs {
		if job.name == "JavDB" && len(hits[i].items) == 0 && len(hits[i].errs) == 0 {
			if isWesternScene(sc, codes) {
				hits[i].notes = []string{"JavDB: 无结果（欧美番号通常不在 JavDB）"}
			} else {
				hits[i].notes = []string{"JavDB: 无结果"}
			}
		}
	}
	found := map[string]Resource{}
	errors := []string{}
	notes := []string{}
	attempts := []searchAttempt{}
	for _, h := range hits {
		errors = append(errors, h.errs...)
		notes = append(notes, h.notes...)
		attempts = append(attempts, h.attempts...)
		for _, r := range h.items {
			r.Score = scoreResource(sc, codes, r)
			if !r.Detail && !keepResource(r.Score) {
				continue
			}
			// dedupe by btih hash: keep the best-matching copy, but
			// remember every source that had it (multi-source label).
			if old, ok := found[r.Hash]; ok {
				srcs := old.Sources
				seen := false
				for _, x := range srcs {
					if x == r.Source {
						seen = true
					}
				}
				if !seen {
					srcs = append(srcs, r.Source)
				}
				if r.Score > old.Score || (r.Detail && !old.Detail) {
					r.Sources = srcs
					if r.SizeBytes == 0 {
						r.SizeBytes = old.SizeBytes
					}
					if strings.HasPrefix(r.Name, "未命名资源") &&
						!strings.HasPrefix(old.Name, "未命名资源") {
						r.Name = old.Name
					}
					if r.PageURL == "" {
						r.PageURL = old.PageURL
					}
					found[r.Hash] = r
				} else {
					old.Sources = srcs
					if old.SizeBytes == 0 {
						old.SizeBytes = r.SizeBytes
					}
					if strings.HasPrefix(old.Name, "未命名资源") &&
						!strings.HasPrefix(r.Name, "未命名资源") {
						old.Name = r.Name
					}
					if old.PageURL == "" {
						old.PageURL = r.PageURL
					}
					found[r.Hash] = old
				}
			} else {
				r.Sources = []string{r.Source}
				found[r.Hash] = r
			}
		}
	}
	// 搜索记录按资源站分组：AvGood / JavDB / SkrBT / 插件，组内保持搜索顺序
	order := map[string]int{"AvGood": 0, "JavDB": 1, "SkrBT": 2}
	for i, p := range plugins {
		order[p.Name] = 3 + i
	}
	sort.SliceStable(attempts, func(i, j int) bool {
		return order[attempts[i].Source] < order[attempts[j].Source]
	})
	if len(jobs) == 0 {
		// All built-ins off and no enabled plugin: a clear empty
		// result with guidance, not an error and no search record.
		notes = append(notes, noSourceNote)
	}
	errors = dedupeErrors(errors)
	notes = dedupeErrors(notes)
	items := []Resource{}
	for _, r := range found {
		verifyResource(sc, codes, &r)
		if len(r.Context) > 300 {
			r.Context = ""
		}
		items = append(items, r)
	}
	sortResources(items)
	if len(errors) > 0 {
		logWarn("资源搜索 %v: 找到 %d 条，错误: %s", codes, len(items), strings.Join(errors, "；"))
	} else if len(notes) > 0 {
		logInfo("资源搜索 %v: 找到 %d 条（%s）", codes, len(items), strings.Join(notes, "；"))
	} else {
		logInfo("资源搜索 %v: 找到 %d 条", codes, len(items))
	}
	result := resourceResult{Codes: codes, Items: items, Errors: errors,
		Notes: notes, Notice: notice, Cached: false, Attempts: attempts}
	if result.Items == nil {
		result.Items = []Resource{}
	}
	if result.Errors == nil {
		result.Errors = []string{}
	}
	// Don't permanently cache an empty result for an unreleased scene:
	// search again on next visit after it comes out.
	if cacheKey != "" && !(notice != "" && len(items) == 0) {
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

// ruleFields builds the field map directory rules match against.
// Download routing and the rule tester share this + evalRule, so a
// test result is exactly what a real download would do.
func ruleFields(sc Scene, resource *Resource) map[string]string {
	sub := ""
	res := ""
	name := ""
	if resource != nil {
		res = resource.Resolution
		name = resource.Name
		if resource.Subtitle {
			sub = "中字"
		}
	}
	return map[string]string{
		"site": sc.Site, "title": sc.Title, "code": strings.Join(deriveCodes(sc), " "),
		"tag": strings.Join(sc.Tags, " "), "performer": strings.Join(sc.Performers, " "),
		"resolution": res, "subtitle": sub, "source": sc.Source, "name": name,
	}
}

// evalRule checks one rule against the field map and explains the
// outcome in Chinese for the rule tester. Operators: contains
// (case-insensitive substring), equals (case-insensitive whole
// value), regex (Go regexp, case-insensitive). An empty rule value
// never matches (it would otherwise swallow every download).
func evalRule(r Rule, fields map[string]string) (bool, string) {
	val, known := fields[r.Field]
	if !known {
		return false, fmt.Sprintf("未知字段 %s", r.Field)
	}
	if strings.TrimSpace(r.Value) == "" {
		return false, "规则值为空，不命中"
	}
	switch r.Operator {
	case "equals":
		if strings.EqualFold(val, r.Value) {
			return true, fmt.Sprintf("%s 等于 “%s”", r.Field, r.Value)
		}
		return false, fmt.Sprintf("%s 是 “%s”，不等于 “%s”", r.Field, val, r.Value)
	case "regex":
		re, err := regexp.Compile("(?i)" + r.Value)
		if err != nil {
			return false, "正则无效: " + err.Error()
		}
		if m := re.FindString(val); m != "" || re.MatchString(val) {
			return true, fmt.Sprintf("%s 正则 /%s/ 命中 “%s”", r.Field, r.Value, m)
		}
		return false, fmt.Sprintf("%s 是 “%s”，正则 /%s/ 未命中", r.Field, val, r.Value)
	default: // contains
		if containsFold(val, r.Value) {
			return true, fmt.Sprintf("%s 包含 “%s”", r.Field, r.Value)
		}
		return false, fmt.Sprintf("%s 是 “%s”，不包含 “%s”", r.Field, val, r.Value)
	}
}

func matchRule(sc Scene, resource *Resource) (Dir, *Rule, bool) {
	fields := ruleFields(sc, resource)
	dirs := listDirs()
	for _, r := range listRules() {
		if ok, _ := evalRule(r, fields); ok {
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

// RuleTestInput is what the rule tester form sends: the same fields
// rules match on. Name is a pasted resource/file name; when
// resolution/subtitle are left blank they are derived from it the
// same way search results are ranked.
type RuleTestInput struct {
	Site       string `json:"site"`
	Title      string `json:"title"`
	Code       string `json:"code"`
	Tag        string `json:"tag"`
	Performer  string `json:"performer"`
	Resolution string `json:"resolution"`
	Subtitle   string `json:"subtitle"`
	Source     string `json:"source"`
	Name       string `json:"name"`
}

func (in RuleTestInput) fields() map[string]string {
	res, sub := in.Resolution, in.Subtitle
	if in.Name != "" && (res == "" || sub == "") {
		fake := Resource{Name: in.Name}
		rankResource(&fake)
		if res == "" {
			res = fake.Resolution
		}
		if sub == "" && fake.Subtitle {
			sub = "中字"
		}
	}
	return map[string]string{
		"site": in.Site, "title": in.Title, "code": in.Code, "tag": in.Tag,
		"performer": in.Performer, "resolution": res, "subtitle": sub,
		"source": in.Source, "name": in.Name,
	}
}

type RuleTestRow struct {
	RuleID  int64  `json:"rule_id"`
	Name    string `json:"name"`
	Field   string `json:"field"`
	Op      string `json:"operator"`
	Value   string `json:"value"`
	DirName string `json:"dir_name"`
	Hit     bool   `json:"hit"`
	Chosen  bool   `json:"chosen"` // first hit = the one routing uses
	Reason  string `json:"reason"`
}

// testRules evaluates every rule in order against the input and
// reports the directory a download would land in. Pure (rules/dirs
// passed in) so it is unit-testable without a database.
func testRules(in RuleTestInput, rules []Rule, dirs []Dir) map[string]any {
	fields := in.fields()
	dirName := func(id int64) string {
		for _, d := range dirs {
			if d.ID == id {
				return d.Name
			}
		}
		return fmt.Sprintf("目录#%d（已删除）", id)
	}
	rows := []RuleTestRow{}
	chosen := -1
	for _, r := range rules {
		hit, reason := evalRule(r, fields)
		row := RuleTestRow{RuleID: r.ID, Name: r.Name, Field: r.Field, Op: r.Operator,
			Value: r.Value, DirName: dirName(r.DirID), Hit: hit, Reason: reason}
		if hit && chosen < 0 {
			// Routing only counts a hit whose directory still exists.
			exists := false
			for _, d := range dirs {
				if d.ID == r.DirID {
					exists = true
				}
			}
			if exists {
				chosen = len(rows)
				row.Chosen = true
			} else {
				row.Reason += "；但目标目录已删除，跳过"
			}
		}
		rows = append(rows, row)
	}
	out := map[string]any{"fields": fields, "rows": rows, "matched": chosen >= 0}
	if chosen >= 0 {
		out["dir"] = rows[chosen].DirName
		out["rule"] = rows[chosen].Name
	} else {
		def := "115 根目录"
		for _, d := range dirs {
			if d.IsDefault {
				def = d.Name
				break
			}
		}
		if len(dirs) > 0 && def == "115 根目录" {
			def = dirs[0].Name
		}
		out["dir"] = def
		out["rule"] = ""
	}
	return out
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
