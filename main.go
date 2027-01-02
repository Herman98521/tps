// TPS (ThePornStash) - self-hosted western scene browser + 115 offline downloader.
// Go + Postgres. TPDB mirror: scene lists/details are permanently
// cached on the NAS and refreshed in the background; magnet
// resources are cached permanently too.
// Resources: AvGood / JavDB / SkrBT magnet search by derived code.
// Download: 115 offline task API with cookie or QR-code login.
package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed assets/logo.png
var logoPNG []byte

// THEPornS wordmark (transparent background, wordmark_data.go):
// header brand and login page. The square logo above stays the
// favicon/container icon, where a wide wordmark would be unreadable.

// Builtin default avatar: a fresh Docker install shows this in the
// top bar / sidebar until the user uploads or picks their own in
// settings -> system (stored in the settings table as "avatar").
//
//go:embed assets/default-avatar.svg
var defaultAvatarSVG []byte

// Real multi-size ICO (16-64, ~15KB: some probers cap icon size) + small PNGs: Docker Copilot and other
// panels probe /favicon.ico on the container port and may reject a
// 512px PNG served under an .ico name, so each icon route serves its
// own correctly-typed, right-sized file.
//
//go:embed assets/favicon-16.png
var favicon16PNG []byte

//go:embed assets/favicon-32.png
var favicon32PNG []byte

//go:embed assets/favicon-64.png
var favicon64PNG []byte

//go:embed assets/favicon-180.png
var favicon180PNG []byte

//go:embed assets/favicon-192.png
var favicon192PNG []byte

//go:embed assets/favicon.svg
var faviconSVG []byte

const version = "2027.01.03-0047"

const userAgent = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36"

var (
	pool        *pgxpool.Pool
	appPassword = os.Getenv("APP_PASSWORD")
	httpClient  = &http.Client{Timeout: 35 * time.Second, Transport: &http.Transport{
		Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true,
		IdleConnTimeout: 30 * time.Second, MaxIdleConns: 20, MaxIdleConnsPerHost: 4,
	}}
)

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		logError("系统启动失败：未设置 DATABASE_URL，无法连接 Postgres。请在 compose 里设置 DATABASE_URL（例 postgres://tps:密码@postgres:5432/tps?sslmode=disable），改完重建 tps 容器")
	}
	// Retry until Postgres is ready (compose starts DB and app together).
	dbStart := time.Now()
	for attempt := 1; ; attempt++ {
		if dsn != "" {
			p, err := pgxpool.New(context.Background(), dsn)
			schemaErr := false
			if err == nil {
				if err = p.Ping(context.Background()); err == nil {
					if err = initDB(p); err != nil {
						schemaErr = true
					} else {
						pool = p
						backfillCollectedFromRSS()
						rebuildCollectedSnapshotsOnce()
						migrateKnownSceneAliasRows()
						var pgVersion string
						var tableCount int
						_ = pool.QueryRow(context.Background(), `SELECT version()`).Scan(&pgVersion)
						_ = pool.QueryRow(context.Background(), `SELECT count(*) FROM information_schema.tables WHERE table_schema='public'`).Scan(&tableCount)
						if i := strings.Index(pgVersion, " on "); i > 0 {
							pgVersion = pgVersion[:i]
						}
						logInfo("Postgres 数据库连接成功：%s，地址 %s，共 %d 张表，表结构已就绪；连接和建表耗时 %s（第 %d 次尝试）", pgVersion, logHostPath(dsn), tableCount, fmtElapsed(time.Since(dbStart)), attempt)
						break
					}
				}
				p.Close()
			}
			if schemaErr {
				// Ping worked, so the database is up: this is a
				// schema/migration failure, not a not-ready DB.
				// Say so instead of sending the user to check
				// the postgres container and DATABASE_URL.
				logWarn("数据库表结构初始化失败（数据库本身已连接，不是没启动）：第 %d 次尝试失败，已等 %s，3 秒后重试。原因：%v", attempt, fmtElapsed(time.Since(dbStart)), err)
			} else {
				logWarn("等待 Postgres 数据库就绪：第 %d 次尝试失败，已等 %s，3 秒后重试。原因：%v。先检查 tps-postgres 容器是否启动、DATABASE_URL 地址和密码是否正确", attempt, fmtElapsed(time.Since(dbStart)), err)
			}
		}
		time.Sleep(3 * time.Second)
	}
	migrateLegacyUserResources()       // old user-system uploads -> resource_cache (once)
	backfillRedirectRecordsFromCache() // 历史转投成功也显示标签/直达按钮
	backfillRedirectSearchPending()
	go sweepHistoricalMismatchRedirects() // upgrade: re-match all cached mismatch resources once
	startPreviewPrefetchWorkers()         // resume the persisted unpack backlog
	startBatchSearchWorker()              // resume queued background batch search
	go sceneCacheScheduler()              // cron pull-new for the permanent NAS scene cache
	go dbShareScheduler()                 // weekly GitHub export + database-source updates
	go rssScheduler()                     // RSS cron auto-refresh + TG summary
	initInitialDB()                       // 初始数据库：本地场景索引+后台全量拉取
	mux := http.NewServeMux()
	mux.HandleFunc("/", gzipMiddleware(handle))
	cfg := loadNetConfig()
	plugins := listPlugins(false)
	enabledPlugins := 0
	for _, p := range plugins {
		if p.Enabled {
			enabledPlugins++
		}
	}
	var previewQueued, batchQueued int
	_ = pool.QueryRow(context.Background(), `SELECT count(*) FROM preview_backlog`).Scan(&previewQueued)
	_ = pool.QueryRow(context.Background(), `SELECT count(*) FROM batch_search_items WHERE status IN ('pending','running')`).Scan(&batchQueued)
	logInfo("系统启动完成：TPS %s，监听端口 %s；站点登录密码%s，TPDB API Key %s，115 登录信息%s；插件共 %d 个（已开启 %d 个）；NAS 代理%s，trawl %s，FlareSolverr %s，qBittorrent %s；后台待解包 %d 条，批量搜索待处理 %d 部，自动获取和定时任务已就绪", version, port, logConfigured(appPassword != ""), logConfigured(getSetting("tpdb_key", "TPDB_API_KEY") != ""), logConfigured(cookie115() != ""), len(plugins), enabledPlugins, logConfigured(cfg.ProxyURL != ""), logConfigured(cfg.TrawlURL != ""), logConfigured(cfg.FlareURL != ""), logConfigured(cfg.QBURL != ""), previewQueued, batchQueued)
	log.Fatal(http.ListenAndServe("0.0.0.0:"+port, mux))
}

func initDB(p *pgxpool.Pool) error {
	_, err := p.Exec(context.Background(), `
CREATE TABLE IF NOT EXISTS settings(k TEXT PRIMARY KEY, v TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS dirs(id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL, path_id TEXT NOT NULL, path_name TEXT NOT NULL DEFAULT '', is_default BOOLEAN NOT NULL DEFAULT FALSE);
CREATE TABLE IF NOT EXISTS rules(id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL DEFAULT '', field TEXT NOT NULL, operator TEXT NOT NULL DEFAULT 'contains', value TEXT NOT NULL DEFAULT '', dir_id BIGINT NOT NULL, priority INT NOT NULL DEFAULT 100, enabled BOOLEAN NOT NULL DEFAULT TRUE);
CREATE TABLE IF NOT EXISTS tasks(id BIGSERIAL PRIMARY KEY, created BIGINT NOT NULL, title TEXT, magnet TEXT, dir_name TEXT, status TEXT, message TEXT);
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS infohash TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS scene_slug TEXT NOT NULL DEFAULT '';
ALTER TABLE tasks ADD COLUMN IF NOT EXISTS resource_name TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS tasks_infohash_idx ON tasks(infohash);
UPDATE tasks SET infohash=COALESCE(lower(substring(lower(magnet) from 'btih:([a-z0-9]{32,40})')),'') WHERE infohash='' AND magnet LIKE '%btih:%';
CREATE TABLE IF NOT EXISTS resource_cache(code TEXT PRIMARY KEY, data JSONB NOT NULL, created BIGINT NOT NULL);
CREATE TABLE IF NOT EXISTS preview_cache(infohash TEXT PRIMARY KEY, data JSONB NOT NULL, created BIGINT NOT NULL);
CREATE TABLE IF NOT EXISTS preview_failures(infohash TEXT PRIMARY KEY, reason TEXT NOT NULL DEFAULT '', failed BIGINT NOT NULL DEFAULT 0, attempts INT NOT NULL DEFAULT 0);
ALTER TABLE preview_failures ADD COLUMN IF NOT EXISTS attempts INT NOT NULL DEFAULT 0;
UPDATE preview_failures SET attempts=1 WHERE attempts=0 AND reason<>'';
CREATE TABLE IF NOT EXISTS preview_backlog(infohash TEXT PRIMARY KEY, magnet TEXT NOT NULL DEFAULT '', priority INT NOT NULL DEFAULT 0, queued BIGINT NOT NULL DEFAULT 0, not_before BIGINT NOT NULL DEFAULT 0, scene_label TEXT NOT NULL DEFAULT '');
ALTER TABLE preview_backlog ADD COLUMN IF NOT EXISTS scene_label TEXT NOT NULL DEFAULT '';
UPDATE preview_backlog SET not_before=0 WHERE not_before>0;
CREATE TABLE IF NOT EXISTS marks(k TEXT PRIMARY KEY, favourite BOOLEAN NOT NULL DEFAULT FALSE, collected BOOLEAN NOT NULL DEFAULT FALSE);
CREATE TABLE IF NOT EXISTS plugins(id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL UNIQUE, version TEXT NOT NULL DEFAULT '1.0.0', description TEXT NOT NULL DEFAULT '', data JSONB NOT NULL, enabled BOOLEAN NOT NULL DEFAULT TRUE, created BIGINT NOT NULL DEFAULT 0, updated BIGINT NOT NULL DEFAULT 0, sort_order BIGINT NOT NULL DEFAULT 0);
ALTER TABLE plugins ADD COLUMN IF NOT EXISTS sort_order BIGINT NOT NULL DEFAULT 0;`+crawlDDL+batchSearchDDL+sceneCacheDDL+rssDDL+collectedDDL+redirectDDL+initialDBDDL)
	if err != nil {
		return err
	}
	// Card-mark counts look resource_cache rows up by their
	// final ":<scene>" segment; without this expression index
	// every list load and 3s mark poll seq-scanned the whole
	// cache table (large JSONB rows included). Best-effort:
	// if index creation ever fails the query still works.
	_, _ = p.Exec(context.Background(),
		`CREATE INDEX IF NOT EXISTS resource_cache_scene_seg_idx ON resource_cache ((substring(code from ':[^:]*$')))`)
	// Only matched resources are background-unpacked (user,
	// 2026-12-30). One-time cleanup: drop backlog rows queued by
	// older versions whose hash only ever appears as a mismatch
	// row in resource_cache; a hash matched on any other scene
	// (or not in the cache at all, e.g. a manual 预览 retry)
	// stays queued. Best-effort, runs once (settings marker).
	var purged string
	if err := p.QueryRow(context.Background(),
		`SELECT v FROM settings WHERE k='unpack_matched_only_purge'`).Scan(&purged); err != nil {
		tag, derr := p.Exec(context.Background(), `
DELETE FROM preview_backlog b
WHERE EXISTS (
  SELECT 1 FROM resource_cache rc,
    jsonb_array_elements(CASE WHEN jsonb_typeof(rc.data->'items') = 'array'
                              THEN rc.data->'items' ELSE '[]'::jsonb END) AS elem
  WHERE lower(COALESCE(NULLIF(elem->>'hash',''), '')) = b.infohash
     OR lower(COALESCE(elem->>'magnet','')) LIKE '%urn:btih:' || b.infohash || '%')
AND NOT EXISTS (
  SELECT 1 FROM resource_cache rc,
    jsonb_array_elements(CASE WHEN jsonb_typeof(rc.data->'items') = 'array'
                              THEN rc.data->'items' ELSE '[]'::jsonb END) AS elem
  WHERE (lower(COALESCE(NULLIF(elem->>'hash',''), '')) = b.infohash
     OR lower(COALESCE(elem->>'magnet','')) LIKE '%urn:btih:' || b.infohash || '%')
    AND elem->>'match_status' IS DISTINCT FROM 'mismatch')`)
		if derr == nil {
			_, _ = p.Exec(context.Background(),
				`INSERT INTO settings(k,v) VALUES('unpack_matched_only_purge','1')
				 ON CONFLICT(k) DO UPDATE SET v='1'`)
			if tag.RowsAffected() > 0 {
				logInfo("后台解包队列清理：只解包匹配的上的资源，已移除旧队列里只有不匹配记录的 %d 条（同一磁力在别的影片匹配的保留）", tag.RowsAffected())
			}
		}
	}
	return nil
}

