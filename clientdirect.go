package main

// Client-network loading (2026-12-30): the phone/browser loads
// film data straight from ThePornDB over its own network (the
// user's proxy makes TPDB reachable and fast; without the proxy
// TPDB is unreachable from the phone, so the frontend falls back
// to the NAS endpoints automatically). TPDB's API allows CORS
// (preflight echoes Origin and allows Authorization), verified
// 2026-12-30, so a browser fetch with the user's own API key
// works. The key is handed only to an already-authenticated
// session via /api/client-config; anyone who can log into TPS
// can read it in the browser, which is the same trust boundary
// as the site password.
//
// Resource search also tries the phone network first: the NAS
// tells the browser which enabled plugins/keywords to fetch,
// the browser fetches the search pages (and exact-match detail
// pages) itself and posts the HTML back (gzip), and the NAS
// extracts/matches/sorts with the existing logic and caches the
// result permanently in resource_cache. Resource sites that do
// not send CORS headers cannot be read by a browser at all
// (verified 2026-12-30: JavDB/AvGood/SkrBT send no
// Access-Control-Allow-Origin), so those sources fall back to
// NAS searching automatically; the frontend remembers blocked
// hosts and skips the doomed client attempt next time. Auto-
// crawl stays on the NAS (background, no phone involved).

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// ---------- client config (TPDB key for browser-direct) ----------

func handleClientConfig(w http.ResponseWriter, r *http.Request) {
	sendJSON(w, 200, map[string]any{
		"tpdb_key":      getSetting("tpdb_key", "TPDB_API_KEY"),
		"tpdb_base":     "https://api.theporndb.net",
		"client_direct": true,
		"emby_marker_style": loadEmbyConfig().MarkerStyle,
	})
}

// ---------- scenes the client already fetched ----------
// The detail page posts the scene it loaded straight from TPDB,
// so resource polls never make the NAS re-fetch TPDB. Kept 30
// minutes in memory; a NAS restart just falls back to one
// server-side sceneDetail fetch.

var (
	clientSceneMu    sync.Mutex
	clientSceneCache = map[string]struct {
		sc Scene
		at time.Time
	}{}
)

func storeClientScene(sc Scene) {
	if sc.Slug == "" && sc.ID == "" {
		return
	}
	clientSceneMu.Lock()
	defer clientSceneMu.Unlock()
	if len(clientSceneCache) > 512 {
		clientSceneCache = map[string]struct {
			sc Scene
			at time.Time
		}{}
	}
	for _, k := range []string{sc.Slug, sc.ID} {
		if k != "" {
			clientSceneCache[k] = struct {
				sc Scene
				at time.Time
			}{sc, time.Now()}
		}
	}
}

func lookupClientScene(id string) (Scene, bool) {
	clientSceneMu.Lock()
	defer clientSceneMu.Unlock()
	hit, ok := clientSceneCache[id]
	if !ok || time.Since(hit.at) > 30*time.Minute {
		return Scene{}, false
	}
	return hit.sc, true
}

// ---------- resources endpoint (GET poll / POST scene+plan) ----------

type resourcesRequest struct {
	Scene    Scene `json:"scene"`
	Force    bool  `json:"force"`
	PlanOnly bool  `json:"plan_only"`
}

func handleResources(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		var d resourcesRequest
		if err := decodeBodyJSON(r, &d, 4<<20); err != nil {
			sendErr(w, err)
			return
		}
		sc := d.Scene
		if sc.Title == "" && sc.Slug == "" && sc.ID == "" {
			sendErr(w, fmt.Errorf("缺少影片信息"))
			return
		}
		if sc.Source == "" {
			sc.Source = "tpdb"
		}
		ensureSlices(&sc)
		storeClientScene(sc)
		if d.PlanOnly {
			sendJSON(w, 200, clientSearchPlan(sc, d.Force))
			return
		}
		sendJSON(w, 200, fetchResourcesDetail(sc, d.Force))
		return
	}
	q := r.URL.Query()
	sc, ok := lookupClientScene(q.Get("id"))
	if !ok {
		var err error
		sc, err = sceneDetail(q.Get("id"))
		if err != nil {
			sendErr(w, err)
			return
		}
	}
	if q.Get("force") == "1" {
		sendJSON(w, 200, fetchResourcesDetail(sc, true))
		return
	}
	sendJSON(w, 200, fetchResourcesDetailPoll(sc))
}

