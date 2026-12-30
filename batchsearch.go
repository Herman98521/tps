package main

// Background batch resource search (2026-12-30): the scenes-page
// 「搜索选中资源」 button used to run the whole basket in the
// phone browser, one scene at a time — switching pages lost the
// progress UI and locking the screen let the OS suspend/kill the
// loop mid-batch. Now the selection is submitted to the NAS and
// searched there in the background: the queue is persisted in
// Postgres (batch_search_runs / batch_search_items), a single
// worker drains it scene by scene with the normal NAS search
// path (enabled plugins, proxy / trawl / FlareSolverr settings,
// permanent resource_cache, background unpack), and the page
// only polls progress. Page switches, locking the screen,
// closing the tab — none of it stops the batch; a NAS/container
// restart resumes from the persisted queue (a scene that was
// mid-search is re-queued). Trade-off, stated in the Wiki:
// batch search now uses the NAS network, not the phone's
// (single-scene detail search stays phone-first), because only
// the NAS can keep searching while the phone is locked.
// Scenes that already have cached resources return instantly
// without re-searching, same rule as everywhere else.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

const batchSearchDDL = `
CREATE TABLE IF NOT EXISTS batch_search_runs(id BIGSERIAL PRIMARY KEY, created BIGINT NOT NULL DEFAULT 0, finished BIGINT NOT NULL DEFAULT 0, status TEXT NOT NULL DEFAULT 'running', total INT NOT NULL DEFAULT 0, message TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS batch_search_items(id BIGSERIAL PRIMARY KEY, run_id BIGINT NOT NULL, scene_key TEXT NOT NULL DEFAULT '', scene JSONB NOT NULL DEFAULT '{}', status TEXT NOT NULL DEFAULT 'pending', resources INT NOT NULL DEFAULT 0, cached BOOLEAN NOT NULL DEFAULT FALSE, message TEXT NOT NULL DEFAULT '', created BIGINT NOT NULL DEFAULT 0, updated BIGINT NOT NULL DEFAULT 0, UNIQUE(run_id,scene_key));
CREATE INDEX IF NOT EXISTS batch_search_items_status_idx ON batch_search_items(status,id);`

const batchSearchMaxItems = 2000

type batchSearchStatus struct {
	RunID          int64  `json:"run_id,omitempty"`
	Running        bool   `json:"running"`
	Status         string `json:"status"` // idle | running | done | stopped
	Total          int    `json:"total"`
	Processed      int    `json:"processed"`
	Pending        int    `json:"pending"`
	FoundScenes    int    `json:"found_scenes"`
	FoundResources int    `json:"found_resources"`
	Empty          int    `json:"empty"`
	Cached         int    `json:"cached"`
	Errors         int    `json:"errors"`
	Current        string `json:"current,omitempty"`
	Created        int64  `json:"created,omitempty"`
	Finished       int64  `json:"finished,omitempty"`
	Message        string `json:"message,omitempty"`
	// Submit-only fields.
	Queued  int `json:"queued,omitempty"`
	Skipped int `json:"skipped,omitempty"` // already queued/running
}

// batchSceneKey is the dedupe identity for a queued scene.
func batchSceneKey(sc Scene) string {
	if sc.Slug != "" {
		return "slug:" + sc.Slug
	}
	if sc.ID != "" {
		return "id:" + sc.ID
	}
	return ""
}

// dedupeBatchScenes drops invalid scenes (no slug/id) and
// repeats within one submission, keeping first-seen order.
func dedupeBatchScenes(in []Scene) []Scene {
	seen := map[string]bool{}
	out := []Scene{}
	for _, sc := range in {
		k := batchSceneKey(sc)
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		if sc.Source == "" {
			sc.Source = "tpdb"
		}
		ensureSlices(&sc)
		out = append(out, sc)
	}
	return out
}

