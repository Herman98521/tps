package main

// Background batch resource search (2026-12-30): the scenes-page
// 「搜索选中资源」 button used to run the whole basket in the
// phone browser, one scene at a time — switching pages lost the
// progress UI and locking the screen let the OS suspend/kill the
// loop mid-batch. Now the selection is submitted to the NAS and
// searched there in the background: the queue is persisted in
// Postgres (batch_search_runs / batch_search_items), a single
// worker drains it scene by scene with the normal NAS search
// path (enabled plugins, proxy / trawl / FlareSolverr settings,
// permanent resource_cache, background unpack), and the page
// only polls progress. Page switches, locking the screen,
// closing the tab — none of it stops the batch; a NAS/container
// restart resumes from the persisted queue (a scene that was
// mid-search is re-queued). Trade-off, stated in the Wiki:
// batch search now uses the NAS network, not the phone's
// (single-scene detail search stays phone-first), because only
// the NAS can keep searching while the phone is locked.
// Scenes that already have cached resources return instantly
// without re-searching, same rule as everywhere else.
//
// Risk control (2026-12-30, user: 单线程、低频率请求，做好缓存；
// 一旦出现 403 或 429 就立刻停下并延长间隔): batch page fetches
// go through batchLimiter — one request at a time across all
// plugins/scenes, a low-frequency gap after every network fetch,
// successful pages cached in memory, and a 403/429 (or CF block)
// immediately pauses that source (10m, doubling to 60m, honouring
// Retry-After) while the request interval doubles (random 1-5s
// base gap -> 60s cap).
// The scene that hit the limit is deferred in the queue (not
// marked empty/error, result not cached as final) and resumes
// after the pause; cached scenes behind it still complete from
// cache during the pause. Pause/interval state persists in the
// settings table so a container restart does not resume hammering.

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand"
	"net/http"
	"strings"
	"sync"
	"time"
)

const batchSearchDDL = `
CREATE TABLE IF NOT EXISTS batch_search_runs(id BIGSERIAL PRIMARY KEY, created BIGINT NOT NULL DEFAULT 0, finished BIGINT NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'running', total INT NOT NULL DEFAULT 0, message TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS batch_search_items(id BIGSERIAL PRIMARY KEY, run_id BIGINT NOT NULL, scene_key TEXT NOT NULL DEFAULT '', scene JSONB NOT NULL DEFAULT '{}', status TEXT NOT NULL DEFAULT 'pending', resources INT NOT NULL DEFAULT 0, cached BOOLEAN NOT NULL DEFAULT FALSE, message TEXT NOT NULL DEFAULT '', created BIGINT NOT NULL DEFAULT 0, updated BIGINT NOT NULL DEFAULT 0, UNIQUE(run_id,scene_key));
CREATE INDEX IF NOT EXISTS batch_search_items_status_idx ON batch_search_items(status,id);`

const batchSearchMaxItems = 2000

type batchSearchStatus struct {
	RunID          int64  `json:"run_id,omitempty"`
	Running        bool   `json:"running"`
	Status         string `json:"status"` // idle | running | done | stopped
	Total          int    `json:"total"`
	Processed      int    `json:"processed"`
	Pending        int    `json:"pending"`
	FoundScenes    int    `json:"found_scenes"`
	FoundResources int    `json:"found_resources"`
	Empty          int    `json:"empty"`
	Cached         int    `json:"cached"`
	Errors         int    `json:"errors"`
	Current        string `json:"current,omitempty"`
	PausedUntil    int64  `json:"paused_until,omitempty"` // 403/429 pause end (unix)
	PauseReason    string `json:"pause_reason,omitempty"`
	IntervalSec    int    `json:"interval_sec,omitempty"` // current batch request gap
	Created        int64  `json:"created,omitempty"`
	Finished       int64  `json:"finished,omitempty"`
	Message        string `json:"message,omitempty"`
	// Submit-only fields.
	Queued  int `json:"queued,omitempty"`
	Skipped int `json:"skipped,omitempty"` // already queued/running
}

// batchSceneKey is the dedupe identity for a queued scene.
func batchSceneKey(sc Scene) string {
	if sc.Slug != "" {
		return "slug:" + sc.Slug
	}
	if sc.ID != "" {
		return "id:" + sc.ID
	}
	return ""
}

