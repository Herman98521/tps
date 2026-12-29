package main

// Background auto-crawl (2026-12-29): walk TPDB scenes from newest
// to oldest and fetch resources for each, so the cache fills up
// without opening every detail page by hand.
//
//   - Manual switch: start/stop from settings （自动获取资源）;
//     stopping takes effect between scenes (an in-flight search
//     finishes, nothing new starts).
//   - Only enabled uploaded plugins are searched — TPS has no
//     built-in sources and this adds none. Anti-risk limits are
//     per plugin: threads (concurrent scenes for that source) and
//     cooldown (each thread rests that long between scenes), plus
//     exponential backoff after failures. Defaults are conservative
//     (JavDB 1 thread / 2min, SkrBT 1 / 3min, AvGood 2 / 1min,
//     others 1 / 1min); no setting can guarantee an IP is never
//     rate-limited — slower is safer.
//   - Scenes that already have cached resources are skipped
//     (existing rule: never auto re-search); empty results are
//     searched. Progress + per-scene history persist in Postgres
//     (crawl_runs / crawl_items) and survive restarts.

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

const crawlDDL = `
CREATE TABLE IF NOT EXISTS crawl_source_settings(plugin_name TEXT PRIMARY KEY, threads INT NOT NULL DEFAULT 1, cooldown_sec INT NOT NULL DEFAULT 60, updated BIGINT NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS crawl_runs(id BIGSERIAL PRIMARY KEY, started BIGINT NOT NULL, finished BIGINT NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'running', start_page INT NOT NULL DEFAULT 1, total_scenes INT NOT NULL DEFAULT 0, processed INT NOT NULL DEFAULT 0, found_scenes INT NOT NULL DEFAULT 0, found_resources INT NOT NULL DEFAULT 0, empty INT NOT NULL DEFAULT 0, skipped INT NOT NULL DEFAULT 0, errors INT NOT NULL DEFAULT 0, message TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS crawl_items(id BIGSERIAL PRIMARY KEY, run_id BIGINT NOT NULL, scene_slug TEXT NOT NULL DEFAULT '', scene_title TEXT NOT NULL DEFAULT '', scene_site TEXT NOT NULL DEFAULT '', scene_date TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT '', resources INT NOT NULL DEFAULT 0, message TEXT NOT NULL DEFAULT '', created BIGINT NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS crawl_items_run_idx ON crawl_items(run_id,id DESC);`

// ---------- per-source limits ----------

type crawlSourceSetting struct {
	Name        string `json:"name"`
	Enabled     bool   `json:"enabled"`
	Threads     int    `json:"threads"`
	CooldownSec int    `json:"cooldown_sec"`
}

// defaultCrawlSetting: conservative starting points. These lower
// the chance of rate-limiting; they cannot promise no ban.
func defaultCrawlSetting(name string) (threads, cooldownSec int) {
	n := strings.ToLower(name)
	switch {
	case strings.Contains(n, "javdb"):
		return 1, 120 // JavDB: single thread, 2min rest between scenes
	case strings.Contains(n, "skrbt"):
		return 1, 180
	case strings.Contains(n, "avgood"):
		return 2, 60
	default:
		return 1, 60
	}
}

func clampCrawlSetting(s crawlSourceSetting) crawlSourceSetting {
	if s.Threads < 1 {
		s.Threads = 1
	}
	if s.Threads > 8 {
		s.Threads = 8
	}
	if s.CooldownSec < 0 {
		s.CooldownSec = 0
	}
	if s.CooldownSec > 24*3600 {
		s.CooldownSec = 24 * 3600
	}
	return s
}

