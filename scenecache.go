package main

// Permanent NAS scene cache (user, 2026-12-30): scene list pages
// and scene details live in Postgres with no expiry, so opening
// TPS / paging / filtering reads the NAS first instead of waiting
// on TPDB every time (the browser-local copy only lasted a day).
// Freshness comes from background refresh, never from blocking
// the page: a cron-scheduled job (default every 5 minutes) pulls
// the newest scene pages and rotates through older cached filter
// pages, and opening a stale list/detail returns the cached copy
// at once while a background refresh swaps in the latest TPDB
// data for the next open. Force refresh still bypasses the cache.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Older installs may already have a scene_cache table from the
// earlier scene-detail cache, with only some of these columns:
// CREATE TABLE IF NOT EXISTS then creates nothing, so every
// column is also added with ALTER ... IF NOT EXISTS before any
// index/query touches it. (2232 only added `detail`, so the
// scene_id index failed on those installs and startup looped
// forever on `column "scene_id" does not exist`.)
const sceneCacheDDL = `
CREATE TABLE IF NOT EXISTS scene_cache(slug TEXT PRIMARY KEY, scene_id TEXT NOT NULL DEFAULT '', data JSONB NOT NULL DEFAULT '{}'::jsonb, detail BOOLEAN NOT NULL DEFAULT FALSE, updated BIGINT NOT NULL DEFAULT 0);
ALTER TABLE scene_cache ADD COLUMN IF NOT EXISTS slug TEXT NOT NULL DEFAULT '';
ALTER TABLE scene_cache ADD COLUMN IF NOT EXISTS scene_id TEXT NOT NULL DEFAULT '';
ALTER TABLE scene_cache ADD COLUMN IF NOT EXISTS data JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE scene_cache ADD COLUMN IF NOT EXISTS detail BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE scene_cache ADD COLUMN IF NOT EXISTS updated BIGINT NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS scene_cache_scene_id_idx ON scene_cache(scene_id);
CREATE TABLE IF NOT EXISTS scene_list_cache(cache_key TEXT PRIMARY KEY, filters JSONB NOT NULL DEFAULT '{}'::jsonb, page INT NOT NULL DEFAULT 1, per_page INT NOT NULL DEFAULT 25, data JSONB NOT NULL DEFAULT '{}'::jsonb, updated BIGINT NOT NULL DEFAULT 0);
ALTER TABLE scene_list_cache ADD COLUMN IF NOT EXISTS filters JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE scene_list_cache ADD COLUMN IF NOT EXISTS page INT NOT NULL DEFAULT 1;
ALTER TABLE scene_list_cache ADD COLUMN IF NOT EXISTS per_page INT NOT NULL DEFAULT 25;
ALTER TABLE scene_list_cache ADD COLUMN IF NOT EXISTS data JSONB NOT NULL DEFAULT '{}'::jsonb;
ALTER TABLE scene_list_cache ADD COLUMN IF NOT EXISTS updated BIGINT NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS scene_list_cache_updated_idx ON scene_list_cache(updated);`

// Default background pull-new schedule: every 5 minutes (5-field
// cron like every TPS timer; setting scene_cache_cron overrides).
const defaultSceneCacheCron = "*/5 * * * *"

// A cached list/detail older than this refreshes in the
// background when opened; younger copies are served as-is (the
// cron job keeps the newest pages fresher than this anyway).
const (
	sceneListRefreshAfter   = 2 * time.Minute
	sceneDetailRefreshAfter = 10 * time.Minute
	// Cached filter pages the cron job rotates through per run.
	sceneListRotatePerRun = 3
	sceneListRotateAfter  = 30 * time.Minute
)

type cachedSceneList struct {
	Items     []Scene `json:"items"`
	LastPage  int     `json:"last_page"`
	Total     int     `json:"total"`
	FetchedAt string  `json:"fetched_at"`
	Updated   int64   `json:"updated"`
	FromCache bool    `json:"-"`
	Warning   string  `json:"-"`
}