// dedupeBatchScenes drops invalid scenes (no slug/id) and
// repeats within one submission, keeping first-seen order.
func dedupeBatchScenes(in []Scene) []Scene {
	seen := map[string]bool{}
	out := []Scene{}
	for _, sc := range in {
		k := batchSceneKey(sc)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		if sc.Source == "" {
			sc.Source = "tpdb"
		}
		ensureSlices(&sc)
		out = append(out, sc)
	}
	return out
}

// classifyBatchResult maps one scene's search result onto the
// item status + message recorded in the queue (same口径 as
// auto-crawl: mismatch-only is not found, cached-with-resources
// is its own bucket, errors only when nothing usable came back).
func classifyBatchResult(res resourceResult) (status string, usable int, cached bool, message string) {
	usable = usableResourceCount(res.Items)
	cached = res.Cached
	switch {
	case usable > 0 && res.Cached:
		return "cached", usable, true, "已有缓存资源，直接显示"
	case usable > 0:
		return "found", usable, false, ""
	case len(res.Items) > 0:
		return "empty", 0, cached, "只找到与本片不匹配的资源，已暗淡弱化列出"
	case len(res.Errors) > 0:
		return "error", 0, cached, strings.Join(firstN(res.Errors, 2), "；")
	default:
		return "empty", 0, cached, strings.Join(firstN(res.Notes, 1), "；")
	}
}

// ---------- batch rate limiter ----------

const (
	batchMaxKeywords    = 3               // per plugin per scene (detail search: 5)
	batchMaxDetailPages = 3               // per keyword (detail search: up to 10)
	batchBaseInterval   = 1 * time.Second // + jitter below = random 1-5s gap
	batchMaxInterval    = 60 * time.Second
	batchJitterMax      = 4 * time.Second // gap = interval + [0,4s)
	batchBasePause      = 10 * time.Minute
	batchMaxPause       = 60 * time.Minute
	batchPageCacheTTL   = 30 * time.Minute
	batchPageCacheMax   = 512
	batchSuccessDecay   = 20 // successes before interval/strikes decay
)

// batchPausedError is returned (without any network request) when
// a source is still paused after a 403/429.
type batchPausedError struct {
	Source string
	Status int
	Until  time.Time
}

func (e *batchPausedError) Error() string {
	return fmt.Sprintf("HTTP %d（%s 暂停中，%s 后再试）", e.Status, e.Source, e.Until.Format("15:04"))
}

type batchSourceState struct {
	Strikes    int   `json:"strikes"`
	PauseUntil int64 `json:"pause_until,omitempty"`
	Status     int   `json:"status,omitempty"`
}

type batchPageCacheEntry struct {
	page string
	via  string
	at   time.Time
}

// batchRateLimiter is the single gate for every batch-search page
// fetch: gate serializes requests (single-thread across plugins
// and scenes), mu guards the state so status polls never block
// behind a fetch or a pause.
type batchRateLimiter struct {
	gate      sync.Mutex
	mu        sync.Mutex
	interval  time.Duration
	lastDone  time.Time
	sources   map[string]*batchSourceState
	successes int
	cache     map[string]batchPageCacheEntry
	cacheKeys []string
	persist   bool
	loaded    bool
	now       func() time.Time
	sleep     func(time.Duration)
	jitter    func() time.Duration
}

func newBatchRateLimiter(persist bool) *batchRateLimiter {
	return &batchRateLimiter{
		interval: batchBaseInterval,
		sources:  map[string]*batchSourceState{},
		cache:    map[string]batchPageCacheEntry{},
		persist:  persist,
		now:      time.Now,
		sleep:    time.Sleep,
		jitter:   func() time.Duration { return time.Duration(rand.Int63n(int64(batchJitterMax))) },
	}
}

var batchLimiter = newBatchRateLimiter(true)

// ensureLoadedLocked restores pause/interval state after a
// restart. Caller holds mu.
func (l *batchRateLimiter) ensureLoadedLocked() {
	if l.loaded || !l.persist || pool == nil {
		return
	}
	l.loaded = true
	raw := getSettingDB("batch_rate_state")
	if raw == "" {
		return
	}
	var saved struct {
		IntervalMs int64                        `json:"interval_ms"`
		Sources    map[string]*batchSourceState `json:"sources"`
	}
	if json.Unmarshal([]byte(raw), &saved) != nil {
		return
	}
	if saved.IntervalMs > 0 {
		l.interval = time.Duration(saved.IntervalMs) * time.Millisecond
		if l.interval < batchBaseInterval {
			l.interval = batchBaseInterval
		}
		if l.interval > batchMaxInterval {
			l.interval = batchMaxInterval
		}
	}
	if saved.Sources != nil {
		l.sources = saved.Sources
	}
}

