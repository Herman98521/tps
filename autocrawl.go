package main

// Background auto-crawl (2026-12-29): walk TPDB scenes from newest
// to oldest and fetch resources for each, so the cache fills up
// without opening every detail page by hand.
//
//   - Manual switch: start/stop from settings （自动获取资源）;
//     stopping takes effect between scenes (an in-flight search
//     finishes, nothing new starts).
//   - Each source has its own auto-crawl switch here, independent
//     of the plugin's enabled flag: crawl-enabled here searches
//     even if the plugin is off (detail-page search still respects
//     the plugin switch), crawl-disabled here never crawls even
//     if the plugin is on. Unset defaults to the plugin flag, so
//     existing setups keep their behavior until toggled here.
//     TPS has no built-in sources and this adds none. Anti-risk
//     limits are
//     per plugin: threads (concurrent scenes for that source) and
//     cooldown (each thread rests that long between scenes), plus
//     exponential backoff after failures. Defaults are conservative
//     (JavDB 1 thread / 2min, SkrBT 1 / 3min, AvGood 2 / 1min,
//     others 1 / 1min); no setting can guarantee an IP is never
//     rate-limited — slower is safer.
//   - Anti-miss: NOT page-offset paging over the whole list
//     (new scenes inserted at the head shift every offset, and
//     TPDB caps list totals). Instead partition by release
//     date, one day at a time newest -> oldest (exact
//     date=day query per day). Each day partition is
//     re-scanned until a full pass finds no new scene, and
//     every processed scene is recorded in crawl_seen and
//     deduped by slug/id within the run, so insertions during
//     the run only cause duplicates (skipped), never a scene
//     pushed past the cursor. Scenes added after the run
//     starts with a newer release date than the start cursor
//     are picked up by incremental catch-up: every run first
//     re-sweeps the most recent N days (new films land there),
//     then resumes the day-by-day backfill from the saved
//     cursor (crawl_state, survives restarts/stops). The run
//     never stops on its own in rounds: while backfilling it
//     returns to sweep recent days every 30 backfill days, and
//     once the oldest day is done it keeps sweeping recent
//     days every 30 minutes for new films, until manually
//     stopped (or an error).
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
CREATE TABLE IF NOT EXISTS crawl_source_settings(plugin_name TEXT PRIMARY KEY, threads INT NOT NULL DEFAULT 1, cooldown_sec INT NOT NULL DEFAULT 60, enabled BOOLEAN, updated BIGINT NOT NULL DEFAULT 0);
ALTER TABLE crawl_source_settings ADD COLUMN IF NOT EXISTS enabled BOOLEAN;
CREATE TABLE IF NOT EXISTS crawl_runs(id BIGSERIAL PRIMARY KEY, started BIGINT NOT NULL, finished BIGINT NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'running', start_page INT NOT NULL DEFAULT 1, total_scenes INT NOT NULL DEFAULT 0, processed INT NOT NULL DEFAULT 0, found_scenes INT NOT NULL DEFAULT 0, found_resources INT NOT NULL DEFAULT 0, empty INT NOT NULL DEFAULT 0, skipped INT NOT NULL DEFAULT 0, errors INT NOT NULL DEFAULT 0, message TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS crawl_items(id BIGSERIAL PRIMARY KEY, run_id BIGINT NOT NULL, scene_slug TEXT NOT NULL DEFAULT '', scene_title TEXT NOT NULL DEFAULT '', scene_site TEXT NOT NULL DEFAULT '', scene_date TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT '', resources INT NOT NULL DEFAULT 0, message TEXT NOT NULL DEFAULT '', created BIGINT NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS crawl_items_run_idx ON crawl_items(run_id,id DESC);
ALTER TABLE crawl_runs ADD COLUMN IF NOT EXISTS start_date TEXT NOT NULL DEFAULT '';
ALTER TABLE crawl_runs ADD COLUMN IF NOT EXISTS cursor_date TEXT NOT NULL DEFAULT '';
CREATE TABLE IF NOT EXISTS crawl_state(key TEXT PRIMARY KEY, value TEXT NOT NULL DEFAULT '', updated BIGINT NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS crawl_seen(scene_key TEXT PRIMARY KEY, scene_slug TEXT NOT NULL DEFAULT '', scene_date TEXT NOT NULL DEFAULT '', last_run BIGINT NOT NULL DEFAULT 0, last_status TEXT NOT NULL DEFAULT '', updated BIGINT NOT NULL DEFAULT 0);`

// ---------- per-source limits ----------

type crawlSourceSetting struct {
	Name string `json:"name"`
	// Enabled is the effective auto-crawl switch for this source
	// (independent of the plugin's own enabled flag).
	Enabled bool `json:"enabled"`
	// PluginEnabled is the plugin-page switch, shown for reference;
	// it only decides detail-page search and the unset default.
	PluginEnabled bool `json:"plugin_enabled"`
	Threads       int  `json:"threads"`
	CooldownSec   int  `json:"cooldown_sec"`
}

// effectiveCrawlEnabled: an explicit crawl switch wins; unset
// (nil, never toggled here / pre-existing rows) follows the
// plugin's enabled flag.
func effectiveCrawlEnabled(pluginEnabled bool, saved *bool) bool {
	if saved != nil {
		return *saved
	}
	return pluginEnabled
}

// selectCrawlPlugins picks the plugins auto-crawl searches: the
// ones crawl-enabled here, regardless of the plugin switch.
func selectCrawlPlugins(plugins []Plugin, settings []crawlSourceSetting) []Plugin {
	on := map[string]bool{}
	for _, s := range settings {
		if s.Enabled {
			on[s.Name] = true
		}
	}
	out := []Plugin{}
	for _, p := range plugins {
		if on[p.Name] {
			out = append(out, p)
		}
	}
	return out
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
	type savedSetting struct {
		threads, cooldownSec int
		enabled              *bool
	}
	saved := map[string]savedSetting{}
	if pool != nil {
		rows, err := pool.Query(context.Background(),
			`SELECT plugin_name,threads,cooldown_sec,enabled FROM crawl_source_settings`)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var name string
				var v savedSetting
				if rows.Scan(&name, &v.threads, &v.cooldownSec, &v.enabled) == nil {
					saved[name] = v
				}
			}
		}
	}
	out := []crawlSourceSetting{}
	for _, p := range plugins {
		th, cd := defaultCrawlSetting(p.Name)
		s := crawlSourceSetting{Name: p.Name, PluginEnabled: p.Enabled, Threads: th, CooldownSec: cd}
		var savedEnabled *bool
		if v, ok := saved[p.Name]; ok {
			s.Threads, s.CooldownSec = v.threads, v.cooldownSec
			savedEnabled = v.enabled
		}
		s.Enabled = effectiveCrawlEnabled(p.Enabled, savedEnabled)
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
INSERT INTO crawl_source_settings(plugin_name,threads,cooldown_sec,enabled,updated) VALUES($1,$2,$3,$4,$5)
ON CONFLICT(plugin_name) DO UPDATE SET threads=excluded.threads,cooldown_sec=excluded.cooldown_sec,enabled=excluded.enabled,updated=excluded.updated`,
			s.Name, s.Threads, s.CooldownSec, s.Enabled, time.Now().Unix()); err != nil {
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
	StartDate      string `json:"start_date,omitempty"`
	EndDate        string `json:"end_date,omitempty"`
	CursorDate     string `json:"cursor_date,omitempty"`
	Partition      string `json:"partition,omitempty"`
	Duplicates     int    `json:"duplicates"`
	Phase          string `json:"phase,omitempty"`
	RecentDays     int    `json:"recent_days,omitempty"`
	BackfillNext   string `json:"backfill_next,omitempty"`
	BackfillDone   bool   `json:"backfill_done"`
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

// crawl_state keys: backfill_next (next day to crawl backwards,
// "" = not started), backfill_done ("1" once oldest day done).
func loadCrawlState(key string) string {
	if pool == nil {
		return ""
	}
	var v string
	_ = pool.QueryRow(context.Background(),
		`SELECT value FROM crawl_state WHERE key=$1`, key).Scan(&v)
	return v
}

func saveCrawlState(key, value string) {
	if pool == nil {
		return
	}
	_, _ = pool.Exec(context.Background(), `
INSERT INTO crawl_state(key,value,updated) VALUES($1,$2,$3)
ON CONFLICT(key) DO UPDATE SET value=excluded.value,updated=excluded.updated`,
		key, value, time.Now().Unix())
}

func clampRecentDays(n int) int {
	if n < 1 {
		return 7
	}
	if n > 90 {
		return 90
	}
	return n
}

// startCrawl begins a run from startDate (release-date cursor,
// "" = newest scene) backwards day by day to the oldest
// scene. Only one run at a time.
func startCrawl(startDate string, recentDays int) (crawlProgress, error) {
	recentDays = clampRecentDays(recentDays)
	startDate = strings.TrimSpace(startDate)
	if startDate != "" {
		if _, err := time.Parse("2006-01-02", startDate); err != nil {
			return crawlSnapshot(), fmt.Errorf("起始日期格式不对，应为 YYYY-MM-DD")
		}
	}
	settings := loadCrawlSettings()
	plugins := selectCrawlPlugins(listPlugins(false), settings)
	if len(plugins) == 0 {
		return crawlSnapshot(), fmt.Errorf("没有在自动获取里启用的源：请在下方每源设置里打开至少一个源的「自动获取启用」（插件本身关着也可以爬）")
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
		StartDate: startDate, CursorDate: startDate, RecentDays: recentDays,
		BackfillNext: loadCrawlState("backfill_next"),
		BackfillDone: loadCrawlState("backfill_done") == "1",
		Message:      "启动中…"}
	crawlMu.Unlock()

	var runID int64
	if pool != nil {
		err := pool.QueryRow(context.Background(),
			`INSERT INTO crawl_runs(started,status,start_date) VALUES($1,'running',$2) RETURNING id`,
			time.Now().Unix(), startDate).Scan(&runID)
		if err != nil {
			cancel()
			crawlUpdate(func(s *crawlProgress) { s.Running = false; s.Message = err.Error() })
			return crawlSnapshot(), err
		}
	}
	crawlUpdate(func(s *crawlProgress) { s.RunID = runID })
	go runCrawl(ctx, runID, startDate, recentDays, settings, plugins)
	sourceNames := []string{}
	for _, p := range plugins {
		sourceNames = append(sourceNames, p.Name)
	}
	logInfo("自动获取资源已启动：从 %s 开始按发布日期往旧爬，先补最近 %d 天新片；启用源 %s（插件本身关着也按这里的开关爬）；断点 %s；走 NAS 流量，手动停止前一直后台跑", func() string {
		if startDate == "" {
			return "最新影片"
		}
		return startDate
	}(), recentDays, strings.Join(sourceNames, "、"), func() string {
		if v := loadCrawlState("backfill_next"); v != "" {
			return "接着 " + v
		}
		return "从头"
	}())
	return crawlSnapshot(), nil
}

func stopCrawl() crawlProgress {
	crawlMu.Lock()
	wasRunning := crawlState.Running
	if crawlState.Running && crawlCancel != nil {
		crawlState.Stopping = true
		crawlState.Message = "正在停止（当前场景搜完后停）…"
		crawlCancel()
	}
	st := crawlState
	crawlMu.Unlock()
	if wasRunning {
		logInfo("自动获取资源已手动停止：当前影片搜完后停；已处理 %d 部，找到 %d 部共 %d 条，断点已保存，下次可接着爬", st.Processed, st.FoundScenes, st.FoundResources)
	}
	return st
}

func finishCrawl(runID int64, status, message string) {
	st := crawlSnapshot()
	if pool != nil && runID > 0 {
		_, _ = pool.Exec(context.Background(), `
UPDATE crawl_runs SET finished=$2,status=$3,total_scenes=$4,processed=$5,found_scenes=$6,
 found_resources=$7,empty=$8,skipped=$9,errors=$10,message=$11,cursor_date=$12 WHERE id=$1`,
			runID, time.Now().Unix(), status, st.TotalScenes, st.Processed, st.FoundScenes,
			st.FoundResources, st.Empty, st.Skipped, st.Errors, message, st.CursorDate)
	}
	crawlUpdate(func(s *crawlProgress) {
		s.Running = false
		s.Stopping = false
		s.Current = ""
		s.Message = message
	})
	logInfo("自动获取资源结束：状态 %s，已处理 %d 部（总共看到 %d 部、重复 %d 部），找到资源 %d 部共 %d 条，没找到 %d 部，跳过 %d 部，失败 %d 部；爬到日期 %s，阶段 %s。%s", status, st.Processed, st.TotalScenes, st.Duplicates, st.FoundScenes, st.FoundResources, st.Empty, st.Skipped, st.Errors, st.CursorDate, st.Phase, message)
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
	_, _ = pool.Exec(context.Background(), `
INSERT INTO crawl_seen(scene_key,scene_slug,scene_date,last_run,last_status,updated)
VALUES($1,$2,$3,$4,$5,$6)
ON CONFLICT(scene_key) DO UPDATE SET scene_slug=excluded.scene_slug,
 scene_date=excluded.scene_date,last_run=excluded.last_run,
 last_status=excluded.last_status,updated=excluded.updated`,
		sceneCrawlKey(sc), firstNonEmpty(sc.Slug, sc.ID), dateOnly(sc.Date),
		runID, status, time.Now().Unix())
}

// ---------- anti-miss date partitioning ----------

// sceneCrawlKey is the dedupe identity recorded in crawl_seen.
func sceneCrawlKey(sc Scene) string {
	if sc.Slug != "" {
		return "slug:" + sc.Slug
	}
	if sc.ID != "" {
		return "id:" + sc.ID
	}
	return "title:" + normKey(sc.Title) + "|" + dateOnly(sc.Date)
}

type dateRange struct{ From, To string } // inclusive, YYYY-MM-DD

// dayPartitions splits [end,start] into single days, newest
// first: crawl one day, then the day before, and so on.
func dayPartitions(start, end time.Time) []dateRange {
	from, to := end, start
	out := []dateRange{}
	for d := to; !d.Before(from); d = d.AddDate(0, 0, -1) {
		day := d.Format("2006-01-02")
		out = append(out, dateRange{day, day})
	}
	return out
}

func inDateRange(sc Scene, r dateRange) bool {
	d := dateOnly(sc.Date)
	return d != "" && d >= r.From && d <= r.To
}

// probeBoundaryDate returns the release date of the first scene
// in the given sort (recently_released = newest, former_released
// = oldest). ok=false when the sort was degraded away, so the
// caller falls back instead of trusting a wrong boundary.
func probeBoundaryDate(sort string) (string, bool) {
	items, _, _, warning, err := tpdbScenes(Filters{Sort: sort}, 1, 25, false)
	if err != nil || warning != "" || len(items) == 0 {
		return "", false
	}
	d := dateOnly(items[0].Date)
	return d, d != ""
}

type crawlRunner struct {
	ctx     context.Context
	runID   int64
	limiter *sourceLimiter
	plugins []Plugin
	workers int
	seen    map[string]bool
	seenMu  sync.Mutex
}

// claim marks a scene processed in this run; false = duplicate
// (insertion shift / re-scan), counted and skipped.
func (r *crawlRunner) claim(sc Scene) bool {
	key := sceneCrawlKey(sc)
	r.seenMu.Lock()
	defer r.seenMu.Unlock()
	if r.seen[key] {
		crawlUpdate(func(s *crawlProgress) { s.Duplicates++ })
		return false
	}
	r.seen[key] = true
	return true
}

// crawlRange processes one date partition. It re-scans the
// partition until a full pass finds no new scene (max 3 passes),
// so scenes inserted/deleted mid-partition shifting page offsets
// are caught by the next pass and deduped by claim(). A month
// needing >400 list pages splits into exact days instead.
func (r *crawlRunner) crawlRange(dr dateRange) error {
	label := dr.From
	for pass := 1; pass <= 3; pass++ {
		newInPass := 0
		for page := 1; ; page++ {
			if r.ctx.Err() != nil {
				return r.ctx.Err()
			}
			f := Filters{Sort: "recently_released", Date: dr.From, DateOp: "="}
			items, lastPage, _, warning, err := tpdbScenes(f, page, 25, false)
			if err != nil {
				return fmt.Errorf("拉取场景列表失败: %w", err)
			}
			if strings.Contains(warning, "不支持搜索/筛选") {
				return fmt.Errorf("ThePornDB Token 不支持日期筛选，无法按日期分区防漏，已停止（换支持筛选的 Token 再爬）")
			}
			crawlUpdate(func(s *crawlProgress) {
				s.Page = page
				s.TotalPages = lastPage
				s.Partition = label
				s.CursorDate = dr.From
			})
			if len(items) == 0 {
				break
			}
			fresh := []Scene{}
			allBefore := true
			for _, sc := range items {
				if dateOnly(sc.Date) >= dr.From {
					allBefore = false
				}
				if inDateRange(sc, dr) && r.claim(sc) {
					fresh = append(fresh, sc)
				}
			}
			newInPass += len(fresh)
			r.processBatch(fresh)
			if r.ctx.Err() != nil {
				return r.ctx.Err()
			}
			// Sorted newest-first: once a whole page is older
			// than the partition, the partition is exhausted.
			// (Skipped when sorting was degraded: page to end.)
			if (allBefore && warning == "") || page >= lastPage {
				break
			}
		}
		if newInPass == 0 {
			return nil // stable: a full pass added nothing
		}
	}
	return nil
}

func (r *crawlRunner) processBatch(items []Scene) {
	if len(items) == 0 {
		return
	}
	jobs := make(chan Scene)
	var wg sync.WaitGroup
	for i := 0; i < r.workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for sc := range jobs {
				crawlOneScene(r.ctx, r.runID, sc, r.limiter, r.plugins)
			}
		}()
	}
feed:
	for _, sc := range items {
		select {
		case jobs <- sc:
		case <-r.ctx.Done():
			break feed
		}
	}
	close(jobs)
	wg.Wait()
}

// runCrawl: continuous day-by-day crawl, never stops in rounds.
//   - 补新: re-sweep the most recent recentDays days (new films
//     land on today/recent dates; cached scenes skip, empty
//     ones re-search in case resources appeared). The newest
//     boundary is re-probed every sweep.
//   - 续爬往前: backfill day by day from the saved cursor
//     (crawl_state) towards the oldest scene, saving the cursor
//     after each day; every 30 backfill days it returns to 补新
//     first, so new films are handled during the continuous
//     crawl, not after it. A manual startDate resets the cursor.
//   - Once the oldest day is done it keeps going: 补新, rest
//     30 minutes, 补新 again… until manually stopped (or error).
func runCrawl(ctx context.Context, runID int64, startDate string, recentDays int, settings []crawlSourceSetting, plugins []Plugin) {
	workers := 1
	for _, s := range settings {
		if s.Enabled && s.Threads > workers {
			workers = s.Threads
		}
	}
	if workers > 8 {
		workers = 8
	}
	end := time.Date(1970, 1, 1, 0, 0, 0, 0, time.UTC)
	if d, ok := probeBoundaryDate("former_released"); ok {
		end, _ = time.Parse("2006-01-02", d)
	}
	done := loadCrawlState("backfill_done") == "1"
	var backfillFrom time.Time
	if startDate != "" {
		backfillFrom, _ = time.Parse("2006-01-02", startDate)
		done = false
		saveCrawlState("backfill_next", startDate)
		saveCrawlState("backfill_done", "")
	} else if saved := loadCrawlState("backfill_next"); saved != "" && !done {
		backfillFrom, _ = time.Parse("2006-01-02", saved)
	}
	crawlUpdate(func(s *crawlProgress) {
		s.EndDate = end.Format("2006-01-02")
		s.BackfillDone = done
		if !backfillFrom.IsZero() {
			s.BackfillNext = backfillFrom.Format("2006-01-02")
		}
	})
	r := &crawlRunner{ctx: ctx, runID: runID, limiter: newSourceLimiter(settings),
		plugins: plugins, workers: workers, seen: map[string]bool{}}
	// sweep crawls [to,from] day by day. Seen resets per sweep:
	// dedupe is within a sweep (day re-scans / insertion shift);
	// across sweeps cached scenes skip and empty ones re-search.
	sweep := func(phase string, from, to time.Time, saveCursor bool) error {
		r.seen = map[string]bool{}
		crawlUpdate(func(s *crawlProgress) {
			s.Phase = phase
			s.Message = phase + "：按发布日期一天一天往前爬（持续爬取，手动停才停）…"
		})
		for _, day := range dayPartitions(from, to) {
			if err := r.crawlRange(day); err != nil {
				return err
			}
			if saveCursor {
				t, _ := time.Parse("2006-01-02", day.From)
				next := t.AddDate(0, 0, -1).Format("2006-01-02")
				saveCrawlState("backfill_next", next)
				crawlUpdate(func(s *crawlProgress) { s.BackfillNext = next })
			}
		}
		return nil
	}
	sweepRecent := func() error {
		newest := time.Now().UTC()
		if d, ok := probeBoundaryDate("recently_released"); ok {
			newest, _ = time.Parse("2006-01-02", d)
		}
		recentFrom := newest.AddDate(0, 0, -(recentDays - 1))
		if recentFrom.Before(end) {
			recentFrom = end
		}
		crawlUpdate(func(s *crawlProgress) {
			s.StartDate = newest.Format("2006-01-02")
			s.CursorDate = s.StartDate
		})
		if backfillFrom.IsZero() && !done {
			// First ever run: backfill starts just before the
			// recent window the sweep is about to cover.
			backfillFrom = recentFrom.AddDate(0, 0, -1)
		}
		return sweep("补新", newest, recentFrom, false)
	}
	for {
		if err := sweepRecent(); err != nil {
			finishCrawlErr(ctx, runID, err)
			return
		}
		if done || backfillFrom.Before(end) {
			if !done {
				done = true
				saveCrawlState("backfill_done", "1")
				saveCrawlState("backfill_next", "")
				crawlUpdate(func(s *crawlProgress) { s.BackfillDone = true; s.BackfillNext = "" })
			}
			// All the way to the oldest scene is done: keep
			// crawling new films, resting between sweeps.
			next := time.Now().Add(30 * time.Minute)
			crawlUpdate(func(s *crawlProgress) {
				s.Phase = "等待补新"
				s.Message = "已爬完最后一部，持续补新中：下次补新 " + next.Format("15:04") + "（手动停才停）"
			})
			t := time.NewTimer(30 * time.Minute)
			select {
			case <-t.C:
				continue
			case <-ctx.Done():
				t.Stop()
				finishCrawlErr(ctx, runID, ctx.Err())
				return
			}
		}
		// Backfill chunk of 30 days, then back to 补新.
		chunkTo := backfillFrom.AddDate(0, 0, -29)
		if chunkTo.Before(end) {
			chunkTo = end
		}
		if err := sweep("续爬往前", backfillFrom, chunkTo, true); err != nil {
			finishCrawlErr(ctx, runID, err)
			return
		}
		backfillFrom = chunkTo.AddDate(0, 0, -1)
	}
}

func finishCrawlErr(ctx context.Context, runID int64, err error) {
	if ctx.Err() != nil {
		finishCrawl(runID, "stopped", "已手动停止（进度已保存，下次先补新再从断点续爬）")
	} else {
		finishCrawl(runID, "error", err.Error())
	}
}

// crawlOneScene searches one scene under the limiter. Scenes with
// cached resources are skipped without touching any source.
func crawlOneScene(ctx context.Context, runID int64, sc Scene, limiter *sourceLimiter, plugins []Plugin) {
	if ctx.Err() != nil {
		return
	}
	crawlUpdate(func(s *crawlProgress) {
		s.Current = strings.TrimSpace(sc.Site + " " + sc.Title)
	})
	res := fetchResourcesLimited(ctx, sc, limiter, plugins)
	usable := usableResourceCount(res.Items)
	st := "empty"
	msg := strings.Join(firstN(res.Errors, 2), "；")
	switch {
	case res.Cached && usable > 0:
		st = "skipped"
		msg = "已有缓存资源，跳过"
	case usable > 0:
		st = "found"
	case len(res.Items) > 0:
		// Only mismatch rows listed: not found, keep re-searching
		// on later runs like an empty result.
		msg = "只找到与本片不匹配的资源，已红色标记列出"
	case len(res.Errors) > 0:
		st = "error"
	}
	if ctx.Err() != nil && st == "error" {
		st = "stopped"
	}
	// One log line per crawled scene (same folded format as
	// batch): the resource-search summary and unpack-queue lines
	// are suppressed on this path, their counts/reasons live here.
	if st == "error" || len(res.Errors) > 0 {
		logWarn("%s", sceneResultLogLine("自动获取", sc, st, res, msg))
	} else {
		logInfo("%s", sceneResultLogLine("自动获取", sc, st, res, msg))
	}
	recordCrawlItem(runID, sc, st, usable, msg)
	crawlUpdate(func(s *crawlProgress) {
		s.Processed++
		switch st {
		case "found":
			s.FoundScenes++
			s.FoundResources += usable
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
	StartDate      string `json:"start_date"`
	CursorDate     string `json:"cursor_date"`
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
 found_resources,empty,skipped,errors,message,COALESCE(start_date,''),COALESCE(cursor_date,'') FROM crawl_runs ORDER BY id DESC LIMIT 20`); err == nil {
			for rows.Next() {
				var r crawlRunRow
				if rows.Scan(&r.ID, &r.Started, &r.Finished, &r.Status, &r.StartPage,
					&r.TotalScenes, &r.Processed, &r.FoundScenes, &r.FoundResources,
					&r.Empty, &r.Skipped, &r.Errors, &r.Message, &r.StartDate, &r.CursorDate) == nil {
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
		prog := crawlSnapshot()
		if !prog.Running {
			prog.BackfillNext = loadCrawlState("backfill_next")
			prog.BackfillDone = loadCrawlState("backfill_done") == "1"
		}
		sendJSON(w, 200, map[string]any{
			"progress": prog,
			"settings": loadCrawlSettings(),
		})
	case r.URL.Path == "/api/crawl/history" && r.Method == "GET":
		sendJSON(w, 200, crawlHistory())
	case r.URL.Path == "/api/crawl/start" && r.Method == "POST":
		var d struct {
			StartDate  string `json:"start_date"`
			RecentDays int    `json:"recent_days"`
		}
		_ = bodyJSON(r, &d)
		st, err := startCrawl(d.StartDate, d.RecentDays)
		if err != nil {
			sendJSON(w, 400, map[string]any{"error": err.Error(), "progress": st})
			return
		}
		sendJSON(w, 200, map[string]any{"ok": true, "progress": st})
	case r.URL.Path == "/api/crawl/reset-progress" && r.Method == "POST":
		if crawlSnapshot().Running {
			sendJSON(w, 400, map[string]any{"error": "自动获取正在运行，先停止再清除进度"})
			return
		}
		saveCrawlState("backfill_next", "")
		saveCrawlState("backfill_done", "")
		crawlUpdate(func(s *crawlProgress) { s.BackfillNext = ""; s.BackfillDone = false })
		logInfo("自动获取进度已清除：下次启动会从最新影片重新往旧爬；已缓存的资源不删除、不会重复搜索已有资源的影片")
		sendJSON(w, 200, map[string]any{"ok": true, "progress": crawlSnapshot()})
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
		parts := []string{}
		for _, s := range loadCrawlSettings() {
			parts = append(parts, fmt.Sprintf("%s %s/%d线程/冷却%d秒", s.Name, logOnOff(s.Enabled), s.Threads, s.CooldownSec))
		}
		logInfo("自动获取设置已保存：%s；这里的开关独立于插件页，插件关着、这里开着也能爬", strings.Join(parts, "；"))
		sendJSON(w, 200, map[string]any{"ok": true, "settings": loadCrawlSettings()})
	default:
		sendJSON(w, 404, map[string]any{"error": "not found"})
	}
}
