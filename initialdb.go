package main

// Initial database (初始数据库): a slim local scene index of ALL
// TPDB scenes in Postgres, so filtering is a local table lookup
// (the AVDB 已入库 way) instead of paging TPDB per filter.
//
// Decisions (user, 2027-01-02): public GitHub, skip allowed,
// full crawl. Concretely:
//   - The index is built three ways, all feeding scene_index:
//     background full crawl of TPDB by date-range partitions
//     (resumable, rate-limited, 429 pauses), import of the
//     public GitHub Release shards (manifest + SHA256), and
//     every scene TPS already caches is indexed as it is stored.
//   - First login on an empty database prompts to pull the
//     public initial database; skipping is allowed and TPS
//     keeps working degraded (TPDB paging) while the background
//     crawl fills the index once a TPDB key is set.
//   - Export publishes gzip NDJSON shards + manifest.json to a
//     GitHub Release (initialdb-YYYYMMDD-HHMM) in the public
//     repo, so a fresh Docker install can pull it.
//   - Covers stay on the TPDB CDN (only the URL is stored),
//     details are still fetched on open into scene_cache, and
//     no keys/magnets/settings ever enter the shards.
//   - Global 资源/Emby filtering queries scene_index locally
//     once the index is complete (full crawl done or initial
//     database imported); before that it falls back to the
//     page scan, never pretending a partial index is complete.
//   - Emby state is materialised into scene_index_emby after
//     each Emby sync, so Emby已有/没有 is a pure SQL lookup.

