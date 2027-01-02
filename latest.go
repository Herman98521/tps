package main

import (
	"context"
	"encoding/json"
	"regexp"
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

// posterLargeURL rewrites a TPDB CDN background original
// (multi-MB) to its -large variant (~9x smaller), the size
// the scene list page loads. GraphQL images{url} returns the
// original, so covers stored from it made 最近 load far
// slower than the scene list.
var posterFullRe = regexp.MustCompile(`(?i)^(https://cdn\.theporndb\.net/scene/.+/background)/([^/]+)\.(?:jpe?g|png|webp)$`)

func posterLargeURL(u string) string {
	return posterFullRe.ReplaceAllString(u, "$1/c/$2-large.jpg")
}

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
	// Store the complete matched scene (cover included) at
	// collection time, so the 最近 page renders the card
	// exactly like the scene list: poster URL in the snapshot,
	// image loaded by the browser straight from the TPDB CDN.
	// No runtime poster repair and no NAS-side TPDB pull for
	// covers. If the collecting flow handed us a scene without
	// a poster, complete it from the local scene cache (already
	// on the NAS, no external fetch), else keep the poster
	// already stored for this scene.
	if sc.Poster == "" {
		if cached, _, _, ok := loadSceneDetail(slug); ok && cached.Poster != "" {
			poster := cached.Poster
			if len(sc.Performers) == 0 && len(cached.Performers) > 0 {
				sc = cached
			}
			sc.Poster = poster
			sc.Slug = slug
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
	sc.Poster = posterLargeURL(sc.Poster)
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

// rebuildCollectedSnapshotsOnce is a one-time upgrade data
// fix (not runtime repair): snapshots seeded bare by the v2
// historical backfill (slug/title/site/date, no cover) are
// rebuilt once from the local scene cache where a complete
// scene already exists on the NAS. Rows still bare afterwards
// get their cover on the 最近 page itself, loaded by the
// browser straight from TPDB like the scene list page, and
// the client-posted scene then completes the snapshot via
// updateCollectedSnapshot. The NAS never pulls TPDB for
// 最近 covers and nothing repairs posters in the background.
func rebuildCollectedSnapshotsOnce() {
	if pool == nil {
		return
	}
	var done string
	if err := pool.QueryRow(context.Background(),
		`SELECT v FROM settings WHERE k='collected_snapshot_v3'`).Scan(&done); err == nil && done == "1" {
		return
	}
	rows, err := pool.Query(context.Background(), `
SELECT c.slug, s.data FROM collected_scenes c
JOIN scene_cache s ON (s.slug=c.slug OR s.scene_id=c.slug)
WHERE COALESCE(c.scene->>'poster','')=''
  AND COALESCE(s.data->>'poster','')<>''`)
	rebuilt := 0
	if err == nil {
		type fix struct {
			slug string
			data []byte
		}
		fixes := []fix{}
		for rows.Next() {
			var f fix
			if rows.Scan(&f.slug, &f.data) == nil {
				fixes = append(fixes, f)
			}
		}
		rows.Close()
		for _, f := range fixes {
			var sc Scene
			if json.Unmarshal(f.data, &sc) != nil || sc.Poster == "" {
				continue
			}
			sc.Slug = f.slug
			sc.Similar = nil
			b, merr := json.Marshal(sc)
			if merr != nil {
				continue
			}
			if tag, uerr := pool.Exec(context.Background(), `
UPDATE collected_scenes SET scene=$2
WHERE slug=$1 AND COALESCE(scene->>'poster','')=''`, f.slug, b); uerr == nil && tag.RowsAffected() > 0 {
				rebuilt++
			}
		}
	}
	_, _ = pool.Exec(context.Background(),
		`INSERT INTO settings(k,v) VALUES('collected_snapshot_v3','1')
		 ON CONFLICT(k) DO UPDATE SET v='1'`)
	if rebuilt > 0 {
		logInfo("最近收录：升级一次性重建 %d 部旧收录的完整资料（含封面，来自 NAS 已有场景缓存）；其余没封面的打开「最近」时由浏览器直连 TPDB 加载封面，和场景列表页一样，不走 NAS 拉取", rebuilt)
	}
}

// updateCollectedSnapshot completes a bare collected snapshot
// with a complete scene the browser itself loaded from TPDB
// and posted back (same post-back as scene detail/list data).
// Only fills rows still missing a poster; never touches the
// collection source/time or ordering.
func updateCollectedSnapshot(sc Scene) {
	if pool == nil || sc.Poster == "" {
		return
	}
	slug := strings.TrimSpace(sc.Slug)
	if slug == "" {
		slug = strings.TrimSpace(sc.ID)
	}
	if slug == "" || strings.TrimSpace(sc.Title) == "" {
		return
	}
	sc.Slug = slug
	sc.Similar = nil
	b, err := json.Marshal(sc)
	if err != nil {
		return
	}
	_, _ = pool.Exec(context.Background(), `
UPDATE collected_scenes SET scene=$2
WHERE slug=$1 AND COALESCE(scene->>'poster','')=''`, slug, b)
}

// collectedPoster is one cover the browser fetched itself
// in the batched 最近-page request, posted back to complete
// a bare collected snapshot. Only the poster (and scene id
// when missing) is written — never the whole scene, so a
// bare snapshot can never poison the scene detail cache.
type collectedPoster struct {
	Slug   string `json:"slug"`
	ID     string `json:"id"`
	Poster string `json:"poster"`
}

func updateCollectedPosters(list []collectedPoster) int {
	if pool == nil {
		return 0
	}
	n := 0
	for _, cp := range list {
		slug := strings.TrimSpace(cp.Slug)
		poster := posterLargeURL(strings.TrimSpace(cp.Poster))
		if slug == "" || poster == "" {
			continue
		}
		tag, err := pool.Exec(context.Background(), `
UPDATE collected_scenes
SET scene=jsonb_set(
      CASE WHEN COALESCE(scene->>'id','')='' AND $3<>''
           THEN jsonb_set(scene,'{id}',to_jsonb($3::text))
           ELSE scene END,
      '{poster}',to_jsonb($2::text))
WHERE slug=$1 AND (COALESCE(scene->>'poster','')='' OR scene->>'poster' LIKE '%/background/%' AND scene->>'poster' NOT LIKE '%/background/c/%')`, slug, poster, strings.TrimSpace(cp.ID))
		if err == nil && tag.RowsAffected() > 0 {
			n++
		}
	}
	return n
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
		// Slim card payload only: the full snapshot (description,
		// tags, hashes, director...) made /api/latest several
		// times larger than the scene list response and it all
		// travels over the NAS tunnel before the first poster
		// URL reaches the browser. Counts/marks are NOT computed
		// here either — applyResourceCounts scans resource_cache
		// JSONB and blocked the whole list (posters included)
		// behind it, while the scene page renders first and
		// refreshes counts async via /api/resource-counts.
		// 最近 now does exactly the same.
		slim := Scene{
			Source: sc.Source, ID: sc.ID, NumericID: sc.NumericID,
			Slug: sc.Slug, Title: sc.Title, Date: sc.Date,
			Duration: sc.Duration, Poster: posterLargeURL(sc.Poster),
			Site: sc.Site, SiteShort: sc.SiteShort, SiteID: sc.SiteID,
			SiteLogo: sc.SiteLogo, SiteFavicon: sc.SiteFavicon,
			Code: sc.Code, ExternalID: sc.ExternalID,
			Performers: sc.Performers, Genders: sc.Genders,
			PerformerList: sc.PerformerList,
			CollectSource: source, CollectedAt: at,
		}
		for i := range slim.PerformerList {
			slim.PerformerList[i].Image = ""
			slim.PerformerList[i].Birthday = ""
		}
		items = append(items, slim)
	}
	out["items"] = items
	return out
}
