package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------- 不匹配资源转投 ----------
//
// A resource that does not match the scene it was found under is
// often a real resource of ANOTHER scene (user, 2027-01-02:
// searching Blacked《Tiny Emiri Loves Black Cock》turned up
// "Blacked - Emiri Momota, Dolly Orchid - Besties Take Turns
// Cumming On His BBC", which belongs to that Besties scene).
// Rule: mismatch rows are matched against other TPDB scenes
// with the same strong combinations; when one verifies, the
// magnet is cached into THAT scene's detail page (source
// 转投 · 原来源, background-unpacked) and the scene enters
// 最近. The current page keeps showing the row as mismatch —
// nothing is removed or re-marked here.
//
// Runs in one background worker so a detail page never waits on
// TPDB candidate searches. Every (hash, from-scene) pair is
// recorded in mismatch_redirects, so re-opening / re-searching
// the same scene does not repeat the candidate search; an
// unmatched verdict is retried after 30 days (TPDB may have
// added the scene since).

const redirectDDL = `
CREATE TABLE IF NOT EXISTS mismatch_redirects(hash TEXT NOT NULL, from_slug TEXT NOT NULL DEFAULT '', to_slug TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT '', checked_at BIGINT NOT NULL DEFAULT 0, PRIMARY KEY(hash, from_slug));
CREATE TABLE IF NOT EXISTS redirect_search_pending(slug TEXT PRIMARY KEY, pending_at BIGINT NOT NULL DEFAULT 0, searched_at BIGINT NOT NULL DEFAULT 0);
ALTER TABLE mismatch_redirects ADD COLUMN IF NOT EXISTS reason TEXT NOT NULL DEFAULT '';
ALTER TABLE mismatch_redirects ADD COLUMN IF NOT EXISTS name TEXT NOT NULL DEFAULT '';
CREATE TABLE IF NOT EXISTS deleted_resources(hash TEXT PRIMARY KEY, deleted_at BIGINT NOT NULL DEFAULT 0);
`

type redirectJob struct {
	from  Scene
	items []Resource
}

var redirectQueue = struct {
	sync.Mutex
	ch      chan redirectJob
	started bool
	queued  map[string]bool // hash|from_slug already queued this run
}{ch: make(chan redirectJob, 64), queued: map[string]bool{}}

func sceneSlugOf(sc Scene) string {
	if s := strings.TrimSpace(sc.Slug); s != "" {
		return s
	}
	return strings.TrimSpace(sc.ID)
}

// markRedirectSearchPending flags a scene that just received
// redirected resources: the next time its detail page is opened
// it auto-triggers ONE manual (force) resource search, then the
// flag is consumed (user, 2027-01-02). A later new redirect to
// the same scene re-arms it once.
func markRedirectSearchPending(sc Scene) {
	if pool == nil {
		return
	}
	slug := sceneSlugOf(sc)
	if slug == "" {
		return
	}
	_, _ = pool.Exec(context.Background(),
		`INSERT INTO redirect_search_pending(slug,pending_at,searched_at) VALUES($1,$2,0)
		 ON CONFLICT(slug) DO UPDATE SET pending_at=excluded.pending_at`,
		slug, time.Now().Unix())
}

// consumeRedirectSearchPending atomically takes the pending flag:
// true exactly once per redirect batch, false afterwards.
func consumeRedirectSearchPending(sc Scene) bool {
	if pool == nil {
		return false
	}
	slug := sceneSlugOf(sc)
	if slug == "" {
		return false
	}
	tag, err := pool.Exec(context.Background(),
		`UPDATE redirect_search_pending SET searched_at=$2
		 WHERE slug=$1 AND pending_at>searched_at`, slug, time.Now().Unix())
	return err == nil && tag.RowsAffected() > 0
}

// backfillRedirectSearchPending arms the one-time detail search
// for scenes redirected to before this feature existed.
func backfillRedirectSearchPending() {
	if pool == nil {
		return
	}
	_, _ = pool.Exec(context.Background(),
		`INSERT INTO redirect_search_pending(slug,pending_at,searched_at)
		 SELECT DISTINCT to_slug, $1, 0 FROM mismatch_redirects
		 WHERE status='matched' AND to_slug<>''
		 ON CONFLICT(slug) DO NOTHING`, time.Now().Unix())
}

// queueMismatchRedirects collects the mismatch rows of one
// scene result and hands them to the background worker.
// Imported/uploaded rows assert their identity on this scene
// and are never mismatch, so they never reach here.
func queueMismatchRedirects(sc Scene, items []Resource) {
	if pool == nil {
		return
	}
	mismatch := []Resource{}
	deleted := deletedResourceSet()
	for _, r := range items {
		if r.MatchStatus == "mismatch" && !r.Imported && !r.Uploaded &&
			resourceHashOf(r) != "" && !deleted[resourceHashOf(r)] &&
			!strings.HasPrefix(r.Name, "未命名资源") {
			mismatch = append(mismatch, r)
		}
	}
	if len(mismatch) == 0 {
		return
	}
	redirectQueue.Lock()
	if !redirectQueue.started {
		redirectQueue.started = true
		go redirectWorker()
	}
	from := sceneSlugOf(sc)
	fresh := mismatch[:0]
	for _, r := range mismatch {
		k := resourceHashOf(r) + "|" + from
		if !redirectQueue.queued[k] {
			redirectQueue.queued[k] = true
			fresh = append(fresh, r)
		}
	}
	redirectQueue.Unlock()
	if len(fresh) == 0 {
		return
	}
	select {
	case redirectQueue.ch <- redirectJob{from: sc, items: fresh}:
	default:
		// Queue full (bulk batch search): drop this round; the
		// rows stay mismatch here and a later open re-queues
		// them (nothing was recorded as checked).
		redirectQueue.Lock()
		for _, r := range fresh {
			delete(redirectQueue.queued, resourceHashOf(r)+"|"+from)
		}
		redirectQueue.Unlock()
	}
}

func redirectWorker() {
	for job := range redirectQueue.ch {
		redirectMismatches(job.from, job.items)
	}
}

// redirectGroupKey groups mismatch rows that name the same
// other scene (720p/1080p of one release) into one candidate
// search.
func redirectGroupKey(r Resource) string {
	id := guessRSSIdentity(r.Name)
	return strings.ToLower(id.Code + "|" + id.Site + "|" + id.Date + "|" + id.Title)
}