// ---------- settings ----------
// In-memory settings cache: getSetting ran a DB query on every TPDB
// request (API key, proxy, ...), several per page load. Values change
// only through setSetting (settings page), which updates the cache;
// env overrides still win and are read live.
var settingCache sync.Map // k -> string

func getSetting(k, env string) string {
	if env != "" {
		if v := os.Getenv(env); v != "" {
			return v
		}
	}
	if v, ok := settingCache.Load(k); ok {
		return v.(string)
	}
	if pool == nil {
		return ""
	}
	var v string
	err := pool.QueryRow(context.Background(), `SELECT v FROM settings WHERE k=$1`, k).Scan(&v)
	if err != nil {
		return ""
	}
	settingCache.Store(k, v)
	return v
}

func setSetting(k, v string) {
	settingCache.Store(k, v)
	invalidateLogSecrets() // sanitizeLog secret cache picks the new value up on the next line
	if pool == nil {
		return
	}
	_, _ = pool.Exec(context.Background(),
		`INSERT INTO settings(k,v) VALUES($1,$2) ON CONFLICT(k) DO UPDATE SET v=excluded.v`, k, v)
}

// ---------- http helpers ----------
type httpError struct {
	Status int
	Body   string
	URL    string
	// RetryAfter is the parsed Retry-After response header
	// (429/503), 0 when absent. Batch search honours it when
	// pausing a rate-limited source.
	RetryAfter time.Duration
}

func (e *httpError) Error() string {
	return fmt.Sprintf("HTTP %d (%s): %s", e.Status, e.URL, truncate(e.Body, 160))
}

// parseRetryAfter parses a Retry-After header value: delta-seconds
// or an HTTP date. Returns 0 when absent/unparseable/past.
func parseRetryAfter(v string, now time.Time) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs > 0 {
			return time.Duration(secs) * time.Second
		}
		return 0
	}
	if t, err := http.ParseTime(v); err == nil {
		if d := t.Sub(now); d > 0 {
			return d
		}
	}
	return 0
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

func doHTTP(method, rawurl string, body io.Reader, headers map[string]string) ([]byte, int, error) {
	return doHTTPTimeout(method, rawurl, body, headers, 0)
}

func doHTTPTimeout(method, rawurl string, body io.Reader, headers map[string]string, timeout time.Duration) ([]byte, int, error) {
	b, status, _, err := doHTTPTimeoutH(method, rawurl, body, headers, timeout)
	return b, status, err
}

// doHTTPTimeoutH also returns response headers (Age / CF-Cache-Status
// logging for upstream cache diagnosis).
func doHTTPTimeoutH(method, rawurl string, body io.Reader, headers map[string]string, timeout time.Duration) ([]byte, int, http.Header, error) {
	ctx := context.Background()
	if timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, method, rawurl, body)
	if err != nil {
		return nil, 0, nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "application/json,text/html,*/*")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := outboundClient(rawurl).Do(req)
	if err != nil {
		return nil, 0, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	return b, resp.StatusCode, resp.Header, err
}

func httpJSON(method, rawurl string, body io.Reader, headers map[string]string, out any) error {
	return httpJSONTimeout(method, rawurl, body, headers, out, 0)
}

func httpJSONTimeout(method, rawurl string, body io.Reader, headers map[string]string, out any, timeout time.Duration) error {
	_, err := httpJSONTimeoutH(method, rawurl, body, headers, out, timeout)
	return err
}

func httpJSONTimeoutH(method, rawurl string, body io.Reader, headers map[string]string, out any, timeout time.Duration) (http.Header, error) {
	b, status, hdr, err := doHTTPTimeoutH(method, rawurl, body, headers, timeout)
	if err != nil {
		return hdr, err
	}
	if status < 200 || status >= 300 {
		return hdr, &httpError{Status: status, Body: string(b), URL: rawurl, RetryAfter: parseRetryAfter(hdr.Get("Retry-After"), time.Now())}
	}
	if out != nil {
		if err := json.Unmarshal(b, out); err != nil {
			return hdr, fmt.Errorf("解析响应失败 (%s): %w", rawurl, err)
		}
	}
	return hdr, nil
}

// tpdbRetrySleep is a var so tests can skip the backoff.
var tpdbRetrySleep = time.Sleep

