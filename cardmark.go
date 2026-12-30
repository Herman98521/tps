package main

import (
	"context"
	"strings"
	"sync"
	"time"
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
// mismatch-only rows do not mark the card; an empty current
// row (manual re-search found nothing) hides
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
	errs   int
}

// cachedResourceCount counts the unique resources the detail
// page would serve from these stored rows without searching.
func cachedResourceCount(rows []cachedHashRow, currentKey string) int {
	cands := make([]cachedCandidate, len(rows))
	for i, r := range rows {
		cands[i] = cachedCandidate{key: r.key, items: len(r.hashes), errs: r.errs}
	}
	idx := pickCachedCandidate(cands, currentKey)
	if idx < 0 || len(rows[idx].hashes) == 0 {
		return 0
	}
	exactEmpty := false
	for _, c := range cands {
		if c.key == currentKey && c.items == 0 && c.errs == 0 {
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
	plugins := enabledPluginsCached()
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
		// An empty scene segment would match every row ending
		// in ":"; such a scene can only match by alias.
		if len(suffix) > 1 && !seenPattern[suffix] {
			seenPattern[suffix] = true
			patterns = append(patterns, suffix)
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
         THEN data->'items' ELSE '[]'::jsonb END) AS elem WHERE elem->>'match_status' IS DISTINCT FROM 'mismatch'
), '{}'), CASE WHEN jsonb_typeof(data->'errors') = 'array'
         THEN jsonb_array_length(data->'errors') ELSE 0 END FROM resource_cache
WHERE substring(code from ':[^:]*$') = ANY($1) OR code = ANY($2)
ORDER BY created DESC`, patterns, aliasList)
	if err != nil {
		return
	}
	defer rows.Close()
	var stored []cachedHashRow
	for rows.Next() {
		var r cachedHashRow
		if rows.Scan(&r.key, &r.hashes, &r.errs) == nil {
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
}

// resourceCounts is the lightweight real-time mark refresh:
// the list page posts the scenes currently on screen and gets
// back just the counts (same applyResourceCounts rules as the
// full list load), so 已有资源 marks appear/update without
// re-fetching the page from TPDB. Capped at one page (100).
func resourceCounts(items []Scene) []int {
	if len(items) > 100 {
		items = items[:100]
	}
	applyResourceCounts(items)
	counts := make([]int, len(items))
	for i := range items {
		counts[i] = items[i].ResourceCount
	}
	return counts
}

// enabledPluginsCached caches the enabled-plugin list for card
// marks: the 3s mark poll used to re-query and re-unmarshal
// every plugin on every tick just to compute the current
// cache-key fingerprint. Invalidated on plugin save/delete/
// toggle; the TTL is only a backstop.
var enabledPluginsMu sync.Mutex
var enabledPluginsAt time.Time
var enabledPluginsList []Plugin

func enabledPluginsCached() []Plugin {
	enabledPluginsMu.Lock()
	defer enabledPluginsMu.Unlock()
	if enabledPluginsList != nil && time.Since(enabledPluginsAt) < time.Minute {
		return enabledPluginsList
	}
	enabledPluginsList = listPlugins(true)
	enabledPluginsAt = time.Now()
	return enabledPluginsList
}

func invalidateEnabledPluginsCache() {
	enabledPluginsMu.Lock()
	enabledPluginsList = nil
	enabledPluginsMu.Unlock()
}