// clientSearchPlan answers the plan step: a cached result when
// one can be served without searching, otherwise the list of
// enabled plugins + rendered keywords for the phone to fetch.
func clientSearchPlan(sc Scene, force bool) any {
	codes := deriveCodes(sc)
	plugins := listPlugins(true)
	if len(plugins) > 0 && consumeRedirectSearchPending(sc) {
		// Scene received redirected resources: this detail-page
		// open auto-triggers one manual search (flag consumed).
		force = true
		logInfo("转投场景自动搜索：%s 之前收到转投资源，本次进入详情页自动触发一次手动搜索（只此一次，之后不再重复）", sceneLogLabel(sc))
	}
	var seed *resourceResult
	var onlySources []string
	if !force {
		if d, ok := lookupCachedResources(sc, codes, plugins, false, false, false); ok {
			inc := incompleteEnabledSources(d, plugins)
			if len(inc) == 0 {
				return d
			}
			// Cached but incomplete: the phone re-fetches only the
			// failed sources (NAS watchdog completes any it cannot),
			// seeded with the cached resources shown immediately.
			if result, _, exists := manualRunSnapshot(sc); exists {
				return result
			}
			seed, onlySources = &d, inc
		}
	}
	if len(plugins) == 0 {
		return fetchResourcesDetail(sc, force)
	}
	if result, done, exists := manualRunSnapshot(sc); exists && done && !force && seed == nil {
		return result
	}
	// Start the run (and its 25s slow-source watchdog) now: plugins
	// the phone has not finished by then are searched by the NAS in
	// the background, and each plugin the phone finishes first is
	// submitted and shown first.
	var run *manualSearchRun
	if seed != nil {
		run, _ = getManualRunSeeded(sc, codes, plugins,
			resourceCacheKey(sc, codes, plugins), futureNotice(sc, time.Now()),
			false, seed.Items, seed.Attempts, onlySources)
	} else {
		run, _ = getManualRun(sc, codes, plugins, resourceCacheKey(sc, codes, plugins),
			futureNotice(sc, time.Now()), force)
	}
	type planPlugin struct {
		Name      string   `json:"name"`
		SearchURL string   `json:"search_url"`
		Keywords  []string `json:"keywords"`
		Host      string   `json:"host"`
	}
	plan := []planPlugin{}
	for _, p := range plugins {
		if onlySources != nil {
			wanted := false
			for _, name := range onlySources {
				if name == p.Name {
					wanted = true
				}
			}
			if !wanted {
				continue
			}
		}
		host := ""
		if u, err := url.Parse(strings.ReplaceAll(p.SearchURL, "{keyword}", "x")); err == nil {
			host = u.Host
		}
		plan = append(plan, planPlugin{p.Name, p.SearchURL,
			pluginKeywords(p, sc, codes), host})
	}
	out := map[string]any{
		"need_client_search": true,
		"codes":              codes,
		"plugins":            plan,
	}
	if seed != nil {
		result, _ := run.snapshot()
		out["result"] = result
	}
	return out
}

// ---------- client-fetched search/detail pages ----------

type clientPage struct {
	Plugin  string `json:"plugin"`
	Keyword string `json:"keyword"`
	URL     string `json:"url"`
	HTML    string `json:"html"`
	Error   string `json:"error"`
}

type clientDetailLink struct {
	Plugin  string `json:"plugin"`
	URL     string `json:"url"`
	Referer string `json:"referer"`
}

type clientSearchSession struct {
	plugin   string // per-plugin pipeline session (empty = all-at-once)
	scene    Scene
	force    bool
	pages    []clientPage
	detail   []clientDetailLink
	overflow map[string]bool // plugins whose detail links were capped
	at       time.Time
}

var (
	clientSearchMu       sync.Mutex
	clientSearchSessions = map[string]*clientSearchSession{}
)

const (
	maxClientPageBytes  = 2 << 20
	maxClientPages      = 40
	maxClientDetail     = 80
	maxClientTotalBytes = 24 << 20
)

func clientPagesValid(pages []clientPage) error {
	if len(pages) > maxClientPages+maxClientDetail {
		return fmt.Errorf("页面太多")
	}
	total := 0
	for _, p := range pages {
		if len(p.HTML) > maxClientPageBytes {
			return fmt.Errorf("页面太大")
		}
		total += len(p.HTML)
	}
	if total > maxClientTotalBytes {
		return fmt.Errorf("页面总大小超限")
	}
	return nil
}