// isTransientTPDBError: EOF / reset / timeout / 5xx are worth a
// retry. 429 is NOT retried here: retrying a rate limit four
// times in 2.4s only digs the hole deeper (initial-database
// crawl log 2027-01-03); callers pause and slow down instead. (stale keep-alive connections through the LAN proxy are the
// usual EOF cause: the proxy closes idle tunnels, Go reuses the dead
// connection once and the request dies with EOF). 4xx like 401/404
// will not fix themselves, so they return immediately.
func isTransientTPDBError(err error) bool {
	var he *httpError
	if errors.As(err, &he) {
		return he.Status >= 500
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	msg := err.Error()
	for _, frag := range []string{"EOF", "connection reset", "broken pipe",
		"TLS handshake timeout", "i/o timeout", "deadline exceeded",
		"server closed idle connection", "connection refused"} {
		if strings.Contains(msg, frag) {
			return true
		}
	}
	return false
}

// tpdbJSON GETs one TPDB endpoint with retry: up to 4 attempts,
// backoff 0.2s/0.6s/1.5s, a fresh cache-bust URL per attempt (makeURL),
// and idle connections dropped between attempts so a stale pooled
// connection (the EOF source) is never reused twice.
func tpdbJSON(makeURL func() string, key string, out any, timeout time.Duration) (http.Header, error) {
	backoff := []time.Duration{200 * time.Millisecond, 600 * time.Millisecond, 1500 * time.Millisecond}
	var hdr http.Header
	var err error
	for attempt := 0; ; attempt++ {
		tpdbGateWait() // shared spacing while the initial-db crawl runs
		rawurl := makeURL()
		hdr, err = httpJSONTimeoutH("GET", rawurl, nil, tpdbHeaders(key), out, timeout)
		if err == nil {
			if attempt > 0 {
				logInfo("TPDB 请求重试成功：接口 %s，第 %d 次尝试成功，NAS 流量恢复正常", logHostPath(rawurl), attempt+1)
			}
			return hdr, nil
		}
		if attempt >= len(backoff) || !isTransientTPDBError(err) {
			return hdr, err
		}
		logWarn("TPDB 请求失败：接口 %s，原因 %v；已丢弃旧连接，%s 后换新连接重试（下一次是第 %d/%d 次）", logHostPath(rawurl), err, backoff[attempt], attempt+2, len(backoff)+1)
		outboundClient(rawurl).CloseIdleConnections()
		tpdbRetrySleep(backoff[attempt])
	}
}

// tpdbHeaders: just the auth header. The old no-cache request
// headers forced every TPDB call past the CDN to the origin, which
// is why TPS felt slower than the TPDB site itself (the site rides
// the CDN). Freshness is bounded by the _cb bucket below instead.
func tpdbHeaders(key string) map[string]string {
	return map[string]string{"Authorization": "Bearer " + key}
}

// cacheBust adds a _cb param bucketed to 30 seconds. TPDB's API is
// fronted by a CDN that caches by exact URL with a long TTL:
// page=1&per_page=20&orderBy=most_relevant was served stale for ~2h
// (verified 2026-12-28). A unique _cb per request fixed freshness
// but made every call a CDN MISS to the origin — slow. Bucketing
// _cb to 30s keeps staleness under ~30s (the bucket URL is first
// seen at the bucket start, then the bucket rolls) while repeat
// calls inside the bucket (pagination, back/forward, detail +
// similar, several users) hit the CDN like the official site.
// Explicit refresh (force) uses a unique _cb and always re-fetches.
const tpdbCacheBucketSec = 30

func cacheBust(v url.Values) url.Values { return cacheBustForce(v, false) }

func cacheBustForce(v url.Values, force bool) url.Values {
	out := url.Values{}
	for k, vs := range v {
		out[k] = append([]string{}, vs...)
	}
	if force {
		out.Set("_cb", strconv.FormatInt(time.Now().UnixNano(), 36))
	} else {
		out.Set("_cb", strconv.FormatInt(time.Now().Unix()/tpdbCacheBucketSec, 36))
	}
	return out
}

func upstreamCacheNote(hdr http.Header) string {
	if hdr == nil {
		return ""
	}
	parts := []string{}
	if v := hdr.Get("Age"); v != "" {
		parts = append(parts, "CDN 缓存年龄 "+v+" 秒")
	}
	if v := hdr.Get("CF-Cache-Status"); v != "" {
		parts = append(parts, "CDN 状态 "+v)
	}
	if v := hdr.Get("Cache-Control"); v != "" {
		parts = append(parts, "缓存规则 "+v)
	}
	return strings.Join(parts, " ")
}

func httpText(rawurl string, headers map[string]string) (string, error) {
	return httpTextTimeout(rawurl, headers, 0)
}

func httpTextTimeout(rawurl string, headers map[string]string, timeout time.Duration) (string, error) {
	b, status, hdr, err := doHTTPTimeoutH("GET", rawurl, nil, headers, timeout)
	if err != nil {
		return "", err
	}
	if status < 200 || status >= 300 {
		return "", &httpError{Status: status, Body: string(b), URL: rawurl, RetryAfter: parseRetryAfter(hdr.Get("Retry-After"), time.Now())}
	}
	return string(b), nil
}

// ---------- auth / server ----------
func sessionToken() string {
	m := hmac.New(sha256.New, []byte(appPassword))
	m.Write([]byte("tps"))
	return hex.EncodeToString(m.Sum(nil))
}

func authed(r *http.Request) bool {
	if appPassword == "" {
		return true
	}
	c, err := r.Cookie("session")
	return err == nil && hmac.Equal([]byte(c.Value), []byte(sessionToken()))
}

func sendJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store") // always latest, no proxy cache
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func sendErr(w http.ResponseWriter, err error) {
	where := "接口"
	if pc, file, line, ok := runtime.Caller(1); ok {
		fn := runtime.FuncForPC(pc).Name()
		if i := strings.LastIndex(fn, "."); i >= 0 {
			fn = fn[i+1:]
		}
		where = fmt.Sprintf("%s（%s:%d）", fn, file[strings.LastIndex(file, "/")+1:], line)
	}
	logError("接口处理失败：位置 %s，原因：%v。页面已把这个错误返回给浏览器", where, err)
	sendJSON(w, 400, map[string]any{"error": err.Error()})
}

func bodyJSON(r *http.Request, v any) error {
	return json.NewDecoder(io.LimitReader(r.Body, 4<<20)).Decode(v)
}

const loginHTML = `<!DOCTYPE html><html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>TPS 登录</title>
<link rel="shortcut icon" type="image/x-icon" href="/favicon.ico">
<link rel="icon" type="image/x-icon" href="/favicon.ico" sizes="16x16 24x24 32x32 48x48 64x64">
<link rel="icon" type="image/svg+xml" href="/favicon.svg">
<link rel="icon" type="image/png" sizes="192x192" href="/icon-192.png">
<link rel="icon" type="image/png" sizes="32x32" href="/favicon-32x32.png">
<link rel="icon" type="image/png" sizes="16x16" href="/favicon-16x16.png">
<link rel="apple-touch-icon" sizes="180x180" href="/apple-touch-icon.png">
<link rel="manifest" href="/site.webmanifest">
<style>
*{box-sizing:border-box}html,body{height:100%}html{-webkit-tap-highlight-color:transparent}body{-webkit-touch-callout:none;-webkit-user-select:none;user-select:none}body input{-webkit-touch-callout:default;-webkit-user-select:text;user-select:text}img{-webkit-user-drag:none}
body{margin:0;background:radial-gradient(920px 560px at 85% -10%,rgba(124,58,237,.34),transparent 62%),radial-gradient(840px 540px at -10% 112%,rgba(67,56,202,.30),transparent 62%),linear-gradient(158deg,#2a0a5e,#1c0b45 52%,#241055);color:#f4f6fb;font-family:-apple-system,"PingFang SC","Microsoft YaHei",sans-serif;display:grid;place-items:center;overflow:hidden;perspective:1100px}
@keyframes cardFloat{0%,100%{transform:rotateX(4deg) rotateY(-5deg) translateY(0)}50%{transform:rotateX(-2deg) rotateY(4deg) translateY(-10px)}}
.card{position:relative;width:min(360px,calc(100vw - 40px));padding:38px 34px 32px;text-align:center;border-radius:30px;background:linear-gradient(160deg,rgba(74,32,140,.44),rgba(46,18,96,.52) 55%,rgba(26,12,58,.60));border:1px solid rgba(196,181,253,.28);box-shadow:0 34px 80px rgba(12,4,36,.60),inset 0 1px 0 rgba(255,255,255,.20);backdrop-filter:blur(16px) saturate(1.3);-webkit-backdrop-filter:blur(16px) saturate(1.3);transform-style:preserve-3d;animation:cardFloat 7s ease-in-out infinite}
.card::before{content:'';position:absolute;inset:0;border-radius:inherit;pointer-events:none;padding:1px;background:linear-gradient(115deg,#e9d5ff,#c084fc,#7c3aed,#6366f1,#f472b6);background-size:220% 220%;animation:bandFlow 8s ease-in-out infinite;opacity:.75;-webkit-mask:linear-gradient(#000 0 0) content-box,linear-gradient(#000 0 0);-webkit-mask-composite:xor;mask:linear-gradient(#000 0 0) content-box,linear-gradient(#000 0 0);mask-composite:exclude}
@keyframes bandFlow{0%,100%{background-position:0% 50%}50%{background-position:100% 50%}}
.card img{width:72px;height:72px;border-radius:18px;box-shadow:0 14px 34px rgba(0,0,0,.6);border:1px solid rgba(255,255,255,.18)}
.card img.wordmark{width:min(272px,100%);height:auto;border:0;border-radius:0;box-shadow:none}
.card h2{margin:14px 0 2px;font-size:26px;letter-spacing:.06em}
.ver{color:rgba(255,255,255,.48);font-size:12px;margin-bottom:22px}
.err{margin:-8px 0 14px;padding:10px 12px;border-radius:11px;background:rgba(244,63,94,.18);border:1px solid rgba(253,164,175,.45);color:#fecdd3;font-size:14px}
.card input{width:100%;padding:13px 15px;border-radius:13px;border:1px solid rgba(255,255,255,.16);background:rgba(255,255,255,.06);color:#fff;font-size:15px;outline:none}
.card input:focus{border-color:rgba(216,180,254,.85);box-shadow:0 0 0 3px rgba(168,85,247,.35)}
.card button{width:100%;margin-top:14px;padding:13px;border:0;border-radius:13px;font-size:15.5px;font-weight:700;color:#fff;cursor:pointer;background:linear-gradient(90deg,#7c3aed,#a855f7 55%,#6366f1);background-size:200% 200%;animation:bandFlow 7s ease-in-out infinite;box-shadow:0 14px 32px rgba(124,58,237,.48)}
.card button:hover{filter:brightness(1.1)}
@media(prefers-reduced-motion:reduce){.card,.card::before,.card button{animation:none}}
</style></head><body>
<form class="card" method="post" action="/login"><img class="wordmark" src="/wordmark.png" alt="THEPornS"><div class="ver">2027.01.03-0047</div>
<div class="err" id="loginerr" hidden>密码错误，请重新输入</div>
<input type="password" name="password" placeholder="访问密码" autocomplete="current-password" autofocus>
<button type="submit">登录</button></form></body></html>`

// iconAssets maps every well-known icon path a browser/panel may probe
// to its embedded file. All are served without login (see handle).
var iconAssets = map[string]struct {
	data        []byte
	contentType string
}{
	"/favicon.ico":                      {faviconICO, "image/x-icon"},
	"/favicon.png":                      {favicon64PNG, "image/png"},
	"/favicon-16x16.png":                {favicon16PNG, "image/png"},
	"/favicon-32x32.png":                {favicon32PNG, "image/png"},
	"/apple-touch-icon.png":             {favicon180PNG, "image/png"},
	"/apple-touch-icon-precomposed.png": {favicon180PNG, "image/png"},
	"/favicon.svg":                      {faviconSVG, "image/svg+xml"},
	"/icon-128.png":                     {favicon128PNG, "image/png"},
	"/icon-192.png":                     {favicon192PNG, "image/png"},
	"/icon-512.png":                     {logoPNG, "image/png"},
	"/logo.png":                         {logoPNG, "image/png"},
	"/wordmark.png":                     {wordmarkPNG, "image/png"},
	// Aliases panels commonly probe when /favicon.ico is not the
	// first path they try (static/public/assets conventions).
	"/assets/favicon.ico":  {faviconICO, "image/x-icon"},
	"/assets/favicon.png":  {favicon64PNG, "image/png"},
	"/assets/logo.png":     {logoPNG, "image/png"},
	"/assets/wordmark.png": {wordmarkPNG, "image/png"},
	"/static/favicon.ico":  {faviconICO, "image/x-icon"},
	"/static/favicon.png":  {favicon64PNG, "image/png"},
	"/static/logo.png":     {logoPNG, "image/png"},
	"/static/wordmark.png": {wordmarkPNG, "image/png"},
	"/public/favicon.ico":  {faviconICO, "image/x-icon"},
	"/public/favicon.png":  {favicon64PNG, "image/png"},
	"/public/logo.png":     {logoPNG, "image/png"},
	"/public/wordmark.png": {wordmarkPNG, "image/png"},
	"/default-avatar.svg":  {defaultAvatarSVG, "image/svg+xml"},
}

const webManifest = `{"name":"TPS","short_name":"TPS","start_url":"/","display":"standalone",` +
	`"icons":[{"src":"/favicon.png","sizes":"64x64","type":"image/png","purpose":"any"},` +
	`{"src":"/icon-128.png","sizes":"128x128","type":"image/png","purpose":"any"},` +
	`{"src":"/icon-192.png","sizes":"192x192","type":"image/png","purpose":"any"},` +
	`{"src":"/icon-512.png","sizes":"512x512","type":"image/png","purpose":"any maskable"}]}`

// validAvatarSetting accepts "" (builtin default), "preset:N"
// (frontend-drawn preset) or a small image data URL. The frontend
// center-crops uploads to 128x128 PNG, so anything big or not really
// an image is rejected instead of bloating the settings table.
func validAvatarSetting(v string) error {
	if v == "" {
		return nil
	}
	if strings.HasPrefix(v, "preset:") {
		n, err := strconv.Atoi(strings.TrimPrefix(v, "preset:"))
		if err != nil || n < 0 || n > 7 {
			return fmt.Errorf("预设头像编号不对")
		}
		return nil
	}
	for _, p := range []string{"data:image/png;base64,", "data:image/jpeg;base64,", "data:image/webp;base64,"} {
		if strings.HasPrefix(v, p) {
			raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(v, p))
			if err != nil || len(raw) == 0 || len(raw) > 200*1024 {
				return fmt.Errorf("头像图片太大或损坏（上限 200KB）")
			}
			return nil
		}
	}
	return fmt.Errorf("头像只能是上传的图片或预设头像")
}

