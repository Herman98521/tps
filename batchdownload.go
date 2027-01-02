package main

import (
	"context"
	"strings"
)

// Batch download order (user rule 2027-01-02): scenes that
// already have cached resources are submitted to 115 first, one
// by one in selection order; only after all of those are
// submitted do the scenes without resources get searched, one
// by one — found ones submit their best resource, not-found
// ones are skipped. Searching a no-resource scene must never
// delay submitting a scene that is ready to download.

type batchDownloadDeps struct {
	cached   func(sc Scene) (resourceResult, bool)
	search   func(sc Scene) resourceResult
	download func(sc Scene, best Resource) map[string]any
}

func runBatchDownload(items []Scene, deps batchDownloadDeps) []map[string]any {
	results := []map[string]any{}
	var pending []Scene
	for _, sc := range items {
		if res, ok := deps.cached(sc); ok && len(res.Items) > 0 {
			best := res.Items[0]
			results = append(results, deps.download(sc, best))
			continue
		}
		pending = append(pending, sc)
	}
	if len(pending) > 0 {
		logInfo("115 批量下载：已有资源的 %d 部已先提交，剩下 %d 部没资源的现在逐部搜索，搜到选最优提交、搜不到跳过",
			len(items)-len(pending), len(pending))
	}
	for _, sc := range pending {
		res := deps.search(sc)
		if len(res.Items) == 0 {
			results = append(results, map[string]any{"status": "error", "title": sc.Title,
				"message": "未找到磁力资源，已跳过 " + strings.Join(firstN(res.Errors, 2), "；")})
			continue
		}
		best := res.Items[0]
		results = append(results, deps.download(sc, best))
	}
	return results
}

// batchDownloadScenes is the /api/download/batch path: cached
// lookup only for phase one (no search), then a real search
// (empty cached rows re-searched) for the rest.
func batchDownloadScenes(items []Scene, dirID *int64) []map[string]any {
	return runBatchDownload(items, batchDownloadDeps{
		cached: func(sc Scene) (resourceResult, bool) {
			return lookupCachedResources(sc, deriveCodes(sc), listPlugins(true), false, false, false)
		},
		search: func(sc Scene) resourceResult {
			return fetchResourcesModeOpts(context.Background(), sc, false, nil, nil, nil, nil,
				fetchOptions{recheckEmpty: true})
		},
		download: func(sc Scene, best Resource) map[string]any {
			return doDownload(sc, best.Magnet, dirID, &best)
		},
	})
}
