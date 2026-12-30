package main

import (
	"fmt"
	"strings"
	"sync"
)

// Page-size choices offered in the UI. 25 is TPDB's per-request maximum,
// so 50 stitches 2 upstream requests and 100 stitches 4.
var pageSizeChoices = []int{25, 50, 100}

const upstreamPageSize = 25

func normalizePerPage(n int) int {
	for _, v := range pageSizeChoices {
		if n == v {
			return v
		}
	}
	return 25
}

// lastPageFor converts an upstream total into a page count for the
// selected page size (e.g. total=10000 -> 400/200/100 pages).
func lastPageFor(total, perPage int) int {
	perPage = normalizePerPage(perPage)
	if total <= 0 {
		return 1
	}
	return (total + perPage - 1) / perPage
}

// stitchPages assembles one UI page (25/50/100 items) from upstream
// requests of at most 25 items. fetch is called with consecutive
// upstream page numbers; every call must use identical filter/sort
// params (callers close over them) and cache-busts itself.
//
// Failure degradation: if a later chunk fails after some items were
// collected, the partial page is returned with a warning instead of an
// error. Duplicates across chunk boundaries (upstream order shifting
// between requests) are dropped by key and the next chunk is fetched
// to fill the page when possible.
func stitchPages[T any](page, perPage int, key func(T) string,
	fetch func(upstreamPage, upstreamPerPage int) ([]T, int, string, error),
) (items []T, lastPage, total int, warning string, err error) {
	perPage = normalizePerPage(perPage)
	if page < 1 {
		page = 1
	}
	items = []T{}
	seen := map[string]bool{}
	warnings := []string{}
	addWarning := func(w string) {
		if w == "" {
			return
		}
		for _, x := range warnings {
			if x == w {
				return
			}
		}
		warnings = append(warnings, w)
	}
	offset := (page - 1) * perPage
	next := offset
	// Parallel chunk prefetch: a 50/100 page used to fetch its 2/4
	// upstream chunks one after another, multiplying upstream
	// latency. After the first chunk lands (so total is known and
	// last-page/beyond-end pages don't waste requests), the
	// remaining chunks this page needs are fetched concurrently;
	// assembly below stays sequential and in order.
	type chunkResult struct {
		rows []T
		tot  int
		warn string
		err  error
	}
	var preMu sync.Mutex
	prefetched := map[int]chan chunkResult{}
	fetchPage := func(up int) ([]T, int, string, error) {
		preMu.Lock()
		ch, ok := prefetched[up]
		preMu.Unlock()
		if ok {
			r := <-ch
			return r.rows, r.tot, r.warn, r.err
		}
		return fetch(up, upstreamPageSize)
	}
	prefetchRest := func(firstUp int) {
		if total <= 0 || perPage <= upstreamPageSize {
			return
		}
		end := offset + perPage
		if end > total {
			end = total
		}
		for p := firstUp + 1; (p-1)*upstreamPageSize < end; p++ {
			ch := make(chan chunkResult, 1)
			preMu.Lock()
			prefetched[p] = ch
			preMu.Unlock()
			go func(p int, ch chan chunkResult) {
				rows, tot, warn, ferr := fetch(p, upstreamPageSize)
				ch <- chunkResult{rows, tot, warn, ferr}
			}(p, ch)
		}
	}
	firstChunk := true
	for len(items) < perPage {
		if total > 0 && next >= total {
			break
		}
		upstreamPage := next/upstreamPageSize + 1
		skip := next % upstreamPageSize
		rows, tot, warn, ferr := fetchPage(upstreamPage)
		if firstChunk {
			firstChunk = false
			if ferr == nil {
				if tot > 0 {
					total = tot
				}
				prefetchRest(upstreamPage)
			}
		}
		if ferr != nil {
			if len(items) == 0 {
				return nil, 1, 0, "", ferr
			}
			addWarning(fmt.Sprintf("后续分页拉取失败，已显示先拉到的 %d 条（%v）", len(items), ferr))
			break
		}
		addWarning(warn)
		if tot > 0 {
			total = tot
		}
		if skip >= len(rows) {
			break // beyond the end (last page short / empty)
		}
		raw := rows[skip:]
		for _, r := range raw {
			if len(items) >= perPage {
				break
			}
			if key != nil {
				if k := key(r); k != "" {
					if seen[k] {
						continue
					}
					seen[k] = true
				}
			}
			items = append(items, r)
		}
		next += len(raw)
		if len(rows) < upstreamPageSize {
			break // upstream last page reached
		}
	}
	lastPage = lastPageFor(total, perPage)
	if total == 0 && len(items) > 0 {
		// Upstream gave no total: at least don't claim fewer pages
		// than the one being shown.
		if page > lastPage {
			lastPage = page
		}
		if len(items) >= perPage {
			lastPage = page + 1
		}
	}
	return items, lastPage, total, strings.Join(warnings, "；"), nil
}