// canonicalSceneFilters normalizes a filter set for cache keying:
// default sort filled, local-only criteria (favourite/collected,
// applied after the cache read) dropped, slices non-nil and
// order-insensitive, so the same filter reached via the scenes
// page, a performer page or the background job shares one entry.
func canonicalSceneFilters(f Filters) Filters {
	f.Sort = f.sortOrder()
	f.Favourite, f.Collected = "", ""
	f.Resource, f.Emby = "", "" // global criteria apply after the cache read
	sortRefs := func(in []TagRef) []TagRef {
		out := append([]TagRef{}, in...)
		sort.Slice(out, func(i, j int) bool {
			if out[i].ID != out[j].ID {
				return out[i].ID < out[j].ID
			}
			return out[i].Name < out[j].Name
		})
		return out
	}
	sortStrs := func(in []string) []string {
		out := append([]string{}, in...)
		sort.Strings(out)
		return out
	}
	f.Tags = sortRefs(f.Tags)
	f.Performers = sortRefs(f.Performers)
	f.DirectorRefs = sortRefs(f.DirectorRefs)
	f.Directors = sortStrs(f.Directors)
	f.Genders = sortStrs(f.Genders)
	return f
}

func sceneListCacheKey(f Filters, page, perPage int) string {
	b, _ := json.Marshal(struct {
		Filters Filters
		Page    int
		PerPage int
	}{canonicalSceneFilters(f), page, normalizePerPage(perPage)})
	return string(b)
}

// storeSceneDetail permanently upserts one scene (no expiry).
// complete=true is a full detail fetch; list pages store
// complete=false and never downgrade a full detail entry.
// Marks/counts/similar are local overlays, never stored.
func storeSceneDetail(sc Scene, complete bool) {
	if pool == nil || sc.Slug == "" {
		return
	}
	sc.Favourite, sc.Collected, sc.ResourceCount, sc.Similar = false, false, 0, nil
	ensureSlices(&sc)
	b, err := json.Marshal(sc)
	if err != nil {
		return
	}
	indexScenesAsync([]Scene{sc})
	_, _ = pool.Exec(context.Background(), `
INSERT INTO scene_cache(slug,scene_id,data,detail,updated) VALUES($1,$2,$3,$4,$5)
ON CONFLICT(slug) DO UPDATE SET scene_id=excluded.scene_id,
  data=CASE WHEN scene_cache.detail AND NOT excluded.detail
            THEN scene_cache.data ELSE excluded.data END,
  detail=scene_cache.detail OR excluded.detail,
  updated=CASE WHEN scene_cache.detail AND NOT excluded.detail
               THEN scene_cache.updated ELSE excluded.updated END`,
		sc.Slug, sc.ID, b, complete, time.Now().Unix())
}

func loadSceneDetail(slug string) (Scene, int64, bool, bool) {
	if pool == nil || slug == "" {
		return Scene{}, 0, false, false
	}
	var b []byte
	var updated int64
	var complete bool
	err := pool.QueryRow(context.Background(),
		`SELECT data,updated,detail FROM scene_cache WHERE slug=$1 OR scene_id=$1
		 ORDER BY (slug=$1) DESC LIMIT 1`, slug).Scan(&b, &updated, &complete)
	if err != nil {
		return Scene{}, 0, false, false
	}
	var sc Scene
	if json.Unmarshal(b, &sc) != nil || sc.Slug == "" {
		return Scene{}, 0, false, false
	}
	ensureSlices(&sc)
	return sc, updated, complete, true
}

// storeSceneList permanently upserts one list page plus every
// scene on it as a detail entry. Degraded upstream results
// (warning != "") are never stored: they are not the filtered
// page the key promises.
func storeSceneList(f Filters, page, perPage int, items []Scene, lastPage, total int) {
	storeSceneListMode(f, page, perPage, items, lastPage, total, true)
}

// sceneListPoisoned: a page claiming results exist (total>0) but
// carrying no items is a poisoned empty copy, never a real page.
// Storing/serving it strands the returned filter page empty.
func sceneListPoisoned(items []Scene, total int) bool {
	return len(items) == 0 && total > 0
}