// classifyBatchResult maps one scene's search result onto the
// item status + message recorded in the queue (same口径 as
// auto-crawl: mismatch-only is not found, cached-with-resources
// is its own bucket, errors only when nothing usable came back).
func classifyBatchResult(res resourceResult) (status string, usable int, cached bool, message string) {
	usable = usableResourceCount(res.Items)
	cached = res.Cached
	switch {
	case usable > 0 && res.Cached:
		return "cached", usable, true, "已有缓存资源，直接显示"
	case usable > 0:
		return "found", usable, false, ""
	case len(res.Items) > 0:
		return "empty", 0, cached, "只找到与本片不匹配的资源，已红色标记列出"
	case len(res.Errors) > 0:
		return "error", 0, cached, strings.Join(firstN(res.Errors, 2), "；")
	default:
		return "empty", 0, cached, strings.Join(firstN(res.Notes, 1), "；")
	}
}

// ---------- worker ----------

var (
	batchSearchMu      sync.Mutex
	batchSearchRunning bool
	batchSearchWake    = make(chan struct{}, 1)
)

// ensureBatchSearchWorker starts the single background worker if
// it is not already running, and nudges it to check the queue.
// Safe to call on every submit / status poll / startup.
func ensureBatchSearchWorker() {
	batchSearchMu.Lock()
	if !batchSearchRunning {
		batchSearchRunning = true
		go batchSearchWorker()
	}
	batchSearchMu.Unlock()
	select {
	case batchSearchWake <- struct{}{}:
	default:
	}
}

// startBatchSearchWorker is the startup hook: scenes left
// mid-search by a restart go back to pending, then the worker
// resumes draining whatever is queued.
func startBatchSearchWorker() {
	if pool != nil {
		_, _ = pool.Exec(context.Background(),
			`UPDATE batch_search_items SET status='pending',updated=$1 WHERE status='running'`,
			time.Now().Unix())
	}
	ensureBatchSearchWorker()
}

func batchSearchWorker() {
	for {
		worked := batchSearchDrainOnce()
		if worked {
			continue
		}
		// Queue empty: park until the next submit wakes us
		// (periodic re-check as a safety net).
		select {
		case <-batchSearchWake:
		case <-time.After(30 * time.Second):
		}
	}
}

// batchSearchDrainOnce claims and searches one pending scene.
// Returns false when the queue is empty (or no DB).
func batchSearchDrainOnce() bool {
	if pool == nil {
		return false
	}
	var itemID, runID int64
	var sceneJSON []byte
	err := pool.QueryRow(context.Background(), `
UPDATE batch_search_items SET status='running',updated=$1
WHERE id=(SELECT id FROM batch_search_items WHERE status='pending' ORDER BY id LIMIT 1)
RETURNING id,run_id,scene`, time.Now().Unix()).Scan(&itemID, &runID, &sceneJSON)
	if err != nil {
		return false // no pending row (or transient DB error; retry on wake/tick)
	}
	var sc Scene
	if json.Unmarshal(sceneJSON, &sc) != nil || batchSceneKey(sc) == "" {
		_, _ = pool.Exec(context.Background(), `
UPDATE batch_search_items SET status='error',message='场景数据损坏，已跳过',updated=$2 WHERE id=$1`,
			itemID, time.Now().Unix())
		finishBatchRunIfDone(runID)
		return true
	}
	ensureSlices(&sc)
	res := fetchResources(sc, false)
	status, usable, cached, message := classifyBatchResult(res)
	_, _ = pool.Exec(context.Background(), `
UPDATE batch_search_items SET status=$2,resources=$3,cached=$4,message=$5,updated=$6 WHERE id=$1`,
		itemID, status, usable, cached, truncate(message, 300), time.Now().Unix())
	logInfo("后台批量搜索 run=%d %s %s 状态=%s 资源=%d", runID, sc.Site, sc.Title, status, usable)
	finishBatchRunIfDone(runID)
	return true
}

