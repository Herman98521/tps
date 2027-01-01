package main

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"sync/atomic"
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
	// Never store a poster-less snapshot over a card that has
	// one (the 最近 page showed No Image on every backfilled
	// card): fill from the scene cache, else keep the poster
	// already stored for this scene.
	if sc.Poster == "" {
		if cached, _, _, ok := loadSceneDetail(slug); ok && cached.Poster != "" {
			sc.Poster = cached.Poster
		} else {
			var old []byte
			if pool.QueryRow(context.Background(),
				`SELECT scene FROM collected_scenes WHERE slug=$1`, slug).Scan(&old) == nil {
				var prev Scene
				if json.Unmarshal(old, &prev) == nil {
					sc.Poster = prev.Poster
				}
			}
		}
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

// backfillCollectedFromRSS seeds the 最近 list once (v2) from
// everything already collected before this version: RSS records
// (rss_items matched + rss_magnets), batch-search history, and
// every scene that already has usable resources in
// resource_cache (manual-search history cannot always be told
// apart from auto-crawl there, so unknown-origin cache rows are
// labelled 已缓存资源; RSS/插件测试 origins keep their label).
// v1 never ran: it was called from initDB before the global
// pool was assigned, so it always saw pool==nil and returned.
func backfillCollectedFromRSS() {
	if pool == nil {
		return
	}
	var done string
	if err := pool.QueryRow(context.Background(),
		`SELECT v FROM settings WHERE k='collected_backfill_v2'`).Scan(&done); err == nil && done == "1" {
		return
	}
	type seed struct {
		sc     Scene
		source string
		at     int64
	}
	seeds := map[string]*seed{}
	add := func(sc Scene, source string, at int64) {
		slug := strings.TrimSpace(sc.Slug)
		if slug == "" {
			slug = strings.TrimSpace(sc.ID)
			sc.Slug = slug
		}
		if slug == "" || strings.TrimSpace(sc.Title) == "" {
			return
		}
		if at <= 0 {
			at = 1
		}
		if old, ok := seeds[slug]; ok {
			if at > old.at {
				old.at, old.source = at, source
			}
			if old.sc.Poster == "" && sc.Poster != "" {
				old.sc = sc
			}
			return
		}
		sc.Similar = nil
		seeds[slug] = &seed{sc: sc, source: source, at: at}
	}
	// Scene snapshots by slug, plus title/code norm keys for
	// mapping resource_cache rows back to scenes.
	bySlug := map[string]Scene{}
	byKey := map[string]Scene{}
	keyDup := map[string]bool{}
	if rows, err := pool.Query(context.Background(),
		`SELECT slug,data FROM scene_cache`); err == nil {
		for rows.Next() {
			var slug string
			var data []byte
			if rows.Scan(&slug, &data) != nil {
				continue
			}
			var sc Scene
			if json.Unmarshal(data, &sc) != nil || sc.Title == "" {
				continue
			}
			if sc.Slug == "" {
				sc.Slug = slug
			}
			bySlug[slug] = sc
			for _, k := range []string{normKey(sc.Title), normKey(sc.Code)} {
				if k == "" {
					continue
				}
				if _, dup := byKey[k]; dup {
					keyDup[k] = true
				} else {
					byKey[k] = sc
				}
			}
		}
		rows.Close()
	}
	snap := func(slug, title, site, date string) Scene {
		if sc, ok := bySlug[slug]; ok {
			sc.Slug = slug
			return sc
		}
		return Scene{Slug: slug, Title: title, Site: site, Date: date}
	}
	counts := map[string]int{}
	// 1) RSS matched records.
	if rows, err := pool.Query(context.Background(), `
SELECT i.scene_slug,
       (array_agg(i.scene_title ORDER BY i.processed_at DESC))[1],
       (array_agg(i.scene_site ORDER BY i.processed_at DESC))[1],
       (array_agg(i.scene_date ORDER BY i.processed_at DESC))[1],
       MAX(i.processed_at),
       COALESCE((SELECT f.name FROM rss_feeds f WHERE f.id =
         (array_agg(i.feed_id ORDER BY i.processed_at DESC))[1]), '')
FROM rss_items i
WHERE i.status='matched' AND i.scene_slug<>''
GROUP BY i.scene_slug`); err == nil {
		for rows.Next() {
			var slug, title, site, date, feed string
			var at int64
			if rows.Scan(&slug, &title, &site, &date, &at, &feed) == nil {
				src := "RSS"
				if feed != "" {
					src = "RSS · " + feed
				}
				add(snap(slug, title, site, date), src, at)
				counts["RSS记录"]++
			}
		}
		rows.Close()
	}
	// 2) RSS magnets actually collected (covers scenes whose
	// rss_items row was later overwritten by an unmatched retry).
	if rows, err := pool.Query(context.Background(), `
SELECT m.scene_slug, MAX(m.first_seen),
       COALESCE((SELECT f.name FROM rss_feeds f WHERE f.id =
         (array_agg(m.feed_id ORDER BY m.first_seen DESC))[1]), '')
FROM rss_magnets m WHERE m.scene_slug<>'' GROUP BY m.scene_slug`); err == nil {
		for rows.Next() {
			var slug, feed string
			var at int64
			if rows.Scan(&slug, &at, &feed) == nil {
				src := "RSS"
				if feed != "" {
					src = "RSS · " + feed
				}
				if sc, ok := bySlug[slug]; ok {
					add(sc, src, at)
					counts["RSS磁力"]++
				}
			}
		}
		rows.Close()
	}
	// 3) Batch-search history (manual by definition).
	if rows, err := pool.Query(context.Background(), `
SELECT scene, GREATEST(updated,created) FROM batch_search_items
WHERE resources>0`); err == nil {
		for rows.Next() {
			var data []byte
			var at int64
			if rows.Scan(&data, &at) == nil {
				var sc Scene
				if json.Unmarshal(data, &sc) == nil {
					add(sc, "批量搜索", at)
					counts["批量搜索"]++
				}
			}
		}
		rows.Close()
	}
	// 4) Every scene with usable cached resources.
	if rows, err := pool.Query(context.Background(),
		`SELECT code,data,created FROM resource_cache`); err == nil {
		for rows.Next() {
			var code string
			var data []byte
			var created int64
			if rows.Scan(&code, &data, &created) != nil {
				continue
			}
			var d resourceResult
			if json.Unmarshal(data, &d) != nil {
				continue
			}
			src := ""
			usable := false
			for _, r := range d.Items {
				if r.MatchStatus == "mismatch" {
					continue
				}
				usable = true
				for _, sname := range append([]string{r.Source}, r.Sources...) {
					if strings.HasPrefix(sname, "RSS") || strings.HasPrefix(sname, "插件测试") {
						src = sname
					}
				}
			}
			if !usable {
				continue
			}
			key := code
			if i := strings.LastIndex(code, ":"); i >= 0 {
				key = code[i+1:]
			}
			sc, ok := byKey[key]
			if !ok || keyDup[key] {
				continue
			}
			if src == "" {
				src = "已缓存资源"
			}
			add(sc, src, created)
			counts["已缓存资源"]++
		}
		rows.Close()
	}
	n := 0
	for slug, s := range seeds {
		b, merr := json.Marshal(s.sc)
		if merr != nil {
			continue
		}
		tag, err := pool.Exec(context.Background(), `
INSERT INTO collected_scenes(slug,scene,source,collected_at) VALUES($1,$2,$3,$4)
ON CONFLICT(slug) DO UPDATE SET scene=excluded.scene, source=excluded.source,
  collected_at=excluded.collected_at
WHERE excluded.collected_at > collected_scenes.collected_at`,
			slug, b, s.source, s.at)
		if err == nil && tag.RowsAffected() > 0 {
			n++
		}
	}
	_, _ = pool.Exec(context.Background(),
		`INSERT INTO settings(k,v) VALUES('collected_backfill_v2','1')
		 ON CONFLICT(k) DO UPDATE SET v='1'`)
	logInfo("最近收录：历史补录完成，共 %d 部场景补进「最近」页（RSS记录 %d、RSS磁力 %d、批量搜索 %d、已缓存资源 %d，按收录时间倒序）",
		len(seeds), counts["RSS记录"], counts["RSS磁力"], counts["批量搜索"], counts["已缓存资源"])
	_ = n
}

// fillCollectedPosters fills empty card posters from the
// permanent scene cache (one query for the page) and persists
// the filled poster back into the collected snapshot, so the
// repair sticks. Returns how many items still have no poster.
func fillCollectedPosters(items []Scene) int {
	missing := []string{}
	for _, sc := range items {
		if sc.Poster == "" && sc.Slug != "" {
			missing = append(missing, sc.Slug)
		}
	}
	if len(missing) == 0 || pool == nil {
		return len(missing)
	}
	posters := map[string]string{}
	if rows, err := pool.Query(context.Background(), `
SELECT slug, scene_id, data->>'poster' FROM scene_cache
WHERE (slug = ANY($1) OR scene_id = ANY($1))
  AND COALESCE(data->>'poster','') <> ''`, missing); err == nil {
		for rows.Next() {
			var slug, sceneID, poster string
			if rows.Scan(&slug, &sceneID, &poster) == nil && poster != "" {
				posters[slug] = poster
				if sceneID != "" {
					posters[sceneID] = poster
				}
			}
		}
		rows.Close()
	}
	still := 0
	for i := range items {
		if items[i].Poster != "" {
			continue
		}
		if p := posters[items[i].Slug]; p != "" {
			items[i].Poster = p
			_, _ = pool.Exec(context.Background(), `
UPDATE collected_scenes
SET scene = jsonb_set(scene, '{poster}', to_jsonb($2::text))
WHERE slug=$1 AND COALESCE(scene->>'poster','')=''`,
				items[i].Slug, p)
		} else {
			still++
		}
	}
	return still
}

var collectedPosterRepairRunning atomic.Bool
var collectedPosterRepairLast atomic.Int64

// repairCollectedPosters heals collected snapshots stored
// without a poster (the v2 backfill seeded bare
// slug/title/site/date snapshots for scenes that were never in
// scene_cache — RSS matches nobody had opened — so every 最近
// card showed No Image while the detail page, fetched live
// from TPDB, had the cover). Scene-cache hits fill instantly;
// the rest are pulled from TPDB one by one in the background
// (which also permanently caches the detail) and written back
// into the snapshot. Runs at startup and when the 最近 page
// still finds poster-less cards, at most every 30 minutes.
func repairCollectedPosters() {
	if pool == nil || !collectedPosterRepairRunning.CompareAndSwap(false, true) {
		return
	}
	defer collectedPosterRepairRunning.Store(false)
	if last := collectedPosterRepairLast.Load(); last > 0 &&
		time.Since(time.Unix(last, 0)) < 30*time.Minute {
		return
	}
	collectedPosterRepairLast.Store(time.Now().Unix())
	rows, err := pool.Query(context.Background(), `
SELECT slug FROM collected_scenes
WHERE COALESCE(scene->>'poster','')=''
ORDER BY collected_at DESC LIMIT 1000`)
	if err != nil {
		return
	}
	slugs := []string{}
	for rows.Next() {
		var slug string
		if rows.Scan(&slug) == nil && slug != "" {
			slugs = append(slugs, slug)
		}
	}
	rows.Close()
	if len(slugs) == 0 {
		return
	}
	fixed, failed := 0, 0
	for _, slug := range slugs {
		sc, _, _, ok := loadSceneDetail(slug)
		if !ok || sc.Poster == "" {
			var ferr error
			sc, ferr = fetchSceneDetailUpstream(slug)
			if ferr != nil || sc.Poster == "" {
				failed++
				time.Sleep(250 * time.Millisecond)
				continue
			}
			time.Sleep(250 * time.Millisecond)
		}
		_, _ = pool.Exec(context.Background(), `
UPDATE collected_scenes
SET scene = jsonb_set(scene, '{poster}', to_jsonb($2::text))
WHERE slug=$1 AND COALESCE(scene->>'poster','')=''`, slug, sc.Poster)
		fixed++
	}
	logInfo("最近收录：封面补齐完成，原来没封面的 %d 部里补上 %d 部（走 NAS 流量从 TPDB 拉详情并永久缓存，打开「最近」卡片封面和场景列表一致）%s",
		len(slugs), fixed,
		map[bool]string{true: "，还有 " + strconv.Itoa(failed) + " 部没拉到（TPDB 没收录或网络问题，下次启动再补）", false: ""}[failed > 0])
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
	if fillCollectedPosters(items) > 0 {
		go repairCollectedPosters()
	}
	applyMarks(items)
	applyResourceCounts(items)
	out["items"] = items
	return out
}
