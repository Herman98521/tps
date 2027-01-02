package main

import (
	"context"
	"encoding/base32"
	"encoding/hex"
	"strings"
)

// 115 download records (user, 2027-01-02): clicking 下载到 115
// and 115 accepting the offline task (add_task_url state=true)
// is the success TPS can confirm — the button then shows
// 已下载, hovering shows 再次下载, clicking again submits
// again. Whether 115's own background download later finishes
// is not visible to TPS (progress lives in 115), so 已下载
// means "115 已接受离线任务". Every attempt (ok or error) is
// recorded in the tasks table with infohash + scene slug +
// resource name; rows written before this feature get their
// infohash backfilled at startup (initDB), so past downloads
// show 已下载 too. Batch download goes through doDownload as
// well, so it records the same way.

// normalizedInfoHash returns the canonical lowercase hex
// infohash for a magnet (or bare hash), "" when unparsable.
// Base32 and hex spellings of the same magnet normalize equal.
func normalizedInfoHash(magnet string) string {
	h := strings.ToLower(strings.TrimSpace(magnetHash(magnet)))
	if h == "" {
		h = strings.ToLower(strings.TrimSpace(magnet))
	}
	if !validBtihHash(h) {
		return ""
	}
	b, err := decodeInfoHash(h)
	if err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}

// hashSpellings lists every stored form a hash may appear in
// tasks.infohash: normalized hex (new rows) and the raw
// lowercase spelling backfilled from old magnets (hex or
// base32).
func hashSpellings(hexHash string) []string {
	out := []string{hexHash}
	if b, err := hex.DecodeString(hexHash); err == nil && len(b) == 20 {
		b32 := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b))
		if b32 != hexHash {
			out = append(out, b32)
		}
	}
	return out
}

type downloadRecord struct {
	at    int64
	count int
}

// downloadRecordsFor looks up successful (status ok) 115
// submissions for the given normalized hashes.
func downloadRecordsFor(hexHashes []string) map[string]downloadRecord {
	out := map[string]downloadRecord{}
	if pool == nil || len(hexHashes) == 0 {
		return out
	}
	spellings := []string{}
	seen := map[string]bool{}
	for _, h := range hexHashes {
		for _, sp := range hashSpellings(h) {
			if !seen[sp] {
				seen[sp] = true
				spellings = append(spellings, sp)
			}
		}
	}
	rows, err := pool.Query(context.Background(),
		`SELECT infohash, COALESCE(MAX(created),0), COUNT(*) FROM tasks
		 WHERE status='ok' AND infohash = ANY($1) GROUP BY infohash`, spellings)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		var at, count int64
		if rows.Scan(&raw, &at, &count) != nil {
			continue
		}
		h := normalizedInfoHash(raw)
		if h == "" {
			continue
		}
		rec := out[h]
		if at > rec.at {
			rec.at = at
		}
		rec.count += int(count)
		out[h] = rec
	}
	return out
}

func downloadCountFor(hexHash string) int {
	if hexHash == "" {
		return 0
	}
	return downloadRecordsFor([]string{hexHash})[hexHash].count
}

// annotateDownloaded marks rows whose magnet already has a
// successful 115 submission on record. Runs on every serve
// path (cache hit, fresh search, poll snapshot) so the button
// state is never stale; a failed submission never marks.
func annotateDownloaded(items []Resource) {
	hashes := make([]string, len(items))
	uniq := []string{}
	seen := map[string]bool{}
	for i := range items {
		items[i].Downloaded = false
		items[i].DownloadedAt = 0
		items[i].DownloadCount = 0
		h := normalizedInfoHash(items[i].Magnet)
		if h == "" {
			h = normalizedInfoHash(items[i].Hash)
		}
		hashes[i] = h
		if h != "" && !seen[h] {
			seen[h] = true
			uniq = append(uniq, h)
		}
	}
	if len(uniq) == 0 {
		return
	}
	records := downloadRecordsFor(uniq)
	for i := range items {
		if rec, ok := records[hashes[i]]; ok && hashes[i] != "" {
			items[i].Downloaded = true
			items[i].DownloadedAt = rec.at
			items[i].DownloadCount = rec.count
		}
	}
}