func storeSceneListMode(f Filters, page, perPage int, items []Scene, lastPage, total int, storeScenes bool) {
	if pool == nil || sceneListPoisoned(items, total) {
		return
	}
	perPage = normalizePerPage(perPage)
	clean := make([]Scene, 0, len(items))
	for _, sc := range items {
		sc.Favourite, sc.Collected, sc.ResourceCount, sc.Similar = false, false, 0, nil
		ensureSlices(&sc)
		clean = append(clean, sc)
		if storeScenes {
			storeSceneDetail(sc, false)
		}
	}
	if storeScenes {
		indexScenesAsync(clean)
	}
	now := time.Now()
	entry := cachedSceneList{Items: clean, LastPage: lastPage, Total: total,
		FetchedAt: now.Format("15:04:05"), Updated: now.Unix()}
	b, err := json.Marshal(entry)
	if err != nil {
		return
	}
	fb, _ := json.Marshal(canonicalSceneFilters(f))
	_, _ = pool.Exec(context.Background(), `
INSERT INTO scene_list_cache(cache_key,filters,page,per_page,data,updated)
VALUES($1,$2,$3,$4,$5,$6)
ON CONFLICT(cache_key) DO UPDATE SET filters=excluded.filters,
  page=excluded.page, per_page=excluded.per_page,
  data=excluded.data, updated=excluded.updated`,
		sceneListCacheKey(f, page, perPage), fb, page, perPage, b, now.Unix())
}

func loadSceneList(f Filters, page, perPage int) (cachedSceneList, bool) {
	if pool == nil {
		return cachedSceneList{}, false
	}
	var b []byte
	err := pool.QueryRow(context.Background(),
		`SELECT data FROM scene_list_cache WHERE cache_key=$1`,
		sceneListCacheKey(f, page, perPage)).Scan(&b)
	if err != nil {
		return cachedSceneList{}, false
	}
	var entry cachedSceneList
	if json.Unmarshal(b, &entry) != nil || sceneListPoisoned(entry.Items, entry.Total) {
		return cachedSceneList{}, false
	}
	if entry.Items == nil {
		entry.Items = []Scene{}
	}
	for i := range entry.Items {
		ensureSlices(&entry.Items[i])
	}
	entry.FromCache = true
	return entry, true
}

// fetchAndStoreSceneList pulls one list page from TPDB (NAS
// network) and permanently caches it. Used on cache miss, force
// refresh and by every background refresh path.
func fetchAndStoreSceneList(f Filters, page, perPage int, force bool) (cachedSceneList, error) {
	items, lastPage, total, warning, err := tpdbScenes(f, page, perPage, force)
	if err != nil {
		return cachedSceneList{}, err
	}
	entry := cachedSceneList{Items: items, LastPage: lastPage, Total: total,
		FetchedAt: time.Now().Format("15:04:05"), Updated: time.Now().Unix(),
		Warning: warning}
	if warning == "" {
		storeSceneList(f, page, perPage, items, lastPage, total)
	}
	return entry, nil
}

// Background refresh dedupe: one in-flight refresh per list key /
// scene slug, so page polls and the cron job never pile up.
var sceneRefreshMu sync.Mutex
var sceneRefreshInFlight = map[string]bool{}

func refreshSceneListAsync(f Filters, page, perPage int) {
	key := "list:" + sceneListCacheKey(f, page, perPage)
	sceneRefreshMu.Lock()
	if sceneRefreshInFlight[key] {
		sceneRefreshMu.Unlock()
		return
	}
	sceneRefreshInFlight[key] = true
	sceneRefreshMu.Unlock()
	go func() {
		defer func() {
			sceneRefreshMu.Lock()
			delete(sceneRefreshInFlight, key)
			sceneRefreshMu.Unlock()
		}()
		if _, err := fetchAndStoreSceneList(f, page, perPage, false); err != nil {
			logWarn("场景列表后台刷新失败：第 %d 页，每页 %d 条，原因 %v；页面继续显示 NAS 永久缓存的旧页，下次打开或定时拉新再重试", page, perPage, err)
		}
	}()
}

