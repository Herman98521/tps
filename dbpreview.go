package main

// Read-only database preview (设置 → 系统 → 数据库预览).
// User requirement (2026-12-29): see table structure and cached
// resources, view only — no download/export, no editing.
// Enforcement: GET-only endpoint, whitelisted tables/columns,
// READ ONLY transaction, secrets and magnet links masked server-side
// (never sent to the browser), no export route.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

type dbTableInfo struct {
	Name    string         `json:"name"`
	Comment string         `json:"comment"`
	Rows    int64          `json:"rows"`
	Size    int64          `json:"size_bytes"`
	Columns []dbColumnInfo `json:"columns"`
}

type dbColumnInfo struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Nullable bool   `json:"nullable"`
	Default  string `json:"default,omitempty"`
	PK       bool   `json:"pk,omitempty"`
}

// dbPreviewTables is the whitelist: table -> comment + default sort.
// Identifiers only ever come from this map, never from the request.
var dbPreviewTables = map[string]struct {
	comment string
	orderBy string
}{
	"scene_cache":           {"场景详情永久缓存（NAS，后台拉新）", "updated"},
	"scene_list_cache":      {"场景列表页永久缓存（NAS，后台拉新）", "updated"},
	"resource_cache":        {"磁力资源缓存（永久，已有资源不重搜）", "created"},
	"preview_cache":         {"磁力预览文件清单缓存（永久）", "created"},
	"preview_backlog":       {"后台解包排队（重启不丢，失败快速重试3次）", "queued"},
	"settings":              {"设置（密钥/Cookie 已打码）", "k"},
	"plugins":               {"上传的资源站插件", "id"},
	"dirs":                  {"115 下载目录", "id"},
	"rules":                 {"目录路由规则", "priority"},
	"tasks":                 {"115 离线下载任务记录（磁链已打码）", "id"},
	"marks":                 {"收藏/已收标记", "k"},
	"crawl_runs":            {"自动获取资源运行记录", "id"},
	"crawl_items":           {"自动获取资源爬取历史", "id"},
	"crawl_source_settings": {"自动获取每源线程/冷却设置", "plugin_name"},
	"crawl_seen":            {"自动获取已处理场景记录（防漏去重）", "scene_key"},
	"batch_search_runs":     {"后台批量搜索运行记录（切页/锁屏不停）", "id"},
	"batch_search_items":    {"后台批量搜索排队（重启续跑）", "id"},
	"rss_feeds":             {"RSS 订阅（名称/链接/自动刷新 cron）", "id"},
	"rss_items":             {"RSS 收录记录（匹配/未匹配原因）", "id"},
	"rss_magnets":           {"RSS 已收录磁力去重记录", "first_seen"},
	"collected_scenes":      {"最近收录场景（RSS/手动搜索，按收录时间倒序）", "collected_at"},
	"mismatch_redirects":    {"不匹配资源转投记录（磁力转投到匹配场景）", "checked_at"},
	"redirect_search_pending": {"转投场景待自动搜索（下次进详情页搜一次）", "pending_at"},
}

var dbPreviewOrder = []string{"scene_cache", "scene_list_cache", "resource_cache", "preview_cache", "preview_backlog", "settings", "plugins", "dirs", "rules", "tasks", "marks", "crawl_runs", "crawl_items", "crawl_source_settings", "crawl_seen", "batch_search_runs", "batch_search_items", "rss_feeds", "rss_items", "rss_magnets", "collected_scenes", "mismatch_redirects", "redirect_search_pending"}

// sensitiveSettingKey: settings values for these keys are never shown.
func sensitiveSettingKey(k string) bool {
	k = strings.ToLower(k)
	for _, s := range []string{"key", "cookie", "pass", "token", "secret", "uid", "avatar"} {
		if strings.Contains(k, s) {
			return true
		}
	}
	return false
}

func maskValue(v string) string {
	if v == "" {
		return "（空）"
	}
	return fmt.Sprintf("已设置（已隐藏，%d 字符）", len([]rune(v)))
}

// maskMagnet keeps only a short hash prefix so a row is identifiable
// but not usable for downloading.
func maskMagnet(m string) string {
	h := magnetHash(m)
	if h == "" {
		if m == "" {
			return ""
		}
		return "（已隐藏）"
	}
	if len(h) > 8 {
		h = h[:8]
	}
	return "magnet:?xt=urn:btih:" + h + "…（已隐藏）"
}

func magnetHash(m string) string {
	if mm := magnetRe.FindStringSubmatch(m); mm != nil {
		return mm[1]
	}
	return ""
}