// gzipMiddleware compresses HTML/JSON/text responses. The SPA shell
// and scene-list JSON were served uncompressed; over the reverse
// proxy on mobile that was most of the 加载中 wait. Binary payloads
// (icons, DB export .gz, plugin zip) pass through untouched, as do
// small bodies where gzip would not pay off.
type gzipCapture struct {
	http.ResponseWriter
	status int
	body   bytes.Buffer
}

func (g *gzipCapture) WriteHeader(code int) { g.status = code }
func (g *gzipCapture) Write(b []byte) (int, error) {
	if g.status == 0 {
		g.status = 200
	}
	return g.body.Write(b)
}

func gzipMiddleware(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			next(w, r)
			return
		}
		g := &gzipCapture{ResponseWriter: w}
		next(g, r)
		if g.status == 0 {
			g.status = 200
		}
		ct := g.Header().Get("Content-Type")
		compressible := strings.Contains(ct, "application/json") ||
			strings.Contains(ct, "text/html") || strings.Contains(ct, "text/plain")
		body := g.body.Bytes()
		if !compressible || len(body) < 1024 ||
			g.Header().Get("Content-Encoding") != "" || g.status == 304 {
			w.WriteHeader(g.status)
			_, _ = w.Write(body)
			return
		}
		var buf bytes.Buffer
		gz, _ := gzip.NewWriterLevel(&buf, gzip.BestSpeed)
		_, _ = gz.Write(body)
		_ = gz.Close()
		h := w.Header()
		h.Set("Content-Encoding", "gzip")
		h.Add("Vary", "Accept-Encoding")
		h.Del("Content-Length")
		w.WriteHeader(g.status)
		_, _ = w.Write(buf.Bytes())
	}
}

// serveIndex serves the SPA shell precompressed with an ETag:
// repeat loads revalidate (304, no body) instead of re-downloading
// ~290KB, and a new release changes the ETag so nobody is stuck on
// a stale shell.
func serveIndex(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-cache")
	h.Set("ETag", indexETag)
	h.Add("Vary", "Accept-Encoding")
	if r.Header.Get("If-None-Match") == indexETag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		h.Set("Content-Encoding", "gzip")
		h.Set("Content-Length", strconv.Itoa(len(indexHTMLGzip)))
		_, _ = w.Write(indexHTMLGzip)
		return
	}
	h.Set("Content-Length", strconv.Itoa(len(indexHTML)))
	_, _ = w.Write([]byte(indexHTML))
}

// captureSiteOrigin remembers the address the user opens TPS at
// (scheme + host, honouring reverse-proxy forwarded headers) so
// Telegram notifications can link back to scene detail pages.
// Only writes when it changed.
func captureSiteOrigin(r *http.Request) {
	host := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if i := strings.Index(host, ","); i >= 0 {
		host = strings.TrimSpace(host[:i])
	}
	if host == "" {
		host = r.Host
	}
	if host == "" || strings.ContainsAny(host, " /\\") {
		return
	}
	scheme := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))
	if i := strings.Index(scheme, ","); i >= 0 {
		scheme = strings.TrimSpace(scheme[:i])
	}
	if scheme != "http" && scheme != "https" {
		if r.TLS != nil {
			scheme = "https"
		} else {
			scheme = "http"
		}
	}
	origin := scheme + "://" + host
	if getSetting("site_origin", "") != origin {
		setSetting("site_origin", origin)
	}
}