// finishBatchRunIfDone closes a run once no pending/running
// items remain (done, or stopped when items were cancelled).
func finishBatchRunIfDone(runID int64) {
	if pool == nil || runID == 0 {
		return
	}
	var left, cancelled int
	err := pool.QueryRow(context.Background(), `
SELECT count(*) FILTER (WHERE status IN ('pending','running')),
       count(*) FILTER (WHERE status='cancelled')
FROM batch_search_items WHERE run_id=$1`, runID).Scan(&left, &cancelled)
	if err != nil || left > 0 {
		return
	}
	status := "done"
	if cancelled > 0 {
		status = "stopped"
	}
	_, _ = pool.Exec(context.Background(), `
UPDATE batch_search_runs SET status=$2,finished=$3 WHERE id=$1 AND status='running'`,
		runID, status, time.Now().Unix())
}

// ---------- submit / status / stop ----------

// submitBatchSearch queues the selection on the NAS. Scenes
// already pending/running (from an earlier submit) are skipped
// instead of duplicated; the rest form one new run behind them.
func submitBatchSearch(items []Scene) (batchSearchStatus, error) {
	scenes := dedupeBatchScenes(items)
	if len(scenes) == 0 {
		return batchSearchStatus{}, fmt.Errorf("先勾选影片（可跨页勾选、点「全选本页」选整页，或只勾几部）")
	}
	if len(scenes) > batchSearchMaxItems {
		return batchSearchStatus{}, fmt.Errorf("一次最多后台搜索 %d 部，这次选了 %d 部，请分批提交", batchSearchMaxItems, len(scenes))
	}
	if pool == nil {
		return batchSearchStatus{}, fmt.Errorf("数据库未连接，无法提交后台搜索")
	}
	// Which of these are already in the queue?
	keys := make([]string, len(scenes))
	for i, sc := range scenes {
		keys[i] = batchSceneKey(sc)
	}
	queued := map[string]bool{}
	rows, err := pool.Query(context.Background(), `
SELECT DISTINCT scene_key FROM batch_search_items
WHERE status IN ('pending','running') AND scene_key = ANY($1)`, keys)
	if err == nil {
		for rows.Next() {
			var k string
			if rows.Scan(&k) == nil {
				queued[k] = true
			}
		}
		rows.Close()
	}
	fresh := []Scene{}
	for _, sc := range scenes {
		if !queued[batchSceneKey(sc)] {
			fresh = append(fresh, sc)
		}
	}
	skipped := len(scenes) - len(fresh)
	if len(fresh) == 0 {
		st := batchSearchLatestStatus()
		st.Queued, st.Skipped = 0, skipped
		return st, nil
	}
	now := time.Now().Unix()
	var runID int64
	if err := pool.QueryRow(context.Background(), `
INSERT INTO batch_search_runs(created,status,total) VALUES($1,'running',$2) RETURNING id`,
		now, len(fresh)).Scan(&runID); err != nil {
		return batchSearchStatus{}, err
	}
	for _, sc := range fresh {
		b, _ := json.Marshal(sc)
		_, _ = pool.Exec(context.Background(), `
INSERT INTO batch_search_items(run_id,scene_key,scene,status,created,updated)
VALUES($1,$2,$3,'pending',$4,$4) ON CONFLICT(run_id,scene_key) DO NOTHING`,
			runID, batchSceneKey(sc), b, now)
	}
	logInfo("后台批量搜索已提交 run=%d 部数=%d 已在队列跳过=%d", runID, len(fresh), skipped)
	ensureBatchSearchWorker()
	st := batchSearchRunStatus(runID)
	st.Queued, st.Skipped = len(fresh), skipped
	return st, nil
}