// clientPluginOK reports whether every keyword page for this
// plugin was fetched by the phone without error/block, and the
// first failure reason when not.
func clientPluginOK(p Plugin, sc Scene, codes []string, pages []clientPage) (bool, string) {
	byKeyword := map[string]clientPage{}
	for _, pg := range pages {
		if pg.Plugin == p.Name {
			byKeyword[pg.Keyword] = pg
		}
	}
	for _, kw := range pluginKeywords(p, sc, codes) {
		pg, ok := byKeyword[kw]
		if !ok {
			return false, "手机未抓取"
		}
		if pg.Error != "" {
			return false, pg.Error
		}
		if isBlocked(nil, pg.HTML) {
			return false, "Cloudflare 拦截"
		}
	}
	return true, ""
}

// clientHitFromPages extracts one plugin's hit from pages the
// phone fetched (search pages + exact-match detail pages), using
// the same extraction/matching as NAS searching.
func clientHitFromPages(p Plugin, sc Scene, codes []string,
	pages []clientPage, detail []clientDetailLink,
	detailPages []clientPage) sourceHit {
	detailByURL := map[string]clientPage{}
	for _, pg := range detailPages {
		detailByURL[pg.URL] = pg
	}
	pageByURL := map[string]string{}
	for _, pg := range pages {
		if pg.Plugin == p.Name {
			pageByURL[pluginSearchURL(p, pg.Keyword)] = pg.HTML
		}
	}
	detailCount := 0
	for _, dl := range detail {
		if dl.Plugin == p.Name {
			pageByURL[dl.URL] = detailByURL[dl.URL].HTML
			detailCount++
		}
	}
	fetch := func(u string, headers map[string]string) (string, string, error) {
		if html, found := pageByURL[u]; found {
			return html, "client", nil
		}
		return "", "client", fmt.Errorf("手机未抓取该页")
	}
	hit := searchPlugin(p, sc, codes, fetch)
	logInfo("资源搜索 %s 的 %s 由手机网络完成：手机抓了 %d 个搜索页、%d 个详情页，提取到 %d 条，错误 %d 个；结果回 NAS 匹配并永久缓存", sceneLogLabel(sc), p.Name, len(pluginKeywords(p, sc, codes)), detailCount, len(hit.items), len(hit.errs))
	return hit
}

// clientRunFor returns the manual-search run a phone submission
// feeds, creating it when the plan step did not (older frontend).
func clientRunFor(sc Scene, force bool) (*manualSearchRun, []Plugin, []string) {
	codes := deriveCodes(sc)
	plugins := listPlugins(true)
	run, _ := getManualRun(sc, codes, plugins,
		resourceCacheKey(sc, codes, plugins), futureNotice(sc, time.Now()), force)
	return run, plugins, codes
}

// submitClientPluginFailure notes why the phone could not search
// a plugin and hands that source to the NAS background search.
func submitClientPluginFailure(run *manualSearchRun, p Plugin, reason string) resourceResult {
	if reason != "" {
		run.addClientNote(fmt.Sprintf(
			"%s: 手机网络直连失败（%s），已改 NAS 搜索", p.Name, reason))
	}
	run.startNASJob(p)
	result, _ := run.snapshot()
	return result
}

