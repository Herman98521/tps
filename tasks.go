package main

import (
	"fmt"
	"net/http"
	"strings"
)

// Header task indicator (user 2027-01-02 23:51): background
// task progress lives in the empty header space beside the
// logo as two weakened small-text lines — task name, then
// progress — display only, not clickable. It replaces the
// bottom initial-database strip removed the same night for
// taking space. One aggregated endpoint so the header polls
// once instead of once per task type.
type headerTask struct {
	Name    string  `json:"name"`
	Detail  string  `json:"detail"`
	Percent float64 `json:"percent"` // -1 = no reliable total
}

func taskPercent(done, total int64) float64 {
	if total <= 0 {
		return -1
	}
	p := float64(done) * 100 / float64(total)
	if p < 0 {
		p = 0
	}
	if p > 100 {
		p = 100
	}
	return p
}

// fmtCount renders a scene count with thousands separators so
// the full-library total stays readable in the header line
// (user 2027-01-02 23:54: 总量几部也要显示出来).
func fmtCount(n int64) string {
	s := fmt.Sprintf("%d", n)
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

func taskPercentText(p float64) string {
	if p < 10 {
		return fmt.Sprintf("%.1f%%", p)
	}
	return fmt.Sprintf("%.0f%%", p)
}

// initialDBHeaderTask shows until the index is complete (the
// old bottom strip's contract, moved to the header), and also
// while an export runs on a complete index.
func initialDBHeaderTask(job initialDBJob, count int64, ready bool) *headerTask {
	if ready && !job.Running {
		return nil
	}
	name := "初始数据库"
	switch job.Kind {
	case "crawl":
		name = "初始数据库全量拉取"
	case "import":
		name = "拉取初始数据库"
	case "export":
		name = "导出初始数据库"
	}
	if job.Kind == "export" && job.Running {
		p := taskPercent(job.Done, job.Total)
		detail := fmt.Sprintf("已打包 %d / %d", job.Done, job.Total)
		if p >= 0 {
			detail += " · " + taskPercentText(p)
		}
		return &headerTask{Name: name, Detail: detail, Percent: p}
	}
	total := job.Total
	if total <= 0 {
		total = 8441327
	}
	p := taskPercent(count, total)
	if ready {
		p = 100
	}
	detail := fmt.Sprintf("%s / %s 部 · %s", fmtCount(count), fmtCount(total), taskPercentText(p))
	if job.Running && strings.TrimSpace(job.Message) != "" {
		// The job message repeats the stored count the detail
		// line already leads with; drop that tail so the
		// segment being pulled survives the narrow header.
		msg := strings.TrimSpace(job.Message)
		if i := strings.Index(msg, "，已入库"); i >= 0 {
			msg = msg[:i]
		}
		// "正在拉 2000-12-08 到 2002-07-02" is too long for
		// the narrow header and got cut off under the menu
		// button; keep only the segment start.
		if strings.HasPrefix(msg, "正在拉 ") {
			rest := strings.TrimPrefix(msg, "正在拉 ")
			if i := strings.Index(rest, " 到 "); i > 0 {
				msg = "正在拉 " + rest[:i] + "起"
			}
		}
		// "限流暂停中，约8分钟后继续" shortened so the wait
		// itself survives the narrow header.
		if strings.HasPrefix(msg, "限流暂停中，约") {
			rest := strings.TrimPrefix(msg, "限流暂停中，约")
			if i := strings.Index(rest, "后继续"); i > 0 {
				msg = "限流暂停约" + rest[:i]
			}
		}
		detail += " · " + msg
	} else if !ready {
		detail += " · 补齐中"
	}
	return &headerTask{Name: name, Detail: detail, Percent: p}
}

func batchHeaderTask(st batchSearchStatus) *headerTask {
	if !st.Running {
		return nil
	}
	p := taskPercent(int64(st.Processed), int64(st.Total))
	detail := fmt.Sprintf("%d / %d 部", st.Processed, st.Total)
	if p >= 0 {
		detail += " · " + taskPercentText(p)
	}
	detail += fmt.Sprintf(" · 还剩 %d 部", st.Pending)
	return &headerTask{Name: "后台搜索", Detail: detail, Percent: p}
}

func crawlHeaderTask(p crawlProgress) *headerTask {
	if !p.Running {
		return nil
	}
	pct := taskPercent(int64(p.Processed), int64(p.TotalScenes))
	detail := fmt.Sprintf("已处理 %s 部", fmtCount(int64(p.Processed)))
	if p.TotalScenes > 0 {
		detail = fmt.Sprintf("已处理 %s / %s 部", fmtCount(int64(p.Processed)), fmtCount(int64(p.TotalScenes)))
	}
	if pct >= 0 {
		detail += " · " + taskPercentText(pct)
	}
	where := p.Partition
	if where == "" {
		where = p.CursorDate
	}
	if where != "" {
		detail += " · 正在爬 " + where
	}
	return &headerTask{Name: "自动获取资源", Detail: detail, Percent: pct}
}

func sweepHeaderTask(running bool, done, total int) *headerTask {
	if !running {
		return nil
	}
	p := taskPercent(int64(done), int64(total))
	detail := fmt.Sprintf("%d / %d 组", done, total)
	if p >= 0 {
		detail += " · " + taskPercentText(p)
	}
	return &headerTask{Name: "全量转投", Detail: detail, Percent: p}
}

func rssHeaderTask(feeds, done, total int) *headerTask {
	if feeds <= 0 {
		return nil
	}
	p := taskPercent(int64(done), int64(total))
	detail := fmt.Sprintf("%d / %d 条", done, total)
	if p >= 0 {
		detail += " · " + taskPercentText(p)
	}
	if feeds > 1 {
		detail += fmt.Sprintf(" · %d 个订阅", feeds)
	}
	return &headerTask{Name: "RSS 刷新", Detail: detail, Percent: p}
}

// embyHeaderTask: any background task shows in the header
// (user 2027-01-02 23:57: 以后有任何任务就在这里显示进度).
func embyHeaderTask(syncing bool, count int) *headerTask {
	if !syncing {
		return nil
	}
	detail := "正在同步媒体库"
	if count > 0 {
		detail += fmt.Sprintf(" · 已入库 %s 部", fmtCount(int64(count)))
	}
	return &headerTask{Name: "Emby 同步", Detail: detail, Percent: -1}
}

func headerTasks() []headerTask {
	tasks := []headerTask{}
	if t := initialDBHeaderTask(initialDBJobState(), initialDBCount(), initialDBReady()); t != nil {
		tasks = append(tasks, *t)
	}
	if t := batchHeaderTask(batchSearchLatestStatus()); t != nil {
		tasks = append(tasks, *t)
	}
	if t := crawlHeaderTask(crawlSnapshot()); t != nil {
		tasks = append(tasks, *t)
	}
	redirectSweepState.Lock()
	sweep := sweepHeaderTask(redirectSweepState.Running, redirectSweepState.Done, redirectSweepState.Total)
	redirectSweepState.Unlock()
	if sweep != nil {
		tasks = append(tasks, *sweep)
	}
	feeds, done, total := 0, 0, 0
	rssProgressMu.Lock()
	for _, p := range rssProgresses {
		if p != nil && p.Running {
			feeds++
			done += p.Done
			total += p.Total
		}
	}
	rssProgressMu.Unlock()
	if t := rssHeaderTask(feeds, done, total); t != nil {
		tasks = append(tasks, *t)
	}
	embyMu.Lock()
	embyCount := 0
	if embyIdx != nil {
		embyCount = embyIdx.count
	}
	emby := embyHeaderTask(embySyncing, embyCount)
	embyMu.Unlock()
	if emby != nil {
		tasks = append(tasks, *emby)
	}
	return tasks
}

func handleHeaderTasks(w http.ResponseWriter, r *http.Request) {
	sendJSON(w, 200, map[string]any{"tasks": headerTasks()})
}