// saveLocked persists pause/interval state. Caller holds mu.
func (l *batchRateLimiter) saveLocked() {
	if !l.persist || pool == nil {
		return
	}
	b, err := json.Marshal(map[string]any{
		"interval_ms": l.interval.Milliseconds(),
		"sources":     l.sources,
	})
	if err == nil {
		setSetting("batch_rate_state", string(b))
	}
}

// snapshot reports the longest active source pause and the
// current request interval, for progress UI / worker waiting.
func (l *batchRateLimiter) snapshot() (pausedUntil int64, reason string, intervalSec int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ensureLoadedLocked()
	now := l.now().Unix()
	for name, st := range l.sources {
		if st != nil && st.PauseUntil > now && st.PauseUntil > pausedUntil {
			pausedUntil = st.PauseUntil
			reason = fmt.Sprintf("%s 返回 HTTP %d，已暂停到 %s，间隔延长到 %d 秒",
				name, st.Status, time.Unix(st.PauseUntil, 0).Format("15:04"), int(l.interval.Seconds()))
		}
	}
	return pausedUntil, reason, int(l.interval.Seconds())
}

// strikeLocked records a 403/429: pause the source (10m doubling
// to 60m, Retry-After honoured up to 2h) and double the request
// interval (cap 60s). Caller holds mu. Returns pause end.
func (l *batchRateLimiter) strikeLocked(source string, status int, retryAfter time.Duration, now time.Time) time.Time {
	st := l.sources[source]
	if st == nil {
		st = &batchSourceState{}
		l.sources[source] = st
	}
	st.Strikes++
	st.Status = status
	pause := batchBasePause << min(st.Strikes-1, 3)
	if pause > batchMaxPause {
		pause = batchMaxPause
	}
	if retryAfter > pause {
		pause = min(retryAfter, 2*time.Hour)
	}
	until := now.Add(pause)
	st.PauseUntil = until.Unix()
	l.interval = min(max(l.interval*2, batchBaseInterval*2), batchMaxInterval)
	l.successes = 0
	l.saveLocked()
	logWarn("批量搜索源站限流：%s 返回 HTTP %d，已立刻停止该源，暂停到 %s（第 %d 次），请求间隔延长到 %d 秒",
		source, status, until.Format("15:04"), st.Strikes, int(l.interval.Seconds()))
	return until
}

// successLocked decays the interval/strikes after a run of
// successful fetches, so one old block does not slow batch
// search forever. Caller holds mu.
func (l *batchRateLimiter) successLocked() {
	l.successes++
	if l.successes < batchSuccessDecay {
		return
	}
	l.successes = 0
	changed := false
	if l.interval > batchBaseInterval {
		l.interval = max(batchBaseInterval, l.interval/2)
		changed = true
	}
	for _, st := range l.sources {
		if st != nil && st.Strikes > 0 {
			st.Strikes--
			changed = true
		}
	}
	if changed {
		l.saveLocked()
	}
}