func redirectMismatches(from Scene, items []Resource) {
	fromSlug := sceneSlugOf(from)
	// Skip pairs already checked (matched forever, unmatched
	// for 30 days).
	pending := []Resource{}
	for _, r := range items {
		var status string
		var checked int64
		err := pool.QueryRow(context.Background(),
			`SELECT status,checked_at FROM mismatch_redirects WHERE hash=$1 AND from_slug=$2`,
			resourceHashOf(r), fromSlug).Scan(&status, &checked)
		if err == nil && (status == "matched" ||
			time.Since(time.Unix(checked, 0)) < 30*24*time.Hour) {
			continue
		}
		pending = append(pending, r)
	}
	if len(pending) == 0 {
		return
	}
	groups := map[string][]Resource{}
	order := []string{}
	for _, r := range pending {
		k := redirectGroupKey(r)
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], r)
	}
	for _, k := range order {
		group := groups[k]
		sc, matched, reason := matchRSSScene(rssEntry{Title: group[0].Name}, group)
		matchedHashes := map[string]bool{}
		// Matched back to this very scene happens under the
		// site+cast-unique rule: the name is missing its date
		// and/or title, so the detail search marked it
		// mismatch, but the cast combination exists in
		// exactly one scene under the site — this one. Store
		// it here with its 缺日期/缺标题 label so the row
		// flips to matched (last among the matched); no
		// redirect notification, it never left this page.
		selfMatch := len(matched) > 0 && sceneSlugOf(sc) == fromSlug
		if len(matched) > 0 {
			// One store per original source so the row keeps
			// where it really came from: 转投 · ThePirateBay.
			bySource := map[string][]Resource{}
			for _, r := range matched {
				src := r.Source
				if src == "" && len(r.Sources) > 0 {
					src = r.Sources[0]
				}
				bySource[src] = append(bySource[src], r)
				matchedHashes[resourceHashOf(r)] = true
			}
			stored := 0
			storedRes := []Resource{}
			storedLabel := ""
			for src, rs := range bySource {
				label := "转投"
				if src != "" {
					label += " · " + src
				}
				if err := storeMatchedMagnets(sc, rs, label, ""); err != nil {
					logWarn("不匹配资源转投写入失败：%s 里的资源本应属于 %s，原因 %v", sceneLogLabel(from), sceneLogLabel(sc), err)
					for _, r := range rs {
						delete(matchedHashes, resourceHashOf(r))
					}
					continue
				}
				if !selfMatch {
					recordCollectedScene(sc, label)
				}
				stored += len(rs)
				storedRes = append(storedRes, rs...)
				storedLabel = label
			}
			if stored > 0 && !selfMatch {
				markRedirectSearchPending(sc)
				notifyRedirect(sc, from, storedRes, storedLabel)
			}
			if stored > 0 && selfMatch {
				note := ""
				if len(storedRes) > 0 {
					note = storedRes[0].DateNote
				}
				logInfo("本页资源匹配确认：%s 里搜到的 %d 条资源名字%s，片商+多演员组合在该片商下只有本片一部，已标为已匹配（排已匹配最后、行上写明%s），后台解包",
					sceneLogLabel(from), stored, note, note)
			} else if stored > 0 {
				logInfo("不匹配资源转投：%s 里搜到的 %d 条资源与本片不匹配，已按匹配规则匹配到 %s，磁力缓存进那部详情页（来源标转投、后台解包、进「最近」页），本页仍显示不匹配",
					sceneLogLabel(from), stored, sceneLogLabel(sc))
			}
		}
		now := time.Now().Unix()
		noteByHash := map[string]string{}
		for _, r := range matched {
			noteByHash[resourceHashOf(r)] = r.DateNote
		}
		for _, r := range group {
			status, toSlug, recReason := "unmatched", "", reason
			if matchedHashes[resourceHashOf(r)] {
				// For a self match the reason column carries
				// the weak-match label （缺日期/缺标题） so the
				// detail annotation can flip the row to
				// matched with its label on the next poll.
				status, toSlug = "matched", sceneSlugOf(sc)
				recReason = noteByHash[resourceHashOf(r)]
			}
			_, _ = pool.Exec(context.Background(),
				`INSERT INTO mismatch_redirects(hash,from_slug,to_slug,status,checked_at,reason,name)
				 VALUES($1,$2,$3,$4,$5,$6,$7)
				 ON CONFLICT(hash,from_slug) DO UPDATE SET to_slug=excluded.to_slug,
				   status=excluded.status, checked_at=excluded.checked_at,
				   reason=excluded.reason, name=excluded.name`,
				resourceHashOf(r), fromSlug, toSlug, status, now, recReason, r.Name)
		}
		if len(matchedHashes) == 0 && reason != "" {
			logInfo("不匹配资源转投：%s 里的《%s》没匹配到其他场景（%s），只在本页列为不匹配",
				sceneLogLabel(from), truncate(group[0].Name, 80), reason)
		}
	}
}

// ---------- 历史不匹配资源全量重匹配 ----------
//
// Upgrade sweep (user, 2027-01-02): every mismatch resource
// already sitting in resource_cache is re-matched under the
// current rules and redirected to the scene it actually belongs
// to. Only a verified match is stored (slug-pinned, background
// unpack, 最近); a resource matching nothing is stored nowhere
// new. Runs once in the background after upgrade; per-hash
// verdicts under from_slug='history-v2' checkpoint progress so
// a restart resumes instead of redoing TPDB searches. A TPDB
// search failure is not recorded and keeps the sweep unfinished
// for the next start.

const historyRedirectFrom = "history-v2"
const historyRedirectMarker = "mismatch_redirect_history_v2"

// collectHistoricalMismatches dedupes cached mismatch rows by
// hash across all cache rows (the same magnet can sit as a
// mismatch under several scenes).
func collectHistoricalMismatches(results []resourceResult) []Resource {
	seen := map[string]bool{}
	out := []Resource{}
	for _, d := range results {
		for _, r := range d.Items {
			h := resourceHashOf(r)
			if r.MatchStatus != "mismatch" || r.Imported || r.Uploaded ||
				h == "" || seen[h] ||
				strings.HasPrefix(r.Name, "未命名资源") {
				continue
			}
			seen[h] = true
			out = append(out, r)
		}
	}
	return out
}

// Manual full redirect sweep (user, 2027-01-02: 转投通知旁边
// 加全量转投按钮，点击对所有不匹配资源全量转投，带进度条).
type redirectSweepFailure struct {
	Name   string   `json:"name"`
	Reason string   `json:"reason"`
	Count  int      `json:"count"`
	Kind   string   `json:"kind"`             // unmatched | failed (user, 2027-01-02: 分成两个)
	Hashes []string `json:"hashes,omitempty"` // per-item 重新匹配/删除 buttons
}

var redirectSweepState = struct {
	sync.Mutex
	Running   bool                   `json:"running"`
	Total     int                    `json:"total"`
	Done      int                    `json:"done"`
	Matched   int                    `json:"matched"`
	Unmatched int                    `json:"unmatched"`
	Failed    int                    `json:"failed"`
	Failures  []redirectSweepFailure `json:"failures"`
	Cancelled bool                   `json:"cancelled"`
}{}

func redirectSweepStatus() map[string]any {
	redirectSweepState.Lock()
	needLoad := redirectSweepState.Failures == nil && !redirectSweepState.Running
	redirectSweepState.Unlock()
	if needLoad && pool != nil {
		// After a restart the in-memory list is gone; rebuild it
		// from the recorded unmatched verdicts (name + reason).
		if rows, err := pool.Query(context.Background(),
			`SELECT name, reason, status, COUNT(*), array_agg(hash) FROM mismatch_redirects
			 WHERE status IN ('unmatched','failed') AND name<>''
			 GROUP BY name, reason, status ORDER BY MAX(checked_at) DESC LIMIT 1000`); err == nil {
			loaded := []redirectSweepFailure{}
			for rows.Next() {
				var f redirectSweepFailure
				if rows.Scan(&f.Name, &f.Reason, &f.Kind, &f.Count, &f.Hashes) == nil {
					if f.Reason == "" {
						f.Reason = "没匹配到其他场景"
					}
					loaded = append(loaded, f)
				}
			}
			rows.Close()
			redirectSweepState.Lock()
			if redirectSweepState.Failures == nil {
				redirectSweepState.Failures = loaded
			}
			redirectSweepState.Unlock()
		}
	}
	redirectSweepState.Lock()
	defer redirectSweepState.Unlock()
	pct := 0
	if redirectSweepState.Total > 0 {
		pct = redirectSweepState.Done * 100 / redirectSweepState.Total
	}
	failures := redirectSweepState.Failures
	if failures == nil {
		failures = []redirectSweepFailure{}
	}
	return map[string]any{"running": redirectSweepState.Running,
		"total": redirectSweepState.Total, "done": redirectSweepState.Done,
		"matched": redirectSweepState.Matched, "unmatched": redirectSweepState.Unmatched,
		"failed": redirectSweepState.Failed, "percent": pct, "cancelled": redirectSweepState.Cancelled,
		"failures": failures, "concurrency": sweepConcurrency()}
}