// summarizeResourceCache renders one resource_cache data blob as a
// view-only summary: counts + per-resource name/source/size/match,
// with magnet links and page URLs stripped.
func summarizeResourceCache(data []byte) map[string]any {
	var d resourceResult
	out := map[string]any{}
	if json.Unmarshal(data, &d) != nil {
		out["summary"] = "（无法解析的缓存数据）"
		return out
	}
	items := make([]map[string]any, 0, len(d.Items))
	for _, it := range d.Items {
		items = append(items, map[string]any{
			"name": it.Name, "source": it.Source, "sources": it.Sources,
			"size_bytes": it.SizeBytes, "resolution": it.Resolution,
			"subtitle": it.Subtitle, "match_status": it.MatchStatus,
			"mismatch_reasons": it.MismatchReasons,
			"hash_prefix":      maskMagnet(it.Magnet),
		})
	}
	attempts := make([]map[string]any, 0, len(d.Attempts))
	for _, a := range d.Attempts {
		attempts = append(attempts, map[string]any{
			"source": a.Source, "keyword": a.Keyword, "status": a.Status,
			"count": a.Count, "via": a.Via,
		})
	}
	out["codes"] = d.Codes
	out["item_count"] = len(d.Items)
	out["items"] = items
	out["attempts"] = attempts
	out["errors"] = d.Errors
	return out
}

func summarizePreviewCache(data []byte) map[string]any {
	var d previewResult
	out := map[string]any{}
	if json.Unmarshal(data, &d) != nil {
		out["summary"] = "（无法解析的缓存数据）"
		return out
	}
	files := make([]map[string]any, 0, len(d.Files))
	for _, f := range d.Files {
		files = append(files, map[string]any{"path": f.Path, "size": f.Size})
	}
	out["name"] = d.Name
	out["file_count"] = d.FileCount
	out["total_size"] = d.TotalSize
	out["files"] = files
	return out
}

// sanitizeDBRow masks secrets/magnets in one generic row (from
// to_jsonb) before it leaves the server.
func sanitizeDBRow(table string, row map[string]any) map[string]any {
	switch table {
	case "settings":
		k, _ := row["k"].(string)
		v, _ := row["v"].(string)
		if sensitiveSettingKey(k) {
			row["v"] = maskValue(v)
		}
	case "rss_items":
		if _, ok := row["magnets"]; ok {
			row["magnets"] = "（磁力已隐藏）"
		}
	case "tasks":
		if m, ok := row["magnet"].(string); ok {
			row["magnet"] = maskMagnet(m)
		}
	case "plugins":
		// Plugin JSON is declarative config (no secrets); keep a
		// compact summary instead of the full blob.
		if raw, ok := row["data"]; ok {
			if b, err := json.Marshal(raw); err == nil {
				var p Plugin
				if json.Unmarshal(b, &p) == nil {
					row["data"] = map[string]any{
						"search_url": p.SearchURL, "keyword_templates": p.KeywordTemplates,
						"use_bypass": p.UseBypass,
					}
				}
			}
		}
	}
	return row
}

// dbPreviewHandler serves GET /api/dbpreview (tables+structure) and
// GET /api/dbpreview/rows?table=&page=&per_page=&q=&sort=&dir= (paged rows;
// per_page only 25/50/100, anything else falls back to 25).
// Any other method is rejected: this surface cannot modify or export.
func dbPreviewHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		sendJSON(w, 405, map[string]any{"error": "数据库预览只读，不支持修改或导出"})
		return
	}
	ctx := context.Background()
	tx, err := pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		sendErr(w, err)
		return
	}
	defer tx.Rollback(ctx) // read-only; nothing to commit

	if r.URL.Path == "/api/dbpreview/rows" {
		dbPreviewRows(w, r, tx)
		return
	}
	tables := []dbTableInfo{}
	for _, name := range dbPreviewOrder {
		info := dbTableInfo{Name: name, Comment: dbPreviewTables[name].comment}
		// name is from the whitelist above, safe to interpolate.
		_ = tx.QueryRow(ctx, `SELECT count(*), pg_total_relation_size($1) FROM `+name, name).Scan(&info.Rows, &info.Size)
		rows, qerr := tx.Query(ctx, `
SELECT c.column_name, c.data_type, c.is_nullable='YES', coalesce(c.column_default,''),
  EXISTS (SELECT 1 FROM information_schema.table_constraints tc
    JOIN information_schema.key_column_usage kcu
      ON tc.constraint_name=kcu.constraint_name AND tc.table_schema=kcu.table_schema
    WHERE tc.table_name=c.table_name AND tc.constraint_type='PRIMARY KEY'
      AND kcu.column_name=c.column_name)
FROM information_schema.columns c
WHERE c.table_schema='public' AND c.table_name=$1
ORDER BY c.ordinal_position`, name)
		if qerr == nil {
			for rows.Next() {
				var col dbColumnInfo
				if rows.Scan(&col.Name, &col.Type, &col.Nullable, &col.Default, &col.PK) == nil {
					info.Columns = append(info.Columns, col)
				}
			}
			rows.Close()
		}
		tables = append(tables, info)
	}
	totalRows := int64(0)
	for _, t := range tables {
		totalRows += t.Rows
	}
	logInfo("数据库预览已打开：只读查看 %d 张表，共 %d 行；敏感字段和磁力已打码，不会修改或导出数据库", len(tables), totalRows)
	sendJSON(w, 200, map[string]any{"tables": tables, "readonly": true})
}