// wrap returns a pageFetcher gated by the limiter: page cache
// first (no request, no waiting), paused source refused without
// a request, otherwise one fetch at a time with the low-frequency
// gap after the previous network fetch. A connection closed
// mid-request (EOF/reset — proxy closed the idle tunnel) is
// retried on a fresh connection up to 2 times, each retry still
// waiting the random low-frequency gap, so the retry never
// becomes a burst; 403/429 are never retried here.
func (l *batchRateLimiter) wrap(source string, base pageFetcher) pageFetcher {
	base = orFetcher(base)
	return func(target string, headers map[string]string) (string, string, error) {
		l.gate.Lock()
		defer l.gate.Unlock()
		key := source + "\n" + target
		for attempt := 0; ; attempt++ {
			l.mu.Lock()
			l.ensureLoadedLocked()
			if ent, ok := l.cache[key]; ok && l.now().Sub(ent.at) < batchPageCacheTTL {
				l.mu.Unlock()
				logInfo("批量搜索页面命中内存缓存：源站 %s，页面 %s，不发请求、不占限速间隔", source, logHostPath(target))
				return ent.page, ent.via, nil
			}
			if st := l.sources[source]; st != nil && st.PauseUntil > l.now().Unix() {
				until := time.Unix(st.PauseUntil, 0)
				status := st.Status
				l.mu.Unlock()
				return "", "direct", &batchPausedError{Source: source, Status: status, Until: until}
			}
			var wait time.Duration
			if !l.lastDone.IsZero() {
				// Gap is measured from the previous fetch finishing,
				// against the limiter clock (tests drive a fake one):
				// target gap = interval + jitter (random 1-5s at base),
				// minus however long ago the previous fetch finished.
				if d := l.lastDone.Add(l.interval + l.jitter()).Sub(l.now()); d > 0 {
					wait = d
				}
			}
			l.mu.Unlock()
			if wait > 0 {
				l.sleep(wait)
			}
			page, via, err := base(target, headers)
			now := l.now()
			l.mu.Lock()
			l.lastDone = now
			if status, retryAfter, limited := rateLimitInfo(err, page); limited {
				l.strikeLocked(source, status, retryAfter, now)
				l.mu.Unlock()
				if err == nil {
					err = &httpError{Status: status, Body: page, URL: target}
				}
				return page, via, err
			}
			if err == nil {
				if _, exists := l.cache[key]; !exists {
					l.cacheKeys = append(l.cacheKeys, key)
					for len(l.cacheKeys) > batchPageCacheMax {
						delete(l.cache, l.cacheKeys[0])
						l.cacheKeys = l.cacheKeys[1:]
					}
				}
				l.cache[key] = batchPageCacheEntry{page: page, via: via, at: now}
				l.successLocked()
				l.mu.Unlock()
				if attempt > 0 {
					logInfo("批量搜索 %s 连接被中途关掉，换新连接重试成功：页面 %s，第 %d 次尝试成功", source, logHostPath(target), attempt+1)
				}
				return page, via, nil
			}
			l.successes = 0
			l.mu.Unlock()
			if isConnClosedError(err) && attempt < sourceConnRetries {
				logWarn("批量搜索 %s 连接被中途关掉：页面 %s；隔随机 1–5 秒低频间隔换新连接重试（下一次第 %d/%d 次），不连发", source, logHostPath(target), attempt+2, sourceConnRetries+1)
				outboundClient(target).CloseIdleConnections()
				continue
			}
			if isConnClosedError(err) {
				return page, via, &connClosedError{err: err, retrying: attempt}
			}
			return page, via, err
		}
	}
}

// ---------- worker ----------

var (
	batchSearchMu      sync.Mutex
	batchSearchRunning bool
	batchSearchWake    = make(chan struct{}, 1)
	// Items deferred by a 403/429 pause: skipped while paused so
	// cached scenes behind them can still complete from cache.
	batchDeferredMu  sync.Mutex
	batchDeferredIDs = map[int64]bool{}
)

func batchDeferredList() []int64 {
	batchDeferredMu.Lock()
	defer batchDeferredMu.Unlock()
	out := []int64{}
	for id := range batchDeferredIDs {
		out = append(out, id)
	}
	return out
}

func batchDeferItem(id int64) {
	batchDeferredMu.Lock()
	batchDeferredIDs[id] = true
	batchDeferredMu.Unlock()
}

func batchClearDeferred() {
	batchDeferredMu.Lock()
	batchDeferredIDs = map[int64]bool{}
	batchDeferredMu.Unlock()
}

// ensureBatchSearchWorker starts the single background worker if
// it is not already running, and nudges it to check the queue.
// Safe to call on every submit / status poll / startup.
func ensureBatchSearchWorker() {
	batchSearchMu.Lock()
	if !batchSearchRunning {
		batchSearchRunning = true
		go batchSearchWorker()
	}
	batchSearchMu.Unlock()
	select {
	case batchSearchWake <- struct{}{}:
	default:
	}
}

// startBatchSearchWorker is the startup hook: scenes left
// mid-search by a restart go back to pending, then the worker
// resumes draining whatever is queued.
func startBatchSearchWorker() {
	if pool != nil {
		_, _ = pool.Exec(context.Background(),
			`UPDATE batch_search_items SET status='pending',updated=$1 WHERE status='running'`,
			time.Now().Unix())
	}
	ensureBatchSearchWorker()
}