// sweepConcurrency: 全量转投并发数可设置，默认 8 防 TPDB 限流
// (user, 2027-01-02: 并发10改8防TPDB限流 / 并发数可设置，默认8).
func sweepConcurrency() int {
	n := atoi2(getSetting("redirect_sweep_concurrency", "8"))
	if n < 1 {
		n = 8
	}
	if n > 20 {
		n = 20
	}
	return n
}

func redirectSweepHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method == "POST" {
		var req struct {
			Retry       string   `json:"retry"` // "" | unmatched | failed
			Cancel      bool     `json:"cancel"`
			Concurrency *int     `json:"concurrency,omitempty"`
			Action      string   `json:"action"` // rematch | delete (one list item)
			Hashes      []string `json:"hashes"`
			Name        string   `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.Action == "rematch" || req.Action == "delete" {
			hashes := sweepItemHashes(req.Hashes, req.Name)
			if len(hashes) == 0 {
				sendJSON(w, 400, map[string]any{"error": "这一条找不到磁力记录，刷新列表再试"})
				return
			}
			if req.Action == "delete" {
				n := deleteUnmatchedResources(hashes, req.Name)
				removeSweepFailureItem(hashes, req.Name)
				st := redirectSweepStatus()
				st["deleted"] = n
				sendJSON(w, 200, st)
				return
			}
			group, originKeys := collectResourcesByHash(hashes)
			if len(group) == 0 {
				sendJSON(w, 400, map[string]any{"error": "这一条资源已不在数据库里，刷新列表再试"})
				return
			}
			removeSweepFailureItem(hashes, req.Name)
			go rematchOneSweepItem(group, originKeys)
			st := redirectSweepStatus()
			st["rematching"] = len(group)
			sendJSON(w, 200, st)
			return
		}
		if req.Concurrency != nil {
			n := *req.Concurrency
			if n < 1 {
				n = 1
			}
			if n > 20 {
				n = 20
			}
			setSetting("redirect_sweep_concurrency", strconv.Itoa(n))
		} else if req.Cancel {
			redirectSweepState.Lock()
			if redirectSweepState.Running {
				redirectSweepState.Cancelled = true
			}
			redirectSweepState.Unlock()
		} else {
			redirectSweepState.Lock()
			running := redirectSweepState.Running
			redirectSweepState.Unlock()
			if !running {
				go runRedirectSweep(true, req.Retry)
			}
		}
	}
	sendJSON(w, 200, redirectSweepStatus())
}

func sweepCancelled() bool {
	redirectSweepState.Lock()
	defer redirectSweepState.Unlock()
	return redirectSweepState.Cancelled
}

func sweepHistoricalMismatchRedirects() { runRedirectSweep(false, "") }

// recordSweepFailure adds one group to the visible failure list
// (user, 2027-01-02: 全量转投失败要能看到失败列表和原因，可选
// 重试). Unmatched groups and hard failures both list, with the
// plain reason; the retry button re-runs the sweep, which only
// re-judges unmatched/failed (matched hashes are skipped).
func recordSweepFailure(name, reason string, count int, kind string, hashes []string) {
	if kind != "failed" {
		kind = "unmatched"
	}
	if reason == "" {
		reason = "没匹配到其他场景"
	}
	redirectSweepState.Lock()
	redirectSweepState.Failures = append(redirectSweepState.Failures,
		redirectSweepFailure{Name: name, Reason: reason, Count: count, Kind: kind, Hashes: hashes})
	redirectSweepState.Unlock()
}

func groupHashes(group []Resource) []string {
	out := []string{}
	for _, r := range group {
		if h := strings.ToLower(strings.TrimSpace(r.Hash)); h != "" {
			out = append(out, h)
		}
	}
	return out
}

// removeSweepFailureItem drops one group from the visible
// unmatched/failed lists after its per-item 重新匹配/删除.
func removeSweepFailureItem(hashes []string, name string) {
	set := map[string]bool{}
	for _, h := range hashes {
		set[strings.ToLower(h)] = true
		set[normalizedInfoHash(h)] = true
	}
	redirectSweepState.Lock()
	kept := redirectSweepState.Failures[:0]
	for _, f := range redirectSweepState.Failures {
		hit := name != "" && f.Name == name && len(f.Hashes) == 0
		for _, h := range f.Hashes {
			if set[strings.ToLower(h)] || set[normalizedInfoHash(h)] {
				hit = true
			}
		}
		if !hit {
			kept = append(kept, f)
		}
	}
	redirectSweepState.Failures = kept
	redirectSweepState.Unlock()
}

// sweepItemHashes validates the hashes a per-item button sent,
// falling back to the recorded verdicts by name for list rows
// built before hashes were carried.
func sweepItemHashes(in []string, name string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, h := range in {
		h = strings.ToLower(strings.TrimSpace(h))
		if validBtihHash(h) && !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	if len(out) == 0 && name != "" && pool != nil {
		if rows, err := pool.Query(context.Background(),
			`SELECT DISTINCT hash FROM mismatch_redirects
			 WHERE name=$1 AND status IN ('unmatched','failed')`, name); err == nil {
			for rows.Next() {
				var h string
				if rows.Scan(&h) == nil {
					h = strings.ToLower(h)
					if validBtihHash(h) && !seen[h] {
						seen[h] = true
						out = append(out, h)
					}
				}
			}
			rows.Close()
		}
	}
	return out
}

// collectResourcesByHash finds the stored resource rows for one
// unmatched/failed group (for its per-item 重新匹配), plus the
// cache-row keys they were found under (origin scene lookup).
func collectResourcesByHash(hashes []string) ([]Resource, map[string][]string) {
	want := map[string]bool{}
	for _, h := range hashes {
		want[normalizedInfoHash(h)] = true
	}
	found := map[string]Resource{}
	originKeys := map[string][]string{}
	if pool == nil {
		return nil, originKeys
	}
	rows, err := pool.Query(context.Background(), `SELECT code,data FROM resource_cache`)
	if err != nil {
		return nil, originKeys
	}
	defer rows.Close()
	for rows.Next() {
		var code string
		var data []byte
		if rows.Scan(&code, &data) != nil {
			continue
		}
		var d resourceResult
		if json.Unmarshal(data, &d) != nil {
			continue
		}
		for _, r := range d.Items {
			h := normalizedInfoHash(resourceHashOf(r))
			if h == "" || !want[h] {
				continue
			}
			originKeys[h] = append(originKeys[h], code)
			if old, ok := found[h]; !ok || (old.MatchStatus != "mismatch" && r.MatchStatus == "mismatch") {
				found[h] = r
			}
		}
	}
	group := []Resource{}
	for _, h := range hashes {
		if r, ok := found[normalizedInfoHash(h)]; ok {
			group = append(group, r)
			delete(found, normalizedInfoHash(h))
		}
	}
	return group, originKeys
}

var singleRematchMu sync.Mutex

// rematchOneSweepItem re-judges ONE unmatched/failed group
// (user, 2027-01-02: 未匹配列表每条加重新匹配按钮): matched
// stores into the right scene + notify like the full sweep,
// still unmatched/failed goes back onto its list with reason.
func rematchOneSweepItem(group []Resource, originKeys map[string][]string) {
	singleRematchMu.Lock()
	defer singleRematchMu.Unlock()
	if len(group) == 0 || pool == nil {
		return
	}
	deleted := deletedResourceSet()
	kept := group[:0]
	for _, r := range group {
		if !deleted[normalizedInfoHash(resourceHashOf(r))] {
			kept = append(kept, r)
		}
	}
	group = kept
	if len(group) == 0 {
		return
	}
	logInfo("单条重新匹配：《%s》共 %d 条，按当前匹配规则重新匹配其他场景", truncate(group[0].Name, 80), len(group))
	sc, matched, reason := matchRSSScene(rssEntry{Title: group[0].Name}, group)
	if len(matched) == 0 && strings.Contains(reason, "TPDB 搜索失败") {
		for _, r := range group {
			recordSweepVerdict(r.Hash, "", "failed", reason, r.Name)
		}
		recordSweepFailure(group[0].Name, reason, len(group), "failed", groupHashes(group))
		logWarn("单条重新匹配失败：《%s》%s，已放回失败列表", truncate(group[0].Name, 80), reason)
		return
	}
	matchedHashes := map[string]bool{}
	storedRes := []Resource{}
	storedLabel := ""
	if len(matched) > 0 {
		bySource := map[string][]Resource{}
		for _, r := range matched {
			src := r.Source
			if src == "" && len(r.Sources) > 0 {
				src = r.Sources[0]
			}
			bySource[src] = append(bySource[src], r)
			matchedHashes[resourceHashOf(r)] = true
		}
		for src, rs := range bySource {
			label := "转投"
			if src != "" {
				label += " · " + src
			}
			if err := storeMatchedMagnets(sc, rs, label, ""); err != nil {
				logWarn("单条重新匹配写入失败：《%s》本应属于 %s，原因 %v", truncate(group[0].Name, 80), sceneLogLabel(sc), err)
				for _, r := range rs {
					delete(matchedHashes, resourceHashOf(r))
				}
				continue
			}
			recordCollectedScene(sc, label)
			storedRes = append(storedRes, rs...)
			storedLabel = label
		}
	}
	unmatched := []Resource{}
	for _, r := range group {
		h := resourceHashOf(r)
		if matchedHashes[h] {
			note := ""
			for _, m := range matched {
				if resourceHashOf(m) == h {
					note = m.DateNote
				}
			}
			recordSweepVerdict(h, sceneSlugOf(sc), "matched", note, r.Name)
		} else {
			kind, fr := "unmatched", reason
			wasMatched := false
			for _, m := range matched {
				if resourceHashOf(m) == h {
					wasMatched = true
				}
			}
			if wasMatched {
				kind, fr = "failed", "匹配到了但写入对的场景失败"
			}
			recordSweepVerdict(h, "", kind, fr, r.Name)
			unmatched = append(unmatched, r)
			if kind == "failed" {
				recordSweepFailure(r.Name, fr, 1, "failed", []string{h})
			}
		}
	}
	if len(unmatched) > 0 && len(matchedHashes) < len(group) {
		onlyFailed := true
		for _, r := range unmatched {
			wasMatched := false
			for _, m := range matched {
				if resourceHashOf(m) == resourceHashOf(r) {
					wasMatched = true
				}
			}
			if !wasMatched {
				onlyFailed = false
			}
		}
		if !onlyFailed {
			recordSweepFailure(group[0].Name, reason, len(unmatched), "unmatched", groupHashes(unmatched))
		}
	}
	if len(storedRes) > 0 {
		markRedirectSearchPending(sc)
		origin := Scene{}
		for _, r := range storedRes {
			for _, key := range originKeys[normalizedInfoHash(resourceHashOf(r))] {
				if o := resolveOriginScene(key); sceneSlugOf(o) != "" && sceneSlugOf(o) != sceneSlugOf(sc) {
					origin = o
					break
				}
			}
			if sceneSlugOf(origin) != "" {
				break
			}
		}
		if sceneSlugOf(origin) != "" {
			for _, r := range storedRes {
				_, _ = pool.Exec(context.Background(),
					`INSERT INTO mismatch_redirects(hash,from_slug,to_slug,status,checked_at,reason,name)
					 VALUES($1,$2,$3,'matched',$4,$5,$6)
					 ON CONFLICT(hash,from_slug) DO UPDATE SET to_slug=excluded.to_slug,
					   status='matched', checked_at=excluded.checked_at,
					   reason=excluded.reason, name=excluded.name`,
					resourceHashOf(r), sceneSlugOf(origin), sceneSlugOf(sc), time.Now().Unix(), r.DateNote, r.Name)
			}
		}
		notifyRedirect(sc, origin, storedRes, storedLabel)
		logInfo("单条重新匹配成功：《%s》已匹配到 %s，磁力缓存进那部详情页（来源标转投、后台解包、进「最近」页）", truncate(group[0].Name, 80), sceneLogLabel(sc))
	} else if len(unmatched) > 0 {
		logInfo("单条重新匹配：《%s》还是没匹配到其他场景（%s），已放回未匹配列表", truncate(group[0].Name, 80), reason)
	}
}

// ---------- 删除未匹配资源 ----------
//
// User, 2027-01-02: 未匹配列表每条加删除按钮，删除后数据库
// 不再存此资源. The resource rows are purged from every table
// that stores them; only the bare infohash stays in
// deleted_resources so a later search/RSS/redirect cannot
// quietly store the same magnet again.
var deletedResCache = struct {
	sync.Mutex
	at  time.Time
	set map[string]bool
}{}

func deletedResourceSet() map[string]bool {
	if pool == nil {
		return map[string]bool{}
	}
	deletedResCache.Lock()
	defer deletedResCache.Unlock()
	if deletedResCache.set != nil && time.Since(deletedResCache.at) < 10*time.Second {
		return deletedResCache.set
	}
	set := map[string]bool{}
	if rows, err := pool.Query(context.Background(), `SELECT hash FROM deleted_resources`); err == nil {
		for rows.Next() {
			var h string
			if rows.Scan(&h) == nil {
				set[strings.ToLower(h)] = true
			}
		}
		rows.Close()
	}
	deletedResCache.set, deletedResCache.at = set, time.Now()
	return set
}

func filterDeletedResources(items []Resource) []Resource {
	deleted := deletedResourceSet()
	if len(deleted) == 0 {
		return items
	}
	out := items[:0]
	for _, r := range items {
		if h := normalizedInfoHash(resourceHashOf(r)); h != "" && deleted[h] {
			continue
		}
		out = append(out, r)
	}
	return out
}

func deleteUnmatchedResources(hashes []string, name string) int {
	if pool == nil || len(hashes) == 0 {
		return 0
	}
	ctx := context.Background()
	norm := map[string]bool{}
	spellings := []string{}
	seenSp := map[string]bool{}
	for _, h := range hashes {
		nh := normalizedInfoHash(h)
		if nh == "" {
			continue
		}
		norm[nh] = true
		for _, sp := range hashSpellings(nh) {
			if !seenSp[sp] {
				seenSp[sp] = true
				spellings = append(spellings, sp)
			}
		}
		_, _ = pool.Exec(ctx,
			`INSERT INTO deleted_resources(hash,deleted_at) VALUES($1,$2)
			 ON CONFLICT(hash) DO UPDATE SET deleted_at=excluded.deleted_at`,
			nh, time.Now().Unix())
	}
	deletedResCache.Lock()
	deletedResCache.set, deletedResCache.at = nil, time.Time{}
	deletedResCache.Unlock()
	removed := 0
	// resource_cache: strip the items out of every row.
	if rows, err := pool.Query(ctx, `SELECT code,data FROM resource_cache`); err == nil {
		type upd struct {
			code string
			data []byte
			drop bool
		}
		updates := []upd{}
		for rows.Next() {
			var code string
			var data []byte
			if rows.Scan(&code, &data) != nil {
				continue
			}
			var d resourceResult
			if json.Unmarshal(data, &d) != nil {
				continue
			}
			kept := d.Items[:0]
			changed := false
			for _, r := range d.Items {
				if norm[normalizedInfoHash(resourceHashOf(r))] {
					changed = true
					removed++
					continue
				}
				kept = append(kept, r)
			}
			if !changed {
				continue
			}
			d.Items = kept
			if d.Items == nil {
				d.Items = []Resource{}
			}
			b, _ := json.Marshal(d)
			updates = append(updates, upd{code, b, len(kept) == 0 && strings.HasPrefix(code, "import:slug:")})
		}
		rows.Close()
		for _, u := range updates {
			if u.drop {
				_, _ = pool.Exec(ctx, `DELETE FROM resource_cache WHERE code=$1`, u.code)
			} else {
				_, _ = pool.Exec(ctx, `UPDATE resource_cache SET data=$2 WHERE code=$1`, u.code, u.data)
			}
		}
	}
	for _, q := range []string{
		`DELETE FROM mismatch_redirects WHERE lower(hash) = ANY($1)`,
		`DELETE FROM rss_magnets WHERE lower(hash) = ANY($1)`,
		`DELETE FROM preview_cache WHERE lower(infohash) = ANY($1)`,
		`DELETE FROM preview_backlog WHERE lower(infohash) = ANY($1)`,
		`DELETE FROM preview_failures WHERE lower(infohash) = ANY($1)`,
	} {
		_, _ = pool.Exec(ctx, q, spellings)
	}
	logInfo("未匹配资源已删除：《%s》共 %d 条磁力已从数据库删除（资源缓存/转投记录/RSS/解包缓存都清掉），以后搜索、RSS、转投再搜到同一磁力也不会再存进来", truncate(name, 80), len(norm))
	return len(norm)
}

// recordSweepVerdict stores one hash verdict (matched/unmatched/
// failed) so the two lists survive restart and each retry only
// re-judges its own kind.
func recordSweepVerdict(hash, toSlug, status, reason, name string) {
	_, _ = pool.Exec(context.Background(),
		`INSERT INTO mismatch_redirects(hash,from_slug,to_slug,status,checked_at,reason,name)
		 VALUES($1,$2,$3,$4,$5,$6,$7)
		 ON CONFLICT(hash,from_slug) DO UPDATE SET to_slug=excluded.to_slug,
		   status=excluded.status, checked_at=excluded.checked_at,
		   reason=excluded.reason, name=excluded.name`,
		normalizedInfoHash(hash), historyRedirectFrom, toSlug, status, time.Now().Unix(), reason, name)
}

// resolveOriginScene maps a resource_cache row key back to
// its scene: slug-pinned rows carry the slug directly, search
// rows carry normKey(title) or normKey(code) after the last
// colon, matched against scene_cache.
func resolveOriginScene(cacheKey string) Scene {
	if pool == nil || cacheKey == "" {
		return Scene{}
	}
	// Slug-pinned rows carry the exact slug: the link works even
	// when that scene was never cached locally. Returning empty
	// here was why some notifications had no 原场景 (Vixen).
	if strings.HasPrefix(cacheKey, "import:slug:") {
		slug := strings.TrimSpace(strings.TrimPrefix(cacheKey, "import:slug:"))
		if slug != "" {
			if sc, _, _, ok := loadSceneDetail(slug); ok {
				return sc
			}
			return Scene{Slug: slug}
		}
	}
	suffix := cacheKey
	if i := strings.LastIndex(cacheKey, ":"); i >= 0 {
		suffix = cacheKey[i+1:]
	}
	if suffix == "" {
		return Scene{}
	}
	if sc, _, _, ok := loadSceneDetail(suffix); ok {
		return sc
	}
	// Candidate origins from every local scene store, not only
	// scene_cache: batch-searched / collected / list scenes may
	// never have landed in scene_cache.
	candidates := []Scene{}
	seenSlug := map[string]bool{}
	addScene := func(sc Scene) {
		slug := sceneSlugOf(sc)
		if slug == "" || seenSlug[slug] {
			return
		}
		seenSlug[slug] = true
		candidates = append(candidates, sc)
	}
	for _, q := range []string{
		`SELECT slug,data FROM scene_cache`,
		`SELECT slug,scene FROM collected_scenes`,
		`SELECT '',scene FROM batch_search_items`,
	} {
		rows, err := pool.Query(context.Background(), q)
		if err != nil {
			continue
		}
		for rows.Next() {
			var slug string
			var data []byte
			if rows.Scan(&slug, &data) != nil {
				continue
			}
			var sc Scene
			if json.Unmarshal(data, &sc) == nil {
				if sc.Slug == "" {
					sc.Slug = slug
				}
				addScene(sc)
			}
		}
		rows.Close()
	}
	if rows, err := pool.Query(context.Background(), `SELECT data FROM scene_list_cache`); err == nil {
		for rows.Next() {
			var data []byte
			if rows.Scan(&data) != nil {
				continue
			}
			var entry cachedSceneList
			if json.Unmarshal(data, &entry) == nil {
				for _, sc := range entry.Items {
					addScene(sc)
				}
			}
		}
		rows.Close()
	}
	for _, sc := range candidates {
		if originKeyMatches(sc, suffix) {
			return sc
		}
	}
	return Scene{}
}

// originKeyMatches checks every cache-key shape a scene can be
// stored under: title/code/slug/id, deriveCodes variants
// (site+YYMMDD), import aliases (site+YYYYMMDD, site+title,
// performer+title, performer+site+YYYYMMDD).
func originKeyMatches(sc Scene, suffix string) bool {
	keys := []string{sc.Title, sc.Code, sc.Slug, sc.ID}
	keys = append(keys, deriveCodes(sc)...)
	site := firstNonEmpty(sc.SiteShort, sc.Site)
	compact := strings.ReplaceAll(dateOnly(sc.Date), "-", "")
	if site != "" && len(compact) == 8 {
		keys = append(keys, site+compact, site+compact[2:])
	}
	if site != "" && sc.Title != "" {
		keys = append(keys, site+" "+sc.Title)
	}
	for _, perf := range sc.Performers {
		if sc.Title != "" {
			keys = append(keys, perf+" "+sc.Title)
		}
		if site != "" && len(compact) == 8 {
			keys = append(keys, perf+" "+site+" "+compact)
		}
	}
	for _, k := range keys {
		if k != "" && normKey(k) == suffix {
			return true
		}
	}
	return false
}

func runRedirectSweep(manual bool, retryKind string) {
	if pool == nil {
		return
	}
	redirectSweepState.Lock()
	if redirectSweepState.Running {
		redirectSweepState.Unlock()
		return
	}
	redirectSweepState.Running = true
	redirectSweepState.Total, redirectSweepState.Done = 0, 0
	redirectSweepState.Matched, redirectSweepState.Unmatched, redirectSweepState.Failed = 0, 0, 0
	redirectSweepState.Failures = nil
	redirectSweepState.Cancelled = false
	redirectSweepState.Unlock()
	defer func() {
		redirectSweepState.Lock()
		redirectSweepState.Running = false
		redirectSweepState.Unlock()
	}()
	if !manual {
		var done string
		if err := pool.QueryRow(context.Background(),
			`SELECT v FROM settings WHERE k=$1`, historyRedirectMarker).Scan(&done); err == nil && done == "1" {
			return
		}
	}
	rows, err := pool.Query(context.Background(),
		`SELECT code,data FROM resource_cache`)
	if err != nil {
		logWarn("历史不匹配资源重匹配未执行：读取资源缓存失败，原因 %v；下次启动再试", err)
		return
	}
	results := []resourceResult{}
	// Origin of each mismatch magnet: which cache row (scene)
	// it was found under, so the redirect notification can
	// link 原场景 even when no per-scene redirect record exists
	// yet (user, 2027-01-02: 有的转投通知没有原场景链接).
	originKeysByHash := map[string][]string{}
	for rows.Next() {
		var code string
		var data []byte
		if rows.Scan(&code, &data) != nil {
			continue
		}
		var d resourceResult
		if json.Unmarshal(data, &d) == nil {
			results = append(results, d)
			for _, r := range d.Items {
				h := resourceHashOf(r)
				if r.MatchStatus == "mismatch" && h != "" {
					originKeysByHash[h] = append(originKeysByHash[h], code)
				}
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		logWarn("历史不匹配资源重匹配未执行：读取资源缓存失败，原因 %v；下次启动再试", err)
		return
	}
	items := collectHistoricalMismatches(results)
	// Skip hashes already judged by an earlier (interrupted) run
	// of this sweep.
	// One query for every already-judged hash instead of one
	// query per magnet (674 groups meant 674+ round trips
	// before any matching even started).
	judged := map[string]bool{}
	verdict := map[string]string{}
	{
		q := `SELECT hash,status FROM mismatch_redirects WHERE from_slug=$1`
		if jrows, jerr := pool.Query(context.Background(), q, historyRedirectFrom); jerr == nil {
			for jrows.Next() {
				var h, st string
				if jrows.Scan(&h, &st) == nil {
					verdict[normalizedInfoHash(h)] = st
				}
			}
			jrows.Close()
		}
		if !manual {
			for h := range verdict {
				judged[h] = true
			}
		} else {
			// Manual sweep skips already-matched; a kind retry
			// only re-judges that kind. Failed hashes from before
			// failed verdicts were recorded have no verdict row,
			// so they count as failed, never as unmatched.
			if mrows, merr := pool.Query(context.Background(),
				`SELECT hash FROM mismatch_redirects WHERE status='matched'`); merr == nil {
				for mrows.Next() {
					var h string
					if mrows.Scan(&h) == nil {
						judged[normalizedInfoHash(h)] = true
					}
				}
				mrows.Close()
			}
		}
	}
	pending := []Resource{}
	for _, r := range items {
		h := resourceHashOf(r)
		if judged[h] {
			continue
		}
		if retryKind == "unmatched" && verdict[h] != "unmatched" {
			continue
		}
		if retryKind == "failed" && verdict[h] != "failed" && verdict[h] != "" {
			continue
		}
		pending = append(pending, r)
	}
	if len(pending) == 0 {
		_, _ = pool.Exec(context.Background(),
			`INSERT INTO settings(k,v) VALUES($1,'1') ON CONFLICT(k) DO UPDATE SET v='1'`,
			historyRedirectMarker)
		settingCache.Store(historyRedirectMarker, "1")
		return
	}
	groups := map[string][]Resource{}
	order := []string{}
	for _, r := range pending {
		k := redirectGroupKey(r)
		if _, ok := groups[k]; !ok {
			order = append(order, k)
		}
		groups[k] = append(groups[k], r)
	}
	redirectSweepState.Lock()
	redirectSweepState.Total = len(order)
	redirectSweepState.Unlock()
	logInfo("历史不匹配资源重匹配开始：缓存里共 %d 条不匹配磁力（去重后），按新规则逐组匹配其他场景，匹配到的转投缓存进对的场景、没匹配到的不存；后台运行不影响使用", len(pending))
	matchedCount, unmatchedCount, failedCount := 0, 0, 0
	// Notify immediately as each group redirects successfully
	// (user, 2027-01-02: 全量转投成功一个发一个通知) instead of
	// aggregating every scene until the whole sweep finishes —
	// a 771-group sweep would otherwise stay silent for its
	// entire run. One notification per successful group/scene,
	// sent right after its verdicts are recorded (so the
	// 原场景 lookup in notifyRedirect can find the origin).
	// Groups match in parallel (user, 2027-01-02: 全量转投
	// 速度太慢 — 674 groups were matched one at a time, each
	// waiting on several TPDB candidate searches plus a fixed
	// 200ms sleep). Workers (default 8, adjustable in 通知设置 to avoid TPDB rate limits) run the TPDB searches
	// concurrently; storing into a scene, recording verdicts
	// and notifying stay serialized under storeMu so two
	// groups landing on the same scene cannot overwrite each
	// other's magnets. Matching rules are unchanged.
	var storeMu sync.Mutex
	doneCount := 0
	jobs := make(chan string)
	var wg sync.WaitGroup
	workers := sweepConcurrency()
	if len(order) < workers {
		workers = len(order)
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for k := range jobs {
				if sweepCancelled() {
					continue // cancelled: remaining groups untouched
				}
				group := filterDeletedResources(groups[k])
				if len(group) == 0 {
					storeMu.Lock()
					doneCount++
					redirectSweepState.Lock()
					redirectSweepState.Done = doneCount
					redirectSweepState.Unlock()
					storeMu.Unlock()
					continue
				}
				sc, matched, reason := matchRSSScene(rssEntry{Title: group[0].Name}, group)
				if len(matched) == 0 && strings.Contains(reason, "TPDB 搜索失败") {
					storeMu.Lock()
					for _, r := range group {
						recordSweepVerdict(r.Hash, "", "failed", reason, r.Name)
					}
					recordSweepFailure(group[0].Name, reason, len(group), "failed", groupHashes(group))
					failedCount += len(group)
					doneCount++
					redirectSweepState.Lock()
					redirectSweepState.Done = doneCount
					redirectSweepState.Matched = matchedCount
					redirectSweepState.Unmatched = unmatchedCount
					redirectSweepState.Failed = failedCount
					redirectSweepState.Unlock()
					storeMu.Unlock()
					continue // not recorded: retried on next start
				}
				storeMu.Lock()
				matchedHashes := map[string]bool{}
				storedRes := []Resource{}
				storedLabel := ""
				if len(matched) > 0 {
					bySource := map[string][]Resource{}
					for _, r := range matched {
						src := r.Source
						if src == "" && len(r.Sources) > 0 {
							src = r.Sources[0]
						}
						bySource[src] = append(bySource[src], r)
						matchedHashes[resourceHashOf(r)] = true
					}
					for src, rs := range bySource {
						label := "转投"
						if src != "" {
							label += " · " + src
						}
						if err := storeMatchedMagnets(sc, rs, label, ""); err != nil {
							logWarn("历史不匹配资源转投写入失败：《%s》本应属于 %s，原因 %v；下次启动重试这一组", truncate(group[0].Name, 80), sceneLogLabel(sc), err)
							for _, r := range rs {
								delete(matchedHashes, resourceHashOf(r))
							}
							failedCount += len(rs)
							continue
						}
						recordCollectedScene(sc, label)
						storedRes = append(storedRes, rs...)
						storedLabel = label
					}
				}
				now := time.Now().Unix()
				for _, r := range group {
					h := resourceHashOf(r)
					// A matched hash whose store failed stays unrecorded
					// so the next start retries it.
					wasMatched := false
					for _, m := range matched {
						if resourceHashOf(m) == h {
							wasMatched = true
						}
					}
					if wasMatched && !matchedHashes[h] {
						recordSweepVerdict(h, "", "failed", "匹配到了但写入对的场景失败", r.Name)
						continue
					}
					status, toSlug, recReason := "unmatched", "", reason
					if matchedHashes[h] {
						status, toSlug = "matched", sceneSlugOf(sc)
						matchedCount++
						recReason = ""
						for _, m := range matched {
							if resourceHashOf(m) == h {
								recReason = m.DateNote
							}
						}
					} else {
						unmatchedCount++
					}
					_, _ = pool.Exec(context.Background(),
						`INSERT INTO mismatch_redirects(hash,from_slug,to_slug,status,checked_at,reason,name)
				 VALUES($1,$2,$3,$4,$5,$6,$7)
				 ON CONFLICT(hash,from_slug) DO UPDATE SET to_slug=excluded.to_slug,
				   status=excluded.status, checked_at=excluded.checked_at,
				   reason=excluded.reason, name=excluded.name`,
						h, historyRedirectFrom, toSlug, status, now, recReason, r.Name)
				}
				if len(matchedHashes) < len(group) {
					fr, kind := reason, "unmatched"
					if len(matched) > 0 && len(matchedHashes) == 0 {
						fr, kind = "匹配到了但写入对的场景失败，下次重试", "failed"
					}
					rest := []Resource{}
					for _, r := range group {
						if !matchedHashes[resourceHashOf(r)] {
							rest = append(rest, r)
						}
					}
					recordSweepFailure(group[0].Name, fr, len(group)-len(matchedHashes), kind, groupHashes(rest))
				}
				if len(storedRes) > 0 {
					markRedirectSearchPending(sc)
					origin := Scene{}
					for _, r := range storedRes {
						for _, key := range originKeysByHash[resourceHashOf(r)] {
							if o := resolveOriginScene(key); sceneSlugOf(o) != "" &&
								sceneSlugOf(o) != sceneSlugOf(sc) {
								origin = o
								break
							}
						}
						if sceneSlugOf(origin) != "" {
							break
						}
					}
					if sceneSlugOf(origin) != "" {
						for _, r := range storedRes {
							_, _ = pool.Exec(context.Background(),
								`INSERT INTO mismatch_redirects(hash,from_slug,to_slug,status,checked_at,reason,name)
								 VALUES($1,$2,$3,'matched',$4,$5,$6)
								 ON CONFLICT(hash,from_slug) DO UPDATE SET to_slug=excluded.to_slug,
								   status='matched', checked_at=excluded.checked_at,
								   reason=excluded.reason, name=excluded.name`,
								resourceHashOf(r), sceneSlugOf(origin), sceneSlugOf(sc), time.Now().Unix(), r.DateNote, r.Name)
						}
					}
					notifyRedirect(sc, origin, storedRes, storedLabel)
				}
				doneCount++
				redirectSweepState.Lock()
				redirectSweepState.Done = doneCount
				redirectSweepState.Matched = matchedCount
				redirectSweepState.Unmatched = unmatchedCount
				redirectSweepState.Failed = failedCount
				redirectSweepState.Unlock()
				if doneCount%50 == 0 {
					logInfo("历史不匹配资源重匹配进度：已处理 %d/%d 组，已转投 %d 条、没匹配到 %d 条", doneCount, len(order), matchedCount, unmatchedCount)
				}
				storeMu.Unlock()
			}
		}()
	}
	for _, k := range order {
		jobs <- k
	}
	close(jobs)
	wg.Wait()
	if sweepCancelled() {
		logInfo("全量转投已取消：已处理 %d/%d 组，已转投 %d 条、没匹配到 %d 条、失败 %d 条；没处理到的下次全量转投再跑", doneCount, len(order), matchedCount, unmatchedCount, failedCount)
		return
	}
	if failedCount > 0 {
		logWarn("历史不匹配资源重匹配未全部完成：已转投 %d 条、没匹配到 %d 条、%d 条因搜索/写入失败待下次启动重试", matchedCount, unmatchedCount, failedCount)
		return
	}
	_, _ = pool.Exec(context.Background(),
		`INSERT INTO settings(k,v) VALUES($1,'1') ON CONFLICT(k) DO UPDATE SET v='1'`,
		historyRedirectMarker)
	settingCache.Store(historyRedirectMarker, "1")
	logInfo("历史不匹配资源重匹配完成：%d 条已转投到对的场景（缓存进详情页、后台解包、进「最近」），%d 条没匹配到任何场景、没有存到任何地方", matchedCount, unmatchedCount)
}

// resourceHashOf returns the btih of a row, from its Hash field
// or parsed out of the magnet link (older cached rows may carry
// the magnet only).
func resourceHashOf(r Resource) string {
	// Canonical hex: the same magnet arrives as 40-char hex from
	// one source and 32-char base32 from another (TPB vs RSS).
	// Every redirect verdict / tag lookup keyed on the raw
	// spelling missed the other spelling, so a row that had
	// already redirected (TG notified) showed no ✅ tag or
	// 直达 button on the origin page (user, 2027-01-02, again).
	if h := normalizedInfoHash(r.Hash); h != "" {
		return h
	}
	return normalizedInfoHash(r.Magnet)
}

// redirectHashSpellings expands normalized hashes to every
// stored spelling (hex + base32) so verdict rows written
// before normalization still match.
func redirectHashSpellings(hashes []string) []string {
	out := []string{}
	seen := map[string]bool{}
	for _, h := range hashes {
		for _, sp := range hashSpellings(h) {
			if !seen[sp] {
				seen[sp] = true
				out = append(out, sp)
			}
		}
	}
	return out
}

// redirectCacheProofScore ranks slug-pinned cache proof that a
// magnet belongs to that scene: an explicit 转投 source wins,
// then RSS/插件测试 collection, then any other matched store.
func redirectCacheProofScore(r Resource) int {
	score := 0
	for _, src := range append([]string{r.Source}, r.Sources...) {
		src = strings.TrimSpace(src)
		if strings.HasPrefix(src, "转投") {
			return 3
		}
		if strings.HasPrefix(src, "RSS · ") || strings.HasPrefix(src, "插件测试 · ") {
			score = 2
		} else if src != "" && score == 0 {
			score = 1
		}
	}
	return score
}

// findRedirectTargetsInSlugCache is the decisive fallback when
// no verdict row matches: a magnet already stored as matched
// under another scene's slug key belongs to that scene, even
// if its verdict was never recorded, was overwritten, or was
// recorded under the other hash spelling. Targeted by hash
// spelling in the JSON text, so it runs on every detail load
// with a missing target — no startup-only / throttled backfill
// can leave the tag missing again.
func findRedirectTargetsInSlugCache(hashes []string, fromSlug string) map[string]string {
	out := map[string]string{}
	if pool == nil || len(hashes) == 0 {
		return out
	}
	want := map[string]bool{}
	patterns := []string{}
	for _, h := range hashes {
		want[h] = true
		for _, sp := range hashSpellings(h) {
			patterns = append(patterns, "%"+sp+"%")
		}
	}
	rows, err := pool.Query(context.Background(),
		`SELECT code, data FROM resource_cache
		 WHERE code LIKE 'import:slug:%' AND data::text ILIKE ANY($1)`, patterns)
	if err != nil {
		logWarn("转投标签标注失败：查已缓存转投资源出错，原因 %v；不匹配行这次不带「✅ 转投成功」标签，下次打开详情页重试", err)
		return out
	}
	type cand struct {
		slug  string
		score int
	}
	best := map[string]cand{}
	for rows.Next() {
		var code string
		var data []byte
		if rows.Scan(&code, &data) != nil {
			continue
		}
		slug := strings.TrimPrefix(code, "import:slug:")
		if slug == "" || slug == fromSlug {
			continue
		}
		var d resourceResult
		if json.Unmarshal(data, &d) != nil {
			continue
		}
		for _, r := range d.Items {
			h := resourceHashOf(r)
			if !want[h] || r.MatchStatus == "mismatch" {
				continue
			}
			score := redirectCacheProofScore(r)
			if old, ok := best[h]; !ok || score > old.score {
				best[h] = cand{slug, score}
			}
		}
	}
	rows.Close()
	now := time.Now().Unix()
	for h, c := range best {
		out[h] = c.slug
		_, _ = pool.Exec(context.Background(),
			`INSERT INTO mismatch_redirects(hash,from_slug,to_slug,status,checked_at)
			 VALUES($1,'backfill-v1',$2,'matched',$3)
			 ON CONFLICT(hash,from_slug) DO UPDATE SET to_slug=excluded.to_slug,
			   status='matched', checked_at=excluded.checked_at`, h, c.slug, now)
	}
	return out
}

// backfillRedirectRecordsFromCache rebuilds mismatch_redirects
// verdicts for redirects that already succeeded before the tag
// existed (user, 2027-01-02: 历史转投成功的也要有标签和直达
// 按钮). The proof is already in the cache: a magnet stored
// under a scene's slug key with a 转投 source was redirected
// into that scene. Rows whose verdict is already recorded are
// left alone (ON CONFLICT DO NOTHING on the backfill key).
func backfillRedirectRecordsFromCache() {
	if pool == nil {
		return
	}
	rows, err := pool.Query(context.Background(),
		`SELECT code, data FROM resource_cache WHERE code LIKE 'import:slug:%'`)
	if err != nil {
		return
	}
	type verdict struct{ hash, slug string }
	found := []verdict{}
	seen := map[string]bool{}
	for rows.Next() {
		var code string
		var data []byte
		if rows.Scan(&code, &data) != nil {
			continue
		}
		slug := strings.TrimPrefix(code, "import:slug:")
		if slug == "" {
			continue
		}
		var d resourceResult
		if json.Unmarshal(data, &d) != nil {
			continue
		}
		for _, r := range d.Items {
			// Any matched store under a slug key is proof, not
			// only 转投-sourced rows: RSS/插件测试/手动搜索先把
			// 磁力存进对的场景时来源不是转投，旧补齐认不出，
			// 原场景就一直没标签。
			h := resourceHashOf(r)
			if r.MatchStatus == "mismatch" || h == "" || seen[h+"|"+slug] {
				continue
			}
			seen[h+"|"+slug] = true
			found = append(found, verdict{h, slug})
		}
	}
	rows.Close()
	if rows.Err() != nil || len(found) == 0 {
		return
	}
	now := time.Now().Unix()
	added := 0
	for _, v := range found {
		tag, err := pool.Exec(context.Background(),
			`INSERT INTO mismatch_redirects(hash,from_slug,to_slug,status,checked_at)
			 VALUES($1,'backfill-v1',$2,'matched',$3)
			 ON CONFLICT(hash,from_slug) DO UPDATE SET to_slug=excluded.to_slug, status='matched', checked_at=excluded.checked_at`, v.hash, v.slug, now)
		if err == nil && tag.RowsAffected() > 0 {
			added++
		}
	}
	if added > 0 {
		logInfo("历史转投记录补齐：从已缓存的转投资源找回 %d 条以前转投成功的记录，原场景详情页的不匹配行也会显示「✅ 转投成功」标签和直达按钮", added)
	}
}

// annotateRedirectTargets marks mismatch rows that already
// redirected successfully: ✅ 转投成功 tag + 直达 button.
// Verdict lookup expands both hash spellings; a missing
// verdict falls back to slug-cache proof on every load.
func annotateRedirectTargets(items []Resource, fromSlug string) int {
	if pool == nil {
		return 0
	}
	hashes := []string{}
	seenHash := map[string]bool{}
	for _, r := range items {
		if r.MatchStatus != "mismatch" {
			continue
		}
		if h := resourceHashOf(r); h != "" && !seenHash[h] {
			seenHash[h] = true
			hashes = append(hashes, h)
		}
	}
	if len(hashes) == 0 {
		return 0
	}
	targets := map[string][2]string{}
	judged := map[string]bool{}
	selfNotes := map[string]string{}
	rows, err := pool.Query(context.Background(),
		`SELECT mr.hash, mr.to_slug, mr.status, mr.checked_at, COALESCE(sc.data->>'title',''), COALESCE(mr.reason,'')
		 FROM mismatch_redirects mr
		 LEFT JOIN scene_cache sc ON sc.slug=mr.to_slug
		 WHERE lower(mr.hash) = ANY($1)`, redirectHashSpellings(hashes))
	if err != nil {
		logWarn("转投标签标注失败：读取转投记录出错，原因 %v；不匹配行这次不带「✅ 转投成功」标签，下次打开详情页重试", err)
	} else {
		for rows.Next() {
			var h, slug, status, title, recReason string
			var checked int64
			if rows.Scan(&h, &slug, &status, &checked, &title, &recReason) != nil {
				continue
			}
			h = normalizedInfoHash(h)
			if h == "" {
				continue
			}
			if status == "matched" && slug != "" {
				judged[h] = true
				if slug != fromSlug {
					if _, ok := targets[h]; !ok {
						targets[h] = [2]string{slug, title}
					}
				} else if isMatchNote(recReason) {
					selfNotes[h] = recReason
				}
			} else if status == "unmatched" && time.Since(time.Unix(checked, 0)) < 30*24*time.Hour {
				judged[h] = true
			}
		}
		rows.Close()
	}
	missHashes := []string{}
	for _, h := range hashes {
		if _, ok := targets[h]; !ok {
			missHashes = append(missHashes, h)
		}
	}
	if len(missHashes) > 0 {
		for h, slug := range findRedirectTargetsInSlugCache(missHashes, fromSlug) {
			targets[h] = [2]string{slug, targets[h][1]}
			judged[h] = true
		}
	}
	redirectSweepState.Lock()
	sweepRunning := redirectSweepState.Running
	redirectSweepState.Unlock()
	pending := 0
	for _, h := range hashes {
		if _, ok := targets[h]; ok {
			continue
		}
		if !judged[h] || sweepRunning {
			pending++
		}
	}
	flipped := false
	for i := range items {
		items[i].RedirectSlug, items[i].RedirectLabel = "", ""
		if items[i].MatchStatus != "mismatch" {
			continue
		}
		h := resourceHashOf(items[i])
		if note, ok := selfNotes[h]; ok {
			items[i].MatchStatus = "ok"
			items[i].MismatchReasons = nil
			items[i].DateNote = note
			flipped = true
			continue
		}
		if t, ok := targets[h]; ok {
			items[i].RedirectSlug = t[0]
			items[i].RedirectLabel = t[1]
		}
	}
	if flipped {
		sortResources(items)
	}
	return pending
}

// refreshRedirectAnnotation re-annotates a result about to be
// served, on a copy of its items, so a snapshot built before a
// redirect verdict landed still shows the ✅ 转投成功 tag and
// 直达 button on the next poll/open instead of serving the
// stale annotation (user screenshot 2027-01-02).
func refreshRedirectAnnotation(result resourceResult, sc Scene) resourceResult {
	if len(result.Items) == 0 {
		return result
	}
	items := filterDeletedResources(append([]Resource(nil), result.Items...))
	result.Items = items
	result.RedirectPending = annotateRedirectTargets(items, sceneSlugOf(sc))
	annotateDownloaded(items)
	return result
}
