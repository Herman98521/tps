package main

import (
	"context"
	"strings"
)

// Scene-card resource marks: every scene card (scenes/filter page,
// performer scenes, detail Similar Scenes — all rendered by the
// shared sceneCard()) shows whether TPS already has cached
// resources for that scene, in one of six user-chosen templates
// (settings -> system, A bright border / B capsule badge /
// C magnet icon / D title dot+count / E dim no-resource /
// F thin border + count badge). The count here must mean the
// same thing the detail page would serve from cache without
// searching, so it reuses pickCachedCandidate's rules: a
// non-empty row under any key (current/legacy template
// fingerprint) counts, external-import alias rows merge in, an
// empty current row (manual re-search found nothing) hides
// legacy rows but not imported ones, and empty-only rows do
// not mark the card. No mark only means "nothing cached yet"
// (maybe never searched), not "no resources exist".

// cachedHashRow is one stored resource_cache row reduced to the
// identities of its items (hash, or magnet when hash is empty),
// newest first — enough to count the merged detail-page result
// without shipping magnets to the card list.
type cachedHashRow struct {
	key    string
	hashes []string
}

// cachedResourceCount counts the unique resources the detail
// page would serve from these stored rows without searching.
func cachedResourceCount(rows []cachedHashRow, currentKey string) int {
	cands := make([]cachedCandidate, len(rows))
	for i, r := range rows {
		cands[i] = cachedCandidate{r.key, len(r.hashes)}
	}
	idx := pickCachedCandidate(cands, currentKey)
	if idx < 0 || len(rows[idx].hashes) == 0 {
		return 0
	}
	exactEmpty := false
	for _, c := range cands {
		if c.key == currentKey && c.items == 0 {
			exactEmpty = true
		}
	}
	seen := map[string]bool{}
	add := func(r cachedHashRow) {
		for _, h := range r.hashes {
			if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
				seen[h] = true
			}
		}
	}
	add(rows[idx])
	for i, r := range rows {
		if i == idx || len(r.hashes) == 0 {
			continue
		}
		if exactEmpty && !strings.HasPrefix(r.key, "import:") {
			continue
		}
		add(r)
	}
	return len(seen)
}

// applyResourceCounts fills ResourceCount for a page of scenes
// with one batch query over resource_cache (suffix patterns for
// searched rows + exact external-import alias keys), instead of
// one query per card.
func applyResourceCounts(items []Scene) {
	if len(items) == 0 || pool == nil {
		return
	}
	plugins := listPlugins(true)
	type sceneKeys struct {
		suffix     string
		currentKey string
		aliases    map[string]bool
	}
	keys := make([]sceneKeys, len(items))
	patterns := []string{}
	aliasList := []string{}
	seenPattern := map[string]bool{}
	seenAlias := map[string]bool{}
	for i, sc := range items {
		codes := deriveCodes(sc)
		suffix := sceneCacheSuffix(sc, codes)
		keys[i].suffix = suffix
		keys[i].currentKey = resourceCacheKey(sc, codes, plugins)
		keys[i].aliases = map[string]bool{}
		// An empty scene segment would pattern-match every row
		// ending in ":"; such a scene can only match by alias.
		if len(suffix) > 1 && !seenPattern[suffix] {
			seenPattern[suffix] = true
			patterns = append(patterns, "%"+suffix)
		}
		for _, a := range sceneImportAliases(sc, codes) {
			keys[i].aliases[a] = true
			if !seenAlias[a] {
				seenAlias[a] = true
				aliasList = append(aliasList, a)
			}
		}
	}
	if len(patterns) == 0 && len(aliasList) == 0 {
		return
	}
	rows, err := pool.Query(context.Background(), `
SELECT code, COALESCE(ARRAY(
  SELECT lower(COALESCE(NULLIF(elem->>'hash',''), elem->>'magnet', ''))
  FROM jsonb_array_elements(
    CASE WHEN jsonb_typeof(data->'items') = 'array'
         THEN data->'items' ELSE '[]'::jsonb END) AS elem
), '{}') FROM resource_cache
WHERE code LIKE ANY($1) OR code = ANY($2)
ORDER BY created DESC`, patterns, aliasList)
	if err != nil {
		return
	}
	defer rows.Close()
	var stored []cachedHashRow
	for rows.Next() {
		var r cachedHashRow
		if rows.Scan(&r.key, &r.hashes) == nil {
			stored = append(stored, r)
		}
	}
	for i := range items {
		var mine []cachedHashRow
		for _, r := range stored {
			if keys[i].aliases[r.key] ||
				(len(keys[i].suffix) > 1 && strings.HasSuffix(r.key, keys[i].suffix)) {
				mine = append(mine, r)
			}
		}
		items[i].ResourceCount = cachedResourceCount(mine, keys[i].currentKey)
	}
	// User-shared resources count too: a scene with only a user
	// share still has resources on its detail page.
	slugs := []string{}
	seenSlug := map[string]bool{}
	for _, sc := range items {
		slug := firstNonEmpty(sc.Slug, sc.ID)
		if slug != "" && !seenSlug[slug] {
			seenSlug[slug] = true
			slugs = append(slugs, slug)
		}
	}
	if len(slugs) > 0 {
		urows, uerr := pool.Query(context.Background(),
			`SELECT scene_slug,COUNT(*) FROM user_resources WHERE scene_slug = ANY($1) GROUP BY scene_slug`, slugs)
		if uerr == nil {
			counts := map[string]int{}
			for urows.Next() {
				var slug string
				var n int
				if urows.Scan(&slug, &n) == nil {
					counts[slug] = n
				}
			}
			urows.Close()
			for i := range items {
				items[i].ResourceCount += counts[firstNonEmpty(items[i].Slug, items[i].ID)]
			}
		}
	}

}