func batchSearchWorker() {
	for {
		pausedUntil, _, _ := batchLimiter.snapshot()
		if pausedUntil <= time.Now().Unix() {
			batchClearDeferred()
		}
		worked := batchSearchDrainOnce()
		if worked {
			continue
		}
		if pausedUntil > time.Now().Unix() {
			// Source paused by 403/429 and everything left
			// needs the network: wait out the pause (stop
			// button / new cached submissions wake us).
			waitBatchPause(pausedUntil)
			continue
		}
		// Queue empty: park until the next submit wakes us
		// (periodic re-check as a safety net).
		select {
		case <-batchSearchWake:
		case <-time.After(30 * time.Second):
		}
	}
}

// waitBatchPause sleeps until the pause ends, the queue is
// emptied by the stop button, or a new submission arrives
// (its cached scenes can complete during the pause).
func waitBatchPause(pausedUntil int64) {
	for time.Now().Unix() < pausedUntil {
		if pool != nil {
			var pending int
			if err := pool.QueryRow(context.Background(),
				`SELECT count(*) FROM batch_search_items WHERE status='pending'`).Scan(&pending); err == nil && pending == 0 {
				return
			}
		}
		select {
		case <-batchSearchWake:
			return
		case <-time.After(2 * time.Second):
		}
	}
}

// batchSearchDrainOnce claims and searches one pending scene.
// Returns false when the queue is empty (or no DB).
func batchSearchDrainOnce() bool {
	if pool == nil {
		return false
	}
	var itemID, runID int64
	var sceneJSON []byte
	err := pool.QueryRow(context.Background(), `
UPDATE batch_search_items SET status='running',updated=$1
WHERE id=(SELECT id FROM batch_search_items
          WHERE status='pending' AND NOT (id = ANY($2)) ORDER BY id LIMIT 1)
RETURNING id,run_id,scene`, time.Now().Unix(), batchDeferredList()).Scan(&itemID, &runID, &sceneJSON)
	if err != nil {
		return false // no pending row (or transient DB error; retry on wake/tick)
	}
	var sc Scene
	if json.Unmarshal(sceneJSON, &sc) != nil || batchSceneKey(sc) == "" {
		_, _ = pool.Exec(context.Background(), `
UPDATE batch_search_items SET status='error',message='场景数据损坏，已跳过',updated=$2 WHERE id=$1`,
			itemID, time.Now().Unix())
		finishBatchRunIfDone(runID)
		return true
	}
	ensureSlices(&sc)
	pausedUntil, pauseReason, _ := batchLimiter.snapshot()
	if pausedUntil > time.Now().Unix() {
		// Paused by 403/429: only cache may complete scenes
		// now — no source requests until the pause ends.
		if cachedRes, ok := lookupCachedResources(sc, deriveCodes(sc), listPlugins(true), false, true, true); ok {
			status, usable, cached, message := classifyBatchResult(cachedRes)
			_, _ = pool.Exec(context.Background(), `
UPDATE batch_search_items SET status=$2,resources=$3,cached=$4,message=$5,updated=$6 WHERE id=$1`,
				itemID, status, usable, cached, truncate(message, 300), time.Now().Unix())
			logInfo("%s（源站暂停期间直接完成）", batchItemLogLine(sc, status, cachedRes, message))
			finishBatchRunIfDone(runID)
			return true
		}
		batchDeferItem(itemID)
		_, _ = pool.Exec(context.Background(), `
UPDATE batch_search_items SET status='pending',message=$2,updated=$3 WHERE id=$1`,
			itemID, truncate("源站限流暂停中，稍后自动继续："+pauseReason, 300), time.Now().Unix())
		return true
	}
	res := fetchResourcesBatch(sc)
	if res.RateLimited {
		// 403/429: defer the whole scene back to pending; it
		// resumes after the pause with the longer interval.
		// Not marked empty/error, result not cached as final.
		batchDeferItem(itemID)
		until := res.PauseUntil
		if until == 0 {
			until, _, _ = batchLimiter.snapshot()
		}
		msg := res.PauseReason
		if msg == "" {
			msg = "源站返回 403/429，已立刻停止并延长间隔"
		}
		_, _ = pool.Exec(context.Background(), `
UPDATE batch_search_items SET status='pending',message=$2,updated=$3 WHERE id=$1`,
			itemID, truncate(fmt.Sprintf("%s；本部已延后，%s 后自动继续", msg,
				time.Unix(until, 0).Format("15:04")), 300), time.Now().Unix())
		logWarn("后台批量搜索 %s遇源站限流，本部延后到 %s 后继续", sceneLogLabel(sc), time.Unix(until, 0).Format("15:04"))
		return true
	}
	status, usable, cached, message := classifyBatchResult(res)
	_, _ = pool.Exec(context.Background(), `
UPDATE batch_search_items SET status=$2,resources=$3,cached=$4,message=$5,updated=$6 WHERE id=$1`,
		itemID, status, usable, cached, truncate(message, 300), time.Now().Unix())
	if status == "error" || len(res.Errors) > 0 {
		logWarn("%s", batchItemLogLine(sc, status, res, message))
	} else {
		logInfo("%s", batchItemLogLine(sc, status, res, message))
	}
	finishBatchRunIfDone(runID)
	return true
}