func refreshSceneDetailAsync(slug string) {
	key := "scene:" + slug
	sceneRefreshMu.Lock()
	if sceneRefreshInFlight[key] {
		sceneRefreshMu.Unlock()
		return
	}
	sceneRefreshInFlight[key] = true
	sceneRefreshMu.Unlock()
	go func() {
		defer func() {
			sceneRefreshMu.Lock()
			delete(sceneRefreshInFlight, key)
			sceneRefreshMu.Unlock()
		}()
		if _, err := fetchSceneDetailUpstream(slug); err != nil {
			logWarn("影片详情后台刷新失败：%s，原因 %v；页面继续显示 NAS 永久缓存的旧详情，下次打开再重试", slug, err)
		}
	}()
}

// refreshNewestScenePages pulls the newest default-sort pages
// (100/page, pages 1-2) and derives the 25/50-per-page entries
// from the same items, so every page-size choice opens on a
// prepared NAS copy without extra upstream requests.
func refreshNewestScenePages() (int, error) {
	f := Filters{Sort: "most_relevant"}
	stored := 0
	for page := 1; page <= 2; page++ {
		items, lastPage, total, warning, err := tpdbScenes(f, page, 100, false)
		if err != nil {
			return stored, err
		}
		if warning != "" {
			return stored, fmt.Errorf("%s", warning)
		}
		storeSceneList(f, page, 100, items, lastPage, total)
		stored++
		for _, perPage := range []int{25, 50} {
			for sub := 0; sub < 100/perPage; sub++ {
				lo := sub * perPage
				if lo >= len(items) && len(items) > 0 {
					break
				}
				hi := lo + perPage
				if hi > len(items) {
					hi = len(items)
				}
				subPage := (page-1)*(100/perPage) + sub + 1
				// Derived page sizes reuse the scenes already
				// stored with the 100-per-page entry.
				storeSceneListMode(f, subPage, perPage, items[lo:hi],
					lastPageFor(total, perPage), total, false)
				stored++
			}
		}
		if len(items) < 100 {
			break
		}
	}
	return stored, nil
}

// rotateStaleSceneLists refreshes a few oldest cached filter
// pages per run, so filtered views also stay current without
// re-pulling every cached query every few minutes.
func rotateStaleSceneLists() int {
	if pool == nil {
		return 0
	}
	rows, err := pool.Query(context.Background(), `
SELECT filters,page,per_page FROM scene_list_cache
WHERE updated < $1 ORDER BY updated ASC LIMIT $2`,
		time.Now().Add(-sceneListRotateAfter).Unix(), sceneListRotatePerRun)
	if err != nil {
		return 0
	}
	type job struct {
		f       Filters
		page    int
		perPage int
	}
	jobs := []job{}
	for rows.Next() {
		var fb []byte
		var j job
		if rows.Scan(&fb, &j.page, &j.perPage) == nil &&
			json.Unmarshal(fb, &j.f) == nil {
			jobs = append(jobs, j)
		}
	}
	rows.Close()
	done := 0
	for _, j := range jobs {
		if _, err := fetchAndStoreSceneList(j.f, j.page, j.perPage, false); err == nil {
			done++
		}
	}
	return done
}

var sceneCacheRefreshMu sync.Mutex