// handleClientPluginPages is one plugin's phone pipeline: search
// pages in, exact-match detail links out (or the merged snapshot
// when this plugin is done / handed to the NAS). Whichever plugin
// the phone finishes first is merged and shown first; the rest
// keep going and update the same run.
func handleClientPluginPages(w http.ResponseWriter, sc Scene, force bool,
	pluginName string, pages []clientPage) {
	run, plugins, codes := clientRunFor(sc, force)
	var plugin *Plugin
	for i := range plugins {
		if plugins[i].Name == pluginName {
			plugin = &plugins[i]
			break
		}
	}
	if plugin == nil {
		sendErr(w, fmt.Errorf("插件不存在或未启用：%s", pluginName))
		return
	}
	p := *plugin
	if ok, reason := clientPluginOK(p, sc, codes, pages); !ok {
		sendJSON(w, 200, submitClientPluginFailure(run, p, reason))
		return
	}
	detail := []clientDetailLink{}
	seenDetail := map[string]bool{}
	overflow := false
	for _, pg := range pages {
		if pg.Plugin != p.Name {
			continue
		}
		links, _ := pluginDetailLinks(p, sc, codes, pg.HTML,
			pluginSearchURL(p, pg.Keyword))
		for _, link := range links {
			if seenDetail[link] {
				continue
			}
			seenDetail[link] = true
			if len(detail) >= maxClientDetail {
				overflow = true
				continue
			}
			detail = append(detail, clientDetailLink{p.Name, link,
				pluginSearchURL(p, pg.Keyword)})
		}
	}
	if overflow {
		sendJSON(w, 200, submitClientPluginFailure(run, p, "详情页太多"))
		return
	}
	if len(detail) == 0 {
		run.submitClientHit(p.Name, clientHitFromPages(p, sc, codes, pages, nil, nil))
		result, _ := run.snapshot()
		sendJSON(w, 200, result)
		return
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		sendErr(w, err)
		return
	}
	token := hex.EncodeToString(raw)
	sess := &clientSearchSession{plugin: p.Name, scene: sc, force: force,
		pages: pages, detail: detail, overflow: map[string]bool{}, at: time.Now()}
	clientSearchMu.Lock()
	for k, old := range clientSearchSessions {
		if time.Since(old.at) > 10*time.Minute {
			delete(clientSearchSessions, k)
		}
	}
	if len(clientSearchSessions) > 40 {
		clientSearchSessions = map[string]*clientSearchSession{}
	}
	clientSearchSessions[token] = sess
	clientSearchMu.Unlock()
	result, _ := run.snapshot()
	sendJSON(w, 200, map[string]any{
		"need_detail": true, "token": token, "detail": detail,
		"result": result,
	})
}

// finishClientPluginDetail completes one plugin's phone pipeline
// after its detail pages arrive.
func finishClientPluginDetail(sess *clientSearchSession,
	detailPages []clientPage) resourceResult {
	sc := sess.scene
	run, plugins, codes := clientRunFor(sc, sess.force)
	var plugin *Plugin
	for i := range plugins {
		if plugins[i].Name == sess.plugin {
			plugin = &plugins[i]
			break
		}
	}
	if plugin == nil {
		result, _ := run.snapshot()
		return result
	}
	p := *plugin
	detailByURL := map[string]clientPage{}
	for _, pg := range detailPages {
		detailByURL[pg.URL] = pg
	}
	for _, dl := range sess.detail {
		pg, found := detailByURL[dl.URL]
		if !found || pg.Error != "" {
			return submitClientPluginFailure(run, p, "详情页抓取失败")
		}
		if isBlocked(nil, pg.HTML) {
			return submitClientPluginFailure(run, p, "详情页 Cloudflare 拦截")
		}
	}
	run.submitClientHit(p.Name,
		clientHitFromPages(p, sc, codes, sess.pages, sess.detail, detailPages))
	result, _ := run.snapshot()
	return result
}