// batchItemLogLine is the ONE log line per finished batch scene
// (auto-crawl uses sceneResultLogLine with its own prefix): the
// resource-search summary and the unpack-queue line are folded
// into it, so a 191-scene batch writes 191 lines, not 191x3, and
// early task/rate-limit/failure lines survive in the ring.
// Detail kept in full: 片商 日期《片名》, 共/匹配/不匹配, which
// site matched how many, 已排队解包几条, and every failure reason.
func batchItemLogLine(sc Scene, status string, res resourceResult, message string) string {
	return sceneResultLogLine("后台批量搜索", sc, status, res, message)
}

func sceneResultLogLine(prefix string, sc Scene, status string, res resourceResult, message string) string {
	label := sceneLogLabel(sc)
	total := len(res.Items)
	usable := usableResourceCount(res.Items)
	counts := fmt.Sprintf("共 %d 条，匹配 %d 条", total, usable)
	if bySrc := matchedBySourceLine(res.Items); bySrc != "" {
		counts += "（" + bySrc + "）"
	}
	counts += fmt.Sprintf("，不匹配 %d 条", total-usable)
	if total > 0 {
		counts += fmt.Sprintf("，已排队解包 %d 条", res.UnpackQueued)
	}
	var line string
	switch status {
	case "found":
		line = fmt.Sprintf("%s %s完成：%s", prefix, label, counts)
	case "cached", "skipped":
		line = fmt.Sprintf("%s %s已有缓存：%s，不重新搜索", prefix, label, counts)
		if res.CachedAt > 0 {
			line += fmt.Sprintf("；缓存于 %s，已解包 %d 条，后台解包中 %d 条，解包失败 %d 条",
				time.Unix(res.CachedAt, 0).Format("2006-01-02 15:04"), res.Unpacked, res.UnpackPending, res.UnpackFailed)
		}
	case "empty":
		line = fmt.Sprintf("%s %s没找到匹配资源：%s", prefix, label, counts)
	case "stopped":
		line = fmt.Sprintf("%s %s已停止：%s", prefix, label, counts)
	default: // error
		line = fmt.Sprintf("%s %s搜索失败：%s", prefix, label, counts)
	}
	// Failure reasons and notes in full (the old separate
	// resource-search summary printed them; folding must not
	// drop any). message only fills in when there is nothing
	// more specific (e.g. mismatch-only explanation).
	extra := append(append([]string{}, res.Errors...), res.Notes...)
	if len(extra) > 0 {
		line += "；" + strings.Join(extra, "；")
	} else if message != "" && status != "found" && status != "cached" && status != "skipped" {
		line += "；" + message
	}
	return line
}