func handle(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	switch {
	case path == "/healthz":
		sendJSON(w, 200, map[string]any{"ok": true, "version": version})
		return
	case iconAssets[path].data != nil:
		// Unauthenticated on purpose: Docker Copilot and browsers probe
		// /favicon.ico (and the icon links in the page head) on the
		// container port to show the TPS logo, before any login.
		// ServeContent answers HEAD/range/conditional requests and sets
		// Content-Length; the type is the file's real type (.ico is a
		// real multi-size ICO, not a renamed PNG).
		a := iconAssets[path]
		w.Header().Set("Content-Type", a.contentType)
		w.Header().Set("Cache-Control", "public, max-age=86400")
		// Panels run on another origin: if they fetch() the icon
		// (instead of an <img> tag) the browser blocks it without
		// CORS, and CORP can block embedding — allow both, plus an
		// ETag so conditional re-probes answer 304 instead of failing.
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
		sum := sha256.Sum256(a.data)
		w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:8])+`"`)
		http.ServeContent(w, r, path, time.Time{}, bytes.NewReader(a.data))
		return
	case path == "/site.webmanifest" || path == "/manifest.json":
		// Unauthenticated: panels that read the PWA manifest for the
		// container icon must reach it (and its icons) without login.
		w.Header().Set("Content-Type", "application/manifest+json")
		w.Header().Set("Cache-Control", "public, max-age=86400")
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Cross-Origin-Resource-Policy", "cross-origin")
		_, _ = w.Write([]byte(webManifest))
		return
	case path == "/login" && r.Method == "POST":
		_ = r.ParseForm()
		if appPassword != "" && hmac.Equal([]byte(r.FormValue("password")), []byte(appPassword)) {
			http.SetCookie(w, &http.Cookie{Name: "session", Value: sessionToken(), Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode})
			logInfo("站点登录成功：来源 %s，浏览器 %s；已发登录 Cookie", r.RemoteAddr, truncate(r.UserAgent(), 80))
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		logWarn("站点登录失败：来源 %s，浏览器 %s；密码不正确，未发登录 Cookie，已回登录页提示重新输入", r.RemoteAddr, truncate(r.UserAgent(), 80))
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(401)
		_, _ = w.Write([]byte(strings.Replace(loginHTML, `id="loginerr" hidden`, `id="loginerr"`, 1)))
		return
	}
	if !authed(r) {
		if strings.HasPrefix(path, "/api/") {
			sendJSON(w, 401, map[string]any{"error": "未登录"})
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(loginHTML))
		return
	}
	captureSiteOrigin(r)
	q := r.URL.Query()
	switch {
	case isSPAPath(path):
		// SPA shell for every page route (refresh-safe, back-button
		// friendly), precompressed + ETag revalidation.
		serveIndex(w, r)
	case path == "/api/home-rows":
		handleHomeRows(w, r)
	case path == "/api/suggest":
		items, err := tpdbIndexSearch(q.Get("type"), q.Get("q"))
		if err != nil {
			sendErr(w, err)
			return
		}
		sendJSON(w, 200, items)
	case path == "/api/performer":
		pd, err := performerDetail(q.Get("slug"))
		if err != nil {
			sendErr(w, err)
			return
		}
		sendJSON(w, 200, pd)
	case path == "/api/browse":
		page, _ := strconv.Atoi(q.Get("page"))
		if page < 1 {
			page = 1
		}
		perPage, _ := strconv.Atoi(q.Get("per_page"))
		res, err := browsePage(q.Get("type"), page, perPage, q.Get("q"), q.Get("gender"), q.Get("letter"), q.Get("sort"))
		if err != nil {
			sendErr(w, err)
			return
		}
		sendJSON(w, 200, res)
	case path == "/api/scene":
		sc, err := sceneDetailMode(q.Get("id"), q.Get("force") == "1")
		if err != nil {
			sendErr(w, err)
			return
		}
		one := []Scene{sc}
		applyMarks(one)
		applyEmbyMarks(one)
		// Similar Scenes is a second upstream request; the detail
		// page passes similar=0 and loads it async via /api/similar
		// so the detail itself renders first instead of waiting.
		if q.Get("similar") != "0" {
			one[0].Similar = similarScenes(one[0])
		}
		sendJSON(w, 200, one[0])
	case path == "/api/similar":
		pid, _ := strconv.ParseInt(q.Get("performer_id"), 10, 64)
		sid, _ := strconv.ParseInt(q.Get("site_id"), 10, 64)
		sc := Scene{ID: q.Get("exclude_id"), Slug: q.Get("exclude_slug"), SiteID: sid}
		if pid != 0 || q.Get("performer") != "" {
			sc.PerformerList = []Performer{{ID: pid, Name: q.Get("performer")}}
		}
		sendJSON(w, 200, map[string]any{"items": similarScenes(sc)})
	case path == "/api/scenes/cache" && r.Method == "POST":
		// Phone-loaded scene data joins the permanent NAS cache.
		handleStoreClientScenes(w, r)
	case path == "/api/latest":
		page, _ := strconv.Atoi(q.Get("page"))
		perPage, _ := strconv.Atoi(q.Get("per_page"))
		sendJSON(w, 200, latestCollectedScenes(page, perPage))
	case path == "/api/scenes":
		page, _ := strconv.Atoi(q.Get("page"))
		if page < 1 {
			page = 1
		}
		perPage, _ := strconv.Atoi(q.Get("per_page"))
		sendJSON(w, 200, listScenes(page, perPage, parseFilters(q), q.Get("force") == "1"))
	case path == "/api/client-config":
		// Authenticated only (below the authed check): the
		// browser loads TPDB data over its own network with
		// the user's key; NAS fallback stays for no-proxy.
		handleClientConfig(w, r)
	case path == "/api/resources":
		handleResources(w, r)
	case path == "/api/resources/client-pages" && r.Method == "POST":
		handleClientSearchPages(w, r)
	case path == "/api/tasks/status" && r.Method == "GET":
		// Header task indicator: aggregated background-task
		// progress, display only.
		handleHeaderTasks(w, r)
	case path == "/api/resources/batch-search" || path == "/api/resources/batch-search/stop":
		// Background batch search on the NAS: submit once, it
		// keeps searching through page switches / lock screen.
		handleBatchSearch(w, r)
	case path == "/api/resource-counts" && r.Method == "POST":
		// Real-time card marks: counts only, no TPDB round trip.
		var d struct {
			Items []Scene `json:"items"`
		}
		if err := bodyJSON(r, &d); err != nil {
			sendErr(w, err)
			return
		}
		var counts []int
		var marksWG sync.WaitGroup
		marksWG.Add(1)
		go func() { defer marksWG.Done(); counts = resourceCounts(d.Items) }()
		applyMarks(d.Items)
		applyEmbyMarks(d.Items)
		marksWG.Wait()
		marks := make([][2]bool, len(d.Items))
		emby := make([]bool, len(d.Items))
		embyKnown := make([]bool, len(d.Items))
		for i, it := range d.Items {
			marks[i] = [2]bool{it.Favourite, it.Collected}
			emby[i] = it.InEmby
			embyKnown[i] = it.EmbyKnown
		}
		sendJSON(w, 200, map[string]any{"counts": counts, "marks": marks, "emby": emby, "emby_known": embyKnown})
	case path == "/api/preview":
		handlePreview(w, r)
	case path == "/api/avatar" && r.Method == "GET":
		// Header avatar on every page load; empty = builtin default.
		sendJSON(w, 200, map[string]any{"avatar": getSetting("avatar", "")})
	case path == "/api/settings" && r.Method == "GET":
		ck := cookie115()
		sendJSON(w, 200, map[string]any{
			"tpdb_key_set":  getSetting("tpdb_key", "TPDB_API_KEY") != "",
			"cookie115_set": ck != "", "uid115": uid115(ck),
			"version": version, "app_password_set": appPassword != "",
			"avatar":                 getSetting("avatar", ""),
			"proxy_url":              redactProxy(loadNetConfig().ProxyURL),
			"proxy_user":             loadNetConfig().ProxyUser,
			"proxy_pass_set":         loadNetConfig().ProxyPass != "",
			"flaresolverr_url":       loadNetConfig().FlareURL,
			"trawl_url":              loadNetConfig().TrawlURL,
			"preview_udp_relay":      loadNetConfig().PreviewUDPRelay,
			"qb_url":                 loadNetConfig().QBURL,
			"qb_user":                loadNetConfig().QBUser,
			"qb_pass_set":            loadNetConfig().QBPass != "",
			"preview_mode":           loadNetConfig().PreviewMode,
			"gh_export_enabled":      loadDBShareConfig().GitHubEnabled,
			"gh_token_set":           loadDBShareConfig().GitHubToken != "",
			"gh_repo":                loadDBShareConfig().GitHubRepo,
			"gh_branch":              loadDBShareConfig().GitHubBranch,
			"gh_path":                loadDBShareConfig().GitHubPath,
			"gh_cron":                loadDBShareConfig().GitHubCron,
			"gh_cron_next":           nextGitHubExport(),
			"gh_last_result":         getSetting("gh_last_result", ""),
			"db_source_url":          loadDBShareConfig().SourceURL,
			"db_source_token_set":    loadDBShareConfig().SourceToken != "",
			"db_source_cron_enabled": loadDBShareConfig().SourceEnabled,
			"db_source_cron":         loadDBShareConfig().SourceCron,
			"db_source_cron_next":    nextSourceUpdate(),
			"db_source_result":       getSetting("db_source_result", ""),
			"emby_enabled":           loadEmbyConfig().Enabled,
			"emby_url":               loadEmbyConfig().URL,
			"emby_key_set":           loadEmbyConfig().APIKey != "",
			"emby_user_id":           loadEmbyConfig().UserID,
			"emby_libraries":         loadEmbyLibraryCatalog(),
			"emby_library_ids":       loadEmbyConfig().LibraryIDs,
			"emby_marker_style":      loadEmbyConfig().MarkerStyle,
			"emby_count":             func() int { _, c, _ := embyStatus(); return c }(),
			"emby_last_sync":         func() string { _, _, t := embyStatus(); return t }(),
		})
	case path == "/api/settings" && r.Method == "POST":
		var d map[string]string
		if err := bodyJSON(r, &d); err != nil {
			sendErr(w, err)
			return
		}
		changedSettings := []string{}
		markSetting := func(k string) { changedSettings = append(changedSettings, k) }
		// switch settings: only touched when present, so saving from
		// another settings tab never flips them; stored as "1"/"0".
		for _, k := range []string{"preview_udp_relay"} {
			if v, ok := d[k]; ok {
				n, valid := normalizeSwitchSetting(v)
				if !valid {
					sendErr(w, fmt.Errorf("%s 只能是 1/0（开/关）", k))
					return
				}
				markSetting(k)
				setSetting(k, n)
			}
		}
		for _, k := range []string{"tpdb_key", "cookie115"} {
			if strings.TrimSpace(d[k]) != "" {
				markSetting(k)
				setSetting(k, strings.TrimSpace(d[k]))
			}
		}
		// network settings: present-but-empty clears, proxy_pass 留空不改;
		// a redacted proxy_url (***@) means unchanged, don't overwrite
		if v := strings.TrimSpace(d["proxy_url"]); v != "" && !strings.Contains(v, "***@") {
			if _, err := parseProxyURL(v, "", ""); err != nil {
				sendErr(w, err)
				return
			}
		}
		for _, k := range []string{"proxy_url", "proxy_user", "flaresolverr_url", "trawl_url"} {
			if v, ok := d[k]; ok && !strings.Contains(v, "***@") {
				markSetting(k)
				setSetting(k, strings.TrimRight(strings.TrimSpace(v), "/"))
			}
		}
		if strings.TrimSpace(d["proxy_pass"]) != "" {
			markSetting("proxy_pass")
			setSetting("proxy_pass", d["proxy_pass"])
		}
		// qBittorrent preview fallback: qb_pass 留空不改、不回显;
		// present-but-empty qb_url/qb_user clears.
		if v, ok := d["qb_url"]; ok {
			if strings.TrimSpace(v) != "" {
				if _, err := normalizeQBBase(v); err != nil {
					sendErr(w, err)
					return
				}
			}
			markSetting("qb_url")
			setSetting("qb_url", strings.TrimRight(strings.TrimSpace(v), "/"))
		}
		if v, ok := d["qb_user"]; ok {
			markSetting("qb_user")
			setSetting("qb_user", strings.TrimSpace(v))
		}
		if d["qb_pass"] != "" {
			markSetting("qb_pass")
			setSetting("qb_pass", d["qb_pass"])
		}
		if v, ok := d["preview_mode"]; ok {
			switch strings.ToLower(strings.TrimSpace(v)) {
			case "auto", "qb", "noqb":
				markSetting("preview_mode")
				setSetting("preview_mode", strings.ToLower(strings.TrimSpace(v)))
			default:
				sendErr(w, fmt.Errorf("preview_mode 只能是 auto/qb/noqb"))
				return
			}
		}
		// database sharing: tokens 留空不改、不回显; present-but-empty
		// repo/branch/path/source_url falls back to defaults on read.
		if v, ok := d["gh_export_enabled"]; ok {
			n, valid := normalizeSwitchSetting(v)
			if !valid {
				sendErr(w, fmt.Errorf("gh_export_enabled 只能是 1/0（开/关）"))
				return
			}
			markSetting("gh_export_enabled")
			setSetting("gh_export_enabled", n)
		}
		if v, ok := d["gh_cron"]; ok {
			cronExpr := strings.Join(strings.Fields(v), " ")
			if cronExpr == "" {
				cronExpr = defaultGitHubCron // empty restores the default
			}
			if _, err := parseCron(cronExpr); err != nil {
				sendErr(w, err)
				return
			}
			markSetting("gh_cron")
			setSetting("gh_cron", cronExpr)
		}
		for _, k := range []string{"gh_repo", "gh_branch", "gh_path", "db_source_url"} {
			if v, ok := d[k]; ok {
				markSetting(k)
				setSetting(k, strings.TrimSpace(v))
			}
		}
		if v := strings.TrimSpace(d["gh_repo"]); v != "" && !strings.Contains(v, "/") {
			sendErr(w, fmt.Errorf("GitHub 仓库格式应为 owner/repo"))
			return
		}
		if strings.TrimSpace(d["gh_token"]) != "" {
			markSetting("gh_token")
			setSetting("gh_token", strings.TrimSpace(d["gh_token"]))
		}
		if strings.TrimSpace(d["db_source_token"]) != "" {
			markSetting("db_source_token")
			setSetting("db_source_token", strings.TrimSpace(d["db_source_token"]))
		}
		if v, ok := d["db_source_cron_enabled"]; ok {
			n, valid := normalizeSwitchSetting(v)
			if !valid {
				sendErr(w, fmt.Errorf("db_source_cron_enabled 只能是 1/0（开/关）"))
				return
			}
			markSetting("db_source_cron_enabled")
			setSetting("db_source_cron_enabled", n)
		}
		if v, ok := d["db_source_cron"]; ok {
			cronExpr := strings.Join(strings.Fields(v), " ")
			if cronExpr == "" {
				cronExpr = defaultSourceCron // empty restores the default
			}
			if _, err := parseCron(cronExpr); err != nil {
				sendErr(w, err)
				return
			}
			markSetting("db_source_cron")
			setSetting("db_source_cron", cronExpr)
			// Cron supersedes the legacy interval; clear it so the
			// old value can never re-enable auto-update by itself.
			setSetting("db_source_interval_hours", "0")
		}
		if v, ok := d["avatar"]; ok {
			if err := validAvatarSetting(v); err != nil {
				sendErr(w, err)
				return
			}
			markSetting("avatar")
			setSetting("avatar", v)
		}
		// Emby: api key 留空不改、不回显; present-but-empty url/user clears.
		if v, ok := d["emby_enabled"]; ok {
			n, valid := normalizeSwitchSetting(v)
			if !valid {
				sendErr(w, fmt.Errorf("emby_enabled 只能是 1/0（开/关）"))
				return
			}
			markSetting("emby_enabled")
			setSetting("emby_enabled", n)
		}
		if v, ok := d["emby_url"]; ok {
			base, err := normalizeEmbyBase(v)
			if err != nil {
				sendErr(w, err)
				return
			}
			markSetting("emby_url")
			setSetting("emby_url", base)
		}
		if strings.TrimSpace(d["emby_api_key"]) != "" {
			markSetting("emby_api_key")
			setSetting("emby_api_key", strings.TrimSpace(d["emby_api_key"]))
		}
		if v, ok := d["emby_user_id"]; ok {
			markSetting("emby_user_id")
			setSetting("emby_user_id", strings.TrimSpace(v))
		}
		if v, ok := d["emby_marker_style"]; ok {
			markSetting("emby_marker_style")
			setSetting("emby_marker_style", normalizeEmbyMarkerStyle(v))
		}
		_, embyLibsTouched := d["emby_library_ids"]
		if v, ok := d["emby_library_ids"]; ok {
			// Empty = all libraries. IDs come from the ticked
			// checkboxes; stored comma-joined, deduped.
			markSetting("emby_library_ids")
			setSetting("emby_library_ids", formatEmbyLibraryIDs(parseEmbyLibraryIDs(v)))
		}
		if d["emby_enabled"] == "1" || d["emby_url"] != "" || d["emby_api_key"] != "" || embyLibsTouched {
			embySyncAsync()
		}
		invalidateNetConfig()
		cfg := loadNetConfig()
		logInfo("设置已保存：本次更新 %s；当前 NAS 代理%s（%s），trawl %s，FlareSolverr %s，qBittorrent %s，磁力预览方式 %s，UDP 中继%s；GitHub 自动导出%s（下次 %s），数据库源自动更新%s（下次 %s）。密码、Key、Token 只记录已更新，不记录内容", settingNamesLog(changedSettings), logConfigured(cfg.ProxyURL != ""), logHostPath(cfg.ProxyURL), logConfigured(cfg.TrawlURL != ""), logConfigured(cfg.FlareURL != ""), logConfigured(cfg.QBURL != ""), cfg.PreviewMode, logOnOff(cfg.PreviewUDPRelay), logOnOff(loadDBShareConfig().GitHubEnabled), nextGitHubExport(), logOnOff(loadDBShareConfig().SourceEnabled), nextSourceUpdate())
		sendJSON(w, 200, map[string]any{"ok": true})
	case path == "/api/settings/test" && r.Method == "POST":
		var d map[string]string
		if err := bodyJSON(r, &d); err != nil {
			sendErr(w, err)
			return
		}
		cfg := loadNetConfig()
		if v, ok := d["proxy_url"]; ok && strings.TrimSpace(v) != "" {
			cfg.ProxyURL = strings.TrimSpace(v)
		}
		if v, ok := d["proxy_user"]; ok {
			cfg.ProxyUser = strings.TrimSpace(v)
		}
		if v := d["proxy_pass"]; v != "" {
			cfg.ProxyPass = v
		}
		if v, ok := d["flaresolverr_url"]; ok && strings.TrimSpace(v) != "" {
			cfg.FlareURL = strings.TrimRight(strings.TrimSpace(v), "/")
		}
		if v, ok := d["trawl_url"]; ok && strings.TrimSpace(v) != "" {
			cfg.TrawlURL = strings.TrimRight(strings.TrimSpace(v), "/")
		}
		if v, ok := d["qb_url"]; ok && strings.TrimSpace(v) != "" {
			cfg.QBURL = strings.TrimRight(strings.TrimSpace(v), "/")
		}
		if v, ok := d["qb_user"]; ok {
			cfg.QBUser = strings.TrimSpace(v)
		}
		if v := d["qb_pass"]; v != "" {
			cfg.QBPass = v
		}
		ok, msg := testNetwork(d["kind"], cfg)
		kindName := map[string]string{"proxy": "NAS 代理", "trawl": "trawl 过墙", "flaresolverr": "FlareSolverr 过墙", "udp_relay": "磁力预览 UDP 中继", "qbittorrent": "qBittorrent"}[d["kind"]]
		if kindName == "" {
			kindName = d["kind"]
		}
		if ok {
			logInfo("网络测试成功：%s，%s；测试走 NAS 流量", kindName, msg)
		} else {
			logWarn("网络测试失败：%s，%s；先检查该服务是否启动、地址端口是否正确，再检查 NAS 代理", kindName, msg)
		}
		sendJSON(w, 200, map[string]any{"ok": ok, "message": msg})
	case (path == "/api/emby/test" || path == "/api/emby/libraries") && r.Method == "POST":
		// Test connection + sync, or just fetch the library list
		// for the selection checkboxes, with the values currently
		// filled in (unsaved allowed, key 留空用已保存的).
		// Key never echoed/logged.
		var d map[string]string
		_ = bodyJSON(r, &d)
		cfg := loadEmbyConfig()
		if v, ok := d["emby_url"]; ok && strings.TrimSpace(v) != "" {
			base, err := normalizeEmbyBase(v)
			if err != nil {
				sendJSON(w, 200, map[string]any{"ok": false, "message": err.Error()})
				return
			}
			cfg.URL = base
		}
		if strings.TrimSpace(d["emby_api_key"]) != "" {
			cfg.APIKey = strings.TrimSpace(d["emby_api_key"])
		}
		if v, ok := d["emby_user_id"]; ok {
			cfg.UserID = strings.TrimSpace(v)
		}
		if v, ok := d["emby_library_ids"]; ok {
			cfg.LibraryIDs = parseEmbyLibraryIDs(v)
		}
		if path == "/api/emby/libraries" {
			libs, err := embyListLibraries(cfg)
			if err != nil {
				logWarn("Emby 获取媒体库失败：%s；检查设置 → EMBY 的服务器地址和 API 密钥", err.Error())
				sendJSON(w, 200, map[string]any{"ok": false, "message": err.Error()})
				return
			}
			sendJSON(w, 200, map[string]any{"ok": true,
				"message":          fmt.Sprintf("已获取 %d 个媒体库，勾选要同步的库后保存（全勾=全部）", len(libs)),
				"libraries":        libs,
				"emby_library_ids": cfg.LibraryIDs})
			return
		}
		msg, err := embySync(cfg)
		if err != nil {
			logWarn("Emby 连接测试失败：%s；检查设置 → EMBY 的服务器地址和 API 密钥", err.Error())
			sendJSON(w, 200, map[string]any{"ok": false, "message": err.Error()})
			return
		}
		_, count, last := embyStatus()
		sendJSON(w, 200, map[string]any{"ok": true, "message": msg, "count": count, "last_sync": last,
			"libraries": loadEmbyLibraryCatalog(), "emby_library_ids": cfg.LibraryIDs})
	case path == "/api/rss":
		rssHandler(w, r)
	case path == "/api/rss/refresh" && r.Method == "POST":
		rssRefreshHandler(w, r)
	case path == "/api/notify":
		notifyHandler(w, r)
	case path == "/api/notify/test" && r.Method == "POST":
		notifyTestHandler(w, r)
	case path == "/api/redirect/sweep":
		redirectSweepHandler(w, r)
	case path == "/api/plugins" && r.Method == "GET":
		sendJSON(w, 200, listPlugins(false))
	case path == "/api/plugins" && r.Method == "POST":
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxPluginBytes+4096))
		if err != nil {
			sendErr(w, err)
			return
		}
		// accept raw plugin JSON, or {"content": "<json text>"} from upload/paste
		var wrap struct {
			Content string `json:"content"`
		}
		if json.Unmarshal(raw, &wrap) == nil && strings.TrimSpace(wrap.Content) != "" {
			raw = []byte(wrap.Content)
		}
		p, err := parsePlugin(raw)
		if err != nil {
			sendErr(w, err)
			return
		}
		saved, err := savePlugin(p)
		if err != nil {
			sendErr(w, err)
			return
		}
		invalidateEnabledPluginsCache()
		logInfo("插件已保存：%s v%s，当前%s；搜索地址 %s，关键词模板 %d 个，详情页上限 %d 个，过墙%s。保存后详情页搜索会按新配置执行", saved.Name, saved.Version, logOnOff(saved.Enabled), logHostPath(saved.SearchURL), len(saved.KeywordTemplates), saved.MaxDetailPages, logOnOff(saved.UseBypass))
		sendJSON(w, 200, saved)
	case path == "/api/plugins" && r.Method == "DELETE":
		id, _ := strconv.ParseInt(q.Get("id"), 10, 64)
		deletedPlugin, _ := getPlugin(id)
		tag, err := pool.Exec(context.Background(), `DELETE FROM plugins WHERE id=$1`, id)
		if err != nil {
			sendErr(w, err)
			return
		}
		invalidateEnabledPluginsCache()
		if tag.RowsAffected() > 0 {
			logInfo("插件已删除：%s v%s；已缓存的资源不会被删除，之后搜索不再使用这个插件", deletedPlugin.Name, deletedPlugin.Version)
		} else {
			logWarn("插件删除未执行：编号 %d 不存在，可能已经删过", id)
		}
		sendJSON(w, 200, map[string]any{"ok": true})
	case path == "/api/plugins/reorder" && r.Method == "POST":
		var d struct {
			IDs []int64 `json:"ids"`
		}
		if err := bodyJSON(r, &d); err != nil || len(d.IDs) == 0 {
			sendErr(w, fmt.Errorf("插件顺序参数错误"))
			return
		}
		if err := reorderPlugins(d.IDs); err != nil {
			sendErr(w, err)
			return
		}
		invalidateEnabledPluginsCache()
		names := []string{}
		for _, p := range listPlugins(false) {
			names = append(names, p.Name)
		}
		logInfo("插件顺序已保存：%s；详情页搜索记录、批量搜索都按这个顺序，靠前的源先搜", strings.Join(names, " → "))
		sendJSON(w, 200, map[string]any{"ok": true})
	case path == "/api/plugins/export" && r.Method == "GET":
		id, _ := strconv.ParseInt(q.Get("id"), 10, 64)
		servePluginExport(w, id)
	case path == "/api/plugins/toggle" && r.Method == "POST":
		var d struct {
			ID      int64 `json:"id"`
			Enabled bool  `json:"enabled"`
		}
		if err := bodyJSON(r, &d); err != nil || d.ID == 0 {
			sendErr(w, fmt.Errorf("插件 id 必填"))
			return
		}
		tag, err := pool.Exec(context.Background(),
			`UPDATE plugins SET enabled=$2,updated=$3 WHERE id=$1`,
			d.ID, d.Enabled, time.Now().Unix())
		if err != nil {
			sendErr(w, err)
			return
		}
		invalidateEnabledPluginsCache()
		if p, ok := getPlugin(d.ID); ok && tag.RowsAffected() > 0 {
			logInfo("插件%s：%s v%s；详情页和批量搜索%s使用它，自动获取仍按自动获取页的独立开关决定", map[bool]string{true: "已开启", false: "已关闭"}[d.Enabled], p.Name, p.Version, map[bool]string{true: "会", false: "不会"}[d.Enabled])
		}
		sendJSON(w, 200, map[string]any{"ok": true})
	case path == "/api/plugins/test" && r.Method == "POST":
		var d struct {
			ID      int64  `json:"id"`
			Content string `json:"content"`
			Keyword string `json:"keyword"`
		}
		if err := bodyJSON(r, &d); err != nil {
			sendErr(w, err)
			return
		}
		var p Plugin
		if strings.TrimSpace(d.Content) != "" {
			parsed, err := parsePlugin([]byte(d.Content))
			if err != nil {
				sendErr(w, err)
				return
			}
			p = parsed
		} else if got, ok := getPlugin(d.ID); ok {
			p = got
		} else {
			sendErr(w, fmt.Errorf("插件不存在，请先上传保存"))
			return
		}
		logInfo("插件测试搜索已开始：%s v%s，测试词《%s》，搜索地址 %s，过墙%s；后台运行，页面会轮询结果", p.Name, p.Version, truncate(d.Keyword, 80), logHostPath(pluginSearchURL(p, d.Keyword)), logOnOff(p.UseBypass))
		// Async: bypass tests can run past reverse-proxy timeouts,
		// so return a job id now and let the page poll the result.
		sendJSON(w, 202, startPluginTest(p, d.Keyword, nil))
	case path == "/api/plugins/test" && r.Method == "GET":
		status, ok := pluginTestJobStatus(q.Get("job_id"))
		if !ok {
			sendJSON(w, 404, map[string]any{"error": "测试任务不存在或已过期，请重新点测试搜索"})
			return
		}
		sendJSON(w, 200, status)
	case path == "/api/dirs" && r.Method == "GET":
		sendJSON(w, 200, listDirs())
	case path == "/api/dirs" && r.Method == "POST":
		var d struct {
			Name     string `json:"name"`
			PathID   string `json:"path_id"`
			PathName string `json:"path_name"`
		}
		if err := bodyJSON(r, &d); err != nil || d.Name == "" || strings.TrimSpace(d.PathID) == "" {
			sendErr(w, fmt.Errorf("目录名和文件夹 id 必填"))
			return
		}
		var n int
		_ = pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM dirs`).Scan(&n)
		_, err := pool.Exec(context.Background(),
			`INSERT INTO dirs(name,path_id,path_name,is_default) VALUES($1,$2,$3,$4)`,
			d.Name, strings.TrimSpace(d.PathID), d.PathName, n == 0)
		if err != nil {
			sendErr(w, err)
			return
		}
		logInfo("115 下载目录已添加：%s（115 路径 %s）%s；现在共 %d 个目录", d.Name, d.PathName, map[bool]string{true: "，并设为默认目录", false: ""}[n == 0], n+1)
		sendJSON(w, 200, map[string]any{"ok": true})
	case path == "/api/dirs/default" && r.Method == "POST":
		var d struct {
			ID int64 `json:"id"`
		}
		_ = bodyJSON(r, &d)
		_, _ = pool.Exec(context.Background(), `UPDATE dirs SET is_default=FALSE`)
		tag, err := pool.Exec(context.Background(), `UPDATE dirs SET is_default=TRUE WHERE id=$1`, d.ID)
		if err != nil {
			sendErr(w, err)
			return
		}
		for _, dir := range listDirs() {
			if dir.ID == d.ID && tag.RowsAffected() > 0 {
				logInfo("115 默认下载目录已改为：%s（115 路径 %s）；没有命中目录规则的下载会进这里", dir.Name, dir.PathName)
			}
		}
		sendJSON(w, 200, map[string]any{"ok": true})
	case path == "/api/rules/reorder" && r.Method == "POST":
		var d struct {
			IDs []int64 `json:"ids"`
		}
		if err := bodyJSON(r, &d); err != nil || len(d.IDs) == 0 {
			sendErr(w, fmt.Errorf("规则顺序参数错误"))
			return
		}
		tx, err := pool.Begin(context.Background())
		if err != nil {
			sendErr(w, err)
			return
		}
		defer tx.Rollback(context.Background())
		for i, id := range d.IDs {
			if _, err := tx.Exec(context.Background(),
				`UPDATE rules SET priority=$1 WHERE id=$2`, (i+1)*10, id); err != nil {
				sendErr(w, err)
				return
			}
		}
		if err := tx.Commit(context.Background()); err != nil {
			sendErr(w, err)
			return
		}
		logInfo("115 目录规则顺序已保存：共 %d 条，下载时从上到下匹配，第一条命中的规则决定目录", len(d.IDs))
		sendJSON(w, 200, map[string]any{"ok": true})
	case path == "/api/rules/test" && r.Method == "POST":
		var in RuleTestInput
		if err := bodyJSON(r, &in); err != nil {
			sendErr(w, fmt.Errorf("测试参数错误"))
			return
		}
		result := testRules(in, listRules(), listDirs())
		logInfo("115 目录规则测试完成：片商 %s，片名《%s》，资源名《%s》；结果进目录《%v》，命中规则《%v》", in.Site, truncate(in.Title, 60), truncate(in.Name, 80), result["dir"], result["rule"])
		sendJSON(w, 200, result)
	case path == "/api/matchrules" && r.Method == "GET":
		sendJSON(w, 200, loadMatchRules())
	case path == "/api/matchrules" && r.Method == "POST":
		var cfg matchRuleConfig
		if err := bodyJSON(r, &cfg); err != nil {
			sendErr(w, fmt.Errorf("匹配规则格式错误"))
			return
		}
		saved := saveMatchRules(cfg)
		enabled := 0
		for _, rule := range saved.Rules {
			if rule.Enabled {
				enabled++
			}
		}
		logInfo("资源匹配规则已保存：共 %d 条组合（开启 %d 条），弱匹配开关：缺日期%s、缺标题%s、日期差%s、月日写反%s、演员名不全%s、片商不一致%s、片商不全%s，辅助信号%s；新规则对之后的手动搜索、批量搜索、RSS、转投判定生效，已缓存资源不重判", len(saved.Rules), enabled, logOnOff(saved.missingDateOn()), logOnOff(saved.missingTitleOn()), logOnOff(saved.dateDiffOn()), logOnOff(saved.SwappedDate), logOnOff(saved.performerIncompleteOn()), logOnOff(saved.siteMismatchOn()), logOnOff(saved.siteIncompleteOn()), logOnOff(saved.Aux))
		sendJSON(w, 200, saved)
	case path == "/api/matchrules/test" && r.Method == "POST":
		var in struct {
			Name string `json:"name"`
		}
		if err := bodyJSON(r, &in); err != nil {
			sendErr(w, fmt.Errorf("测试参数错误"))
			return
		}
		result := testMatchResourceName(in.Name)
		if result["matched"] == true {
			sc, _ := result["scene"].(map[string]any)
			logInfo("测试匹配完成：资源名《%s》匹配到 %v %v《%v》%s，命中规则：%v；只测试不保存资源", truncate(in.Name, 80), sc["site"], sc["date"], sc["title"], result["label"], result["rule"])
		} else {
			logInfo("测试匹配完成：资源名《%s》没匹配到，原因：%v；只测试不保存资源", truncate(in.Name, 80), result["reason"])
		}
		sendJSON(w, 200, result)
	case path == "/api/rules" && r.Method == "GET":
		sendJSON(w, 200, listRules())
	case path == "/api/rules" && r.Method == "POST":
		var d Rule
		if err := bodyJSON(r, &d); err != nil || d.Field == "" || d.DirID == 0 {
			sendErr(w, fmt.Errorf("规则字段和目标目录必填"))
			return
		}
		if d.Operator == "" {
			d.Operator = "contains"
		}
		if d.Operator != "contains" && d.Operator != "equals" && d.Operator != "regex" {
			sendErr(w, fmt.Errorf("条件只能是包含/等于/正则匹配"))
			return
		}
		if d.Operator == "regex" {
			if _, err := regexp.Compile("(?i)" + d.Value); err != nil {
				sendErr(w, fmt.Errorf("正则无效: %v", err))
				return
			}
		}
		_, err := pool.Exec(context.Background(),
			`INSERT INTO rules(name,field,operator,value,dir_id,priority) VALUES($1,$2,$3,$4,$5,(SELECT COALESCE(MAX(priority),0)+10 FROM rules))`,
			d.Name, d.Field, d.Operator, d.Value, d.DirID)
		if err != nil {
			sendErr(w, err)
			return
		}
		dirName := ""
		for _, dir := range listDirs() {
			if dir.ID == d.DirID {
				dirName = dir.Name
			}
		}
		logInfo("115 目录规则已添加：《%s》，条件 %s %s《%s》，命中后进目录《%s》；排在现有规则最后，可拖动调整顺序", d.Name, d.Field, d.Operator, truncate(d.Value, 80), dirName)
		sendJSON(w, 200, map[string]any{"ok": true})
	case (path == "/api/dirs" || path == "/api/rules") && r.Method == "DELETE":
		table := "dirs"
		if path == "/api/rules" {
			table = "rules"
		}
		id, _ := strconv.ParseInt(q.Get("id"), 10, 64)
		deletedName := ""
		if table == "dirs" {
			for _, dir := range listDirs() {
				if dir.ID == id {
					deletedName = dir.Name
				}
			}
		} else {
			for _, rule := range listRules() {
				if rule.ID == id {
					deletedName = rule.Name
				}
			}
		}
		tag, err := pool.Exec(context.Background(), `DELETE FROM `+table+` WHERE id=$1`, id)
		if err != nil {
			sendErr(w, err)
			return
		}
		kindName := map[string]string{"dirs": "115 下载目录", "rules": "115 目录规则"}[table]
		if tag.RowsAffected() > 0 {
			logInfo("%s已删除：《%s》；已经下载到 115 的文件不受影响", kindName, deletedName)
		} else {
			logWarn("%s删除未执行：编号 %d 不存在，可能已经删过", kindName, id)
		}
		sendJSON(w, 200, map[string]any{"ok": true})
	case path == "/api/marks" && r.Method == "POST":
		var d struct {
			Scene Scene  `json:"scene"`
			Field string `json:"field"` // favourite | collected
			Value bool   `json:"value"`
		}
		if err := bodyJSON(r, &d); err != nil || (d.Field != "favourite" && d.Field != "collected") {
			sendErr(w, fmt.Errorf("标记参数错误"))
			return
		}
		k := markKey(d.Scene)
		_, err := pool.Exec(context.Background(),
			`INSERT INTO marks(k,`+d.Field+`) VALUES($1,$2)
			 ON CONFLICT(k) DO UPDATE SET `+d.Field+`=excluded.`+d.Field, k, d.Value)
		if err != nil {
			sendErr(w, err)
			return
		}
		markName := map[string]string{"favourite": "收藏", "collected": "已收集"}[d.Field]
		logInfo("影片标记已更新：%s，%s%s", sceneLogLabel(d.Scene), markName, map[bool]string{true: "已加上", false: "已取消"}[d.Value])
		sendJSON(w, 200, map[string]any{"ok": true})
	case path == "/api/115/folders":
		fs, err := list115Folders(q.Get("cid"))
		if err != nil {
			logWarn("115 文件夹读取失败：目录编号 %s，原因 %v；先确认 115 登录没过期，再检查 NAS 代理", q.Get("cid"), err)
			sendErr(w, err)
			return
		}
		logInfo("115 文件夹读取成功：目录编号 %s，共 %d 个文件夹，走 NAS 流量", q.Get("cid"), len(fs))
		sendJSON(w, 200, fs)
	case path == "/api/115/qr/start" && r.Method == "POST":
		var d struct {
			App string `json:"app"`
		}
		_ = bodyJSON(r, &d)
		res, err := qrStart(d.App)
		if err != nil {
			logWarn("115 扫码登录二维码获取失败：登录方式 %s，原因 %v；先检查 NAS 代理", qrApp(d.App), err)
			sendErr(w, err)
			return
		}
		logInfo("115 扫码登录二维码已生成：登录方式 %s，等待手机扫码确认", qrApp(d.App))
		sendJSON(w, 200, res)
	case path == "/api/115/qr/image":
		b, status, err := doHTTP("GET", "https://qrcodeapi.115.com/api/1.0/web/1.0/qrcode?qrfrom=1&client=0&uid="+url.QueryEscape(q.Get("uid")), nil, nil)
		if err != nil || status != 200 {
			sendErr(w, fmt.Errorf("二维码图片获取失败"))
			return
		}
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(b)
	case path == "/api/115/qr/status":
		st, err := qrStatus(q.Get("uid"), q.Get("time"), q.Get("sign"))
		if err != nil {
			sendErr(w, err)
			return
		}
		sendJSON(w, 200, map[string]any{"status": st})
	case path == "/api/115/qr/finish" && r.Method == "POST":
		var d struct {
			UID string `json:"uid"`
			App string `json:"app"`
		}
		_ = bodyJSON(r, &d)
		res, err := qrFinish(d.UID, d.App)
		if err != nil {
			logWarn("115 扫码登录完成失败：登录方式 %s，原因 %v；二维码可能已过期，请重新扫码", qrApp(d.App), err)
			sendErr(w, err)
			return
		}
		sendJSON(w, 200, res)
	case path == "/api/download" && r.Method == "POST":
		var d struct {
			Scene    Scene     `json:"scene"`
			Magnet   string    `json:"magnet"`
			DirID    *int64    `json:"dir_id"`
			Resource *Resource `json:"resource"`
		}
		if err := bodyJSON(r, &d); err != nil {
			sendErr(w, err)
			return
		}
		sendJSON(w, 200, doDownload(d.Scene, d.Magnet, d.DirID, d.Resource))
	case path == "/api/download/batch" && r.Method == "POST":
		var d struct {
			Items []Scene `json:"items"`
			DirID *int64  `json:"dir_id"`
		}
		if err := bodyJSON(r, &d); err != nil {
			sendErr(w, err)
			return
		}
		logInfo("115 批量下载已开始：共 %d 部，有资源的先一部一部提交 115，全部提交完后没资源的再逐部搜索，搜到选最优提交、搜不到跳过", len(d.Items))
		results := batchDownloadScenes(d.Items, d.DirID)
		okCount := 0
		for _, r := range results {
			if r["status"] == "ok" {
				okCount++
			}
		}
		logInfo("115 批量下载完成：共 %d 部，成功提交 %d 部，失败 %d 部；每部的目录和失败原因见上面的逐条日志", len(results), okCount, len(results)-okCount)
		sendJSON(w, 200, map[string]any{"results": results})
	case path == "/api/tasks":
		rows, _ := pool.Query(context.Background(),
			`SELECT id,created,title,dir_name,status,message FROM tasks ORDER BY id DESC LIMIT 100`)
		tasks := []map[string]any{}
		if rows != nil {
			defer rows.Close()
			for rows.Next() {
				var id, created int64
				var title, dir, status, msg *string
				_ = rows.Scan(&id, &created, &title, &dir, &status, &msg)
				tasks = append(tasks, map[string]any{"id": id, "created": created,
					"title": strVal(title), "dir": strVal(dir), "status": strVal(status), "message": strVal(msg)})
			}
		}
		sendJSON(w, 200, tasks)
	case path == "/api/upload" || path == "/api/identity/random":
		uploadHandler(w, r)
	case strings.HasPrefix(path, "/api/crawl/"):
		crawlHandler(w, r)
	case path == "/api/dbpreview" || path == "/api/dbpreview/rows":
		dbPreviewHandler(w, r)
	case strings.HasPrefix(path, "/api/dbshare/"):
		dbShareHandler(w, r)
	case strings.HasPrefix(path, "/api/initialdb/"):
		initialDBHandler(w, r)
	case path == "/api/logs":
		// Dialog renders the newest 1000; export carries all 5000.
		sendJSON(w, 200, map[string]any{"logs": recentLogsLimit(1000)})
	case path == "/api/logs/client" && r.Method == "POST":
		// Phone/browser-side events (client-network load/search) so the
		// log distinguishes 客户端流量 from NAS流量. Short + sanitized.
		var d struct {
			Level string `json:"level"`
			Msg   string `json:"msg"`
		}
		_ = bodyJSON(r, &d)
		msg := strings.TrimSpace(d.Msg)
		if r := []rune(msg); len(r) > 600 {
			msg = string(r[:600])
		}
		level := "INFO"
		if d.Level == "WARN" || d.Level == "ERROR" {
			level = d.Level
		}
		if msg != "" {
			logClient(level, msg)
		}
		sendJSON(w, 200, map[string]any{"ok": true})
	case path == "/api/logs/export":
		logs := recentLogs()
		logInfo("日志已导出：共 %d 条，包含时间、分类、正常/提醒/错误、NAS 或客户端流量来源；敏感信息已打码", len(logs))
		var b strings.Builder
		for _, e := range logs {
			fmt.Fprintf(&b, "%s [%s][%s][%s] %s\n", e.Time, e.Category, e.Level, e.Source, e.Msg)
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Content-Disposition",
			"attachment; filename=tps-log-"+time.Now().Format("20060102-150405")+".txt")
		_, _ = w.Write([]byte(b.String()))
	default:
		sendJSON(w, 404, map[string]any{"error": "not found"})
	}
}

// isSPAPath: page routes served the SPA shell. Each page has its own URL
// suffix like TPDB: /scenes /performers /performer-sites /sites /tags
// /scenes/<slug> /performers/<slug> /wiki /settings[/<tab>]; / is the scenes homepage.
func isSPAPath(path string) bool {
	switch path {
	case "/", "/scenes", "/performers", "/performer-sites", "/sites", "/tags", "/latest", "/wiki", "/settings":
		return true
	}
	return strings.HasPrefix(path, "/scenes/") || strings.HasPrefix(path, "/performers/") || strings.HasPrefix(path, "/settings/")
}

func strVal(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func settingOr(k, env, def string) string {
	if v := getSetting(k, env); v != "" {
		return v
	}
	return def
}

func firstN(s []string, n int) []string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