// batchSearchRunStatus aggregates one run from its items, so
// progress can never drift from the persisted queue.
func batchSearchRunStatus(runID int64) batchSearchStatus {
	st := batchSearchStatus{Status: "idle"}
	if pool == nil || runID == 0 {
		return st
	}
	var created, finished int64
	var status, message string
	err := pool.QueryRow(context.Background(), `
SELECT created,finished,status,message FROM batch_search_runs WHERE id=$1`, runID).
		Scan(&created, &finished, &status, &message)
	if err != nil {
		return st
	}
	st.RunID, st.Created, st.Finished, st.Message = runID, created, finished, message
	rows, qerr := pool.Query(context.Background(), `
SELECT status,resources,cached,scene->>'title',scene->>'site'
FROM batch_search_items WHERE run_id=$1 ORDER BY id`, runID)
	if qerr == nil {
		for rows.Next() {
			var itemStatus, title, site string
			var resources int
			var cached bool
			if rows.Scan(&itemStatus, &resources, &cached, &title, &site) != nil {
				continue
			}
			st.Total++
			switch itemStatus {
			case "pending":
				st.Pending++
			case "running":
				st.Pending++
				st.Current = strings.TrimSpace(site + " " + title)
			case "found":
				st.Processed++
				st.FoundScenes++
				st.FoundResources += resources
			case "cached":
				st.Processed++
				st.Cached++
				st.FoundScenes++
				st.FoundResources += resources
			case "empty":
				st.Processed++
				st.Empty++
			case "error":
				st.Processed++
				st.Errors++
			case "cancelled":
				st.Processed++
			}
		}
		rows.Close()
	}
	st.Running = st.Pending > 0
	if st.Running {
		st.Status = "running"
	} else if status == "stopped" {
		st.Status = "stopped"
	} else {
		st.Status = "done"
	}
	return st
}

// batchSearchLatestStatus reports the newest run (running or
// just finished), so returning to the page — or unlocking the
// phone — shows live progress or the final summary.
func batchSearchLatestStatus() batchSearchStatus {
	if pool == nil {
		return batchSearchStatus{Status: "idle"}
	}
	var runID int64
	err := pool.QueryRow(context.Background(),
		`SELECT id FROM batch_search_runs ORDER BY id DESC LIMIT 1`).Scan(&runID)
	if err != nil {
		return batchSearchStatus{Status: "idle"}
	}
	st := batchSearchRunStatus(runID)
	if st.Running {
		ensureBatchSearchWorker() // safety net: never leave a queue unworked
	}
	return st
}

// stopBatchSearch cancels everything still pending (the scene
// currently searching finishes, nothing new starts). Only an
// explicit tap does this — page switches and lock screen don't.
func stopBatchSearch() batchSearchStatus {
	if pool == nil {
		return batchSearchStatus{Status: "idle"}
	}
	_, _ = pool.Exec(context.Background(), `
UPDATE batch_search_items SET status='cancelled',message='已手动停止',updated=$1
WHERE status='pending'`, time.Now().Unix())
	rows, err := pool.Query(context.Background(),
		`SELECT DISTINCT run_id FROM batch_search_items WHERE status='cancelled'`)
	if err == nil {
		var runIDs []int64
		for rows.Next() {
			var id int64
			if rows.Scan(&id) == nil {
				runIDs = append(runIDs, id)
			}
		}
		rows.Close()
		for _, id := range runIDs {
			finishBatchRunIfDone(id)
		}
	}
	logInfo("后台批量搜索已手动停止（正在搜的这一部搜完后停）")
	return batchSearchLatestStatus()
}

func handleBatchSearch(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == "POST" && r.URL.Path == "/api/resources/batch-search":
		var d struct {
			Items []Scene `json:"items"`
		}
		if err := decodeBodyJSON(r, &d, 16<<20); err != nil {
			sendErr(w, err)
			return
		}
		st, err := submitBatchSearch(d.Items)
		if err != nil {
			sendErr(w, err)
			return
		}
		sendJSON(w, 200, st)
	case r.Method == "POST" && r.URL.Path == "/api/resources/batch-search/stop":
		sendJSON(w, 200, stopBatchSearch())
	case r.Method == "GET" && r.URL.Path == "/api/resources/batch-search":
		sendJSON(w, 200, batchSearchLatestStatus())
	default:
		sendErr(w, fmt.Errorf("不支持的请求"))
	}
}