func dbPreviewRows(w http.ResponseWriter, r *http.Request, tx pgx.Tx) {
	ctx := context.Background()
	q := r.URL.Query()
	table := q.Get("table")
	meta, ok := dbPreviewTables[table]
	if !ok {
		sendJSON(w, 400, map[string]any{"error": "未知表"})
		return
	}
	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	perPageReq, _ := strconv.Atoi(q.Get("per_page"))
	perPage := normalizePerPage(perPageReq)
	search := strings.TrimSpace(q.Get("q"))

	// Sort: column must be a real column of this whitelisted table
	// (checked against information_schema), direction asc|desc only.
	// Clicking a column header in the UI toggles asc/desc.
	sortCol := meta.orderBy
	dir := "DESC"
	if table == "settings" || table == "marks" || table == "rules" {
		dir = "ASC"
	}
	if s := q.Get("sort"); s != "" {
		var exists bool
		_ = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM information_schema.columns
			WHERE table_schema='public' AND table_name=$1 AND column_name=$2)`, table, s).Scan(&exists)
		if exists {
			sortCol = s
		}
	}
	if strings.EqualFold(q.Get("dir"), "asc") {
		dir = "ASC"
	} else if strings.EqualFold(q.Get("dir"), "desc") {
		dir = "DESC"
	}

	where := ""
	args := []any{}
	if search != "" {
		where = ` WHERE to_jsonb(t)::text ILIKE $1`
		args = append(args, "%"+search+"%")
	}
	var total int64
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table+` t`+where, args...).Scan(&total); err != nil {
		sendErr(w, err)
		return
	}
	// table/sortCol/dir are whitelist-validated identifiers above.
	query := `SELECT to_jsonb(t) FROM ` + table + ` t` + where +
		` ORDER BY t."` + sortCol + `" ` + dir + ` NULLS LAST LIMIT $` +
		strconv.Itoa(len(args)+1) + ` OFFSET $` + strconv.Itoa(len(args)+2)
	args = append(args, perPage, (page-1)*perPage)
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		sendErr(w, err)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var raw []byte
		if rows.Scan(&raw) != nil {
			continue
		}
		var row map[string]any
		if json.Unmarshal(raw, &row) != nil {
			continue
		}
		// Cache blobs get a structured, magnet-free summary instead
		// of the raw JSON (which contains full magnet links).
		if table == "resource_cache" || table == "preview_cache" {
			if d, ok := row["data"]; ok {
				if b, err := json.Marshal(d); err == nil {
					if table == "resource_cache" {
						row["data"] = summarizeResourceCache(b)
					} else {
						row["data"] = summarizePreviewCache(b)
					}
				}
			}
		}
		out = append(out, sanitizeDBRow(table, row))
	}
	// Stable key order hint for the frontend table header.
	keys := []string{}
	if len(out) > 0 {
		for k := range out[0] {
			keys = append(keys, k)
		}
		sort.Strings(keys)
	}
	logInfo("数据库预览读取完成：表 %s（%s），第 %d 页，每页 %d 条，本页 %d 条，符合条件共 %d 条；搜索词《%s》，按 %s %s 排序；只读，敏感字段已打码", table, meta.comment, page, perPage, len(out), total, truncate(search, 60), sortCol, map[string]string{"ASC": "升序", "DESC": "降序"}[dir])
	sendJSON(w, 200, map[string]any{
		"table": table, "page": page, "per_page": perPage, "total": total,
		"sort": sortCol, "dir": strings.ToLower(dir), "rows": out, "readonly": true,
	})
}
