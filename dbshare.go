package main

// Database sharing: export/import the permanent magnet caches so a
// fresh TPS (rebuilt container, or a friend's new install) does not
// have to re-search scenes that were already found.
//
//   - Export/import: one gzipped JSON file with resource_cache rows
//     that have resources (empty results are skipped: sharing them
//     would block the other side from searching) and preview_cache.
//     Uploaded resources live in resource_cache like crawled ones,
//     so they ride along. Secrets/dirs/rules/tasks are never
//     exported. Old v2 files with user-system sections still
//     import: their uploaded resources merge into resource_cache,
//     account/points sections are ignored (no user system).
//   - Import merges, never wipes: a non-empty local row is only
//     replaced by a newer non-empty imported row; an empty local row
//     is filled by any imported row with resources.
//   - GitHub auto-export: on a user-set 5-field cron schedule
//     (default "0 8 * * 1", Monday 08:00 local time; catching up
//     after downtime) the export file is committed to a GitHub repo
//     via the Contents API. Token/repo/branch/path/cron are settings.
//   - Custom database source: download an export file from a URL
//     (default: the owner's GitHub raw file) manually, or on a
//     user-set 5-field cron schedule, and merge it the same way.
//     All TPS scheduled tasks use 5-field cron (minute hour
//     day-of-month month day-of-week; no seconds, no year) and
//     share the visual cron editor in the settings page.

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	cacheExportFormat  = "tps-cache-export"
	cacheExportVersion = 2
	// Default database source / GitHub export target: the owner's
	// cache repo. The weekly export writes this file, and a fresh
	// install downloads from the same place by default.
	defaultGitHubRepo   = "Herman98521/tps-cache"
	defaultGitHubBranch = "main"
	defaultGitHubPath   = "tps-cache.json.gz"
	defaultDBSourceURL  = "https://raw.githubusercontent.com/Herman98521/tps-cache/main/tps-cache.json.gz"

	maxImportBytes    = 512 << 20 // decompressed import cap
	maxImportRows     = 2000000
	githubContentsMax = 95 << 20 // Contents API practical limit ~100MB
	dbShareTickEvery  = time.Minute
	// Default auto-export schedule: Monday 08:00 local time.
	// Users can change it to any 5-field cron expression.
	defaultGitHubCron = "0 8 * * 1"
	// Default database-source auto-update schedule (off until the
	// user enables it): Monday 09:00, an hour after the default
	// export so a fresh export is what gets downloaded.
	defaultSourceCron = "0 9 * * 1"
)

type cacheExportRow struct {
	Key     string          `json:"key"`
	Data    json.RawMessage `json:"data"`
	Created int64           `json:"created"`
}

type cacheExport struct {
	Format        string           `json:"format"`
	Version       int              `json:"version"`
	ExportedAt    int64            `json:"exported_at"`
	TPSVersion    string           `json:"tps_version"`
	ResourceCache []cacheExportRow `json:"resource_cache"`
	PreviewCache  []cacheExportRow `json:"preview_cache"`
	// Legacy (pre-1234 user system): uploaded resources from old
	// v2 exports; merged into resource_cache on import. New
	// exports never write this (uploads are already in the cache).
	UserResources []exportUserResource `json:"user_resources,omitempty"`
}

type exportUserResource struct {
	ID         int64  `json:"id"`
	UserID     int64  `json:"user_id"`
	SceneSlug  string `json:"scene_slug"`
	SceneTitle string `json:"scene_title,omitempty"`
	SceneSite  string `json:"scene_site,omitempty"`
	SceneDate  string `json:"scene_date,omitempty"`
	SceneCode  string `json:"scene_code,omitempty"`
	Title      string `json:"title"`
	Link       string `json:"link"`
	SizeText   string `json:"size_text,omitempty"`
	SizeBytes  int64  `json:"size_bytes,omitempty"`
	Resolution string `json:"resolution,omitempty"`
	Source     string `json:"source,omitempty"`
	SubLang    string `json:"sub_lang,omitempty"`
	SubType    string `json:"sub_type,omitempty"`
	Note       string `json:"note,omitempty"`
	Created    int64  `json:"created,omitempty"`
}

// resourceItemCount counts items in a resource_cache data blob.
func resourceItemCount(data json.RawMessage) int {
	var d struct {
		Items []json.RawMessage `json:"items"`
	}
	if json.Unmarshal(data, &d) != nil {
		return 0
	}
	return len(d.Items)
}