import (
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const initialDBDDL = `
CREATE TABLE IF NOT EXISTS scene_index(
  slug TEXT PRIMARY KEY, scene_id TEXT NOT NULL DEFAULT '',
  numeric_id BIGINT NOT NULL DEFAULT 0, title TEXT NOT NULL DEFAULT '',
  date TEXT NOT NULL DEFAULT '', duration INT NOT NULL DEFAULT 0,
  poster TEXT NOT NULL DEFAULT '', site TEXT NOT NULL DEFAULT '',
  site_short TEXT NOT NULL DEFAULT '', site_id BIGINT NOT NULL DEFAULT 0,
  site_logo TEXT NOT NULL DEFAULT '', site_favicon TEXT NOT NULL DEFAULT '',
  code TEXT NOT NULL DEFAULT '', external_id TEXT NOT NULL DEFAULT '',
  rating DOUBLE PRECISION NOT NULL DEFAULT 0, created TEXT NOT NULL DEFAULT '',
  director TEXT NOT NULL DEFAULT '', resource_key TEXT NOT NULL DEFAULT '',
  data JSONB NOT NULL DEFAULT '{}'::jsonb, updated BIGINT NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS scene_index_date_idx ON scene_index(date DESC);
CREATE INDEX IF NOT EXISTS scene_index_created_idx ON scene_index(created DESC);
CREATE INDEX IF NOT EXISTS scene_index_site_idx ON scene_index(site_id, date DESC);
CREATE INDEX IF NOT EXISTS scene_index_title_idx ON scene_index(lower(title) text_pattern_ops);
CREATE INDEX IF NOT EXISTS scene_index_duration_idx ON scene_index(duration);
CREATE TABLE IF NOT EXISTS scene_index_performers(
  slug TEXT NOT NULL, performer_id BIGINT NOT NULL DEFAULT 0,
  name TEXT NOT NULL DEFAULT '', gender TEXT NOT NULL DEFAULT '',
  PRIMARY KEY(slug, performer_id, name));
CREATE INDEX IF NOT EXISTS scene_index_perf_id_idx ON scene_index_performers(performer_id);
CREATE INDEX IF NOT EXISTS scene_index_perf_name_idx ON scene_index_performers(lower(name) text_pattern_ops);
CREATE TABLE IF NOT EXISTS scene_index_tags(
  slug TEXT NOT NULL, tag_id BIGINT NOT NULL DEFAULT 0,
  name TEXT NOT NULL DEFAULT '', PRIMARY KEY(slug, tag_id, name));
CREATE INDEX IF NOT EXISTS scene_index_tag_id_idx ON scene_index_tags(tag_id);
CREATE TABLE IF NOT EXISTS scene_index_emby(
  slug TEXT PRIMARY KEY, updated BIGINT NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS initialdb_partitions(
  part TEXT PRIMARY KEY, total INT NOT NULL DEFAULT 0,
  fetched INT NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT '',
  updated BIGINT NOT NULL DEFAULT 0);
`

const (
	initialDBDefaultRepo = "Herman98521/tps"
	initialDBShardScenes = 500000
	initialDBCrawlFrom   = "1990-01-01"
	initialDBCrawlTo     = "2040-01-01"
)

// slimScene strips everything the card/filter layer does not
// need (description, hashes, similar, marks) before indexing or
// exporting, keeping shards and the index small.
func slimScene(sc Scene) Scene {
	sc.Description, sc.Hash, sc.URL = "", "", ""
	sc.Hashes, sc.Similar = nil, nil
	sc.Favourite, sc.Collected, sc.ResourceCount = false, false, 0
	sc.InEmby, sc.EmbyKnown = false, false
	sc.CollectedAt, sc.CollectSource = 0, ""
	ensureSlices(&sc)
	return sc
}

// indexScenes upserts scenes into the local index with their
// performer/tag relations. Idempotent; safe to replay.
func indexScenes(items []Scene) error {
	if pool == nil || len(items) == 0 {
		return nil
	}
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	now := time.Now().Unix()
	for _, raw := range items {
		sc := slimScene(raw)
		if sc.Slug == "" {
			continue
		}
		b, err := json.Marshal(sc)
		if err != nil {
			continue
		}
		rk := sceneCacheSuffix(sc, deriveCodes(sc))
		if _, err := tx.Exec(ctx, `
INSERT INTO scene_index(slug,scene_id,numeric_id,title,date,duration,poster,
  site,site_short,site_id,site_logo,site_favicon,code,external_id,rating,
  created,director,resource_key,data,updated)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20)
ON CONFLICT(slug) DO UPDATE SET scene_id=excluded.scene_id,
  numeric_id=excluded.numeric_id, title=excluded.title, date=excluded.date,
  duration=excluded.duration, poster=excluded.poster, site=excluded.site,
  site_short=excluded.site_short, site_id=excluded.site_id,
  site_logo=excluded.site_logo, site_favicon=excluded.site_favicon,
  code=excluded.code, external_id=excluded.external_id,
  rating=excluded.rating, created=excluded.created,
  director=excluded.director, resource_key=excluded.resource_key,
  data=excluded.data, updated=excluded.updated`,
			sc.Slug, sc.ID, sc.NumericID, sc.Title, dateOnly(sc.Date),
			sc.Duration, sc.Poster, sc.Site, sc.SiteShort, sc.SiteID,
			sc.SiteLogo, sc.SiteFavicon, sc.Code, sc.ExternalID, sc.Rating,
			sc.Created, sc.Director, rk, b, now); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`DELETE FROM scene_index_performers WHERE slug=$1`, sc.Slug); err != nil {
			return err
		}
		for _, p := range sc.PerformerList {
			if _, err := tx.Exec(ctx, `
INSERT INTO scene_index_performers(slug,performer_id,name,gender)
VALUES($1,$2,$3,$4) ON CONFLICT DO NOTHING`,
				sc.Slug, p.ID, p.Name, p.Gender); err != nil {
				return err
			}
		}
		if len(sc.PerformerList) == 0 {
			for i, name := range sc.Performers {
				g := ""
				if i < len(sc.Genders) {
					g = sc.Genders[i]
				}
				if _, err := tx.Exec(ctx, `
INSERT INTO scene_index_performers(slug,performer_id,name,gender)
VALUES($1,0,$2,$3) ON CONFLICT DO NOTHING`, sc.Slug, name, g); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec(ctx,
			`DELETE FROM scene_index_tags WHERE slug=$1`, sc.Slug); err != nil {
			return err
		}
		for _, t := range sc.TagList {
			if _, err := tx.Exec(ctx, `
INSERT INTO scene_index_tags(slug,tag_id,name) VALUES($1,$2,$3)
ON CONFLICT DO NOTHING`, sc.Slug, t.ID, t.Name); err != nil {
				return err
			}
		}
		if len(sc.TagList) == 0 {
			for _, name := range sc.Tags {
				if _, err := tx.Exec(ctx, `
INSERT INTO scene_index_tags(slug,tag_id,name) VALUES($1,0,$2)
ON CONFLICT DO NOTHING`, sc.Slug, name); err != nil {
					return err
				}
			}
		}
	}
	return tx.Commit(ctx)
}

// Async indexing for the hot paths (list/detail store): one
// worker drains a bounded queue so page loads never wait on it.
var indexQueue = make(chan []Scene, 512)

func indexScenesAsync(items []Scene) {
	if len(items) == 0 {
		return
	}
	select {
	case indexQueue <- items:
	default: // queue full: the crawl/import paths still cover it
	}
}

func initialDBCount() int64 {
	if pool == nil {
		return 0
	}
	var n int64
	_ = pool.QueryRow(context.Background(),
		`SELECT count(*) FROM scene_index`).Scan(&n)
	return n
}

// initialDBReady: the index may answer global filtering only
// once it is complete — full crawl finished or the public
// initial database was imported. A partial index must never
// silently hide scenes.
func initialDBReady() bool {
	return getSetting("initialdb_crawl_done_at", "") != "" ||
		getSetting("initialdb_imported_at", "") != ""
}

type initialDBJob struct {
	Kind    string `json:"kind"`
	Running bool   `json:"running"`
	Done    int64  `json:"done"`
	Total   int64  `json:"total"`
	Message string `json:"message"`
	Started int64  `json:"started"`
}

var (
	initialDBMu     sync.Mutex
	initialDBCur    initialDBJob
	initialDBStop   bool
	initialDBEmbyMu sync.Mutex
)

func initialDBSetJob(j initialDBJob) {
	initialDBMu.Lock()
	initialDBCur = j
	initialDBMu.Unlock()
}

func initialDBJobState() initialDBJob {
	initialDBMu.Lock()
	defer initialDBMu.Unlock()
	return initialDBCur
}

func initialDBStopped() bool {
	initialDBMu.Lock()
	defer initialDBMu.Unlock()
	return initialDBStop
}

func initialDBStatus() map[string]any {
	job := initialDBJobState()
	count := initialDBCount()
	skipped := getSetting("initialdb_skipped", "") == "1"
	var partsDone, partsTotal int64
	if pool != nil {
		_ = pool.QueryRow(context.Background(), `
SELECT count(*) FILTER (WHERE status IN ('done','oversized')), count(*)
FROM initialdb_partitions`).Scan(&partsDone, &partsTotal)
	}
	return map[string]any{
		"count":          count,
		"ready":          initialDBReady(),
		"skipped":        skipped,
		"prompt":         count == 0 && !skipped && !job.Running,
		"job":            job,
		"partitions":     partsDone,
		"partitions_all": partsTotal,
		"crawl_done_at":  getSetting("initialdb_crawl_done_at", ""),
		"imported_at":    getSetting("initialdb_imported_at", ""),
		"last_result":    getSetting("initialdb_last_result", ""),
		"repo":           settingOr("initialdb_repo", "", initialDBDefaultRepo),
		"tpdb_key_set":   getSetting("tpdb_key", "TPDB_API_KEY") != "",
	}
}

// ---------- full crawl by date-range partitions ----------
//
// TPDB caps list totals at 10000, so plain paging can never
// reach all ~8.4M scenes. The crawl recurses over date ranges:
// a range whose total is under the cap is paged fully (25 per
// page, TPDB's per_page max — 100 gets HTTP 422); a range at the cap splits in half; a single day still
// at the cap is crawled to the cap and marked oversized in the
// log instead of pretending completeness. Every finished range
// is recorded, so a restart resumes instead of starting over.
//
// Rate limiting v2 (user 2027-01-03, proxy egress; log showed
// a 429 every ~23 pages / ~575 scenes, each log line saying
// the interval had slowed to 400ms): v1 sped back up after
// only 20 smooth pages, so pacing oscillated 200ms→400ms→
// 200ms and never learned. Now pacing starts slow (1 request
// per second), steps down a ladder on each 429
// (0.7s→1s→1.5s→2s between requests), and the learned rung
// is persisted in settings so restarts/rebuilds do not reset
// to fast. Speeding up needs 500 smooth pages and moves one
// small rung. A 429 pauses 30s (Retry-After wins if longer);
// hitting again within 2 minutes of resuming doubles the
// pause; the pause level clears only after 10 smooth
// minutes. While a crawl runs, every NAS TPDB request shares
// one spacing gate (tpdbGateWait) and the scene-cache
// scheduler yields, so other flows cannot burst the same
// proxy quota. 429s are never retried inside tpdbJSON.

var initialDBIntervalLadder = []time.Duration{
	700 * time.Millisecond, time.Second,
	1500 * time.Millisecond, 2 * time.Second,
}

func snapInitialDBInterval(d time.Duration) time.Duration {
	for _, rung := range initialDBIntervalLadder {
		if d <= rung {
			return rung
		}
	}
	return initialDBIntervalLadder[len(initialDBIntervalLadder)-1]
}

// initialDBCrawlInterval is the learned pacing: the persisted
// rung if one was learned, else the slow 1s start. The old
// initialdb_interval_ms setting is honoured only if it is at
// least the slowest-fast rung (700ms); a legacy 200ms value
// is exactly what kept hitting the wall.
func initialDBCrawlInterval() time.Duration {
	if ms, _ := strconv.Atoi(getSetting("initialdb_learned_interval_ms", "")); ms > 0 {
		return snapInitialDBInterval(time.Duration(ms) * time.Millisecond)
	}
	if ms, _ := strconv.Atoi(getSetting("initialdb_interval_ms", "")); ms >= 700 {
		return snapInitialDBInterval(time.Duration(ms) * time.Millisecond)
	}
	return time.Second
}

func persistInitialDBInterval(d time.Duration) {
	if pool == nil {
		return
	}
	setSetting("initialdb_learned_interval_ms",
		strconv.FormatInt(d.Milliseconds(), 10))
}

// Active crawl count gates the shared TPDB spacing and makes
// the scene-cache scheduler yield.
var (
	initialDBActiveMu     sync.Mutex
	initialDBActiveCrawls int
)

func initialDBCrawlActive() bool {
	initialDBActiveMu.Lock()
	defer initialDBActiveMu.Unlock()
	return initialDBActiveCrawls > 0
}

func initialDBCrawlEnter() {
	initialDBActiveMu.Lock()
	initialDBActiveCrawls++
	initialDBActiveMu.Unlock()
}

func initialDBCrawlLeave() {
	initialDBActiveMu.Lock()
	initialDBActiveCrawls--
	initialDBActiveMu.Unlock()
}

// tpdbGateWait spaces NAS TPDB request starts by the learned
// interval while a full crawl / recheck runs, so the crawl,
// list/detail refreshes and redirect matching share one quota
// instead of bursting the proxy egress together. Slots are
// reserved under the lock, waited for outside it.
var (
	tpdbGateMu   sync.Mutex
	tpdbGateNext time.Time
)

func tpdbGateWait() {
	if !initialDBCrawlActive() {
		return
	}
	interval := initialDBCrawlInterval()
	now := time.Now()
	tpdbGateMu.Lock()
	slot := tpdbGateNext
	if slot.Before(now) {
		slot = now
	}
	tpdbGateNext = slot.Add(interval)
	tpdbGateMu.Unlock()
	if d := time.Until(slot); d > 0 {
		time.Sleep(d)
	}
}

type initialDBCrawler struct {
	key          string
	pause        time.Duration // current 429 pause level; 0 = next hit pauses 30s
	interval     time.Duration // current pacing; 0 = learned/default
	okStreak     int           // smooth pages since last 429 / speed-up
	smoothSince  time.Time     // start of the current smooth run
	resumeAt     time.Time     // when the last 429 pause ends
	last429Log   time.Time
	suppressed   int // 429 log lines folded into the next summary
	fetched      int64
	oversized    int
}

func (c *initialDBCrawler) effectiveInterval() time.Duration {
	if c.interval <= 0 {
		return initialDBCrawlInterval()
	}
	return c.interval
}

// onSuccess records a page that came back fine. The pause
// level clears only after 10 smooth minutes; pacing speeds
// up one small rung after 500 smooth pages.
func (c *initialDBCrawler) onSuccess() {
	now := time.Now()
	if c.smoothSince.IsZero() {
		c.smoothSince = now
	}
	if c.pause > 0 && now.Sub(c.smoothSince) >= 10*time.Minute {
		c.pause = 0
		c.resumeAt = time.Time{}
	}
	c.okStreak++
	if c.okStreak >= 500 {
		c.okStreak = 0
		cur := c.effectiveInterval()
		for i, rung := range initialDBIntervalLadder {
			if rung == cur && i > 0 {
				c.interval = initialDBIntervalLadder[i-1]
				persistInitialDBInterval(c.interval)
				break
			}
		}
	}
}

// onRateLimit returns how long to wait out this 429 and
// slows pacing one rung for the requests after it. The
// learned rung persists across restarts.
func (c *initialDBCrawler) onRateLimit(retryAfter time.Duration) time.Duration {
	now := time.Now()
	if c.pause > 0 && !c.resumeAt.IsZero() &&
		now.Sub(c.resumeAt) < 2*time.Minute {
		c.pause *= 2
		if c.pause > 30*time.Minute {
			c.pause = 30 * time.Minute
		}
	} else {
		c.pause = 30 * time.Second
	}
	wait := c.pause
	if retryAfter > wait {
		wait = retryAfter
	}
	c.resumeAt = now.Add(wait)
	cur := c.effectiveInterval()
	for i, rung := range initialDBIntervalLadder {
		if rung == cur && i < len(initialDBIntervalLadder)-1 {
			c.interval = initialDBIntervalLadder[i+1]
			break
		}
	}
	if c.interval <= 0 {
		c.interval = cur
	}
	persistInitialDBInterval(c.interval)
	c.okStreak = 0
	c.smoothSince = time.Time{}
	return wait
}

func fmtRateLimitWait(d time.Duration) string {
	if d < time.Minute {
		s := int(d / time.Second)
		if s < 1 {
			s = 1
		}
		return fmt.Sprintf("%d秒", s)
	}
	m := int(d / time.Minute)
	if d%time.Minute != 0 {
		m++
	}
	return fmt.Sprintf("%d分钟", m)
}

func (c *initialDBCrawler) fetchPage(params url.Values) ([]Scene, int, error) {
	for {
		if initialDBStopped() {
			return nil, 0, fmt.Errorf("已停止")
		}
		var d struct {
			Data []map[string]any `json:"data"`
			Meta struct {
				Total int `json:"total"`
			} `json:"meta"`
		}
		_, err := tpdbJSON(func() string {
			return "https://api.theporndb.net/scenes?" + params.Encode()
		}, c.key, &d, 15*time.Second)
		if err == nil {
			items := make([]Scene, 0, len(d.Data))
			for _, s := range d.Data {
				items = append(items, normTPDB(s))
			}
			c.onSuccess()
			return items, d.Meta.Total, nil
		}
		if he, ok := err.(*httpError); ok && he.Status == 429 {
			wait := c.onRateLimit(he.RetryAfter)
			// Log denoising: at most one 429 line per
			// 10 minutes; folded hits are counted into
			// the next summary line.
			if time.Since(c.last429Log) >= 10*time.Minute {
				extra := ""
				if c.suppressed > 0 {
					extra = fmt.Sprintf("（期间还撞了 %d 次限流，已合并记这一条）", c.suppressed)
				}
				logWarn("初始数据库全量拉取撞到 TPDB 限流（429），暂停 %s 后自动继续，已拉 %d 部，之后请求放慢到每 %s 一次，这个速度会记住、重启不重置%s；走 NAS 流量",
					fmtRateLimitWait(wait), c.fetched, c.effectiveInterval(), extra)
				c.last429Log = time.Now()
				c.suppressed = 0
			} else {
				c.suppressed++
			}
			// Say the wait out loud in the job message so the
			// header task line and settings show a countdown
			// instead of looking stuck on 正在拉.
			prev := initialDBJobState()
			deadline := time.Now().Add(wait)
			for {
				remain := time.Until(deadline)
				if remain <= 0 {
					break
				}
				if initialDBStopped() {
					initialDBSetJob(prev)
					return nil, 0, fmt.Errorf("已停止")
				}
				job := initialDBJobState()
				job.Done = initialDBCount()
				job.Message = fmt.Sprintf("限流暂停中，约%s后继续，已入库 %d 部",
					fmtRateLimitWait(remain), job.Done)
				initialDBSetJob(job)
				step := 5 * time.Second
				if remain < step {
					step = remain
				}
				time.Sleep(step)
			}
			initialDBSetJob(prev)
			continue
		}
		return nil, 0, err
	}
}

func initialDBPartitionStatus(part string) string {
	var st string
	_ = pool.QueryRow(context.Background(),
		`SELECT status FROM initialdb_partitions WHERE part=$1`, part).Scan(&st)
	return st
}

func initialDBMarkPartition(part string, total, fetched int, status string) {
	_, _ = pool.Exec(context.Background(), `
INSERT INTO initialdb_partitions(part,total,fetched,status,updated)
VALUES($1,$2,$3,$4,$5)
ON CONFLICT(part) DO UPDATE SET total=excluded.total,
  fetched=excluded.fetched, status=excluded.status, updated=excluded.updated`,
		part, total, fetched, status, time.Now().Unix())
}

// crawlRange indexes every scene with date in [from, to).
// Pages ascend (former_released) from `from`; a probe of page
// 400 (25/page = TPDB's 10000 cap) decides the split: if page 400 is short or already
// reaches `to`, the range fits under TPDB's 10000 cap and is
// paged fully; otherwise it splits in half (one probe request
// per node, no wasted paging).
func (c *initialDBCrawler) crawlRange(from, to time.Time, force bool) error {
	initialDBCrawlEnter()
	defer initialDBCrawlLeave()
	if initialDBStopped() {
		return fmt.Errorf("已停止")
	}
	part := from.Format("2006-01-02") + ".." + to.Format("2006-01-02")
	if !force {
		switch initialDBPartitionStatus(part) {
		case "done", "oversized":
			return nil
		case "split":
			mid := from.Add(to.Sub(from) / 2)
			if err := c.crawlRange(from, mid, force); err != nil {
				return err
			}
			return c.crawlRange(mid, to, force)
		}
	}
	params := url.Values{
		"page": {"400"}, "per_page": {"25"},
		"orderBy": {"former_released"},
		"date":    {from.Format("2006-01-02")}, "date_operation": {">="},
	}
	probe, total, err := c.fetchPage(params)
	if err != nil {
		return err
	}
	days := int(to.Sub(from).Hours() / 24)
	fits := len(probe) < 25 ||
		dateOnly(probe[len(probe)-1].Date) >= to.Format("2006-01-02")
	if !fits && days > 1 {
		initialDBMarkPartition(part, total, 0, "split")
		mid := from.Add(to.Sub(from) / 2)
		if err := c.crawlRange(from, mid, force); err != nil {
			return err
		}
		return c.crawlRange(mid, to, force)
	}
	fetched := 0
	for page := 1; page <= 400; page++ {
		params.Set("page", strconv.Itoa(page))
		items, _, err := c.fetchPage(params)
		if err != nil {
			return err
		}
		kept := items[:0]
		for _, sc := range items {
			d := dateOnly(sc.Date)
			if d >= from.Format("2006-01-02") && d < to.Format("2006-01-02") {
				kept = append(kept, sc)
			}
		}
		if err := indexScenes(kept); err != nil {
			return err
		}
		fetched += len(kept)
		c.fetched += int64(len(kept))
		job := initialDBJobState()
		job.Done = initialDBCount()
		job.Message = fmt.Sprintf("正在拉 %s 到 %s，已入库 %d 部", part[:10], part[12:], job.Done)
		initialDBSetJob(job)
		if len(items) < 25 ||
			dateOnly(items[len(items)-1].Date) >= to.Format("2006-01-02") {
			break
		}
	}
	status := "done"
	if !fits {
		status = "oversized"
		c.oversized++
		logWarn("初始数据库：%s 一天就超过 TPDB 上限 10000 部，只拉到前 10000 部并已标记，筛选这一天可能不全；走 NAS 流量", part[:10])
	}
	initialDBMarkPartition(part, total, fetched, status)
	return nil
}

func startInitialDBCrawl() error {
	key := getSetting("tpdb_key", "TPDB_API_KEY")
	if key == "" {
		return fmt.Errorf("还没填 ThePornDB API Key，先去设置 → 网络 → API 填好，再开始全量拉取")
	}
	initialDBMu.Lock()
	if initialDBCur.Running {
		initialDBMu.Unlock()
		return fmt.Errorf("初始数据库任务正在跑：%s", initialDBCur.Message)
	}
	initialDBStop = false
	initialDBCur = initialDBJob{Kind: "crawl", Running: true,
		Done: initialDBCount(), Started: time.Now().Unix(),
		Message: "全量拉取开始（按日期分区，断点续爬）"}
	initialDBMu.Unlock()
	go func() {
		c := &initialDBCrawler{key: key}
		from, _ := time.Parse("2006-01-02", initialDBCrawlFrom)
		to, _ := time.Parse("2006-01-02", initialDBCrawlTo)
		err := c.crawlRange(from, to, false)
		job := initialDBJobState()
		job.Running = false
		job.Done = initialDBCount()
		if err != nil {
			job.Message = "全量拉取中断：" + err.Error() + "，已拉的都存好了，再点开始会接着拉"
			setSetting("initialdb_last_result", job.Message)
			logWarn("初始数据库全量拉取中断：%v，已入库 %d 部，断点已存，再次开始接着拉；走 NAS 流量", err, job.Done)
		} else {
			setSetting("initialdb_crawl_done_at",
				time.Now().Format("2006-01-02 15:04:05"))
			job.Message = fmt.Sprintf("全量拉取完成，共 %d 部场景已在本地，筛选走本地查表", job.Done)
			if c.oversized > 0 {
				job.Message += fmt.Sprintf("（%d 天超过 TPDB 上限只拉到前 10000 部，日志有写明）", c.oversized)
			}
			setSetting("initialdb_last_result", job.Message)
			logInfo("初始数据库全量拉取完成：共 %d 部场景存入本地索引，之后每 5 分钟增量补新、每天复查近 30 天；走 NAS 流量", job.Done)
			go rebuildSceneIndexEmby()
		}
		initialDBSetJob(job)
	}()
	return nil
}

func stopInitialDBJob() {
	initialDBMu.Lock()
	initialDBStop = true
	initialDBMu.Unlock()
}

// ---------- Emby materialisation ----------

// rebuildSceneIndexEmby materialises Emby state for every
// indexed scene into scene_index_emby (only the "has" rows),
// so global Emby已有/没有 filtering is a pure SQL lookup like
// AVDB's 已入库 set. Runs in the background after each Emby
// sync and after crawl/import completes.
func rebuildSceneIndexEmby() {
	if pool == nil || !initialDBEmbyMu.TryLock() {
		return
	}
	defer initialDBEmbyMu.Unlock()
	cfg := loadEmbyConfig()
	if !cfg.Enabled || cfg.URL == "" || cfg.APIKey == "" {
		return
	}
	embyMu.Lock()
	idx := embyIdx
	embyMu.Unlock()
	if idx == nil {
		return
	}
	started := time.Now()
	ctx := context.Background()
	rows, err := pool.Query(ctx, `SELECT slug, data FROM scene_index`)
	if err != nil {
		return
	}
	has := []string{}
	for rows.Next() {
		var slug string
		var b []byte
		if rows.Scan(&slug, &b) != nil {
			continue
		}
		var sc Scene
		if json.Unmarshal(b, &sc) != nil {
			continue
		}
		ensureSlices(&sc)
		if sceneInEmby(idx, sc) {
			has = append(has, slug)
		}
	}
	rows.Close()
	tx, err := pool.Begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM scene_index_emby`); err != nil {
		return
	}
	now := time.Now().Unix()
	for _, slug := range has {
		if _, err := tx.Exec(ctx,
			`INSERT INTO scene_index_emby(slug,updated) VALUES($1,$2)
			 ON CONFLICT DO NOTHING`, slug, now); err != nil {
			return
		}
	}
	if tx.Commit(ctx) != nil {
		return
	}
	setSetting("initialdb_emby_built_at", time.Now().Format("2006-01-02 15:04:05"))
	logInfo("初始数据库 Emby 已有表已更新：本地索引里 %d 部 Emby 已有，耗时 %s，之后全局筛选 Emby已有/没有走本地查表；走 NAS 本机流量",
		len(has), fmtElapsed(time.Since(started)))
}

// ---------- export shards to a public GitHub Release ----------

type initialDBShard struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
	Scenes int    `json:"scenes"`
}

type initialDBManifest struct {
	Version   int              `json:"version"`
	CreatedAt string           `json:"created_at"`
	TPS       string           `json:"tps_version"`
	Scenes    int64            `json:"scenes"`
	Shards    []initialDBShard `json:"shards"`
}

// buildInitialDBShards streams the index (date, slug order)
// into gzip NDJSON shard files under dir, returning the
// manifest. Slim scenes only: no keys, magnets or settings.
func buildInitialDBShards(dir string) (initialDBManifest, error) {
	man := initialDBManifest{Version: 1, TPS: version,
		CreatedAt: time.Now().Format("2006-01-02 15:04:05")}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return man, err
	}
	rows, err := pool.Query(context.Background(),
		`SELECT data FROM scene_index ORDER BY date, slug`)
	if err != nil {
		return man, err
	}
	defer rows.Close()
	var (
		f     *os.File
		gz    *gzip.Writer
		bw    *bufio.Writer
		hash  = sha256.New()
		count int
	)
	closeShard := func() error {
		if f == nil {
			return nil
		}
		if err := bw.Flush(); err != nil {
			return err
		}
		if err := gz.Close(); err != nil {
			return err
		}
		st, err := f.Stat()
		if err != nil {
			return err
		}
		name := filepath.Base(f.Name())
		if err := f.Close(); err != nil {
			return err
		}
		man.Shards = append(man.Shards, initialDBShard{
			Name: name, SHA256: hex.EncodeToString(hash.Sum(nil)),
			Bytes: st.Size(), Scenes: count})
		f, count = nil, 0
		return nil
	}
	openShard := func() error {
		name := fmt.Sprintf("initialdb-%03d.ndjson.gz", len(man.Shards)+1)
		var err error
		f, err = os.Create(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		hash = sha256.New()
		gz, _ = gzip.NewWriterLevel(io.MultiWriter(f, hash), gzip.BestCompression)
		bw = bufio.NewWriterSize(gz, 1<<20)
		return nil
	}
	for rows.Next() {
		var b []byte
		if rows.Scan(&b) != nil {
			continue
		}
		if f == nil {
			if err := openShard(); err != nil {
				return man, err
			}
		}
		if _, err := bw.Write(append(b, '\n')); err != nil {
			return man, err
		}
		count++
		man.Scenes++
		if count >= initialDBShardScenes {
			if err := closeShard(); err != nil {
				return man, err
			}
		}
	}
	if err := rows.Err(); err != nil {
		return man, err
	}
	if err := closeShard(); err != nil {
		return man, err
	}
	mb, _ := json.MarshalIndent(man, "", " ")
	return man, os.WriteFile(filepath.Join(dir, "manifest.json"), mb, 0o644)
}

func githubAPI(method, rawurl, token string, body io.Reader, out any) error {
	headers := map[string]string{"Accept": "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28"}
	if token != "" {
		headers["Authorization"] = "Bearer " + token
	}
	b, status, err := doHTTPTimeout(method, rawurl, body, headers, 120*time.Second)
	if err != nil {
		return err
	}
	if status < 200 || status >= 300 {
		return &httpError{Status: status, Body: string(b), URL: rawurl}
	}
	if out != nil {
		return json.Unmarshal(b, out)
	}
	return nil
}

// exportInitialDB builds shards and publishes them as a public
// GitHub Release. Needs the GitHub token from 数据库 settings
// (Contents write on the repo); without it the shards stay in
// the temp dir and the result says where.
func exportInitialDB() error {
	initialDBMu.Lock()
	if initialDBCur.Running {
		initialDBMu.Unlock()
		return fmt.Errorf("初始数据库任务正在跑：%s", initialDBCur.Message)
	}
	initialDBStop = false
	initialDBCur = initialDBJob{Kind: "export", Running: true,
		Started: time.Now().Unix(), Message: "正在打包初始数据库分片"}
	initialDBMu.Unlock()
	go func() {
		job := initialDBJobState()
		defer func() {
			job.Running = false
			initialDBSetJob(job)
			setSetting("initialdb_last_result", job.Message)
		}()
		dir := filepath.Join(os.TempDir(), "tps-initialdb")
		man, err := buildInitialDBShards(dir)
		if err != nil {
			job.Message = "打包初始数据库失败：" + err.Error()
			logError("初始数据库打包失败：%v；走 NAS 本机流量", err)
			return
		}
		repo := settingOr("initialdb_repo", "", initialDBDefaultRepo)
		token := getSetting("gh_token", "")
		if token == "" {
			job.Message = fmt.Sprintf("已打包 %d 部、%d 个分片到 %s；还没填 GitHub Token（设置 → 数据库 → 导入导出数据库），填好后点「导出并发布到 GitHub」即可公开",
				man.Scenes, len(man.Shards), dir)
			logInfo("初始数据库已打包：%d 部 %d 个分片在 %s，未填 GitHub Token 所以还没发布；走 NAS 本机流量",
				man.Scenes, len(man.Shards), dir)
			return
		}
		tag := "initialdb-" + time.Now().Format("20060102-1504")
		var rel struct {
			ID        int64  `json:"id"`
			UploadURL string `json:"upload_url"`
			HTMLURL   string `json:"html_url"`
		}
		body, _ := json.Marshal(map[string]any{
			"tag_name": tag, "name": "TPS 初始数据库 " + tag,
			"body": fmt.Sprintf("TPDB 全量场景瘦身索引，共 %d 部，%d 个分片。新建 Docker 登录后拉取即可本地筛选；封面仍走 TPDB CDN，不含任何密钥和磁力。",
				man.Scenes, len(man.Shards)),
			"prerelease": false})
		if err := githubAPI("POST",
			"https://api.github.com/repos/"+repo+"/releases",
			token, strings.NewReader(string(body)), &rel); err != nil {
			job.Message = "发布初始数据库到 GitHub 失败：" + err.Error() +
				"（分片已打包在 " + dir + "，检查 Token 对 " + repo + " 的 Contents 权限）"
			logError("初始数据库发布 GitHub 失败：%v；走 NAS 流量", err)
			return
		}
		upload := strings.Split(rel.UploadURL, "{")[0]
		names := []string{"manifest.json"}
		for _, s := range man.Shards {
			names = append(names, s.Name)
		}
		for i, name := range names {
			f, err := os.Open(filepath.Join(dir, name))
			if err != nil {
				job.Message = "发布中断，打开分片失败：" + err.Error()
				return
			}
			err = githubAPI("POST", upload+"?name="+url.QueryEscape(name),
				token, f, nil)
			f.Close()
			if err != nil {
				job.Message = fmt.Sprintf("发布中断：第 %d/%d 个文件 %s 上传失败：%v", i+1, len(names), name, err)
				logError("初始数据库分片上传失败：%s %v；走 NAS 流量", name, err)
				return
			}
			job.Done = int64(i + 1)
			job.Total = int64(len(names))
			job.Message = fmt.Sprintf("正在发布到 GitHub：第 %d/%d 个文件", i+1, len(names))
			initialDBSetJob(job)
		}
		job.Message = fmt.Sprintf("初始数据库已公开发布：%d 部、%d 个分片，%s", man.Scenes, len(man.Shards), rel.HTMLURL)
		logInfo("初始数据库已公开发布到 GitHub：%s，共 %d 部 %d 个分片；走 NAS 流量", rel.HTMLURL, man.Scenes, len(man.Shards))
	}()
	return nil
}

// ---------- import the public initial database ----------

type ghRelease struct {
	TagName string `json:"tag_name"`
	HTMLURL string `json:"html_url"`
	Assets  []struct {
		Name               string `json:"name"`
		BrowserDownloadURL string `json:"browser_download_url"`
		Size               int64  `json:"size"`
	} `json:"assets"`
}

// findInitialDBRelease returns the newest initialdb-* release
// of the public repo, or nil when none is published yet.
func findInitialDBRelease(repo, token string) (*ghRelease, error) {
	var rels []ghRelease
	if err := githubAPI("GET",
		"https://api.github.com/repos/"+repo+"/releases?per_page=30",
		token, nil, &rels); err != nil {
		return nil, err
	}
	for i := range rels {
		if strings.HasPrefix(rels[i].TagName, "initialdb-") {
			return &rels[i], nil
		}
	}
	return nil, nil
}

// importInitialDBShard streams one shard, verifying SHA256
// while importing; rows upsert idempotently so a re-import
// after a checksum failure repairs instead of duplicating.
func importInitialDBShard(rawurl string, shard initialDBShard, progress func(int64)) error {
	req, err := http.NewRequest("GET", rawurl, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := outboundClient(rawurl).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return &httpError{Status: resp.StatusCode, URL: rawurl}
	}
	hash := sha256.New()
	gz, err := gzip.NewReader(io.TeeReader(resp.Body, hash))
	if err != nil {
		return err
	}
	rd := bufio.NewReaderSize(gz, 1<<20)
	batch := make([]Scene, 0, 1000)
	var done int64
	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		if err := indexScenes(batch); err != nil {
			return err
		}
		done += int64(len(batch))
		batch = batch[:0]
		if progress != nil {
			progress(done)
		}
		return nil
	}
	for {
		if initialDBStopped() {
			return fmt.Errorf("已停止")
		}
		line, err := rd.ReadBytes('\n')
		if len(line) > 0 {
			var sc Scene
			if json.Unmarshal(line, &sc) == nil && sc.Slug != "" {
				batch = append(batch, sc)
				if len(batch) >= 1000 {
					if err := flush(); err != nil {
						return err
					}
				}
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	if err := flush(); err != nil {
		return err
	}
	if got := hex.EncodeToString(hash.Sum(nil)); shard.SHA256 != "" && got != shard.SHA256 {
		return fmt.Errorf("分片 %s 校验不过（下载可能损坏），再点一次拉取会重新下载修复", shard.Name)
	}
	return nil
}

func importInitialDB() error {
	initialDBMu.Lock()
	if initialDBCur.Running {
		initialDBMu.Unlock()
		return fmt.Errorf("初始数据库任务正在跑：%s", initialDBCur.Message)
	}
	initialDBStop = false
	initialDBCur = initialDBJob{Kind: "import", Running: true,
		Started: time.Now().Unix(), Message: "正在找公开初始数据库"}
	initialDBMu.Unlock()
	go func() {
		job := initialDBJobState()
		defer func() {
			job.Running = false
			initialDBSetJob(job)
			setSetting("initialdb_last_result", job.Message)
		}()
		repo := settingOr("initialdb_repo", "", initialDBDefaultRepo)
		rel, err := findInitialDBRelease(repo, getSetting("gh_token", ""))
		if err != nil {
			job.Message = "找公开初始数据库失败：" + err.Error() +
				"，可以先跳过正常使用，后台全量拉取会慢慢补齐"
			logWarn("初始数据库拉取失败：%v；可跳过降级使用，走 NAS 流量", err)
			return
		}
		if rel == nil {
			job.Message = "公开仓库 " + repo + " 还没发布初始数据库，可以先跳过正常使用；填好 TPDB Key 后后台会全量拉取，拉完在设置 → 数据库 → 初始数据库点导出发布"
			logInfo("初始数据库：公开仓库 %s 暂无 initialdb 发布，先跳过降级使用，后台全量拉取补齐；走 NAS 流量", repo)
			return
		}
		assets := map[string]string{}
		for _, a := range rel.Assets {
			assets[a.Name] = a.BrowserDownloadURL
		}
		manURL, ok := assets["manifest.json"]
		if !ok {
			job.Message = "初始数据库发布里没有 manifest.json，无法拉取，可以先跳过"
			return
		}
		var man initialDBManifest
		if err := githubAPI("GET", manURL, "", nil, &man); err != nil {
			job.Message = "下载初始数据库清单失败：" + err.Error() + "，可以先跳过"
			return
		}
		job.Total = man.Scenes
		var base int64
		for i, shard := range man.Shards {
			shardURL, ok := assets[shard.Name]
			if !ok {
				job.Message = "初始数据库缺分片 " + shard.Name + "，无法拉取，可以先跳过"
				return
			}
			job.Message = fmt.Sprintf("正在拉取初始数据库：第 %d/%d 个分片", i+1, len(man.Shards))
			initialDBSetJob(job)
			err := importInitialDBShard(shardURL, shard, func(done int64) {
				j := initialDBJobState()
				j.Done = base + done
				j.Message = fmt.Sprintf("正在拉取初始数据库：第 %d/%d 个分片，已入库 %d/%d 部",
					i+1, len(man.Shards), j.Done, man.Scenes)
				initialDBSetJob(j)
			})
			if err != nil {
				job.Message = "拉取初始数据库中断：" + err.Error() +
					"，已入库的都在，再点一次接着拉；也可以先跳过正常使用"
				logWarn("初始数据库拉取中断：%v，已入库 %d 部；走 NAS 流量", err, initialDBCount())
				return
			}
			base += int64(shard.Scenes)
		}
		setSetting("initialdb_imported_at", time.Now().Format("2006-01-02 15:04:05"))
		setSetting("initialdb_skipped", "")
		job.Done = initialDBCount()
		job.Message = fmt.Sprintf("初始数据库拉取完成，共 %d 部场景已在本地，筛选走本地查表", job.Done)
		logInfo("初始数据库拉取完成：%s，共 %d 部；走 NAS 流量", rel.HTMLURL, job.Done)
		go rebuildSceneIndexEmby()
	}()
	return nil
}

// ---------- local global filtering ----------

// localListScenesGlobal answers the global 资源/Emby filter
// from scene_index in SQL once the index is complete. It
// returns ok=false (caller falls back to the page scan) when
// the index is partial or the filter uses criteria the index
// cannot express exactly (hash, favourite/collected marks).
func localListScenesGlobal(page, perPage int, f Filters) (map[string]any, bool) {
	if pool == nil || !initialDBReady() {
		return nil, false
	}
	if f.Hash != "" || f.Favourite != "" || f.Collected != "" {
		return nil, false
	}
	if f.Emby != "" && getSetting("initialdb_emby_built_at", "") == "" {
		return nil, false
	}
	where := []string{"TRUE"}
	args := []any{}
	add := func(cond string, vals ...any) {
		for _, v := range vals {
			args = append(args, v)
			cond = strings.Replace(cond, "?", fmt.Sprintf("$%d", len(args)), 1)
		}
		where = append(where, cond)
	}
	if f.SiteID != 0 {
		add("si.site_id=?", f.SiteID)
	} else if f.Site != "" {
		add("si.site ILIKE ?", "%"+f.Site+"%")
	}
	perfs := f.Performers
	if f.PerformerID != 0 {
		perfs = append([]TagRef{{ID: f.PerformerID, Name: f.Performer}}, perfs...)
	}
	perfCond := func(p TagRef) {
		if p.ID != 0 {
			add(`EXISTS(SELECT 1 FROM scene_index_performers sp
				WHERE sp.slug=si.slug AND sp.performer_id=?)`, p.ID)
		} else if p.Name != "" {
			add(`EXISTS(SELECT 1 FROM scene_index_performers sp
				WHERE sp.slug=si.slug AND sp.name ILIKE ?)`, p.Name)
		}
	}
	if f.PerformerAnd {
		for _, p := range perfs {
			perfCond(p)
		}
	} else if len(perfs) > 0 {
		ids := []string{}
		for _, p := range perfs {
			if p.ID != 0 {
				ids = append(ids, strconv.FormatInt(p.ID, 10))
			}
		}
		if len(ids) > 0 {
			where = append(where, `EXISTS(SELECT 1 FROM scene_index_performers sp
				WHERE sp.slug=si.slug AND sp.performer_id IN (`+strings.Join(ids, ",")+`))`)
		}
	}
	if f.Performer != "" && f.PerformerID == 0 && len(f.Performers) == 0 {
		add(`EXISTS(SELECT 1 FROM scene_index_performers sp
			WHERE sp.slug=si.slug AND sp.name ILIKE ?)`, "%"+f.Performer+"%")
	}
	tags := f.Tags
	if f.TagID != 0 {
		tags = append([]TagRef{{ID: f.TagID, Name: f.Tag}}, tags...)
	}
	for _, t := range tags {
		if t.ID != 0 {
			add(`EXISTS(SELECT 1 FROM scene_index_tags st
				WHERE st.slug=si.slug AND st.tag_id=?)`, t.ID)
		} else if t.Name != "" {
			add(`EXISTS(SELECT 1 FROM scene_index_tags st
				WHERE st.slug=si.slug AND st.name ILIKE ?)`, t.Name)
		}
	}
	if f.Tag != "" && f.TagID == 0 && len(f.Tags) == 0 {
		add(`EXISTS(SELECT 1 FROM scene_index_tags st
			WHERE st.slug=si.slug AND st.name ILIKE ?)`, "%"+f.Tag+"%")
	}
	genders := f.Genders
	if f.Gender != "" {
		genders = append([]string{f.Gender}, genders...)
	}
	for _, g := range genders {
		add(`EXISTS(SELECT 1 FROM scene_index_performers sp
			WHERE sp.slug=si.slug AND upper(sp.gender)=upper(?))`, g)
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
		add("si.director ILIKE ?", "%"+d+"%")
	}
	if f.Date != "" {
		op := f.DateOp
		if op != "=" && op != ">=" && op != "<=" && op != ">" && op != "<" {
			op = "="
		}
		add("si.date "+op+" ?", f.Date)
	}
	if f.DateFrom != "" {
		add("si.date >= ?", f.DateFrom)
	}
	if f.DateTo != "" {
		add("si.date <= ? AND si.date <> ''", f.DateTo)
	}
	if f.DurationMin > 0 {
		op := f.DurationOp
		if op != "=" && op != ">=" && op != "<=" && op != ">" && op != "<" {
			op = ">="
		}
		add("si.duration "+op+" ?", f.DurationMin*60)
	}
	if f.DurMin > 0 {
		add("si.duration >= ?", f.DurMin*60)
	}
	if f.DurMax > 0 {
		add("si.duration <= ? AND si.duration > 0", f.DurMax*60)
	}
	if f.Q != "" && !f.hasEntityFilter() {
		switch f.SearchType {
		case "title":
			add("si.title ILIKE ?", "%"+f.Q+"%")
		case "code":
			add("(si.code ILIKE ? OR si.external_id ILIKE ?)",
				"%"+f.Q+"%", "%"+f.Q+"%")
		default:
			add(`(si.title ILIKE ? OR si.site ILIKE ? OR EXISTS(
				SELECT 1 FROM scene_index_performers sp
				WHERE sp.slug=si.slug AND sp.name ILIKE ?))`,
				"%"+f.Q+"%", "%"+f.Q+"%", "%"+f.Q+"%")
		}
	}
	if f.Exclude != "" {
		add("si.title NOT ILIKE ?", "%"+f.Exclude+"%")
	}
	switch f.Resource {
	case "has":
		where = append(where, `EXISTS(SELECT 1 FROM resource_cache rc
			WHERE rc.code LIKE '%'||si.resource_key AND EXISTS(
			  SELECT 1 FROM jsonb_array_elements(
			    CASE WHEN jsonb_typeof(rc.data->'items')='array'
			         THEN rc.data->'items' ELSE '[]'::jsonb END) elem
			  WHERE elem->>'match_status' IS DISTINCT FROM 'mismatch'))`)
	case "none":
		where = append(where, `NOT EXISTS(SELECT 1 FROM resource_cache rc
			WHERE rc.code LIKE '%'||si.resource_key AND EXISTS(
			  SELECT 1 FROM jsonb_array_elements(
			    CASE WHEN jsonb_typeof(rc.data->'items')='array'
			         THEN rc.data->'items' ELSE '[]'::jsonb END) elem
			  WHERE elem->>'match_status' IS DISTINCT FROM 'mismatch'))`)
	}
	switch f.Emby {
	case "has":
		where = append(where,
			`EXISTS(SELECT 1 FROM scene_index_emby se WHERE se.slug=si.slug)`)
	case "none":
		where = append(where,
			`NOT EXISTS(SELECT 1 FROM scene_index_emby se WHERE se.slug=si.slug)`)
	}
	order := "si.date DESC, si.slug"
	switch f.sortOrder() {
	case "former_released":
		order = "si.date ASC, si.slug"
	case "recently_created":
		order = "si.created DESC, si.slug"
	case "former_created":
		order = "si.created ASC, si.slug"
	case "duration_desc":
		order = "si.duration DESC, si.slug"
	case "duration_asc":
		order = "si.duration ASC, si.slug"
	case "recently_updated", "former_updated":
		order = "si.updated DESC, si.slug"
	}
	cond := strings.Join(where, " AND ")
	ctx := context.Background()
	var total int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM scene_index si WHERE `+cond, args...).Scan(&total); err != nil {
		logWarn("全局筛选本地查表失败，回退逐页扫描：%v；走 NAS 本机流量", err)
		return nil, false
	}
	if page < 1 {
		page = 1
	}
	lastPage := lastPageFor(total, perPage)
	if page > lastPage {
		page = lastPage
	}
	rows, err := pool.Query(ctx,
		`SELECT si.data FROM scene_index si WHERE `+cond+
			` ORDER BY `+order+fmt.Sprintf(" LIMIT %d OFFSET %d",
			perPage, (page-1)*perPage), args...)
	if err != nil {
		return nil, false
	}
	defer rows.Close()
	items := []Scene{}
	for rows.Next() {
		var b []byte
		if rows.Scan(&b) != nil {
			continue
		}
		var sc Scene
		if json.Unmarshal(b, &sc) == nil {
			ensureSlices(&sc)
			items = append(items, sc)
		}
	}
	var marksWG sync.WaitGroup
	marksWG.Add(1)
	go func() { defer marksWG.Done(); applyResourceCounts(items) }()
	applyMarks(items)
	applyEmbyMarks(items)
	marksWG.Wait()
	logInfo("全局筛选：资源=%s Emby=%s，本地初始数据库查表，符合 %d 部，本页 %d 部；走 NAS 本机流量",
		f.Resource, f.Emby, total, len(items))
	return map[string]any{
		"items": items, "last_page": lastPage, "total": total,
		"errors": []string{}, "page": page, "per_page": perPage,
		"unfiltered": total, "sort": f.sortOrder(),
		"fetched_at":    time.Now().Format("15:04:05"),
		"first_created": "", "from_nas_cache": true,
		"global_scanned": total, "global_total": total,
	}, true
}

// ---------- incremental upkeep ----------

// initialDBIncremental pulls the newest-created scenes until
// it reaches ones already indexed, and once a day rechecks
// the last 30 days of release dates for late edits.
func initialDBIncremental() {
	key := getSetting("tpdb_key", "TPDB_API_KEY")
	if key == "" || initialDBJobState().Running {
		return
	}
	for page := 1; page <= 20; page++ {
		items, _, _, err := tpdbScenesChunk(
			Filters{Sort: "recently_created"}, page, 100, false)
		if err != nil || len(items) == 0 {
			return
		}
		known := 0
		for _, sc := range items {
			var n int
			_ = pool.QueryRow(context.Background(),
				`SELECT count(*) FROM scene_index WHERE slug=$1`, sc.Slug).Scan(&n)
			if n > 0 {
				known++
			}
		}
		_ = indexScenes(items)
		if known == len(items) {
			break
		}
	}
	today := time.Now().Format("2006-01-02")
	if getSetting("initialdb_recheck_day", "") != today {
		setSetting("initialdb_recheck_day", today)
		c := &initialDBCrawler{key: key}
		from := time.Now().AddDate(0, 0, -30)
		to := time.Now().AddDate(2, 0, 0)
		if err := c.crawlRange(from, to, true); err != nil {
			logWarn("初始数据库近 30 天复查中断：%v，明天再复查；走 NAS 流量", err)
		} else {
			logInfo("初始数据库近 30 天复查完成，本地共 %d 部；走 NAS 流量", initialDBCount())
		}
	}
}

func initialDBScheduler() {
	for {
		time.Sleep(5 * time.Minute)
		if initialDBReady() {
			initialDBIncremental()
		}
	}
}

// backfillSceneIndexOnce indexes everything already in
// scene_cache so existing installs start with a warm index.
func backfillSceneIndexOnce() {
	if getSetting("initialdb_backfilled", "") == "1" {
		return
	}
	rows, err := pool.Query(context.Background(),
		`SELECT data FROM scene_cache`)
	if err != nil {
		return
	}
	defer rows.Close()
	batch := make([]Scene, 0, 1000)
	total := 0
	for rows.Next() {
		var b []byte
		if rows.Scan(&b) != nil {
			continue
		}
		var sc Scene
		if json.Unmarshal(b, &sc) == nil && sc.Slug != "" {
			batch = append(batch, sc)
			if len(batch) >= 1000 {
				_ = indexScenes(batch)
				total += len(batch)
				batch = batch[:0]
			}
		}
	}
	_ = indexScenes(batch)
	total += len(batch)
	setSetting("initialdb_backfilled", "1")
	if total > 0 {
		logInfo("初始数据库：已把本地缓存的 %d 部场景补进场景索引；走 NAS 本机流量", total)
	}
}

// initInitialDB starts the index worker, backfill, scheduler,
// and — once a TPDB key exists and the index is incomplete —
// the background full crawl (the user's 全量 decision). A
// skipped first-login prompt does not stop the crawl; skip
// only means "let me in now, fill it in the background".
func initInitialDB() {
	go func() {
		for items := range indexQueue {
			_ = indexScenes(items)
		}
	}()
	go func() {
		backfillSceneIndexOnce()
		go initialDBScheduler()
		if initialDBReady() {
			go rebuildSceneIndexEmby()
			return
		}
		if getSetting("tpdb_key", "TPDB_API_KEY") != "" &&
			getSetting("initialdb_crawl_disabled", "") != "1" {
			if err := startInitialDBCrawl(); err != nil {
				logInfo("初始数据库后台全量拉取未启动：%s", err.Error())
			} else {
				logInfo("初始数据库：本地索引不完整，后台全量拉取 TPDB 全部场景（按日期分区、断点续爬、限流自动暂停），拉完筛选走本地查表；走 NAS 流量")
			}
		}
	}()
}

// ---------- HTTP ----------

func initialDBHandler(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	writeJSON := func(v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	switch {
	case path == "/api/initialdb/status" && r.Method == "GET":
		writeJSON(initialDBStatus())
	case path == "/api/initialdb/crawl" && r.Method == "POST":
		setSetting("initialdb_crawl_disabled", "")
		if err := startInitialDBCrawl(); err != nil {
			writeJSON(map[string]any{"ok": false, "message": err.Error(),
				"status": initialDBStatus()})
			return
		}
		writeJSON(map[string]any{"ok": true,
			"message": "后台全量拉取已开始，按日期分区、断点续爬，关掉页面也会继续",
			"status":  initialDBStatus()})
	case path == "/api/initialdb/import" && r.Method == "POST":
		if err := importInitialDB(); err != nil {
			writeJSON(map[string]any{"ok": false, "message": err.Error(),
				"status": initialDBStatus()})
			return
		}
		writeJSON(map[string]any{"ok": true,
			"message": "正在拉取公开初始数据库，进度在这里看，关掉页面也会继续",
			"status":  initialDBStatus()})
	case path == "/api/initialdb/export" && r.Method == "POST":
		if err := exportInitialDB(); err != nil {
			writeJSON(map[string]any{"ok": false, "message": err.Error(),
				"status": initialDBStatus()})
			return
		}
		writeJSON(map[string]any{"ok": true,
			"message": "正在打包初始数据库分片并发布到公开 GitHub",
			"status":  initialDBStatus()})
	case path == "/api/initialdb/stop" && r.Method == "POST":
		stopInitialDBJob()
		writeJSON(map[string]any{"ok": true,
			"message": "正在停止，已入库的都存好了，再开始会接着拉",
			"status":  initialDBStatus()})
	case path == "/api/initialdb/skip" && r.Method == "POST":
		setSetting("initialdb_skipped", "1")
		logInfo("初始数据库：用户选择先跳过，正常使用，后台全量拉取继续补齐；走 NAS 本机流量")
		writeJSON(map[string]any{"ok": true,
			"message": "已跳过，先正常用，后台会慢慢把初始数据库补齐",
			"status":  initialDBStatus()})
	default:
		http.NotFound(w, r)
	}
}

// sortedInitialDBShards is a small helper kept for tests of
// manifest ordering.
func sortedInitialDBShards(m initialDBManifest) []string {
	names := make([]string, 0, len(m.Shards))
	for _, s := range m.Shards {
		names = append(names, s.Name)
	}
	sort.Strings(names)
	return names
}