// refreshSceneCacheOnce is one background pull-new run: newest
// pages first, then rotate stale filter pages.
func refreshSceneCacheOnce() {
	if !sceneCacheRefreshMu.TryLock() {
		return
	}
	defer sceneCacheRefreshMu.Unlock()
	if getSetting("tpdb_key", "TPDB_API_KEY") == "" {
		return
	}
	if initialDBCrawlActive() {
		// Yield the shared TPDB quota to the initial-database
		// full crawl; pages keep serving the NAS cache and
		// the next cron slot retries. Silent on purpose so
		// the log is not spammed every cycle for days.
		return
	}
	start := time.Now()
	stored, err := refreshNewestScenePages()
	if err != nil {
		logWarn("场景数据定时拉新失败：最新页没拉下来（已存 %d 页），原因 %v；打开页面继续读 NAS 永久缓存，下个定时周期重试。先检查 NAS 代理（设置→网络→代理）和 TPDB API Key", stored, err)
		return
	}
	rotated := rotateStaleSceneLists()
	var scenes, lists int
	if pool != nil {
		_ = pool.QueryRow(context.Background(), `SELECT count(*) FROM scene_cache`).Scan(&scenes)
		_ = pool.QueryRow(context.Background(), `SELECT count(*) FROM scene_list_cache`).Scan(&lists)
	}
	logInfo("场景数据定时拉新完成：最新场景页已更新 %d 页（25/50/100 每页都备好），轮换刷新旧筛选页 %d 页，耗时 %s；NAS 永久缓存现有场景 %d 部、列表页 %d 页，打开先读 NAS、后台再拉新，走 NAS 流量",
		stored, rotated, fmtElapsed(time.Since(start)), scenes, lists)
}

// sceneCacheScheduler: cron-scheduled pull-new (default every
// 5 minutes). Runs once shortly after startup when the last run
// is not from this cron slot, so a fresh install prepares the
// newest pages without waiting for the first slot.
func sceneCacheScheduler() {
	for {
		expr := getSetting("scene_cache_cron", "")
		if strings.TrimSpace(expr) == "" {
			expr = defaultSceneCacheCron
		}
		now := time.Now()
		if cronDue(now, settingUnix("scene_cache_last"), expr) {
			setSetting("scene_cache_last", strconv.FormatInt(now.Unix(), 10))
			refreshSceneCacheOnce()
		}
		time.Sleep(30 * time.Second)
	}
}

// handleStoreClientScenes accepts scene data the browser loaded
// over the phone network (list page or single detail) and
// permanently caches it on the NAS, so phone-loaded pages also
// become NAS-prepared for the next open / other devices.
func handleStoreClientScenes(w http.ResponseWriter, r *http.Request) {
	var d struct {
		Params           string            `json:"params"`
		Page             int               `json:"page"`
		PerPage          int               `json:"per_page"`
		Items            []Scene           `json:"items"`
		LastPage         int               `json:"last_page"`
		Total            int               `json:"total"`
		Scene            *Scene            `json:"scene"`
		CollectedPosters []collectedPoster `json:"collected_posters"`
	}
	if err := bodyJSON(r, &d); err != nil {
		sendErr(w, err)
		return
	}
	if len(d.CollectedPosters) > 0 {
		sendJSON(w, 200, map[string]any{"ok": true,
			"stored": updateCollectedPosters(d.CollectedPosters)})
		return
	}
	if d.Scene != nil && d.Scene.Slug != "" {
		storeSceneDetail(*d.Scene, true)
		// A complete scene the browser loaded itself also
		// completes a bare 最近 snapshot (cover included);
		// the NAS does not pull TPDB for 最近 covers.
		updateCollectedSnapshot(*d.Scene)
		sendJSON(w, 200, map[string]any{"ok": true, "stored": 1})
		return
	}
	q, _ := url.ParseQuery(d.Params)
	page := d.Page
	if page < 1 {
		page, _ = strconv.Atoi(q.Get("page"))
	}
	if page < 1 {
		page = 1
	}
	perPage := normalizePerPage(d.PerPage)
	if d.PerPage == 0 {
		n, _ := strconv.Atoi(q.Get("per_page"))
		perPage = normalizePerPage(n)
	}
	if len(d.Items) > perPage {
		d.Items = d.Items[:perPage]
	}
	lastPage := d.LastPage
	if lastPage < 1 {
		lastPage = lastPageFor(d.Total, perPage)
	}
	storeSceneList(parseFilters(q), page, perPage, d.Items, lastPage, d.Total)
	sendJSON(w, 200, map[string]any{"ok": true, "stored": len(d.Items)})
}