// loadCrawlSettings returns one setting per uploaded plugin
// (enabled or not, so the UI can show all), DB values over defaults.
func loadCrawlSettings() []crawlSourceSetting {
	plugins := listPlugins(false)
	saved := map[string]crawlSourceSetting{}
	if pool != nil {
		rows, err := pool.Query(context.Background(),
			`SELECT plugin_name,threads,cooldown_sec FROM crawl_source_settings`)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var s crawlSourceSetting
				if rows.Scan(&s.Name, &s.Threads, &s.CooldownSec) == nil {
					saved[s.Name] = s
				}
			}
		}
	}
	out := []crawlSourceSetting{}
	for _, p := range plugins {
		th, cd := defaultCrawlSetting(p.Name)
		s := crawlSourceSetting{Name: p.Name, Enabled: p.Enabled, Threads: th, CooldownSec: cd}
		if v, ok := saved[p.Name]; ok {
			s.Threads, s.CooldownSec = v.Threads, v.CooldownSec
		}
		out = append(out, clampCrawlSetting(s))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

func saveCrawlSettings(list []crawlSourceSetting) error {
	if pool == nil {
		return fmt.Errorf("数据库未连接")
	}
	for _, s := range list {
		s = clampCrawlSetting(s)
		if strings.TrimSpace(s.Name) == "" {
			continue
		}
		if _, err := pool.Exec(context.Background(), `
INSERT INTO crawl_source_settings(plugin_name,threads,cooldown_sec,updated) VALUES($1,$2,$3,$4)
ON CONFLICT(plugin_name) DO UPDATE SET threads=excluded.threads,cooldown_sec=excluded.cooldown_sec,updated=excluded.updated`,
			s.Name, s.Threads, s.CooldownSec, time.Now().Unix()); err != nil {
			return err
		}
	}
	return nil
}

// sourceLimiter enforces per-plugin threads + cooldown + failure
// backoff during a crawl run. Each thread slot carries its own
// "ready at" time: after a scene finishes, that slot rests for the
// cooldown (longer after failures) before the next scene.
type sourceLimiter struct {
	settings map[string]crawlSourceSetting
	slots    map[string]chan time.Time
	mu       sync.Mutex
	fails    map[string]int
}

func newSourceLimiter(settings []crawlSourceSetting) *sourceLimiter {
	l := &sourceLimiter{
		settings: map[string]crawlSourceSetting{},
		slots:    map[string]chan time.Time{},
		fails:    map[string]int{},
	}
	for _, s := range settings {
		s = clampCrawlSetting(s)
		l.settings[s.Name] = s
		ch := make(chan time.Time, s.Threads)
		for i := 0; i < s.Threads; i++ {
			ch <- time.Time{}
		}
		l.slots[s.Name] = ch
	}
	return l
}

// backoffCooldown: rest after one scene. Success = plain cooldown;
// failure = max(cooldown,30s) doubled per consecutive failure,
// capped at 30 minutes.
func backoffCooldown(cooldownSec, failStreak int) time.Duration {
	base := time.Duration(cooldownSec) * time.Second
	if failStreak <= 0 {
		return base
	}
	if base < 30*time.Second {
		base = 30 * time.Second
	}
	d := base << min(failStreak, 5)
	if d > 30*time.Minute {
		d = 30 * time.Minute
	}
	return d
}

// acquire waits for a free slot for this source and for its
// cooldown to pass. The returned release must be called with
// failed=true when the source errored/blocked.
func (l *sourceLimiter) acquire(ctx context.Context, name string) (func(bool), error) {
	ch, ok := l.slots[name]
	if !ok {
		return func(bool) {}, nil // unknown source: no limit recorded
	}
	var ready time.Time
	select {
	case ready = <-ch:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if wait := time.Until(ready); wait > 0 {
		t := time.NewTimer(wait)
		select {
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			ch <- ready // give the slot back untouched
			return nil, ctx.Err()
		}
	}
	setting := l.settings[name]
	return func(failed bool) {
		l.mu.Lock()
		if failed {
			l.fails[name]++
		} else {
			l.fails[name] = 0
		}
		streak := l.fails[name]
		l.mu.Unlock()
		ch <- time.Now().Add(backoffCooldown(setting.CooldownSec, streak))
	}, nil
}

// ---------- crawl state / progress ----------

type crawlProgress struct {
	Running        bool   `json:"running"`
	Stopping       bool   `json:"stopping"`
	RunID          int64  `json:"run_id,omitempty"`
	Started        int64  `json:"started,omitempty"`
	Page           int    `json:"page"`
	TotalPages     int    `json:"total_pages"`
	TotalScenes    int    `json:"total_scenes"`
	Processed      int    `json:"processed"`
	FoundScenes    int    `json:"found_scenes"`
	FoundResources int    `json:"found_resources"`
	Empty          int    `json:"empty"`
	Skipped        int    `json:"skipped"`
	Errors         int    `json:"errors"`
	Current        string `json:"current,omitempty"`
	Message        string `json:"message,omitempty"`
}

var crawlMu sync.Mutex
var crawlState crawlProgress
var crawlCancel context.CancelFunc

func crawlSnapshot() crawlProgress {
	crawlMu.Lock()
	defer crawlMu.Unlock()
	return crawlState
}

func crawlUpdate(fn func(*crawlProgress)) {
	crawlMu.Lock()
	fn(&crawlState)
	crawlMu.Unlock()
}

// startCrawl begins a run from startPage (1 = newest) to the last
// page. Only one run at a time.
func startCrawl(startPage int) (crawlProgress, error) {
	if startPage < 1 {
		startPage = 1
	}
	plugins := listPlugins(true)
	if len(plugins) == 0 {
		return crawlSnapshot(), fmt.Errorf("没有启用的插件：自动获取只用已启用插件搜索，请先在设置 → 插件上传并启用")
	}
	crawlMu.Lock()
	if crawlState.Running {
		st := crawlState
		crawlMu.Unlock()
		return st, fmt.Errorf("自动获取正在运行，先停止再重新开始")
	}
	ctx, cancel := context.WithCancel(context.Background())
	crawlCancel = cancel
	crawlState = crawlProgress{Running: true, Started: time.Now().Unix(),
		Page: startPage, Message: "启动中…"}
	crawlMu.Unlock()

	var runID int64
	if pool != nil {
		err := pool.QueryRow(context.Background(),
			`INSERT INTO crawl_runs(started,status,start_page) VALUES($1,'running',$2) RETURNING id`,
			time.Now().Unix(), startPage).Scan(&runID)
		if err != nil {
			cancel()
			crawlUpdate(func(s *crawlProgress) { s.Running = false; s.Message = err.Error() })
			return crawlSnapshot(), err
		}
	}
	crawlUpdate(func(s *crawlProgress) { s.RunID = runID })
	settings := loadCrawlSettings()
	go runCrawl(ctx, runID, startPage, settings)
	logInfo("自动获取资源已启动: run=%d start_page=%d sources=%d", runID, startPage, len(plugins))
	return crawlSnapshot(), nil
}

func stopCrawl() crawlProgress {
	crawlMu.Lock()
	if crawlState.Running && crawlCancel != nil {
		crawlState.Stopping = true
		crawlState.Message = "正在停止（当前场景搜完后停）…"
		crawlCancel()
	}
	st := crawlState
	crawlMu.Unlock()
	return st
}

func finishCrawl(runID int64, status, message string) {
	st := crawlSnapshot()
	if pool != nil && runID > 0 {
		_, _ = pool.Exec(context.Background(), `
UPDATE crawl_runs SET finished=$2,status=$3,total_scenes=$4,processed=$5,found_scenes=$6,
 found_resources=$7,empty=$8,skipped=$9,errors=$10,message=$11 WHERE id=$1`,
			runID, time.Now().Unix(), status, st.TotalScenes, st.Processed, st.FoundScenes,
			st.FoundResources, st.Empty, st.Skipped, st.Errors, message)
	}
	crawlUpdate(func(s *crawlProgress) {
		s.Running = false
		s.Stopping = false
		s.Current = ""
		s.Message = message
	})
	logInfo("自动获取资源结束: run=%d status=%s processed=%d found=%d empty=%d skipped=%d errors=%d %s",
		runID, status, st.Processed, st.FoundScenes, st.Empty, st.Skipped, st.Errors, message)
}

func recordCrawlItem(runID int64, sc Scene, status string, resources int, message string) {
	if pool == nil || runID == 0 {
		return
	}
	_, _ = pool.Exec(context.Background(), `
INSERT INTO crawl_items(run_id,scene_slug,scene_title,scene_site,scene_date,status,resources,message,created)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
		runID, firstNonEmpty(sc.Slug, sc.ID), sc.Title, sc.Site, sc.Date,
		status, resources, truncate(message, 300), time.Now().Unix())
}

// runCrawl pages newest -> oldest (recently_created), feeding
// scenes to a worker pool sized by the largest per-source thread
// count; the limiter enforces each source's own threads/cooldown.
func runCrawl(ctx context.Context, runID int64, startPage int, settings []crawlSourceSetting) {
	limiter := newSourceLimiter(settings)
	workers := 1
	for _, s := range settings {
		if s.Enabled && s.Threads > workers {
			workers = s.Threads
		}
	}
	if workers > 8 {
		workers = 8
	}
	status, message := "done", "已爬到最后一个场景"
pageLoop:
	for page := startPage; ; page++ {
		if ctx.Err() != nil {
			status, message = "stopped", "已手动停止"
			break
		}
		items, lastPage, total, warning, err := tpdbScenes(
			Filters{Sort: "recently_created"}, page, 25, false)
		if err != nil {
			status, message = "error", "拉取场景列表失败: "+err.Error()
			break
		}
		crawlUpdate(func(s *crawlProgress) {
			s.Page = page
			s.TotalPages = lastPage
			s.TotalScenes = total
			if warning != "" {
				s.Message = warning
			}
		})
		if len(items) == 0 {
			break
		}
		jobs := make(chan Scene)
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for sc := range jobs {
					crawlOneScene(ctx, runID, sc, limiter)
				}
			}()
		}
	feed:
		for _, sc := range items {
			select {
			case jobs <- sc:
			case <-ctx.Done():
				break feed
			}
		}
		close(jobs)
		wg.Wait()
		if ctx.Err() != nil {
			status, message = "stopped", "已手动停止"
			break pageLoop
		}
		if page >= lastPage {
			break
		}
	}
	finishCrawl(runID, status, message)
}

// crawlOneScene searches one scene under the limiter. Scenes with
// cached resources are skipped without touching any source.
func crawlOneScene(ctx context.Context, runID int64, sc Scene, limiter *sourceLimiter) {
	if ctx.Err() != nil {
		return
	}
	crawlUpdate(func(s *crawlProgress) {
		s.Current = strings.TrimSpace(sc.Site + " " + sc.Title)
	})
	res := fetchResourcesLimited(ctx, sc, limiter)
	st := "empty"
	msg := strings.Join(firstN(res.Errors, 2), "；")
	switch {
	case res.Cached && len(res.Items) > 0:
		st = "skipped"
		msg = "已有缓存资源，跳过"
	case len(res.Items) > 0:
		st = "found"
	case len(res.Errors) > 0:
		st = "error"
	}
	if ctx.Err() != nil && st == "error" {
		st = "stopped"
	}
	recordCrawlItem(runID, sc, st, len(res.Items), msg)
	crawlUpdate(func(s *crawlProgress) {
		s.Processed++
		switch st {
		case "found":
			s.FoundScenes++
			s.FoundResources += len(res.Items)
		case "skipped":
			s.Skipped++
		case "error":
			s.Errors++
		case "empty":
			s.Empty++
		}
	})
}

// ---------- history ----------

type crawlRunRow struct {
	ID             int64  `json:"id"`
	Started        int64  `json:"started"`
	Finished       int64  `json:"finished"`
	Status         string `json:"status"`
	StartPage      int    `json:"start_page"`
	TotalScenes    int    `json:"total_scenes"`
	Processed      int    `json:"processed"`
	FoundScenes    int    `json:"found_scenes"`
	FoundResources int    `json:"found_resources"`
	Empty          int    `json:"empty"`
	Skipped        int    `json:"skipped"`
	Errors         int    `json:"errors"`
	Message        string `json:"message"`
}

type crawlItemRow struct {
	ID         int64  `json:"id"`
	RunID      int64  `json:"run_id"`
	SceneSlug  string `json:"scene_slug"`
	SceneTitle string `json:"scene_title"`
	SceneSite  string `json:"scene_site"`
	SceneDate  string `json:"scene_date"`
	Status     string `json:"status"`
	Resources  int    `json:"resources"`
	Message    string `json:"message"`
	Created    int64  `json:"created"`
}

func crawlHistory() map[string]any {
	runs := []crawlRunRow{}
	items := []crawlItemRow{}
	if pool != nil {
		if rows, err := pool.Query(context.Background(), `
SELECT id,started,finished,status,start_page,total_scenes,processed,found_scenes,
 found_resources,empty,skipped,errors,message FROM crawl_runs ORDER BY id DESC LIMIT 20`); err == nil {
			for rows.Next() {
				var r crawlRunRow
				if rows.Scan(&r.ID, &r.Started, &r.Finished, &r.Status, &r.StartPage,
					&r.TotalScenes, &r.Processed, &r.FoundScenes, &r.FoundResources,
					&r.Empty, &r.Skipped, &r.Errors, &r.Message) == nil {
					runs = append(runs, r)
				}
			}
			rows.Close()
		}
		if rows, err := pool.Query(context.Background(), `
SELECT id,run_id,scene_slug,scene_title,scene_site,scene_date,status,resources,message,created
FROM crawl_items ORDER BY id DESC LIMIT 100`); err == nil {
			for rows.Next() {
				var it crawlItemRow
				if rows.Scan(&it.ID, &it.RunID, &it.SceneSlug, &it.SceneTitle, &it.SceneSite,
					&it.SceneDate, &it.Status, &it.Resources, &it.Message, &it.Created) == nil {
					items = append(items, it)
				}
			}
			rows.Close()
		}
	}
	return map[string]any{"runs": runs, "items": items}
}

// crawlHandler serves /api/crawl/* (behind APP_PASSWORD session).
func crawlHandler(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/api/crawl/status" && r.Method == "GET":
		sendJSON(w, 200, map[string]any{
			"progress": crawlSnapshot(),
			"settings": loadCrawlSettings(),
		})
	case r.URL.Path == "/api/crawl/history" && r.Method == "GET":
		sendJSON(w, 200, crawlHistory())
	case r.URL.Path == "/api/crawl/start" && r.Method == "POST":
		var d struct {
			StartPage int `json:"start_page"`
		}
		_ = bodyJSON(r, &d)
		st, err := startCrawl(d.StartPage)
		if err != nil {
			sendJSON(w, 400, map[string]any{"error": err.Error(), "progress": st})
			return
		}
		sendJSON(w, 200, map[string]any{"ok": true, "progress": st})
	case r.URL.Path == "/api/crawl/stop" && r.Method == "POST":
		sendJSON(w, 200, map[string]any{"ok": true, "progress": stopCrawl()})
	case r.URL.Path == "/api/crawl/settings" && r.Method == "POST":
		var d struct {
			Settings []crawlSourceSetting `json:"settings"`
		}
		if err := bodyJSON(r, &d); err != nil {
			sendErr(w, err)
			return
		}
		if err := saveCrawlSettings(d.Settings); err != nil {
			sendErr(w, err)
			return
		}
		sendJSON(w, 200, map[string]any{"ok": true, "settings": loadCrawlSettings()})
	default:
		sendJSON(w, 404, map[string]any{"error": "not found"})
	}
}