// finishBatchRunIfDone closes a run once no pending/running
// items remain (done, or stopped when items were cancelled).
func finishBatchRunIfDone(runID int64) {
	if pool == nil || runID == 0 {
		return
	}
	var left, cancelled int
	err := pool.QueryRow(context.Background(), `
SELECT count(*) FILTER (WHERE status IN ('pending','running')),
       count(*) FILTER (WHERE status='cancelled')
FROM batch_search_items WHERE run_id=$1`, runID).Scan(&left, &cancelled)
	if err != nil || left > 0 {
		return
	}
	status := "done"
	if cancelled > 0 {
		status = "stopped"
	}
	tag, _ := pool.Exec(context.Background(), `
UPDATE batch_search_runs SET status=$2,finished=$3 WHERE id=$1 AND status='running'`,
		runID, status, time.Now().Unix())
	if tag.RowsAffected() > 0 {
		st := batchSearchRunStatus(runID)
		logInfo("后台批量搜索任务结束：共 %d 部，已处理 %d 部；找到资源 %d 部共 %d 条（其中已有缓存 %d 部），没找到 %d 部，失败 %d 部，取消 %d 部；结果已永久缓存到 NAS", st.Total, st.Processed, st.FoundScenes, st.FoundResources, st.Cached, st.Empty, st.Errors, cancelled)
	}
}

// ---------- submit / status / stop ----------

// submitBatchSearch queues the selection on the NAS. Scenes
// already pending/running (from an earlier submit) are skipped
// instead of duplicated; the rest form one new run behind them.
func submitBatchSearch(items []Scene) (batchSearchStatus, error) {
	scenes := dedupeBatchScenes(items)
	if len(scenes) == 0 {
		return batchSearchStatus{}, fmt.Errorf("先勾选影片（可跨页勾选、点「全选本页」选整页，或只勾几部）")
	}
	if len(scenes) > batchSearchMaxItems {
		return batchSearchStatus{}, fmt.Errorf("一次最多后台搜索 %d 部，这次选了 %d 部，请分批提交", batchSearchMaxItems, len(scenes))
	}
	if pool == nil {
		return batchSearchStatus{}, fmt.Errorf("数据库未连接，无法提交后台搜索")
	}
	// Which of these are already in the queue?
	keys := make([]string, len(scenes))
	for i, sc := range scenes {
		keys[i] = batchSceneKey(sc)
	}
	queued := map[string]bool{}
	rows, err := pool.Query(context.Background(), `
SELECT DISTINCT scene_key FROM batch_search_items
WHERE status IN ('pending','running') AND scene_key = ANY($1)`, keys)
	if err == nil {
		for rows.Next() {
			var k string
			if rows.Scan(&k) == nil {
				queued[k] = true
			}
		}
		rows.Close()
	}
	fresh := []Scene{}
	for _, sc := range scenes {
		if !queued[batchSceneKey(sc)] {
			fresh = append(fresh, sc)
		}
	}
	skipped := len(scenes) - len(fresh)
	if len(fresh) == 0 {
		st := batchSearchLatestStatus()
		st.Queued, st.Skipped = 0, skipped
		return st, nil
	}
	now := time.Now().Unix()
	var runID int64
	if err := pool.QueryRow(context.Background(), `
INSERT INTO batch_search_runs(created,status,total) VALUES($1,'running',$2) RETURNING id`,
		now, len(fresh)).Scan(&runID); err != nil {
		return batchSearchStatus{}, err
	}
	for _, sc := range fresh {
		b, _ := json.Marshal(sc)
		_, _ = pool.Exec(context.Background(), `
INSERT INTO batch_search_items(run_id,scene_key,scene,status,created,updated)
VALUES($1,$2,$3,'pending',$4,$4) ON CONFLICT(run_id,scene_key) DO NOTHING`,
			runID, batchSceneKey(sc), b, now)
	}
	pluginNames := []string{}
	for _, p := range listPlugins(true) {
		pluginNames = append(pluginNames, p.Name)
	}
	logInfo("后台批量搜索已提交：选中 %d 部，新排队 %d 部，%d 部已在队列中跳过；用插件 %s，单线程、每请求随机间隔 1–5 秒，切换页面/锁屏都不停，走 NAS 流量", len(scenes), len(fresh), skipped, strings.Join(pluginNames, "、"))
	ensureBatchSearchWorker()
	st := batchSearchRunStatus(runID)
	st.Queued, st.Skipped = len(fresh), skipped
	return st, nil
}