func handleClientSearchPages(w http.ResponseWriter, r *http.Request) {
	var d struct {
		Scene       Scene        `json:"scene"`
		Force       bool         `json:"force"`
		Token       string       `json:"token"`
		Partial     bool         `json:"partial"`
		Plugin      string       `json:"plugin"`
		Pages       []clientPage `json:"pages"`
		DetailPages []clientPage `json:"detail_pages"`
	}
	if err := decodeBodyJSON(r, &d, 32<<20); err != nil {
		sendErr(w, err)
		return
	}
	if d.Token != "" {
		clientSearchMu.Lock()
		sess, ok := clientSearchSessions[d.Token]
		if ok {
			delete(clientSearchSessions, d.Token)
		}
		clientSearchMu.Unlock()
		if !ok || time.Since(sess.at) > 10*time.Minute {
			sendErr(w, fmt.Errorf("手机搜索会话已过期，请重新搜索"))
			return
		}
		if err := clientPagesValid(d.DetailPages); err != nil {
			sendErr(w, err)
			return
		}
		if sess.plugin != "" {
			sendJSON(w, 200, finishClientPluginDetail(sess, d.DetailPages))
			return
		}
		sendJSON(w, 200, finalizeClientSearch(sess, d.DetailPages))
		return
	}
	sc := d.Scene
	if sc.Title == "" && sc.Slug == "" && sc.ID == "" {
		sendErr(w, fmt.Errorf("缺少影片信息"))
		return
	}
	if sc.Source == "" {
		sc.Source = "tpdb"
	}
	ensureSlices(&sc)
	storeClientScene(sc)
	if err := clientPagesValid(d.Pages); err != nil {
		sendErr(w, err)
		return
	}
	if d.Partial && d.Plugin != "" {
		handleClientPluginPages(w, sc, d.Force, d.Plugin, d.Pages)
		return
	}
	codes := deriveCodes(sc)
	plugins := listPlugins(true)
	byName := map[string]Plugin{}
	for _, p := range plugins {
		byName[p.Name] = p
	}
	// Exact-match detail links from the phone-fetched search
	// pages (same selection as NAS searching); the phone then
	// fetches those detail pages itself.
	detail := []clientDetailLink{}
	overflow := map[string]bool{}
	seenDetail := map[string]bool{}
	for _, pg := range d.Pages {
		p, ok := byName[pg.Plugin]
		if !ok || pg.Error != "" || isBlocked(nil, pg.HTML) {
			continue
		}
		if ok2, _ := clientPluginOK(p, sc, codes, d.Pages); !ok2 {
			continue
		}
		links, _ := pluginDetailLinks(p, sc, codes, pg.HTML,
			pluginSearchURL(p, pg.Keyword))
		for _, link := range links {
			if seenDetail[link] {
				continue
			}
			seenDetail[link] = true
			if len(detail) >= maxClientDetail {
				overflow[p.Name] = true
				continue
			}
			detail = append(detail, clientDetailLink{p.Name, link,
				pluginSearchURL(p, pg.Keyword)})
		}
	}
	sess := &clientSearchSession{scene: sc, force: d.Force,
		pages: d.Pages, detail: detail, overflow: overflow, at: time.Now()}
	if len(detail) == 0 {
		sendJSON(w, 200, finalizeClientSearch(sess, nil))
		return
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		sendErr(w, err)
		return
	}
	token := hex.EncodeToString(raw)
	clientSearchMu.Lock()
	for k, s := range clientSearchSessions {
		if time.Since(s.at) > 10*time.Minute {
			delete(clientSearchSessions, k)
		}
	}
	if len(clientSearchSessions) > 20 {
		clientSearchSessions = map[string]*clientSearchSession{}
	}
	clientSearchSessions[token] = sess
	clientSearchMu.Unlock()
	sendJSON(w, 200, map[string]any{
		"need_detail": true, "token": token, "detail": detail,
	})
}

// finalizeClientSearch builds per-plugin hits from the pages the
// phone fetched (existing extraction/matching via searchPlugin
// with a map fetcher), leaves failed/blocked sources to NAS
// searching, and merges+caches everything permanently through
// fetchResourcesMode.
func finalizeClientSearch(sess *clientSearchSession, detailPages []clientPage) resourceResult {
	sc := sess.scene
	codes := deriveCodes(sc)
	plugins := listPlugins(true)
	detailByURL := map[string]clientPage{}
	for _, pg := range detailPages {
		detailByURL[pg.URL] = pg
	}
	clientHits := map[string]sourceHit{}
	notes := []string{}
	for _, p := range plugins {
		ok, reason := clientPluginOK(p, sc, codes, sess.pages)
		if ok && sess.overflow[p.Name] {
			ok, reason = false, "详情页太多"
		}
		if ok {
			for _, dl := range sess.detail {
				if dl.Plugin != p.Name {
					continue
				}
				pg, found := detailByURL[dl.URL]
				if !found || pg.Error != "" {
					ok, reason = false, "详情页抓取失败"
					break
				}
				if isBlocked(nil, pg.HTML) {
					ok, reason = false, "详情页 Cloudflare 拦截"
					break
				}
			}
		}
		if !ok {
			if reason != "" {
				notes = append(notes, fmt.Sprintf(
					"%s: 手机网络直连失败（%s），已改 NAS 搜索", p.Name, reason))
			}
			continue
		}
		clientHits[p.Name] = clientHitFromPages(p, sc, codes, sess.pages, sess.detail, detailPages)
	}
	return fetchResourcesModeOpts(context.Background(), sc, sess.force,
		nil, nil, clientHits, notes,
		fetchOptions{fast: true, partial: true, waitPartial: true})
}

// decodeBodyJSON is bodyJSON with a caller-chosen size cap and
// optional gzip request bodies (phone uploads search-page HTML
// compressed so mobile data is not wasted re-uploading it raw).
func decodeBodyJSON(r *http.Request, v any, limit int64) error {
	var body io.Reader = io.LimitReader(r.Body, limit)
	if strings.EqualFold(r.Header.Get("Content-Encoding"), "gzip") {
		zr, err := gzip.NewReader(body)
		if err != nil {
			return err
		}
		defer zr.Close()
		body = io.LimitReader(zr, limit)
	}
	return json.NewDecoder(body).Decode(v)
}
