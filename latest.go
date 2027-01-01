package main

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// ---------- 最近收录 (collected scenes) ----------
//
// The 最近 nav page lists scenes whose resources were collected
// by RSS or by a manual search (detail-page search, batch search,
// plugin test), newest collection first. One row per scene: the
// scene snapshot for the card, where it was collected from, and
// when. Re-collecting a scene (new RSS magnets, a fresh manual
// search that finds resources) moves it back to the front.
// Auto-crawl finds are not recorded here — the page is RSS +
// manual only, per the user.

const collectedDDL = `
CREATE TABLE IF NOT EXISTS collected_scenes(slug TEXT PRIMARY KEY, scene JSONB NOT NULL DEFAULT '{}'::jsonb, source TEXT NOT NULL DEFAULT '', collected_at BIGINT NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS collected_scenes_at_idx ON collected_scenes(collected_at DESC);
`

// recordCollectedScene upserts one collected scene at the front
// of the 最近 list. Best-effort: a failure here never breaks the
// search/RSS flow that collected the resources.
func recordCollectedScene(sc Scene, source string) {
	if pool == nil {
		return
	}
	slug := strings.TrimSpace(sc.Slug)
	if slug == "" {
		slug = strings.TrimSpace(sc.ID)
	}
	if slug == "" || strings.TrimSpace(sc.Title) == "" {
		return
	}
	sc.Similar = nil
	b, err := json.Marshal(sc)
	if err != nil {
		return
	}
	_, _ = pool.Exec(context.Background(), `
INSERT INTO collected_scenes(slug,scene,source,collected_at) VALUES($1,$2,$3,$4)
ON CONFLICT(slug) DO UPDATE SET scene=excluded.scene, source=excluded.source,
  collected_at=excluded.collected_at`,
		slug, b, source, time.Now().Unix())
}

// backfillCollectedFromRSS seeds the 最近 list once from RSS
// history (matched rss_items), so scenes RSS already collected
// before this version show up immediately. Scene snapshots come
// from scene_cache when present; otherwise a minimal card is
// built from the rss_items fields (detail page loads by slug).
// Manual-search history cannot be told apart from auto-crawl in
// the old cache, so manual collection is recorded from this
// version on.
func backfillCollectedFromRSS() {
	if pool == nil {
		return
	}
	var done string
	if err := pool.QueryRow(context.Background(),
		`SELECT v FROM settings WHERE k='collected_backfill_v1'`).Scan(&done); err == nil && done == "1" {
		return
	}
	rows, err := pool.Query(context.Background(), `
SELECT i.scene_slug,
       (array_agg(i.scene_title ORDER BY i.processed_at DESC))[1],
       (array_agg(i.scene_site ORDER BY i.processed_at DESC))[1],
       (array_agg(i.scene_date ORDER BY i.processed_at DESC))[1],
       MAX(i.processed_at),
       COALESCE((SELECT f.name FROM rss_feeds f WHERE f.id =
         (array_agg(i.feed_id ORDER BY i.processed_at DESC))[1]), '')
FROM rss_items i
WHERE i.status='matched' AND i.scene_slug<>''
GROUP BY i.scene_slug`)
	if err != nil {
		return
	}
	type seed struct {
		slug, title, site, date, feed string
		at                            int64
	}
	seeds := []seed{}
	for rows.Next() {
		var s seed
		if rows.Scan(&s.slug, &s.title, &s.site, &s.date, &s.at, &s.feed) == nil {
			seeds = append(seeds, s)
		}
	}
	rows.Close()
	n := 0
	for _, s := range seeds {
		sc := Scene{Slug: s.slug, Title: s.title, Site: s.site, Date: s.date}
		var data []byte
		if err := pool.QueryRow(context.Background(),
			`SELECT data FROM scene_cache WHERE slug=$1`, s.slug).Scan(&data); err == nil {
			var cached Scene
			if json.Unmarshal(data, &cached) == nil && cached.Title != "" {
				sc = cached
				sc.Slug = s.slug
			}
		}
		source := "RSS"
		if s.feed != "" {
			source = "RSS · " + s.feed
		}
		b, merr := json.Marshal(sc)
		if merr != nil {
			continue
		}
		tag, err := pool.Exec(context.Background(), `
INSERT INTO collected_scenes(slug,scene,source,collected_at) VALUES($1,$2,$3,$4)
ON CONFLICT(slug) DO NOTHING`, s.slug, b, source, s.at)
		if err == nil && tag.RowsAffected() > 0 {
			n++
		}
	}
	_, _ = pool.Exec(context.Background(),
		`INSERT INTO settings(k,v) VALUES('collected_backfill_v1','1')
		 ON CONFLICT(k) DO UPDATE SET v='1'`)
	if n > 0 {
		logInfo("最近收录：已把历史 RSS 收录的 %d 部场景补进「最近」页（按收录时间倒序），手动搜索收录从本版起记录", n)
	}
}

// latestCollectedScenes returns one page of the 最近 list,
// newest collection first, with card resource counts and marks.
func latestCollectedScenes(page, perPage int) map[string]any {
	if page < 1 {
		page = 1
	}
	if perPage != 25 && perPage != 50 && perPage != 100 {
		perPage = 25
	}
	out := map[string]any{"items": []Scene{}, "page": page,
		"per_page": perPage, "total": 0, "last_page": 1}
	if pool == nil {
		return out
	}
	var total int
	_ = pool.QueryRow(context.Background(),
		`SELECT count(*) FROM collected_scenes`).Scan(&total)
	out["total"] = total
	if total > 0 {
		out["last_page"] = (total + perPage - 1) / perPage
	}
	rows, err := pool.Query(context.Background(), `
SELECT scene,source,collected_at FROM collected_scenes
ORDER BY collected_at DESC, slug LIMIT $1 OFFSET $2`,
		perPage, (page-1)*perPage)
	if err != nil {
		return out
	}
	defer rows.Close()
	items := []Scene{}
	for rows.Next() {
		var data []byte
		var source string
		var at int64
		if rows.Scan(&data, &source, &at) != nil {
			continue
		}
		var sc Scene
		if json.Unmarshal(data, &sc) != nil {
			continue
		}
		sc.CollectSource = source
		sc.CollectedAt = at
		items = append(items, sc)
	}
	applyMarks(items)
	applyResourceCounts(items)
	out["items"] = items
	return out
}