// batchSearchRunStatus aggregates one run from its items, so
// progress can never drift from the persisted queue.
func batchSearchRunStatus(runID int64) batchSearchStatus {
	st := batchSearchStatus{Status: "idle"}
	if pool == nil || runID == 0 {
		return st
	}
	var created, finished int64
	var status, message string
	err := pool.QueryRow(context.Background(), `
SELECT created,finished,status,message FROM batch_search_runs WHERE id=$1`, runID).
		Scan(&created, &finished, &status, &message)
	if err != nil {
		return st
	}
	st.RunID, st.Created, st.Finished, st.Message = runID, created, finished, message
	rows, qerr := pool.Query(context.Background(), `
SELECT status,resources,cached,scene->>'title',scene->>'site'
FROM batch_search_items WHERE run_id=$1 ORDER BY id`, runID)
	if qerr == nil {
		for rows.Next() {
			var itemStatus, title, site string
			var resources int
			var cached bool
			if rows.Scan(&itemStatus, &resources, &cached, &title, &site) != nil {
				continue
			}
			st.Total++
			switch itemStatus {
			case "pending":
				st.Pending++
			case "running":
				st.Pending++
				st.Current = strings.TrimSpace(site + " " + title)
			case "found":
				st.Processed++
				st.FoundScenes++
				st.FoundResources += resources
			case "cached":
				st.Processed++
				st.Cached++
				st.FoundScenes++
				st.FoundResources += resources
			case "empty":
				st.Processed++
				st.Empty++
			case "error":
				st.Processed++
				st.Errors++
			case "cancelled":
				st.Processed++
			}
		}
		rows.Close()
	}
	st.Running = st.Pending > 0
	if st.Running {
		st.PausedUntil, st.PauseReason, st.IntervalSec = batchLimiter.snapshot()
		if st.PausedUntil <= time.Now().Unix() {
			st.PausedUntil, st.PauseReason = 0, ""
		}
	}
	if st.Running {
		st.Status = "running"
	} else if status == "stopped" {
		st.Status = "stopped"
	} else {
		st.Status = "done"
	}
	return st
}

// batchSearchLatestStatus reports the newest run (running or
// just finished), so returning to the page — or unlocking the
// phone — shows live progress or the final summary.
func batchSearchLatestStatus() batchSearchStatus {
	if pool == nil {
		return batchSearchStatus{Status: "idle"}
	}
	var runID int64
	err := pool.QueryRow(context.Background(),
		`SELECT id FROM batch_search_runs ORDER BY id DESC LIMIT 1`).Scan(&runID)
	if err != nil {
		return batchSearchStatus{Status: "idle"}
	}
	st := batchSearchRunStatus(runID)
	if st.Running {
		ensureBatchSearchWorker() // safety net: never leave a queue unworked
	}
	return st
}

// stopBatchSearch cancels everything still pending (the scene
// currently searching finishes, nothing new starts). Only an
// explicit tap does this — page switches and lock screen don't.
func stopBatchSearch() batchSearchStatus {
	if pool == nil {
		return batchSearchStatus{Status: "idle"}
	}
	tag, _ := pool.Exec(context.Background(), `
UPDATE batch_search_items SET status='cancelled',message='已手动停止',updated=$1
WHERE status='pending'`, time.Now().Unix())
	cancelledNow := tag.RowsAffected()
	rows, err := pool.Query(context.Background(),
		`SELECT DISTINCT run_id FROM batch_search_items WHERE status='cancelled'`)
	if err == nil {
		var runIDs []int64
		for rows.Next() {
			var id int64
			if rows.Scan(&id) == nil {
				runIDs = append(runIDs, id)
			}
		}
		rows.Close()
		for _, id := range runIDs {
			finishBatchRunIfDone(id)
		}
	}
	logInfo("后台批量搜索已手动停止：取消还没开始的 %d 部，正在搜的这一部搜完后停；已经找到并缓存的资源不丢", cancelledNow)
	return batchSearchLatestStatus()
}

func handleBatchSearch(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == "POST" && r.URL.Path == "/api/resources/batch-search":
		var d struct {
			Items []Scene `json:"items"`
		}
		if err := decodeBodyJSON(r, &d, 16<<20); err != nil {
			sendErr(w, err)
			return
		}
		st, err := submitBatchSearch(d.Items)
		if err != nil {
			sendErr(w, err)
			return
		}
		sendJSON(w, 200, st)
	case r.Method == "POST" && r.URL.Path == "/api/resources/batch-search/stop":
		sendJSON(w, 200, stopBatchSearch())
	case r.Method == "GET" && r.URL.Path == "/api/resources/batch-search":
		sendJSON(w, 200, batchSearchLatestStatus())
	default:
		sendErr(w, fmt.Errorf("不支持的请求"))
	}
}