// buildCacheExport reads both caches. Resource rows with no items
// are skipped (see file header).
func buildCacheExport(ctx context.Context) (*cacheExport, error) {
	exp := &cacheExport{
		Format: cacheExportFormat, Version: cacheExportVersion,
		ExportedAt: time.Now().Unix(), TPSVersion: version,
		ResourceCache: []cacheExportRow{}, PreviewCache: []cacheExportRow{},
	}
	rows, err := pool.Query(ctx, `SELECT code,data,created FROM resource_cache ORDER BY code`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r cacheExportRow
		var data []byte
		if err := rows.Scan(&r.Key, &data, &r.Created); err != nil {
			rows.Close()
			return nil, err
		}
		if resourceItemCount(data) == 0 {
			continue
		}
		r.Data = json.RawMessage(data)
		exp.ResourceCache = append(exp.ResourceCache, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = pool.Query(ctx, `SELECT infohash,data,created FROM preview_cache ORDER BY infohash`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r cacheExportRow
		var data []byte
		if err := rows.Scan(&r.Key, &data, &r.Created); err != nil {
			return nil, err
		}
		r.Data = json.RawMessage(data)
		exp.PreviewCache = append(exp.PreviewCache, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	return exp, nil
}

func gzipCacheExport(exp *cacheExport) ([]byte, error) {
	raw, err := json.Marshal(exp)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	gz, _ := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if _, err := gz.Write(raw); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// parseCacheExport accepts gzipped or plain JSON and validates the
// envelope. Row data must be JSON objects; resource rows must carry
// an items array (empty ones are dropped by the importer).
func parseCacheExport(raw []byte) (*cacheExport, error) {
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		gz, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("导出文件不是有效的 gzip: %v", err)
		}
		raw, err = io.ReadAll(io.LimitReader(gz, maxImportBytes+1))
		if err != nil {
			return nil, fmt.Errorf("解压导出文件失败: %v", err)
		}
		if len(raw) > maxImportBytes {
			return nil, fmt.Errorf("导出文件过大（解压后超过 %d MB）", maxImportBytes>>20)
		}
	}
	var exp cacheExport
	if err := json.Unmarshal(raw, &exp); err != nil {
		return nil, fmt.Errorf("不是 TPS 缓存导出文件（JSON 解析失败）: %v", err)
	}
	if exp.Format != cacheExportFormat {
		return nil, fmt.Errorf("不是 TPS 缓存导出文件（format=%q）", exp.Format)
	}
	if exp.Version > cacheExportVersion {
		return nil, fmt.Errorf("导出文件版本 %d 比当前 TPS 支持的 %d 新，请先升级 TPS", exp.Version, cacheExportVersion)
	}
	if len(exp.ResourceCache)+len(exp.PreviewCache)+
		len(exp.UserResources) > maxImportRows {
		return nil, fmt.Errorf("导出文件行数过多（超过 %d 行）", maxImportRows)
	}
	for _, r := range exp.ResourceCache {
		if r.Key == "" || !json.Valid(r.Data) {
			return nil, fmt.Errorf("导出文件里有损坏的 resource_cache 行")
		}
	}
	for _, r := range exp.PreviewCache {
		if r.Key == "" || !json.Valid(r.Data) {
			return nil, fmt.Errorf("导出文件里有损坏的 preview_cache 行")
		}
	}
	for _, r := range exp.UserResources {
		if r.SceneSlug == "" || r.Link == "" {
			return nil, fmt.Errorf("导出文件里有损坏的用户资源行")
		}
	}
	return &exp, nil
}

type importResult struct {
	ResourceInserted      int `json:"resource_inserted"`
	ResourceUpdated       int `json:"resource_updated"`
	ResourceSkipped       int `json:"resource_skipped"`
	PreviewInserted       int `json:"preview_inserted"`
	PreviewSkipped        int `json:"preview_skipped"`
	UserResourcesInserted int `json:"user_resources_inserted"`
	UserResourcesSkipped  int `json:"user_resources_skipped"`
}

// importCacheExport merges an export into the local caches in one
// transaction. Existing resources are never wiped: a resource row is
// replaced only when the local row is empty and the imported row has
// items, or both have items and the imported row is newer.
func importCacheExport(ctx context.Context, exp *cacheExport) (importResult, error) {
	var res importResult
	tx, err := pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(ctx)
	for _, r := range exp.ResourceCache {
		if resourceItemCount(r.Data) == 0 {
			res.ResourceSkipped++
			continue
		}
		var inserted bool
		err := tx.QueryRow(ctx, `
INSERT INTO resource_cache(code,data,created) VALUES($1,$2,$3)
ON CONFLICT(code) DO UPDATE SET data=excluded.data, created=excluded.created
WHERE jsonb_array_length(COALESCE(resource_cache.data->'items','[]'::jsonb)) = 0
   OR excluded.created > resource_cache.created
RETURNING (xmax = 0)`, r.Key, []byte(r.Data), r.Created).Scan(&inserted)
		if errors.Is(err, pgx.ErrNoRows) {
			// Conflict and the WHERE kept the local row.
			res.ResourceSkipped++
			continue
		}
		if err != nil {
			return res, err
		}
		if inserted {
			res.ResourceInserted++
		} else {
			res.ResourceUpdated++
		}
	}
	for _, r := range exp.PreviewCache {
		tag, err := tx.Exec(ctx, `
INSERT INTO preview_cache(infohash,data,created) VALUES($1,$2,$3)
ON CONFLICT(infohash) DO NOTHING`, r.Key, []byte(r.Data), r.Created)
		if err != nil {
			return res, err
		}
		if tag.RowsAffected() > 0 {
			res.PreviewInserted++
		} else {
			res.PreviewSkipped++
		}
	}
	if err := importLegacyUserResources(ctx, tx, exp, &res); err != nil {
		return res, err
	}
	if err := tx.Commit(ctx); err != nil {
		return res, err
	}
	// Imported resources without a preview yet are queued for
	// background unpack too (low priority); already-unpacked
	// ones are skipped by the worker via preview_cache.
	queued := 0
	for _, r := range exp.ResourceCache {
		var d resourceResult
		if json.Unmarshal(r.Data, &d) == nil && len(d.Items) > 0 {
			queued += prefetchPreviewResourcesPrio(d.Items, false, "") // cache rows carry no scene label
		}
	}
	logInfo("数据库缓存导入完成：文件来自 TPS %s，导出于 %s；资源缓存文件里 %d 行，新增 %d 行、更新 %d 行、跳过 %d 行（本地更新或空结果不覆盖）；磁力预览文件里 %d 条，新增 %d 条、已有跳过 %d 条；旧版上传资源合并 %d 条、跳过 %d 条。导入只合并、不清空本地缓存，已排队解包 %d 条", exp.TPSVersion, time.Unix(exp.ExportedAt, 0).Format("2006-01-02 15:04"), len(exp.ResourceCache), res.ResourceInserted, res.ResourceUpdated, res.ResourceSkipped, len(exp.PreviewCache), res.PreviewInserted, res.PreviewSkipped, res.UserResourcesInserted, res.UserResourcesSkipped, queued)
	return res, nil
}

// ---------- settings ----------
type dbShareConfig struct {
	GitHubEnabled bool
	GitHubToken   string
	GitHubRepo    string
	GitHubBranch  string
	GitHubPath    string
	GitHubCron    string
	SourceURL     string
	SourceToken   string
	SourceEnabled bool
	SourceCron    string
}

// legacyIntervalCron maps the pre-cron source-update interval
// (hours) to the closest 5-field cron expression, so users who
// had auto-update on keep it after upgrading to cron scheduling.
func legacyIntervalCron(hours int) (string, bool) {
	switch hours {
	case 24:
		return "0 8 * * *", true // daily 08:00
	case 72:
		return "0 8 */3 * *", true // every 3 days 08:00
	case 168:
		return "0 8 * * 1", true // Monday 08:00
	case 720:
		return "0 8 1 * *", true // monthly, 1st 08:00
	}
	return "", false
}

func loadDBShareConfig() dbShareConfig {
	// Source auto-update is cron-scheduled like every TPS timer.
	// Until the user saves the new settings, a legacy interval
	// (>0 hours) means enabled with the mapped cron expression.
	sourceCron := getSetting("db_source_cron", "")
	sourceEnabled := getSetting("db_source_cron_enabled", "") == "1"
	if sourceCron == "" {
		interval, _ := strconv.Atoi(getSetting("db_source_interval_hours", ""))
		if mapped, ok := legacyIntervalCron(interval); ok {
			sourceCron, sourceEnabled = mapped, true
		} else {
			sourceCron = defaultSourceCron
		}
	}
	return dbShareConfig{
		GitHubEnabled: getSetting("gh_export_enabled", "") == "1",
		GitHubToken:   getSetting("gh_token", ""),
		GitHubRepo:    settingOr("gh_repo", "", defaultGitHubRepo),
		GitHubBranch:  settingOr("gh_branch", "", defaultGitHubBranch),
		GitHubPath:    settingOr("gh_path", "", defaultGitHubPath),
		GitHubCron:    settingOr("gh_cron", "", defaultGitHubCron),
		SourceURL:     settingOr("db_source_url", "", defaultDBSourceURL),
		SourceToken:   getSetting("db_source_token", ""),
		SourceEnabled: sourceEnabled,
		SourceCron:    sourceCron,
	}
}

// ---------- GitHub export ----------
func githubContentsURL(repo, path string) string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return "https://api.github.com/repos/" + repo + "/contents/" + strings.Join(parts, "/")
}

func githubHeaders(token string) map[string]string {
	return map[string]string{
		"Authorization":        "Bearer " + token,
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
	}
}

// exportToGitHub builds the export file and commits it to the
// configured repo via the Contents API (create or update in place).
func exportToGitHub(ctx context.Context) (string, error) {
	cfg := loadDBShareConfig()
	if cfg.GitHubToken == "" {
		return "", fmt.Errorf("未填写 GitHub Token（设置 → 系统 → 导入导出数据库）")
	}
	if !strings.Contains(cfg.GitHubRepo, "/") {
		return "", fmt.Errorf("GitHub 仓库格式应为 owner/repo，当前 %q", cfg.GitHubRepo)
	}
	exp, err := buildCacheExport(ctx)
	if err != nil {
		return "", err
	}
	gz, err := gzipCacheExport(exp)
	if err != nil {
		return "", err
	}
	if len(gz) > githubContentsMax {
		return "", fmt.Errorf("导出文件 %d MB，超过 GitHub Contents API 上限，请改用手动导出分享", len(gz)>>20)
	}
	apiURL := githubContentsURL(cfg.GitHubRepo, cfg.GitHubPath)
	// Existing file sha is required to update it.
	sha := ""
	var existing struct {
		SHA string `json:"sha"`
	}
	if err := httpJSONTimeout("GET", apiURL+"?ref="+url.QueryEscape(cfg.GitHubBranch),
		nil, githubHeaders(cfg.GitHubToken), &existing, 60*time.Second); err == nil {
		sha = existing.SHA
	}
	payload := map[string]any{
		"message": fmt.Sprintf("TPS cache export %s (%d scenes, %d previews)",
			time.Now().Format("2006-01-02 15:04"), len(exp.ResourceCache), len(exp.PreviewCache)),
		"content": base64.StdEncoding.EncodeToString(gz),
		"branch":  cfg.GitHubBranch,
	}
	if sha != "" {
		payload["sha"] = sha
	}
	body, _ := json.Marshal(payload)
	var out struct {
		Content struct {
			HTMLURL string `json:"html_url"`
		} `json:"content"`
	}
	if err := httpJSONTimeout("PUT", apiURL, bytes.NewReader(body),
		githubHeaders(cfg.GitHubToken), &out, 180*time.Second); err != nil {
		return "", fmt.Errorf("导出到 GitHub 失败: %w", err)
	}
	msg := fmt.Sprintf("已导出 %d 部场景资源 + %d 条预览缓存（含上传资源）到 %s/%s（%s）",
		len(exp.ResourceCache), len(exp.PreviewCache), cfg.GitHubRepo, cfg.GitHubPath,
		out.Content.HTMLURL)
	logInfo("GitHub 导出成功：仓库 %s，分支 %s，文件 %s，大小 %s；%s。Token 不记录", cfg.GitHubRepo, cfg.GitHubBranch, cfg.GitHubPath, humanSize(int64(len(gz))), msg)
	return msg, nil
}

// ---------- database source update ----------
// updateFromSource downloads the export file from the configured
// source URL and merges it into the local caches.
func updateFromSource(ctx context.Context) (string, error) {
	cfg := loadDBShareConfig()
	if cfg.SourceURL == "" {
		return "", fmt.Errorf("未填写数据库源地址（设置 → 系统 → 导入导出数据库）")
	}
	headers := map[string]string{}
	if cfg.SourceToken != "" {
		headers["Authorization"] = "Bearer " + cfg.SourceToken
	}
	// Not doHTTPTimeout: that caps bodies at 8MB, exports can be bigger.
	reqCtx, cancel := context.WithTimeout(ctx, 300*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, "GET", cfg.SourceURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := outboundClient(cfg.SourceURL).Do(req)
	if err != nil {
		return "", fmt.Errorf("下载数据库源失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("下载数据库源失败: HTTP %d（%s）", resp.StatusCode, cfg.SourceURL)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxImportBytes+1))
	if err != nil {
		return "", fmt.Errorf("下载数据库源失败: %w", err)
	}
	exp, err := parseCacheExport(raw)
	if err != nil {
		return "", err
	}
	res, err := importCacheExport(ctx, exp)
	if err != nil {
		return "", err
	}
	msg := fmt.Sprintf("数据库源更新完成：资源 新增 %d、更新 %d、跳过 %d；预览 新增 %d、跳过 %d；旧版上传资源 合并 %d",
		res.ResourceInserted, res.ResourceUpdated, res.ResourceSkipped,
		res.PreviewInserted, res.PreviewSkipped, res.UserResourcesInserted)
	logInfo("数据库源更新成功：来源 %s，下载文件 %s；%s。Token 不记录", logHostPath(cfg.SourceURL), humanSize(int64(len(raw))), msg)
	return msg, nil
}

// ---------- scheduler ----------
// 5-field cron: minute hour day-of-month month day-of-week.
// Supports *, lists (1,15), ranges (1-5), steps (*/6, 1-30/2) and
// English names (JAN-DEC, SUN-SAT); day-of-week 0 and 7 are Sunday.
// Standard cron day rule: when both day-of-month and day-of-week
// are restricted, a day matches if either matches.
type cronSchedule struct {
	minute, hour, dom, month, dow map[int]bool
	domRestricted, dowRestricted  bool
}

var cronMonthNames = map[string]int{
	"JAN": 1, "FEB": 2, "MAR": 3, "APR": 4, "MAY": 5, "JUN": 6,
	"JUL": 7, "AUG": 8, "SEP": 9, "OCT": 10, "NOV": 11, "DEC": 12,
}
var cronDowNames = map[string]int{
	"SUN": 0, "MON": 1, "TUE": 2, "WED": 3, "THU": 4, "FRI": 5, "SAT": 6,
}

func parseCronField(field string, min, max int, names map[string]int) (map[int]bool, error) {
	out := map[int]bool{}
	value := func(tok string) (int, error) {
		if names != nil {
			if v, ok := names[strings.ToUpper(tok)]; ok {
				return v, nil
			}
		}
		v, err := strconv.Atoi(tok)
		if err != nil || v < min || v > max {
			return 0, fmt.Errorf("%q 不在 %d-%d 范围内", tok, min, max)
		}
		return v, nil
	}
	for _, part := range strings.Split(field, ",") {
		base, step := part, 1
		if i := strings.Index(part, "/"); i >= 0 {
			base = part[:i]
			n, err := strconv.Atoi(part[i+1:])
			if err != nil || n < 1 {
				return nil, fmt.Errorf("步长 %q 无效", part[i+1:])
			}
			step = n
		}
		lo, hi := min, max
		switch {
		case base == "*":
		case strings.Contains(base, "-"):
			ab := strings.SplitN(base, "-", 2)
			var err error
			if lo, err = value(ab[0]); err != nil {
				return nil, err
			}
			if hi, err = value(ab[1]); err != nil {
				return nil, err
			}
			if lo > hi {
				return nil, fmt.Errorf("范围 %q 起始大于结束", base)
			}
		default:
			v, err := value(base)
			if err != nil {
				return nil, err
			}
			lo, hi = v, v
			if step > 1 { // "2/6" means from 2 to max step 6
				hi = max
			}
		}
		for v := lo; v <= hi; v += step {
			out[v] = true
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("字段 %q 为空", field)
	}
	return out, nil
}

func parseCron(expr string) (*cronSchedule, error) {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return nil, fmt.Errorf("cron 表达式应为 5 位（分 时 日 月 周），如 %q（每周一 08:00）", defaultGitHubCron)
	}
	specs := []struct {
		min, max int
		names    map[string]int
		label    string
	}{
		{0, 59, nil, "分钟"}, {0, 23, nil, "小时"}, {1, 31, nil, "日"},
		{1, 12, cronMonthNames, "月"}, {0, 7, cronDowNames, "周"},
	}
	sets := make([]map[int]bool, 5)
	for i, sp := range specs {
		set, err := parseCronField(fields[i], sp.min, sp.max, sp.names)
		if err != nil {
			return nil, fmt.Errorf("cron 第 %d 位（%s）无效: %v", i+1, sp.label, err)
		}
		sets[i] = set
	}
	if sets[4][7] { // 7 = Sunday, same as 0
		sets[4][0] = true
		delete(sets[4], 7)
	}
	return &cronSchedule{
		minute: sets[0], hour: sets[1], dom: sets[2], month: sets[3], dow: sets[4],
		domRestricted: fields[2] != "*", dowRestricted: fields[4] != "*",
	}, nil
}

func (c *cronSchedule) matchesDay(t time.Time) bool {
	if !c.month[int(t.Month())] {
		return false
	}
	domOK, dowOK := c.dom[t.Day()], c.dow[int(t.Weekday())]
	switch {
	case c.domRestricted && c.dowRestricted:
		return domOK || dowOK
	case c.domRestricted:
		return domOK
	case c.dowRestricted:
		return dowOK
	default:
		return true
	}
}

// prevCronSlot returns the latest cron slot at or before now
// (searching back up to ~5 years so Feb-29 schedules resolve).
func prevCronSlot(expr string, now time.Time) (time.Time, bool) {
	c, err := parseCron(expr)
	if err != nil {
		return time.Time{}, false
	}
	now = now.Truncate(time.Minute)
	for d := 0; d < 366*5; d++ {
		day := now.AddDate(0, 0, -d)
		if !c.matchesDay(day) {
			continue
		}
		for h := 23; h >= 0; h-- {
			if !c.hour[h] {
				continue
			}
			for m := 59; m >= 0; m-- {
				if !c.minute[m] {
					continue
				}
				slot := time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, now.Location())
				if !slot.After(now) {
					return slot, true
				}
			}
		}
	}
	return time.Time{}, false
}

// nextCronSlot returns the first cron slot strictly after now.
func nextCronSlot(expr string, now time.Time) (time.Time, bool) {
	c, err := parseCron(expr)
	if err != nil {
		return time.Time{}, false
	}
	for d := 0; d < 366*5; d++ {
		day := now.AddDate(0, 0, d)
		if !c.matchesDay(day) {
			continue
		}
		for h := 0; h < 24; h++ {
			if !c.hour[h] {
				continue
			}
			for m := 0; m < 60; m++ {
				if !c.minute[m] {
					continue
				}
				slot := time.Date(day.Year(), day.Month(), day.Day(), h, m, 0, 0, now.Location())
				if slot.After(now) {
					return slot, true
				}
			}
		}
	}
	return time.Time{}, false
}

// cronDue: the latest cron slot has not run yet (catches up once
// if the container was off at the slot). Shared by every TPS
// scheduled task; all of them are 5-field cron.
func cronDue(now time.Time, lastRun int64, expr string) bool {
	slot, ok := prevCronSlot(expr, now)
	return ok && lastRun < slot.Unix()
}

func settingUnix(k string) int64 {
	v, _ := strconv.ParseInt(getSetting(k, ""), 10, 64)
	return v
}

// dbShareScheduler runs the cron-scheduled GitHub export and the periodic
// database-source update. Results land in settings for the UI.
func dbShareScheduler() {
	for {
		time.Sleep(dbShareTickEvery)
		cfg := loadDBShareConfig()
		now := time.Now()
		if cfg.GitHubEnabled && cfg.GitHubToken != "" &&
			cronDue(now, settingUnix("gh_last_export"), cfg.GitHubCron) {
			msg, err := exportToGitHub(context.Background())
			// Record the attempt either way: a missed slot catches
			// up once, a failure waits for the next slot instead of
			// retrying every minute.
			setSetting("gh_last_export", strconv.FormatInt(now.Unix(), 10))
			if err != nil {
				logError("GitHub 自动导出失败：仓库 %s，分支 %s，文件 %s，计划时间 %s，下次 %s；原因 %v。先检查 GitHub Token 权限、仓库名和 NAS 代理", cfg.GitHubRepo, cfg.GitHubBranch, cfg.GitHubPath, cfg.GitHubCron, nextGitHubExport(), err)
				setSetting("gh_last_result", "失败 "+now.Format("2006-01-02 15:04")+": "+err.Error())
			} else {
				setSetting("gh_last_result", "成功 "+now.Format("2006-01-02 15:04")+": "+msg)
			}
		}
		if cfg.SourceEnabled && cronDue(now, settingUnix("db_source_last"), cfg.SourceCron) {
			msg, err := updateFromSource(context.Background())
			// Record the attempt either way so a broken source is
			// retried at the next cron slot, not every minute.
			setSetting("db_source_last", strconv.FormatInt(now.Unix(), 10))
			if err != nil {
				logError("数据库源自动更新失败：来源 %s，计划时间 %s，下次 %s；原因 %v。先检查数据库源地址、Token 和 NAS 代理", logHostPath(cfg.SourceURL), cfg.SourceCron, nextSourceUpdate(), err)
				setSetting("db_source_result", "失败 "+now.Format("2006-01-02 15:04")+": "+err.Error())
			} else {
				setSetting("db_source_result", "成功 "+now.Format("2006-01-02 15:04")+": "+msg)
			}
		}
	}
}

// nextGitHubExport formats the next scheduled auto-export for the
// settings page ("" when the expression has no slot in ~5 years).
func nextGitHubExport() string {
	slot, ok := nextCronSlot(loadDBShareConfig().GitHubCron, time.Now())
	if !ok {
		return ""
	}
	return slot.Format("2006-01-02 15:04")
}

// nextSourceUpdate formats the next scheduled source auto-update.
func nextSourceUpdate() string {
	slot, ok := nextCronSlot(loadDBShareConfig().SourceCron, time.Now())
	if !ok {
		return ""
	}
	return slot.Format("2006-01-02 15:04")
}

// ---------- HTTP handlers ----------
func dbShareHandler(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch {
	case r.URL.Path == "/api/dbshare/export" && r.Method == "GET":
		exp, err := buildCacheExport(ctx)
		if err != nil {
			sendErr(w, err)
			return
		}
		gz, err := gzipCacheExport(exp)
		if err != nil {
			sendErr(w, err)
			return
		}
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("Content-Disposition",
			"attachment; filename=tps-cache-"+time.Now().Format("20060102-150405")+".json.gz")
		_, _ = w.Write(gz)
		logInfo("数据库缓存已手动导出：资源缓存 %d 行，磁力预览 %d 条，文件大小 %s；不包含密码、Key、Token、115 登录信息、目录和规则", len(exp.ResourceCache), len(exp.PreviewCache), humanSize(int64(len(gz))))
	case r.URL.Path == "/api/dbshare/import-template" && r.Method == "GET":
		serveImportTemplate(w, "tps-import-template.json", importTemplateJSON, "application/json")
	case r.URL.Path == "/api/dbshare/import-examples" && r.Method == "GET":
		serveImportTemplate(w, "tps-import-examples.json", importExamplesJSON, "application/json")
	case r.URL.Path == "/api/dbshare/import-template.csv" && r.Method == "GET":
		serveImportTemplate(w, "tps-import-template.csv", importTemplateCSV, "text/csv; charset=utf-8")
	case r.URL.Path == "/api/dbshare/import" && r.Method == "POST":
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxImportBytes+1))
		if err != nil {
			sendErr(w, err)
			return
		}
		// External resources crawled from other sites (template in
		// IMPORT.md) are detected by format/array/CSV/JSONL shape
		// and merged by identity alias; anything else is treated
		// as a TPS cache export.
		logInfo("数据库导入文件已收到：大小 %s，正在识别是 TPS 缓存文件还是外部资源文件", humanSize(int64(len(raw))))
		if entries, source, ok, perr := parseExternalImport(raw); ok {
			if perr != nil {
				logWarn("外部资源导入文件解析失败：大小 %s，原因 %v", humanSize(int64(len(raw))), perr)
				sendErr(w, perr)
				return
			}
			res, err := importExternalEntries(ctx, entries, source)
			if err != nil {
				logError("外部资源导入失败：文件里 %d 条，来源 %s，原因 %v；本地缓存未清空", len(entries), source, err)
				sendErr(w, err)
				return
			}
			sendJSON(w, 200, res)
			return
		}
		exp, err := parseCacheExport(raw)
		if err != nil {
			logWarn("数据库导入文件识别失败：大小 %s，原因 %v", humanSize(int64(len(raw))), err)
			sendErr(w, err)
			return
		}
		res, err := importCacheExport(ctx, exp)
		if err != nil {
			logError("数据库缓存导入失败：文件里资源 %d 行、预览 %d 条，原因 %v；导入事务已回滚，本地缓存未清空", len(exp.ResourceCache), len(exp.PreviewCache), err)
			sendErr(w, err)
			return
		}
		sendJSON(w, 200, res)
	case r.URL.Path == "/api/dbshare/github-export" && r.Method == "POST":
		logInfo("GitHub 手动导出已开始：仓库 %s，分支 %s，文件 %s", loadDBShareConfig().GitHubRepo, loadDBShareConfig().GitHubBranch, loadDBShareConfig().GitHubPath)
		msg, err := exportToGitHub(ctx)
		if err != nil {
			logError("GitHub 手动导出失败：原因 %v。先检查 GitHub Token 权限、仓库名和 NAS 代理", err)
			sendErr(w, err)
			return
		}
		now := time.Now()
		setSetting("gh_last_export", strconv.FormatInt(now.Unix(), 10))
		setSetting("gh_last_result", "成功 "+now.Format("2006-01-02 15:04")+": "+msg)
		sendJSON(w, 200, map[string]any{"ok": true, "message": msg})
	case r.URL.Path == "/api/dbshare/source-update" && r.Method == "POST":
		logInfo("数据库源手动更新已开始：来源 %s，下载后只合并、不清空本地缓存", logHostPath(loadDBShareConfig().SourceURL))
		msg, err := updateFromSource(ctx)
		now := time.Now()
		setSetting("db_source_last", strconv.FormatInt(now.Unix(), 10))
		if err != nil {
			setSetting("db_source_result", "失败 "+now.Format("2006-01-02 15:04")+": "+err.Error())
			logError("数据库源手动更新失败：来源 %s，原因 %v。先检查地址、Token 和 NAS 代理", logHostPath(loadDBShareConfig().SourceURL), err)
			sendErr(w, err)
			return
		}
		setSetting("db_source_result", "成功 "+now.Format("2006-01-02 15:04")+": "+msg)
		sendJSON(w, 200, map[string]any{"ok": true, "message": msg})
	default:
		sendJSON(w, 404, map[string]any{"error": "not found"})
	}
}

// importLegacyUserResources merges uploaded resources from old
// (pre-1234 user-system) v2 exports into resource_cache, grouped
// under an external-import alias key for their scene so the detail
// page merges them in. Account/points sections of old files are
// ignored entirely.
func importLegacyUserResources(ctx context.Context, tx pgx.Tx, exp *cacheExport, res *importResult) error {
	groups := map[string][]Resource{}
	order := []string{}
	for _, r := range exp.UserResources {
		item, err := uploadToResource(uploadInput{
			Title: r.Title, Link: r.Link, SizeText: r.SizeText,
			Resolution: r.Resolution, Source: r.Source,
			SubLang: r.SubLang, SubType: r.SubType, Note: r.Note,
		})
		if err != nil {
			res.UserResourcesSkipped++
			continue
		}
		if r.SizeBytes > 0 {
			item.SizeBytes = r.SizeBytes
		}
		if r.Created > 0 {
			item.Created = r.Created
		}
		sc := Scene{Slug: r.SceneSlug, Title: r.SceneTitle, Site: r.SceneSite,
			Date: r.SceneDate, Code: r.SceneCode}
		aliases := sceneImportAliases(sc, deriveCodes(sc))
		if len(aliases) == 0 {
			res.UserResourcesSkipped++
			continue
		}
		key := aliases[0]
		if _, ok := groups[key]; !ok {
			order = append(order, key)
		}
		groups[key] = append(groups[key], item)
	}
	for _, key := range order {
		var data []byte
		var created int64
		existing := resourceResult{Items: []Resource{}, Errors: []string{}}
		err := tx.QueryRow(ctx,
			`SELECT data,created FROM resource_cache WHERE code=$1`, key).Scan(&data, &created)
		if err == nil {
			_ = json.Unmarshal(data, &existing)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		before := len(existing.Items)
		existing.Items, _ = mergeResourceItems(existing.Items, groups[key])
		res.UserResourcesInserted += len(existing.Items) - before
		b, err := json.Marshal(existing)
		if err != nil {
			return err
		}
		if created == 0 {
			created = time.Now().Unix()
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO resource_cache(code,data,created) VALUES($1,$2,$3)
ON CONFLICT(code) DO UPDATE SET data=excluded.data,created=excluded.created`,
			key, b, created); err != nil {
			return err
		}
	}
	return nil
}
