package main

// RSS subscriptions + Telegram notifications.
//
// RSS: multiple feeds (name / URL / enabled / 5-field cron). A
// refresh (manual single/all, or cron) reads every item link,
// enters the resource page, extracts magnets, matches them to a
// TPDB scene with the same strong-combination rules as plugin
// search (verifyMatch), and stores matched magnets into the
// scene's resource cache labelled "RSS · <feed name>" via the
// external-import alias rows, so they show on the scene detail
// page merged with searched/uploaded resources. Magnets dedupe
// by hash (rss_magnets); unmatched items keep a record with the
// reason and their magnets, and a manual refresh retries them.
//
// Notifications: one Telegram bot (token stored in settings on
// the NAS, never echoed, never logged), chat id, optional topic
// id, success/failure switches and editable templates with
// variables. Out of the box both templates have defaults;
// 恢复默认 returns to them. Each feed has its own 启用通知
// switch (default on); when on, every finished refresh sends a
// summary even if nothing new was collected or all items were
// unmatched (no per-item spam).

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const rssDDL = `
CREATE TABLE IF NOT EXISTS rss_feeds(id BIGSERIAL PRIMARY KEY, name TEXT NOT NULL DEFAULT '', url TEXT NOT NULL, enabled BOOLEAN NOT NULL DEFAULT TRUE, notify BOOLEAN NOT NULL DEFAULT TRUE, cron TEXT NOT NULL DEFAULT '0 */6 * * *', last_run BIGINT NOT NULL DEFAULT 0, last_result TEXT NOT NULL DEFAULT '', created BIGINT NOT NULL DEFAULT 0, updated BIGINT NOT NULL DEFAULT 0);
CREATE TABLE IF NOT EXISTS rss_items(id BIGSERIAL PRIMARY KEY, feed_id BIGINT NOT NULL, guid TEXT NOT NULL, link TEXT NOT NULL DEFAULT '', title TEXT NOT NULL DEFAULT '', pub_date TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'pending', reason TEXT NOT NULL DEFAULT '', scene_slug TEXT NOT NULL DEFAULT '', scene_title TEXT NOT NULL DEFAULT '', scene_site TEXT NOT NULL DEFAULT '', scene_date TEXT NOT NULL DEFAULT '', magnet_count INT NOT NULL DEFAULT 0, new_count INT NOT NULL DEFAULT 0, magnets JSONB NOT NULL DEFAULT '[]'::jsonb, first_seen BIGINT NOT NULL DEFAULT 0, last_seen BIGINT NOT NULL DEFAULT 0, processed_at BIGINT NOT NULL DEFAULT 0, UNIQUE(feed_id, guid));
ALTER TABLE rss_feeds ADD COLUMN IF NOT EXISTS notify BOOLEAN NOT NULL DEFAULT TRUE;
CREATE TABLE IF NOT EXISTS rss_magnets(hash TEXT NOT NULL, scene_slug TEXT NOT NULL DEFAULT '', feed_id BIGINT NOT NULL DEFAULT 0, first_seen BIGINT NOT NULL DEFAULT 0, PRIMARY KEY(hash, scene_slug));
`

const defaultRSSFeedCron = "0 */6 * * *"

// ---------- default notification templates (out of the box) ----------

const defaultNotifySuccessTemplate = `✅ <b>RSS 收录成功</b> · {{feed_name}}
🆕 新收录 {{new_scenes}} 部 · {{new_magnets}} 条磁力
📥 本批共 {{total}} 条：匹配 {{matched}} · 未匹配 {{unmatched}} · 失败 {{failed}} · 已收录跳过 {{skipped}}
{{items}}
🕐 {{time}}`

const defaultNotifyRedirectTemplate = `{{scene_link}}{{performers_block}}
✅ <b>转投成功</b>{{origin_link}}
共转投 {{count}} 条磁力链接，下面是最优一条
{{magnets}}`

// old defaults, migrated on load so the new icon/summary/link lines show
const oldDefaultNotifyRedirectTemplate = "{{scene_label}}\n转投成功\n{{magnets}}"
const oldDefaultNotifyRedirectTemplate2 = "{{scene_label}}\n✅ <b>转投成功</b>\n📥 共转投 {{count}} 条磁力链接，下面是最优一条\n{{magnets}}"
const oldDefaultNotifyRedirectTemplate3 = "{{scene_link}}\n✅ <b>转投成功</b>\n📥 共转投 {{count}} 条磁力链接，下面是最优一条\n{{magnets}}"
const oldDefaultNotifyRedirectTemplate4 = "{{scene_link}}\n✅ <b>转投成功</b>\n共转投 {{count}} 条磁力链接，下面是最优一条\n{{magnets}}"
const oldDefaultNotifyRedirectTemplate5 = "{{scene_link}}\n✅ <b>转投成功</b>{{origin_link}}\n共转投 {{count}} 条磁力链接，下面是最优一条\n{{magnets}}"

const defaultNotifyFailureTemplate = `⚠️ <b>RSS 收录失败</b> · {{feed_name}}
❌ 失败 {{failed}} 条 · 未匹配 {{unmatched}} 条（共 {{total}} 条）
{{items}}
原因：{{reason}}
🕐 {{time}}`

var notifyVariables = []struct {
	Name string `json:"name"`
	Desc string `json:"desc"`
}{
	{"feed_name", "RSS 名称"},
	{"total", "本批条数"},
	{"new_scenes", "新收录部数"},
	{"new_magnets", "新收录磁力条数"},
	{"matched", "匹配条数"},
	{"unmatched", "未匹配条数"},
	{"failed", "失败条数"},
	{"skipped", "已收录跳过条数"},
	{"items", "逐条明细（片商 日期《片名》· 新增 N 条）"},
	{"reason", "失败原因汇总"},
	{"time", "通知时间"},
	{"title", "片名（测试/单条时）"},
	{"site", "片商"},
	{"date", "日期"},
	{"performers", "演员"},
	{"scene_url", "场景链接"},
	{"scene_label", "转投场景（片商.日期 片名，如 Blacked.25.08.01 片名）"},
	{"scene_link", "转投场景标题带链接（点开跳 TPS 场景详情页）"},
	{"performers_block", "演员块（标题下，每行性别图标+演员名链接跳演员详情页；同一块里最多先露 2 位，其余折叠、展开看全部）"},
	{"origin_link", "原场景链接（转投成功后显示，点开跳原来不匹配的场景详情页）"},
	{"origin_label", "原场景（片商.日期 片名）"},
	{"origin_url", "原场景链接地址"},
	{"magnets", "转投最优一条磁力（🧲名称+代码块链接可点按复制）"},
	{"count", "转投磁力条数"},
	{"source", "转投来源"},
}

// ---------- RSS feed / item types ----------

type rssFeed struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	URL        string `json:"url"`
	Enabled    bool   `json:"enabled"`
	Notify     bool   `json:"notify"`
	Cron       string `json:"cron"`
	LastRun    int64  `json:"last_run"`
	LastResult string `json:"last_result"`
	NextRun    string `json:"next_run"`
}

type rssItemRecord struct {
	ID          int64  `json:"id"`
	FeedID      int64  `json:"feed_id"`
	FeedName    string `json:"feed_name"`
	Title       string `json:"title"`
	Link        string `json:"link"`
	Status      string `json:"status"` // matched | unmatched | failed
	Reason      string `json:"reason"`
	SceneSlug   string `json:"scene_slug"`
	SceneTitle  string `json:"scene_title"`
	SceneSite   string `json:"scene_site"`
	SceneDate   string `json:"scene_date"`
	MagnetCount int    `json:"magnet_count"`
	NewCount    int    `json:"new_count"`
	ProcessedAt int64  `json:"processed_at"`
}

type rssProgress struct {
	Running   bool   `json:"running"`
	Total     int    `json:"total"`
	Done      int    `json:"done"`
	NewScenes int    `json:"new_scenes"`
	NewMagnet int    `json:"new_magnets"`
	Matched   int    `json:"matched"`
	Unmatched int    `json:"unmatched"`
	Failed    int    `json:"failed"`
	Skipped   int    `json:"skipped"`
	Message   string `json:"message"`
	StartedAt int64  `json:"started_at"`
}

var (
	rssProgressMu sync.Mutex
	rssProgresses = map[int64]*rssProgress{}
)

func rssProgressOf(feedID int64) rssProgress {
	rssProgressMu.Lock()
	defer rssProgressMu.Unlock()
	if p := rssProgresses[feedID]; p != nil {
		return *p
	}
	return rssProgress{}
}

func rssSetProgress(feedID int64, fn func(*rssProgress)) {
	rssProgressMu.Lock()
	defer rssProgressMu.Unlock()
	p := rssProgresses[feedID]
	if p == nil {
		p = &rssProgress{}
		rssProgresses[feedID] = p
	}
	fn(p)
}

// ---------- feed storage ----------

func listRSSFeeds() []rssFeed {
	feeds := []rssFeed{}
	if pool == nil {
		return feeds
	}
	rows, err := pool.Query(context.Background(),
		`SELECT id,name,url,enabled,notify,cron,last_run,last_result FROM rss_feeds ORDER BY id`)
	if err != nil {
		return feeds
	}
	defer rows.Close()
	for rows.Next() {
		var f rssFeed
		if rows.Scan(&f.ID, &f.Name, &f.URL, &f.Enabled, &f.Notify, &f.Cron, &f.LastRun, &f.LastResult) == nil {
			if f.Enabled {
				if slot, ok := nextCronSlot(f.Cron, time.Now()); ok {
					f.NextRun = slot.Format("2006-01-02 15:04")
				}
			}
			feeds = append(feeds, f)
		}
	}
	return feeds
}

func getRSSFeed(id int64) (rssFeed, bool) {
	for _, f := range listRSSFeeds() {
		if f.ID == id {
			return f, true
		}
	}
	return rssFeed{}, false
}

func saveRSSFeed(f rssFeed) (rssFeed, error) {
	f.Name = strings.TrimSpace(f.Name)
	f.URL = strings.TrimSpace(f.URL)
	if f.URL == "" {
		return f, fmt.Errorf("RSS 链接不能为空")
	}
	u, err := url.Parse(f.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return f, fmt.Errorf("RSS 链接应为 http/https 地址")
	}
	if f.Name == "" {
		f.Name = u.Host
	}
	f.Cron = strings.Join(strings.Fields(f.Cron), " ")
	if f.Cron == "" {
		f.Cron = defaultRSSFeedCron
	}
	if _, err := parseCron(f.Cron); err != nil {
		return f, err
	}
	now := time.Now().Unix()
	if f.ID > 0 {
		tag, err := pool.Exec(context.Background(),
			`UPDATE rss_feeds SET name=$1,url=$2,enabled=$3,notify=$4,cron=$5,updated=$6 WHERE id=$7`,
			f.Name, f.URL, f.Enabled, f.Notify, f.Cron, now, f.ID)
		if err != nil {
			return f, err
		}
		if tag.RowsAffected() == 0 {
			return f, fmt.Errorf("RSS 不存在（可能已被删除）")
		}
	} else {
		err := pool.QueryRow(context.Background(),
			`INSERT INTO rss_feeds(name,url,enabled,notify,cron,created,updated) VALUES($1,$2,$3,$4,$5,$6,$6) RETURNING id`,
			f.Name, f.URL, f.Enabled, f.Notify, f.Cron, now).Scan(&f.ID)
		if err != nil {
			return f, err
		}
	}
	saved, _ := getRSSFeed(f.ID)
	return saved, nil
}

func recentRSSItems(limit int) []rssItemRecord {
	items := []rssItemRecord{}
	if pool == nil {
		return items
	}
	rows, err := pool.Query(context.Background(), `
SELECT i.id,i.feed_id,coalesce(f.name,''),i.title,i.link,i.status,i.reason,
       i.scene_slug,i.scene_title,i.scene_site,i.scene_date,
       i.magnet_count,i.new_count,i.processed_at
FROM rss_items i LEFT JOIN rss_feeds f ON f.id=i.feed_id
ORDER BY i.processed_at DESC, i.id DESC LIMIT $1`, limit)
	if err != nil {
		return items
	}
	defer rows.Close()
	for rows.Next() {
		var it rssItemRecord
		if rows.Scan(&it.ID, &it.FeedID, &it.FeedName, &it.Title, &it.Link,
			&it.Status, &it.Reason, &it.SceneSlug, &it.SceneTitle, &it.SceneSite,
			&it.SceneDate, &it.MagnetCount, &it.NewCount, &it.ProcessedAt) == nil {
			items = append(items, it)
		}
	}
	return items
}

// ---------- RSS parsing (RSS 2.0 / Atom / RDF) ----------

type rssEntry struct {
	Title       string
	Link        string
	GUID        string
	Description string
	Content     string
	PubDate     string
	Enclosures  []string
}

type xmlText struct {
	Text string `xml:",chardata"`
}

func parseRSSFeed(raw string) ([]rssEntry, error) {
	// Generic walk: collect <item>/<entry> blocks, then pull the
	// fields we need out of each block. Namespace prefixes vary
	// wildly between generators; a tolerant scan beats strict
	// struct decoding here.
	dec := xml.NewDecoder(strings.NewReader(raw))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	entries := []rssEntry{}
	var cur *rssEntry
	var field string
	var buf strings.Builder
	flushField := func() {
		if cur == nil || field == "" {
			return
		}
		v := strings.TrimSpace(buf.String())
		switch field {
		case "title":
			if cur.Title == "" {
				cur.Title = stripTags(v)
			}
		case "link":
			if cur.Link == "" && strings.HasPrefix(v, "http") {
				cur.Link = v
			}
		case "guid", "id":
			if cur.GUID == "" {
				cur.GUID = v
			}
		case "description", "summary":
			cur.Description += v
		case "encoded", "content":
			cur.Content += v
		case "pubdate", "published", "updated", "date":
			if cur.PubDate == "" {
				cur.PubDate = v
			}
		}
		buf.Reset()
		field = ""
	}
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			if len(entries) == 0 && cur == nil {
				return nil, fmt.Errorf("RSS 内容无法解析：%v", err)
			}
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := strings.ToLower(t.Name.Local)
			if name == "item" || name == "entry" {
				cur = &rssEntry{}
				continue
			}
			if cur == nil {
				continue
			}
			if name == "enclosure" || name == "link" {
				for _, a := range t.Attr {
					if strings.ToLower(a.Name.Local) == "href" && strings.HasPrefix(a.Value, "http") {
						rel := ""
						for _, b := range t.Attr {
							if strings.ToLower(b.Name.Local) == "rel" {
								rel = b.Value
							}
						}
						if name == "enclosure" || rel == "" || rel == "alternate" {
							if cur.Link == "" && name == "link" {
								cur.Link = a.Value
							} else {
								cur.Enclosures = append(cur.Enclosures, a.Value)
							}
						}
					}
					if name == "enclosure" && strings.ToLower(a.Name.Local) == "url" {
						cur.Enclosures = append(cur.Enclosures, a.Value)
					}
				}
			}
			field = name
			buf.Reset()
		case xml.CharData:
			if cur != nil && field != "" {
				buf.Write([]byte(t))
			}
		case xml.EndElement:
			name := strings.ToLower(t.Name.Local)
			if (name == "item" || name == "entry") && cur != nil {
				flushField()
				if cur.GUID == "" {
					cur.GUID = cur.Link + "|" + cur.Title
				}
				entries = append(entries, *cur)
				cur = nil
				field = ""
				continue
			}
			if cur != nil && name == field {
				flushField()
			}
		}
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("RSS 里没有条目（链接可能不是 RSS，或需要登录/被拦截）")
	}
	return entries, nil
}

// ---------- identity guessing from an RSS item ----------

type rssIdentity struct {
	Code       string
	Title      string
	Site       string
	Date       string // YYYY-MM-DD
	Performers []string
}

var (
	// Western scene code, dot- or space-separated alike:
	// "Slayed.25.04.29.…", "Slayed 25 04 29 …" and mixed
	// separators all carry site + YY MM DD (user, 2027-01-02:
	// the space form parsed as neither site nor date, so no
	// structured candidate query ever ran for it).
	rssWesternRe = regexp.MustCompile(`(?i)^\s*\[?([A-Za-z][A-Za-z0-9&' .-]{1,40}?)[\]. ]+(\d{2})[.\-_ ](\d{2})[.\-_ ](\d{2})\b[ ._-]*(.*)$`)
	rssDateRe    = regexp.MustCompile(`\b(20\d{2})[-./ ](\d{1,2})[-./ ](\d{1,2})\b`)
	// European bracket date: "EvilAngel - Lucy Lotus, Vince
	// Karter (21.11.2025)" is DD.MM.YYYY at the end.
	rssEuroDateRe = regexp.MustCompile(`\((\d{1,2})\.(\d{1,2})\.(\d{2}|20\d{2})\)`)
	rssBracketRe  = regexp.MustCompile(`^\s*\[([^\]]{2,40})\]\s*(.+)$`)
	rssDashRe     = regexp.MustCompile(`^\s*([A-Za-z][A-Za-z0-9&' .-]{1,40}?)\s+-\s+(.+)$`)
)

// guessRSSIdentity extracts site/date/title/code from an item or
// resource name like "BrazzersExxtra.21.02.01 Some Title 1080p" or
// "[Vixen] 2027-01-01 Some Title". It only guesses search terms;
// the final match verdict is verifyMatch against a real scene.
func guessRSSIdentity(name string) rssIdentity {
	var id rssIdentity
	s := strings.TrimSpace(html.UnescapeString(name))
	if m := jpCodeRe.FindStringSubmatch(s); m != nil {
		if a := strings.ToLower(m[1]); a != "mp4" && a != "xxx" && a != "hd" && a != "4k" {
			id.Code = strings.ToUpper(m[1]) + "-" + m[2]
		}
	}
	if m := rssWesternRe.FindStringSubmatch(s); m != nil &&
		atoi2(m[3]) >= 1 && atoi2(m[3]) <= 12 && atoi2(m[4]) >= 1 && atoi2(m[4]) <= 31 {
		id.Site = strings.TrimSpace(m[1])
		id.Date = "20" + m[2] + "-" + m[3] + "-" + m[4]
		id.Title = cleanRSSTitle(m[5])
		// "Slayed 25 …" is site + year, not a JP code SLAYED-25.
		id.Code = ""
		return id
	}
	if m := rssEuroDateRe.FindStringSubmatch(s); m != nil &&
		atoi2(m[2]) >= 1 && atoi2(m[2]) <= 12 && atoi2(m[1]) >= 1 && atoi2(m[1]) <= 31 {
		y := m[3]
		if len(y) == 2 {
			y = "20" + y
		}
		id.Date = y + "-" + pad2(m[2]) + "-" + pad2(m[1])
		s = rssEuroDateRe.ReplaceAllString(s, " ")
	} else if m := rssDateRe.FindStringSubmatch(s); m != nil {
		id.Date = m[1] + "-" + pad2(m[2]) + "-" + pad2(m[3])
	}
	rest := s
	if m := rssBracketRe.FindStringSubmatch(rest); m != nil {
		id.Site = strings.TrimSpace(m[1])
		rest = m[2]
	} else if m := rssDashRe.FindStringSubmatch(rest); m != nil &&
		(id.Date != "" || len(strings.Fields(m[1])) <= 3) {
		// "Blacked - Emiri Momota, Dolly Orchid - Besties Take
		// Turns Cumming On His BBC": no date, but the short
		// segment before the first dash is the site and the
		// rest is performers + title. Candidate search reads
		// the performer segment off it; verifyMatch still has
		// the final say, so a wrong site guess only costs a
		// query.
		id.Site = strings.TrimSpace(m[1])
		rest = m[2]
	}
	id.Title = cleanRSSTitle(rssDateRe.ReplaceAllString(rest, " "))
	return id
}

var rssQualityRe = regexp.MustCompile(`(?i)\b(2160p?|1080p?|720p?|480p?|4k|uhd|fhd|hd|sd|x264|x265|h\.?264|h\.?265|hevc|avc|mp4|mkv|web-?dl|webrip|bluray|xxx|中字|字幕|无码|有码)\b`)

// Release-group tags glued to the end of scene names (pornrips
// names end in PRT). They are not part of the title or the
// performer name, and leaving them in poisons title searches.
var rssReleaseTags = map[string]bool{
	"prt": true, "rarbg": true, "yts": true, "yify": true,
	"galaxyrg": true, "tgx": true, "ettv": true, "fgt": true,
	"cmrg": true, "ntg": true, "qxr": true, "evo": true,
	"psa": true, "pornrips": true, "xpost": true, "vxt": true,
	"nbq": true, "ktr": true,
}

func cleanRSSTitle(s string) string {
	s = rssQualityRe.ReplaceAllString(s, " ")
	s = strings.NewReplacer(".", " ", "_", " ", "[", " ", "]", " ", "(", " ", ")", " ").Replace(s)
	s = spaceRe.ReplaceAllString(s, " ")
	words := strings.Fields(strings.Trim(s, " -|·"))
	for len(words) > 1 && (rssReleaseTags[strings.ToLower(strings.Trim(words[len(words)-1], "-–"))] ||
		words[len(words)-1] == "-" || words[len(words)-1] == "–") {
		words = words[:len(words)-1]
	}
	return strings.Join(words, " ")
}

// ---------- structured candidate search ----------
//
// pornrips-style names are "Site.YY.MM.DD.Performer[.Title]":
// there is often no real title at all. Searching TPDB with the
// plain string "Site YY.MM.DD" or with the performer name as a
// title returns nothing useful, so candidates are searched
// structurally instead: resolve the site name to a TPDB site
// and filter that exact date, resolve the performer segment to
// a TPDB performer and filter by performer, and only then fall
// back to title / plain keyword searches.

var rssEntityCache sync.Map // kind|normkey -> IndexItem (ID 0 = unresolved)

// In-flight entity resolutions, shared between sweep workers:
// 10 groups naming the same studio at once used to each query
// TPDB before the first result landed in rssEntityCache.
var rssEntityCalls = struct {
	sync.Mutex
	m map[string]chan struct{}
}{m: map[string]chan struct{}{}}

// rssCamelSplit turns a glued site name into spaced words:
// GirlsOutWest -> Girls Out West, LegalPorno -> Legal Porno.
func rssCamelSplit(s string) string {
	var b strings.Builder
	runes := []rune(s)
	for i, r := range runes {
		if i > 0 && r >= 'A' && r <= 'Z' {
			prev := runes[i-1]
			nextLower := i+1 < len(runes) && runes[i+1] >= 'a' && runes[i+1] <= 'z'
			if (prev >= 'a' && prev <= 'z') || (prev >= '0' && prev <= '9') ||
				(prev >= 'A' && prev <= 'Z' && nextLower) {
				b.WriteRune(' ')
			}
		}
		b.WriteRune(r)
	}
	return b.String()
}

// rssResolveEntity resolves a guessed site/performer name to a
// TPDB entity by exact normalized-name match (separator/case
// insensitive, site short_name counts too). Results, including
// misses, are cached for the process lifetime: a feed repeats
// the same sites constantly. A search error is not cached.
func rssResolveEntity(kind, name string) (IndexItem, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return IndexItem{}, false
	}
	cacheKey := kind + "|" + normKey(name)
	for {
		if v, ok := rssEntityCache.Load(cacheKey); ok {
			it := v.(IndexItem)
			return it, it.ID != 0
		}
		rssEntityCalls.Lock()
		if wait, busy := rssEntityCalls.m[cacheKey]; busy {
			rssEntityCalls.Unlock()
			<-wait
			continue
		}
		done := make(chan struct{})
		rssEntityCalls.m[cacheKey] = done
		rssEntityCalls.Unlock()
		defer func() {
			rssEntityCalls.Lock()
			delete(rssEntityCalls.m, cacheKey)
			rssEntityCalls.Unlock()
			close(done)
		}()
		break
	}
	variants := []string{name}
	if split := rssCamelSplit(name); split != name {
		variants = append(variants, split)
	}
	var found IndexItem
	hadErr := false
	for _, q := range variants {
		items, err := tpdbIndexSearch(kind, q)
		if err != nil {
			hadErr = true
			continue
		}
		for _, it := range items {
			if it.ID == 0 {
				continue
			}
			if normKey(it.Name) == normKey(name) ||
				(kind == "site" && it.Sub != "" && normKey(it.Sub) == normKey(name)) {
				found = it
				break
			}
		}
		if found.ID != 0 {
			break
		}
	}
	if !hadErr || found.ID != 0 {
		rssEntityCache.Store(cacheKey, found)
	}
	return found, found.ID != 0
}

// rssPerformerSegment tries to read the start of a cleaned
// remainder as performer name(s): "Eden Creed" (rest ""),
// "Lula Stocch And Leya Desantis A Horny Christmas Surprise"
// (two performers, rest is the real title), or a whole cast
// list "Maitland Ward, Phoenix Marie, Brandi Love, Christy
// Canyon, Serenity Cox" (rest ""). Only exact TPDB performer
// matches count, so a plain title is left alone. The list
// continues only across a comma or And/& joiner, so title
// words after the cast are never eaten as performers.
var rssVariantCache sync.Map // normkey -> IndexItem (ID 0 = no unique variant)

// rssResolvePerformerVariant resolves a two-token name that is
// a variant of exactly one TPDB performer: Charlie Phoenix ->
// Charli Phoenix, Ellie Tay -> Ellie Taylor, Kate Vixen ->
// Kate. Ambiguous variant sets resolve to nothing.
func rssResolvePerformerVariant(name string) (IndexItem, bool) {
	key := normKey(name)
	if v, ok := rssVariantCache.Load(key); ok {
		it := v.(IndexItem)
		return it, it.ID != 0
	}
	items, err := tpdbIndexSearch("performer", name)
	if err != nil {
		return IndexItem{}, false
	}
	found := map[int64]IndexItem{}
	for _, it := range items {
		if it.ID != 0 && performerNameMatches(name, it.Name) {
			found[it.ID] = it
		}
	}
	if len(found) != 1 {
		rssVariantCache.Store(key, IndexItem{})
		return IndexItem{}, false
	}
	for _, it := range found {
		rssVariantCache.Store(key, it)
		return it, true
	}
	return IndexItem{}, false
}

func rssPerformerSegment(title string) (performers []IndexItem, rest string) {
	// "Episode 478 Sakura Lin": episode number + performer,
	// no title segment (LANewGirl). Read the performer after
	// the episode number; the rest is the episode label, so
	// candidate queries get site+performer instead of a
	// whole-string title search that finds nothing
	// (user, 2027-01-02).
	if m := episodePerformerRe.FindStringSubmatchIndex(title); m != nil && m[0] == 0 {
		num := title[m[2]:m[3]]
		after := strings.TrimSpace(title[m[1]:])
		// The regex ate up to 3 name words; re-read from the
		// performer start so exact resolution decides how
		// many words are the name.
		perfStart := strings.TrimSpace(title[m[4]:])
		if perfs, _ := rssPerformerSegment(perfStart); len(perfs) > 0 {
			rest = "Episode " + num
			if after != "" {
				rest += " " + after
			}
			return perfs, rest
		}
	}
	words := strings.Fields(title)
	tryPrefix := func(ws []string) (IndexItem, int, bool) {
		for _, n := range []int{2, 3, 1} {
			if len(ws) < n {
				continue
			}
			// A lone first name followed by another word is
			// usually the first half of a two-word name
			// (Charlie Phoenix, Ellie Tay, Megan Longoria):
			// eating only "Charlie" then gates the real
			// scene out. Mononyms count only at the end or
			// before a joiner/dash.
			if n == 1 && len(ws) > 1 && !strings.HasSuffix(ws[0], ",") &&
				!strings.EqualFold(ws[1], "and") && ws[1] != "&" && ws[1] != "-" {
				continue
			}
			name := strings.Join(ws[:n], " ")
			if it, ok := rssResolveEntity("performer", name); ok {
				return it, n, true
			}
			if n == 2 {
				if it, ok := rssResolvePerformerVariant(name); ok {
					return it, n, true
				}
			}
		}
		// Extra middle name: "Silvia Sylvia Saige" is Silvia
		// Saige — first+last resolves, consume all three.
		if len(ws) >= 3 {
			if it, ok := rssResolveEntity("performer", ws[0]+" "+ws[2]); ok {
				return it, 3, true
			}
		}
		return IndexItem{}, 0, false
	}
	it, n, ok := tryPrefix(words)
	if !ok {
		return nil, title
	}
	performers = append(performers, it)
	lastConsumed := words[n-1]
	words = words[n:]
	// Further performers joined by And/& or a comma, as many as
	// the name lists: "Emiri Momota, Dolly Orchid - Besties..."
	// (the dash before the title is dropped from the rest
	// below), "Maitland Ward, Phoenix Marie, Brandi Love,
	// Christy Canyon, Serenity Cox" (five, no title at all —
	// user, 2027-01-02: 片商+多演员唯一也匹配）. Reading only
	// the first two left the rest of the cast in the "title",
	// so the site+cast query never carried the full cast and
	// uniqueness could not be judged.
	for len(performers) < 8 {
		tail := words
		joined := strings.HasSuffix(lastConsumed, ",")
		if len(words) > 2 && (strings.EqualFold(words[0], "and") || words[0] == "&") {
			tail = words[1:]
			joined = true
		}
		if !joined {
			break
		}
		it2, n2, ok2 := tryPrefix(tail)
		if !ok2 {
			break
		}
		dup := false
		for _, p := range performers {
			if p.ID == it2.ID {
				dup = true
			}
		}
		if dup {
			break
		}
		performers = append(performers, it2)
		lastConsumed = tail[n2-1]
		words = tail[n2:]
	}
	for len(words) > 0 && (words[0] == "-" || words[0] == "–") {
		words = words[1:]
	}
	return performers, strings.Join(words, " ")
}

// namedPerformersAllInScene: every performer read off the
// resource name must be in the candidate scene (user,
// 2027-01-02: 多个演员的话要多个演员都匹配上). One of two
// named performers matching is a different scene that happens
// to share the other performer.
// performerNameMatches: resource names truncate and alias
// performer names — "Ellie Tay" is Ellie Taylor (last name cut
// short), "Heidi Haze" is Hotwife Heidi Haze (prefix dropped),
// "Silvia Sylvia Saige" is Silvia Saige (extra middle name).
// Exact-norm equality rejected those candidates outright even
// when site+date+title all matched (user, 2027-01-02).
func performerNameMatches(named, scene string) bool {
	a, b := normTokens(named), normTokens(scene)
	if len(a) == 0 || len(b) == 0 {
		return false
	}
	if normKey(named) == normKey(scene) {
		return true
	}
	// One name a contiguous run inside the other (prefix or
	// middle name dropped/added); need at least two tokens so
	// a shared first name alone never counts.
	containsRun := func(short, long []string) bool {
		if len(short) < 2 || len(short) > len(long) {
			return false
		}
		for i := 0; i+len(short) <= len(long); i++ {
			ok := true
			for j := range short {
				if short[j] != long[i+j] {
					ok = false
					break
				}
			}
			if ok {
				return true
			}
		}
		return false
	}
	if containsRun(a, b) || containsRun(b, a) {
		return true
	}
	// Mononym in the scene, extra surname in the name (Kate
	// Vixen / Kate, Taylor Vixxen / Taylor) or the reverse.
	if (len(a) == 1 || len(b) == 1) && a[0] == b[0] && len(a[0]) >= 3 {
		return true
	}
	// Same first name, last name truncated to a prefix
	// (Ellie Tay / Ellie Taylor). Prefix at least 3 letters.
	if len(a) >= 2 && len(b) >= 2 && a[0] == b[0] {
		la, lb := a[len(a)-1], b[len(b)-1]
		if len(la) >= 3 && len(lb) >= 3 &&
			(strings.HasPrefix(lb, la) || strings.HasPrefix(la, lb)) {
			return true
		}
	}
	// Spelling variants: Charlie/Charli Phoenix, Rachael/Rachel
	// Cavalli — same token count, one token near-identical
	// (edit distance 1, or 2 for long tokens), the rest exact.
	if len(a) == len(b) && len(a) >= 2 {
		diff := 0
		for i := range a {
			if a[i] != b[i] {
				diff++
				if !tokenNear(a[i], b[i]) {
					return false
				}
			}
		}
		if diff == 1 {
			return true
		}
	}
	return false
}

// tokenNear: spelling variant of one name token.
func tokenNear(a, b string) bool {
	if len(a) < 4 || len(b) < 4 {
		return false
	}
	limit := 1
	if len(a) >= 8 && len(b) >= 8 {
		limit = 2
	}
	// Levenshtein, small tokens only.
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := []int{i}
		for j := 1; j <= len(b); j++ {
			cost := 0
			if a[i-1] != b[j-1] {
				cost = 1
			}
			cur = append(cur, min3(prev[j]+1, cur[j-1]+1, prev[j-1]+cost))
		}
		prev = cur
	}
	return prev[len(b)] <= limit
}

func min3(a, b, c int) int {
	if a < b {
		if a < c {
			return a
		}
		return c
	}
	if b < c {
		return b
	}
	return c
}

func namedPerformersAllInScene(named []string, sc Scene) bool {
	for _, n := range named {
		found := false
		for _, p := range sc.Performers {
			if performerNameMatches(n, p) {
				found = true
			}
		}
		if !found {
			return false
		}
	}
	return true
}

// rssDistinguishScore reports whether the name pins down THIS
// candidate among the many a site+performer search can return,
// and how strongly (user, 2027-01-02: 片商加演员有可能出现
// 多部，最后还是要根据日期或者关键词判定具体哪一部).
// Site+performers alone never distinguishes: the name must also
// carry the candidate's exact date or title keywords covering
// at least half the title (or half the leftover title segment).
// An exact code / hash / slug alone never distinguishes (user,
// 2027-01-02). Score orders candidates; equal top scores are
// ambiguous and must not be guessed.
func rssDistinguishScore(sc Scene, ids []rssIdentity, restTitles, names []string) (int, bool) {
	// Full title pins it down; a code/hash/slug alone does not.
	hay := normKey(strings.Join(names, " "))
	if tk := normKey(sc.Title); len(tk) >= 6 && strings.Contains(hay, tk) {
		return 300, true
	}
	score, ok := 0, false
	for _, id := range ids {
		// TPDB dates can carry a time ("2024-04-17 00:34:43");
		// compare the date part only, or site+date scenes with
		// no title in the resource name never distinguish.
		if id.Date != "" && id.Date == dateOnly(sc.Date) {
			score, ok = 200, true
		}
		// Date off by one day (timezone/release naming) still
		// distinguishes when every named performer is in the
		// scene (user, 2027-01-02).
		if id.Date != "" && len(id.Performers) > 0 &&
			namedPerformersAllInScene(id.Performers, sc) {
			if dateOffByOne(id.Date, dateOnly(sc.Date)) && score < 190 {
				score, ok = 190, true
			}
			// LANewGirl dates run up to 2 days early.
			if pd, e1 := time.Parse("2006-01-02", id.Date); e1 == nil {
				if pt, e2 := time.Parse("2006-01-02", dateOnly(sc.Date)); e2 == nil {
					d := int(pd.Sub(pt).Hours() / 24)
					if d >= -2 && d <= 2 && d != 0 && score < 185 {
						score, ok = 185, true
					}
				}
			}
		}
	}
	cov := titleCoverage(sc.Title, normKey(strings.Join(names, " ")))
	for _, rest := range restTitles {
		if c := titleCoverage(rest, normKey(sc.Title)); c > cov {
			cov = c
		}
	}
	if cov >= 0.5 {
		score += int(cov * 100)
		ok = true
	}
	return score, ok
}

// weakSiteCastNote reports whether a candidate is eligible for
// old combination 11 as a weak match (user, 2027-01-02:
// 第11片商全部演员只有一部就是他，多部看片名日期对不上不匹配；
// 第11放弱相关不参与排序）. It lives in the exception rules
// with its own switch （片商+全部演员只有一部也认）, outside the
// combination priority ordering. Eligibility here is only half
// the rule: matchRSSScene additionally requires the
// site+all-named-performers query to have succeeded with a
// total of exactly one scene, so uniqueness is proven against
// TPDB, not assumed. When that proof holds, this candidate is
// the scene even if the name's date or leftover title does not
// fit it — only one scene under that site carries the whole
// named cast. When several scenes carry the cast, this note
// never decides: title/date distinction in matchRSSScene picks
// one, and if neither fits, it does not match. The other weak
// switches still gate their own defect （缺日期/缺标题/日期差/
// 月日写反/片商不全 off means that defect is not forgiven).
// The note names the defect for the row label; such rows sort
// last among the matched, like 日期差一天.
func weakSiteCastNote(sc Scene, ids []rssIdentity, restTitles, names []string) (string, bool) {
	cfg := loadMatchRules()
	if !cfg.siteCastUniqueOn() {
		return "", false
	}
	// Site in the name must be this scene's site. A site
	// written short (prefix/containment only) is the
	// 片商不全 weak match and needs its own switch on.
	siteOK, siteShort := false, false
	for _, id := range ids {
		if id.Site == "" {
			continue
		}
		k := normKey(id.Site)
		for _, a := range siteAliases(sc) {
			if a == k {
				siteOK = true
			} else if strings.Contains(a, k) || strings.Contains(k, a) {
				siteShort = true
			}
		}
	}
	if !siteOK && !(siteShort && cfg.siteIncompleteOn()) {
		return "", false
	}
	dateMissing, dateNote := true, ""
	for _, id := range ids {
		if id.Date == "" {
			continue
		}
		dateMissing = false
		target := dateOnly(sc.Date)
		switch {
		case id.Date == target:
		case dateOffByOne(id.Date, target):
			if !cfg.dateDiffOn() {
				return "", false
			}
			if id.Date < target {
				dateNote = "日期早一天"
			} else {
				dateNote = "日期晚一天"
			}
		default:
			// Month/day swapped is its own switch; a swapped
			// date must not sneak back in as 日期差N天.
			if m := isoDateRe.FindStringSubmatch(sc.Date); m != nil &&
				id.Date == m[1]+"-"+m[3]+"-"+m[2] {
				if !cfg.SwappedDate {
					return "", false
				}
				dateNote = "月日写反"
				continue
			}
			// Any other date difference: the unique cast
			// still pins the scene, labelled 日期差N天,
			// gated by the 日期差 switch.
			if !cfg.dateDiffOn() {
				return "", false
			}
			if pd, e1 := time.Parse("2006-01-02", id.Date); e1 == nil {
				if pt, e2 := time.Parse("2006-01-02", target); e2 == nil {
					d := int(pd.Sub(pt).Hours() / 24)
					if d < 0 {
						d = -d
					}
					dateNote = "日期差" + strconv.Itoa(d) + "天"
				}
			}
			if dateNote == "" {
				dateNote = "片商+全部演员唯一"
			}
		}
	}
	// A leftover title segment that does not fit this scene
	// does not veto the unique-cast rule: only one scene
	// carries the cast, so it is this one, labelled
	// 片商+全部演员唯一. (Several scenes: title/date decide
	// in matchRSSScene, neither fitting means no match.)
	titleMissing := len(restTitles) == 0
	titleNote := ""
	if !titleMissing {
		fits := titleCoverage(sc.Title, normKey(strings.Join(names, " "))) >= 0.5
		for _, rest := range restTitles {
			if titleCoverage(rest, normKey(sc.Title)) >= 0.5 {
				fits = true
			}
		}
		if !fits {
			titleNote = "片商+全部演员唯一"
		}
	}
	if !dateMissing && !titleMissing && dateNote == "" && titleNote == "" {
		// Date and title both present and fitting: the strong
		// combinations decide, no weak label needed.
		return "", false
	}
	if (dateMissing && !cfg.missingDateOn()) ||
		(titleMissing && !cfg.missingTitleOn()) {
		return "", false
	}
	parts := []string{}
	if dateMissing {
		parts = append(parts, "缺日期")
	} else if dateNote != "" {
		parts = append(parts, dateNote)
	}
	if titleMissing {
		parts = append(parts, "缺标题")
	} else if titleNote != "" {
		parts = append(parts, titleNote)
	}
	if !siteOK && siteShort {
		parts = append(parts, "片商不全")
	}
	if len(parts) == 0 {
		parts = append(parts, "片商+全部演员唯一")
	}
	return strings.Join(parts, "、"), true
}

// Candidate-query cache: a full redirect sweep asks TPDB the
// same site+date / performer+date question for many groups
// (same studio, same day, variants). Cache each query's page
// for 60 minutes and share one in-flight request between
// concurrent workers, so repeats cost no TPDB round trip.
// Only candidate retrieval is cached; verifyMatch still
// decides every group on its own names.
type candidateCall struct {
	done    chan struct{}
	items   []Scene
	total   int
	warning string
	err     error
	at      time.Time
}

var candidateCache = struct {
	sync.Mutex
	m map[string]*candidateCall
}{m: map[string]*candidateCall{}}

// tpdbCandidateChunk returns the page plus TPDB's total for
// the query and any degradation warning. Total matters for
// the site+cast-unique rule: uniqueness is total == 1 on the
// site+all-performers query, and a degraded (unfiltered)
// response proves nothing.
func tpdbCandidateChunk(q Filters) ([]Scene, int, string, error) {
	perfIDs := []string{}
	for _, pf := range q.Performers {
		perfIDs = append(perfIDs, strconv.FormatInt(pf.ID, 10))
	}
	key := strings.Join([]string{q.Q, q.SearchType,
		strconv.FormatInt(q.SiteID, 10), q.Date, q.DateOp,
		strings.Join(perfIDs, ",")}, "|")
	candidateCache.Lock()
	if c, ok := candidateCache.m[key]; ok && time.Since(c.at) < 60*time.Minute {
		candidateCache.Unlock()
		<-c.done
		return c.items, c.total, c.warning, c.err
	}
	c := &candidateCall{done: make(chan struct{}), at: time.Now()}
	candidateCache.m[key] = c
	if len(candidateCache.m) > 2000 {
		for k, v := range candidateCache.m {
			if time.Since(v.at) >= 60*time.Minute {
				delete(candidateCache.m, k)
			}
		}
	}
	candidateCache.Unlock()
	c.items, c.total, c.warning, c.err = tpdbScenesChunk(q, 1, 25, false)
	if c.err == nil {
		// Feed the local scene cache so the next sweep/RSS
		// group for these scenes matches locally, no TPDB.
		for _, sc := range c.items {
			storeSceneDetail(sc, false)
		}
	}
	if c.err != nil {
		candidateCache.Lock()
		if candidateCache.m[key] == c {
			delete(candidateCache.m, key)
		}
		candidateCache.Unlock()
	}
	close(c.done)
	return c.items, c.total, c.warning, c.err
}

// matchRSSScene searches TPDB for candidate scenes and keeps the
// one whose strong combination verifies against the magnets (or
// the item title). Returns the scene and the magnets that match.
//
// Candidate queries run most-precise first and every query gets
// its turn: a query returning 25 unrelated scenes no longer
// fills the pool and blocks the rest. Verification runs after
// each query and stops early once every magnet matched.
// localSceneCandidates pulls candidate scenes from the NAS
// scene_cache (the whole-site mirror already on disk) by the
// parsed date / exact title / code, so matching can reuse the
// local cache first and only hit TPDB when local has no
// unambiguous strong match (user, 2027-01-02: 能复用就优先
// 用本地场景缓存匹配，少打TPDB).
func localSceneCandidates(ids []rssIdentity) []Scene {
	if pool == nil {
		return nil
	}
	dates, titles, codes := []string{}, []string{}, []string{}
	seen := map[string]bool{}
	add := func(dst *[]string, v string) {
		v = strings.TrimSpace(v)
		if v != "" && !seen[v] {
			seen[v] = true
			*dst = append(*dst, v)
		}
	}
	for _, id := range ids {
		add(&dates, id.Date)
		// Episode names (LANewGirl) run 1-2 days early:
		// pull neighbouring dates from the local cache too.
		if strings.HasPrefix(strings.ToLower(id.Title), "episode ") {
			if pd, err := time.Parse("2006-01-02", id.Date); err == nil {
				for _, off := range []int{-2, -1, 1, 2} {
					add(&dates, pd.AddDate(0, 0, off).Format("2006-01-02"))
				}
			}
		}
		add(&titles, strings.ToLower(id.Title))
		add(&codes, id.Code)
	}
	if len(dates) == 0 && len(titles) == 0 && len(codes) == 0 {
		return nil
	}
	rows, err := pool.Query(context.Background(), `
SELECT slug,data FROM scene_cache
WHERE left(data->>'date',10) = ANY($1)
   OR lower(data->>'title') = ANY($2)
   OR upper(data->>'code') = ANY($3)
LIMIT 200`, dates, titles, codes)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []Scene{}
	for rows.Next() {
		var slug string
		var data []byte
		if rows.Scan(&slug, &data) != nil {
			continue
		}
		var sc Scene
		if json.Unmarshal(data, &sc) != nil || sc.Slug == "" {
			continue
		}
		ensureSlices(&sc)
		out = append(out, sc)
	}
	return out
}

// matchLocalSceneCache tries the local scene cache first with
// the same strong-combination rules as the TPDB path: every
// magnet must verify, the winner must be distinguished by
// date/title, and an equal top score is ambiguous (fall
// through to TPDB instead of guessing).
func matchLocalSceneCache(entry rssEntry, magnets []Resource, ids []rssIdentity, names []string) (Scene, []Resource, bool) {
	type cand struct {
		sc      Scene
		matched []Resource
		dist    int
	}
	cands := []cand{}
	for _, sc := range localSceneCandidates(ids) {
		dist, distinguished := rssDistinguishScore(sc, ids, nil, names)
		if !distinguished {
			continue
		}
		codes := deriveCodes(sc)
		matched := []Resource{}
		for _, r := range magnets {
			if status, reasons := verifyMatch(sc, codes, []string{r.Name, entry.Title}); status == "ok" {
				applyMatchVerdict(&r, status, reasons)
				matched = append(matched, r)
			}
		}
		if len(matched) == len(magnets) && len(magnets) > 0 {
			cands = append(cands, cand{sc, matched, dist})
		}
	}
	if len(cands) == 0 {
		return Scene{}, nil, false
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].dist > cands[j].dist })
	if len(cands) > 1 && cands[0].dist == cands[1].dist {
		return Scene{}, nil, false
	}
	return cands[0].sc, cands[0].matched, true
}

func matchRSSScene(entry rssEntry, magnets []Resource) (Scene, []Resource, string) {
	names := []string{entry.Title}
	ids := []rssIdentity{}
	seenID := map[string]bool{}
	addID := func(name string) {
		id := guessRSSIdentity(name)
		k := id.Code + "|" + id.Site + "|" + id.Date + "|" + id.Title
		if !seenID[k] {
			seenID[k] = true
			ids = append(ids, id)
		}
		// Bracket date, other reading: "(26.10.23)" is
		// YY.MM.DD 2026-10-23 for Bellesa, DD.MM.YY for
		// others. Try both when the alternate year is a
		// plausible release year; scene verification
		// picks the reading that fits (user, 2027-01-02).
		if m := rssEuroDateRe.FindStringSubmatch(name); m != nil && len(m[3]) == 2 {
			alt := "20" + m[1] + "-" + pad2(m[2]) + "-" + pad2(m[3])
			altYear := 2000 + atoi2(m[1])
			if alt != id.Date && atoi2(m[3]) >= 1 && atoi2(m[3]) <= 31 &&
				altYear >= 2020 && altYear <= time.Now().Year()+1 {
				altID := id
				altID.Date = alt
				ak := altID.Code + "|" + altID.Site + "|" + altID.Date + "|" + altID.Title
				if !seenID[ak] {
					seenID[ak] = true
					ids = append(ids, altID)
				}
			}
		}
	}
	addID(entry.Title)
	for _, r := range magnets {
		names = append(names, r.Name)
		addID(r.Name)
	}
	// Local scene cache first: a hit here costs no TPDB
	// entity resolution or candidate search at all.
	if sc, matched, ok := matchLocalSceneCache(entry, magnets, ids, names); ok {
		return sc, matched, ""
	}
	queries := []Filters{}
	seenQ := map[string]bool{}
	addQ := func(f Filters) {
		perfIDs := []string{}
		for _, p := range f.Performers {
			perfIDs = append(perfIDs, strconv.FormatInt(p.ID, 10))
		}
		k := strings.Join([]string{f.Q, f.SearchType,
			strconv.FormatInt(f.SiteID, 10), f.Date, strings.Join(perfIDs, ",")}, "|")
		if (strings.TrimSpace(f.Q) != "" || f.SiteID != 0 || len(f.Performers) > 0) && !seenQ[k] {
			seenQ[k] = true
			queries = append(queries, f)
		}
	}
	// Tier 1: exact code.
	for _, id := range ids {
		if id.Code != "" {
			addQ(Filters{Q: id.Code, SearchType: "code"})
		}
	}
	// Tier 2/3: structured site+date and performer(+date) filters.
	// The performer segment is only read off western
	// Site.Date.Performer names, where the remainder really does
	// start with the performer; the leftover rest is the title.
	restTitles := []string{}
	namedPerformers := []string{}
	seenNamed := map[string]bool{}
	for _, id := range ids {
		if id.Site == "" {
			continue
		}
		site, siteOK := rssResolveEntity("site", id.Site)
		if siteOK && id.Date != "" {
			addQ(Filters{Site: site.Name, SiteID: site.ID, Date: id.Date, DateOp: "="})
			// Episode names (LANewGirl) run 1-2 days early
			// of the TPDB date: neighbouring-date site
			// queries bring the real scene into the pool.
			if num, _ := episodePerformerName([]string{id.Title}); num != "" {
				if pd, err := time.Parse("2006-01-02", id.Date); err == nil {
					for _, off := range []int{1, 2, -1, -2} {
						addQ(Filters{Site: site.Name, SiteID: site.ID,
							Date: pd.AddDate(0, 0, off).Format("2006-01-02"), DateOp: "="})
					}
				}
				addQ(Filters{Q: id.Site + " Ep" + num})
			}
		}
		// Performer segment also for dateless dash names
		// ("Blacked - Emiri Momota, Dolly Orchid - Besties..."):
		// site+performers and the leftover real title are the
		// candidate queries; verifyMatch decides.
		performers, rest := rssPerformerSegment(id.Title)
		if len(performers) > 0 {
			refs := []TagRef{}
			perfNames := []string{}
			for _, p := range performers {
				refs = append(refs, TagRef{ID: p.ID, Name: p.Name})
				perfNames = append(perfNames, p.Name)
				if !seenNamed[normKey(p.Name)] {
					seenNamed[normKey(p.Name)] = true
					namedPerformers = append(namedPerformers, p.Name)
				}
			}
			if id.Date != "" {
				addQ(Filters{Performers: refs, PerformerAnd: len(refs) > 1, Date: id.Date, DateOp: "="})
			}
			if siteOK {
				addQ(Filters{Site: site.Name, SiteID: site.ID, Performers: refs, PerformerAnd: len(refs) > 1})
			}
			// Keyword fallback: plain "Site Performer1
			// Performer2" search. Structured filters miss
			// when TPDB index resolution or the date parse
			// fails; this plain string finds the scene
			// (verified for Slayed Angel Youngs Hazel
			// Heart). It only widens the candidate pool —
			// date/keyword distinction still decides.
			addQ(Filters{Q: strings.TrimSpace(id.Site + " " + strings.Join(perfNames, " "))})
			if rest != "" && rest != id.Title {
				restTitles = append(restTitles, rest)
			}
		}
	}
	// Tier 4: real title left after the performer segment, then
	// the whole cleaned remainder as a title.
	for _, t := range restTitles {
		addQ(Filters{Q: t, SearchType: "title"})
	}
	for _, id := range ids {
		if id.Title != "" {
			addQ(Filters{Q: id.Title, SearchType: "title"})
		}
	}
	// Tier 5: plain keyword fallbacks, for sites/performers
	// TPDB index search cannot resolve: site + dotted date, and
	// the cleaned name itself as keywords (quality/release tags
	// stripped), so a name no structured tier understood still
	// gets a candidate pool.
	for _, id := range ids {
		if id.Site != "" && id.Date != "" {
			addQ(Filters{Q: id.Site + " " + strings.ReplaceAll(id.Date[2:], "-", ".")})
		}
	}
	addQ(Filters{Q: cleanRSSTitle(entry.Title)})
	if len(queries) > 14 {
		queries = queries[:14]
	}
	seenScene := map[string]bool{}
	candidateCount := 0
	var searchErr error
	// Verified candidates, keyed by scene. Site+performer
	// searches can return many scenes; the winner must be
	// pinned down by date or title keywords
	// (rssDistinguishScore) with every named performer in the
	// scene, and an equal top score is ambiguous, not a guess.
	type rssCandidate struct {
		sc      Scene
		matched []Resource
		score   int
		dist    int
	}
	verified := map[string]*rssCandidate{}
	// Weak site+cast candidates (old combination 11): they
	// only match when the site+all-cast query itself
	// succeeded with a total of exactly one scene, proving
	// no second scene under that site carries the whole
	// cast (a keyword hit alone proves nothing — the other
	// scene may simply not have been returned). Several
	// scenes: title/date distinction above decides, and if
	// neither fits, no match.
	weak := map[string]*rssCandidate{}
	weakNote := map[string]string{}
	siteCastProof := false
	siteCastTotal := -1 // TPDB total for site+all-cast; -1 = query never succeeded
	bestReason := ""
	for _, q := range queries {
		items, total, warning, err := tpdbCandidateChunk(q)
		if err != nil {
			searchErr = err
			continue
		}
		if q.SiteID != 0 && len(q.Performers) >= 1 &&
			len(namedPerformers) >= 1 && warning == "" &&
			(len(q.Performers) == 1 || q.PerformerAnd) {
			covered := true
			for _, n := range namedPerformers {
				found := false
				for _, p := range q.Performers {
					if normKey(p.Name) == normKey(n) {
						found = true
					}
				}
				if !found {
					covered = false
				}
			}
			if covered {
				siteCastTotal = total
				siteCastProof = total == 1
			}
		}
		for _, sc := range items {
			k := sc.ID + "|" + sc.Slug
			if seenScene[k] || candidateCount >= 250 {
				continue
			}
			seenScene[k] = true
			candidateCount++
			codes := deriveCodes(sc)
			matched := []Resource{}
			namedOK := namedPerformersAllInScene(namedPerformers, sc)
			if !namedOK && len(namedPerformers) > 0 {
				// Duplicate/variant performer entities
				// (Megan Longoria vs Megan Murkovski) must
				// not gate out a scene pinned by exact
				// site+date and title coverage, with at
				// least one named performer really in it.
				oneIn := false
				for _, n := range namedPerformers {
					if namedPerformersAllInScene([]string{n}, sc) {
						oneIn = true
					}
				}
				siteDateExact := false
				for _, id := range ids {
					if id.Date != "" && id.Date == dateOnly(sc.Date) {
						siteDateExact = true
					}
					// Episode names run 1-2 days early and
					// the named performer may hang under a
					// parent performer entity (Phoebe
					// Kalib / Elle): episode + title
					// coverage + near date still pins it.
					if num, _ := episodePerformerName([]string{id.Title}); num != "" && id.Date != "" {
						if pd, e1 := time.Parse("2006-01-02", id.Date); e1 == nil {
							if pt, e2 := time.Parse("2006-01-02", dateOnly(sc.Date)); e2 == nil {
								d := int(pd.Sub(pt).Hours() / 24)
								if d >= -2 && d <= 2 {
									siteDateExact = true
									oneIn = true
								}
							}
						}
					}
				}
				if oneIn && siteDateExact &&
					titleCoverage(sc.Title, normKey(strings.Join(names, " "))) >= 0.5 {
					namedOK = true
				}
			}
			if namedOK {
				if len(namedPerformers) >= 1 {
					if note, ok := weakSiteCastNote(sc, ids, restTitles, names); ok {
						weak[k] = &rssCandidate{sc: sc}
						weakNote[k] = note
					}
				}
				if dist, distinguished := rssDistinguishScore(sc, ids, restTitles, names); distinguished {
					for _, r := range magnets {
						status, reasons := verifyMatch(sc, codes, []string{r.Name, entry.Title})
						if status == "ok" {
							applyMatchVerdict(&r, status, reasons)
							matched = append(matched, r)
						}
					}
					if len(matched) > 0 {
						score := len(matched)*1000 + scoreMatch(sc, codes, strings.Join(names, " "), "")
						verified[k] = &rssCandidate{sc: sc, matched: matched, score: score, dist: dist}
					}
				}
			}
			if bestReason == "" {
				_, reasons := verifyMatch(sc, codes, names)
				if len(reasons) > 0 {
					bestReason = strings.Join(reasons, "、")
				}
			}
		}
		// Stop once every magnet matched a distinguished
		// candidate; the whole query page was evaluated, so
		// same-page ambiguity is already visible below.
		for _, c := range verified {
			if len(c.matched) == len(magnets) && len(magnets) > 0 {
				goto picked
			}
		}
	}
picked:
	var bestScene Scene
	var bestMatched []Resource
	{
		cands := []*rssCandidate{}
		for _, c := range verified {
			cands = append(cands, c)
		}
		sort.Slice(cands, func(i, j int) bool {
			if len(cands[i].matched) != len(cands[j].matched) {
				return len(cands[i].matched) > len(cands[j].matched)
			}
			if cands[i].dist != cands[j].dist {
				return cands[i].dist > cands[j].dist
			}
			return cands[i].score > cands[j].score
		})
		if len(cands) > 1 && len(cands[0].matched) == len(cands[1].matched) &&
			cands[0].dist == cands[1].dist {
			return Scene{}, nil, "片商+演员搜到多部，日期/关键词还分不出具体哪一部，不猜"
		}
		if len(cands) > 0 {
			bestScene, bestMatched = cands[0].sc, cands[0].matched
		}
	}
	if candidateCount == 0 {
		if searchErr != nil {
			return Scene{}, nil, "TPDB 搜索失败：" + searchErr.Error()
		}
		return Scene{}, nil, "TPDB 没搜到对应场景（片商+日期/演员/片名都对不上，太新的片 TPDB 可能还没收录）"
	}
	// Duplicate performer entity spelling (Maitland Ward in
	// the index, Maiitland Ward on the scene) makes the exact
	// site+cast query return 0; with 3+ named cast and exactly
	// one weak candidate whose cast name-matches, that is the
	// scene. Label the variant like other weak matches.
	weakProof := siteCastProof ||
		(siteCastTotal == 0 && len(namedPerformers) >= 3)
	if len(bestMatched) == 0 && len(weak) == 1 && weakProof {
		// 片商+全部演员只有一部就是他 (user, 2027-01-02):
		// exactly one scene under this site carries the
		// whole named cast and the site+cast query proved
		// it, so there is no second scene it could be.
		// Match it, labelled with the defect, sorted last
		// among the matched.
		for k, c := range weak {
			matched := make([]Resource, 0, len(magnets))
			for _, r := range magnets {
				r.MatchStatus = "ok"
				r.MismatchReasons = nil
				r.DateNote = weakNote[k]
				if performerVariantNamed(c.sc, []string{r.Name, entry.Title},
					normKey(r.Name+" "+entry.Title)) {
					if !loadMatchRules().performerIncompleteOn() {
						return Scene{}, nil, "演员名不全开关已关，演员名写法不同不按同一人认"
					}
					r.DateNote += "、演员名不全"
				}
				matched = append(matched, r)
			}
			return c.sc, matched, ""
		}
	}
	if len(bestMatched) == 0 {
		if len(weak) > 1 || siteCastTotal > 1 {
			return Scene{}, nil, "片商+全部演员搜到多部，片名/日期对不上分不出具体哪一部，不匹配"
		}
		if len(weak) == 1 && !weakProof {
			return Scene{}, nil, "片商+全部演员只搜到一部，但片商+演员查询没成功（可能被 TPDB 限流），无法确认是不是唯一，不猜；稍后重试"
		}
		reason := "搜到候选场景但强组合没对上"
		if bestReason != "" {
			reason += "（" + bestReason + "）"
		}
		return Scene{}, nil, reason
	}
	return bestScene, bestMatched, ""
}

// storeMatchedMagnets writes matched magnets into the scene
// resource cache (merged, background-unpacked) under the given
// source label. Shared by RSS collection, plugin test
// collection and mismatch redirect. The exact scene is known
// here, so SceneSlug pins the magnets to this scene's slug key
// only: the fuzzy identity aliases (title / site+date / ...)
// would also surface them, marked matched, on other scenes
// sharing that title or site+date.
func storeMatchedMagnets(sc Scene, magnets []Resource, source, pageURL string) error {
	magnets = filterDeletedResources(append([]Resource(nil), magnets...))
	if len(magnets) == 0 {
		return nil
	}
	entries := []externalEntry{}
	for _, r := range magnets {
		entries = append(entries, externalEntry{
			Code: sc.Code, Title: sc.Title, Site: firstNonEmpty(sc.SiteShort, sc.Site),
			Date: sc.Date, Performers: sc.Performers,
			Magnet: r.Magnet, Name: r.Name, SizeBytes: r.SizeBytes,
			Source: source, PageURL: firstNonEmpty(r.PageURL, pageURL),
			MatchNote: r.DateNote,
			SceneSlug: strings.TrimSpace(sc.Slug),
			SceneID:   strings.TrimSpace(sc.ID),
		})
	}
	_, err := importExternalEntries(context.Background(), entries, source)
	return err
}

// storeRSSMagnets writes matched magnets into the scene resource
// cache and returns how many were newly collected by RSS for
// this scene. New magnets also put the scene at the front of
// the 最近 list.
func storeRSSMagnets(feed rssFeed, sc Scene, magnets []Resource, pageURL string) int {
	if err := storeMatchedMagnets(sc, magnets, "RSS · "+feed.Name, pageURL); err != nil {
		logWarn("RSS 收录写入失败：%s，%s，原因 %v", feed.Name, sceneLogLabel(sc), err)
		return 0
	}
	newCount := 0
	now := time.Now().Unix()
	for _, r := range magnets {
		tag, err := pool.Exec(context.Background(),
			`INSERT INTO rss_magnets(hash,scene_slug,feed_id,first_seen) VALUES($1,$2,$3,$4)
			 ON CONFLICT(hash,scene_slug) DO NOTHING`,
			strings.ToLower(r.Hash), sc.Slug, feed.ID, now)
		if err == nil && tag.RowsAffected() > 0 {
			newCount++
		}
	}
	if newCount > 0 {
		recordCollectedScene(sc, "RSS · "+feed.Name)
	}
	return newCount
}

// ---------- refresh engine ----------

type rssBatchResult struct {
	Feed      rssFeed
	Total     int
	NewScenes int
	NewMagnet int
	Matched   int
	Unmatched int
	Failed    int
	Skipped   int
	Lines     []string // collected lines for the success template, one per scene
	FailLines []string
	lineIdx   map[string]int    // scene slug -> Lines index (dedupe 720p/1080p entries)
	lineCount map[string]int    // scene slug -> new magnets this batch
	lineHead  map[string]string // scene slug -> line prefix
	Reason    string
	Err       error
}

var rssFetchPage = func(label, target string) (string, string, error) {
	return cfBypassFetcher(label, false, nil)(target, map[string]string{
		"Accept": "text/html,application/xhtml+xml,application/rss+xml,application/atom+xml,*/*",
	})
}

// refreshRSSFeed runs one feed refresh synchronously (callers run
// it in a goroutine). manual=true reprocesses every item; cron
// refreshes only new/changed/failed items.
func refreshRSSFeed(feed rssFeed, manual bool) rssBatchResult {
	res := rssBatchResult{Feed: feed}
	start := time.Now()
	rssSetProgress(feed.ID, func(p *rssProgress) {
		*p = rssProgress{Running: true, StartedAt: start.Unix(),
			Message: "正在读取 RSS…"}
	})
	defer func() {
		rssSetProgress(feed.ID, func(p *rssProgress) {
			p.Running = false
			p.Total, p.Done = res.Total, res.Total
			p.NewScenes, p.NewMagnet = res.NewScenes, res.NewMagnet
			p.Matched, p.Unmatched, p.Failed, p.Skipped =
				res.Matched, res.Unmatched, res.Failed, res.Skipped
			if res.Err != nil {
				p.Message = "刷新失败：" + res.Err.Error()
			} else {
				p.Message = fmt.Sprintf("完成：新收录 %d 部 / %d 条磁力，匹配 %d，未匹配 %d，失败 %d，跳过 %d",
					res.NewScenes, res.NewMagnet, res.Matched, res.Unmatched, res.Failed, res.Skipped)
			}
		})
	}()
	_, _ = pool.Exec(context.Background(),
		`UPDATE rss_feeds SET last_run=$1 WHERE id=$2`, start.Unix(), feed.ID)
	logInfo("RSS 刷新开始：%s（%s），%s，走 NAS 流量", feed.Name, logHostPath(feed.URL),
		map[bool]string{true: "手动刷新，全部条目重新处理", false: "自动刷新，只处理新条目"}[manual])
	raw, via, err := rssFetchPage("RSS「"+feed.Name+"」", feed.URL)
	if err != nil {
		res.Err = err
		res.Reason = err.Error()
		res.FailLines = append(res.FailLines, "• 读取 RSS 失败："+truncate(err.Error(), 120))
		_, _ = pool.Exec(context.Background(),
			`UPDATE rss_feeds SET last_result=$1 WHERE id=$2`,
			"失败 "+start.Format("2006-01-02 15:04")+"："+truncate(err.Error(), 160), feed.ID)
		logError("RSS 刷新失败：%s，地址 %s，原因 %v；先检查 RSS 链接、NAS 代理和过 CF 设置", feed.Name, logHostPath(feed.URL), err)
		notifyRSSBatch(res)
		return res
	}
	entries, err := parseRSSFeed(raw)
	if err != nil {
		res.Err = err
		res.Reason = err.Error()
		res.FailLines = append(res.FailLines, "• "+err.Error())
		_, _ = pool.Exec(context.Background(),
			`UPDATE rss_feeds SET last_result=$1 WHERE id=$2`,
			"失败 "+start.Format("2006-01-02 15:04")+"："+truncate(err.Error(), 160), feed.ID)
		logError("RSS 刷新失败：%s，%v", feed.Name, err)
		notifyRSSBatch(res)
		return res
	}
	res.Total = len(entries)
	logInfo("RSS 读取成功：%s 共 %d 条（经 %s），开始逐条进资源页抓磁力", feed.Name, len(entries), via)
	for i, entry := range entries {
		rssSetProgress(feed.ID, func(p *rssProgress) {
			p.Total, p.Done = res.Total, i
			p.Message = fmt.Sprintf("处理中 %d/%d：%s", i+1, res.Total, truncate(entry.Title, 60))
		})
		processRSSEntry(feed, entry, manual, &res)
		if i+1 < len(entries) {
			time.Sleep(300 * time.Millisecond) // gentle on the source site
		}
	}
	summary := fmt.Sprintf("成功 %s：共 %d 条，新收录 %d 部/%d 条磁力，匹配 %d，未匹配 %d，失败 %d，跳过 %d",
		start.Format("2006-01-02 15:04"), res.Total, res.NewScenes, res.NewMagnet,
		res.Matched, res.Unmatched, res.Failed, res.Skipped)
	_, _ = pool.Exec(context.Background(),
		`UPDATE rss_feeds SET last_result=$1 WHERE id=$2`, summary, feed.ID)
	logInfo("RSS 刷新完成：%s，共 %d 条，新收录 %d 部 / %d 条磁力，匹配 %d 条，未匹配 %d 条，失败 %d 条，已收录跳过 %d 条，耗时 %s，走 NAS 流量",
		feed.Name, res.Total, res.NewScenes, res.NewMagnet, res.Matched,
		res.Unmatched, res.Failed, res.Skipped, fmtElapsed(time.Since(start)))
	notifyRSSBatch(res)
	return res
}

// torrentFileMagnet parses a .torrent file body (many RSS feeds
// link/enclose the torrent file itself instead of printing a
// magnet: link) and builds the magnet from its infohash, with
// the torrent name and total size. ok=false when the body is not
// a torrent file.
func torrentFileMagnet(body, source, pageURL string) (Resource, bool) {
	data := []byte(body)
	if len(data) < 10 || data[0] != 'd' {
		return Resource{}, false
	}
	pos := 1
	var infoRaw []byte
	var info map[string]any
	for pos < len(data) && data[pos] != 'e' {
		keyAny, next, err := bdecodeAt(data, pos, 0)
		if err != nil {
			return Resource{}, false
		}
		key, _ := keyAny.([]byte)
		valStart := next
		val, valEnd, err := bdecodeAt(data, valStart, 0)
		if err != nil {
			return Resource{}, false
		}
		if string(key) == "info" {
			infoRaw = data[valStart:valEnd]
			info, _ = val.(map[string]any)
		}
		pos = valEnd
	}
	if len(infoRaw) == 0 || info == nil {
		return Resource{}, false
	}
	sum := sha1.Sum(infoRaw)
	hash := hex.EncodeToString(sum[:])
	name := ""
	if b, ok := info["name"].([]byte); ok {
		name = string(b)
	}
	size := int64(0)
	if n, ok := info["length"].(int64); ok {
		size = n
	}
	if files, ok := info["files"].([]any); ok {
		for _, f := range files {
			if fm, ok := f.(map[string]any); ok {
				if n, ok := fm["length"].(int64); ok {
					size += n
				}
			}
		}
	}
	magnet := "magnet:?xt=urn:btih:" + hash
	if name != "" {
		magnet += "&dn=" + url.QueryEscape(name)
	}
	return Resource{Magnet: magnet, Hash: hash, Name: name,
		Source: source, Page: pageURL, PageURL: pageURL,
		SizeBytes: size}, true
}

// extractRSSMagnets is extractMagnets plus .torrent-file bodies.
func extractRSSMagnets(page, source, pageURL string) []Resource {
	out := extractMagnets(page, source, pageURL)
	if r, ok := torrentFileMagnet(page, source, pageURL); ok {
		dup := false
		for _, e := range out {
			if strings.EqualFold(e.Hash, r.Hash) {
				dup = true
			}
		}
		if !dup {
			out = append(out, r)
		}
	}
	return out
}

var torrentURLRe = regexp.MustCompile(`(?i)https?://[^\s"'<>]+\.torrent(?:\?[^\s"'<>]*)?`)

func processRSSEntry(feed rssFeed, entry rssEntry, manual bool, res *rssBatchResult) {
	now := time.Now().Unix()
	// Existing record?
	var oldStatus, oldLink, oldTitle string
	err := pool.QueryRow(context.Background(),
		`SELECT status,link,title FROM rss_items WHERE feed_id=$1 AND guid=$2`,
		feed.ID, entry.GUID).Scan(&oldStatus, &oldLink, &oldTitle)
	exists := err == nil
	if exists && !manual && oldStatus != "failed" &&
		oldLink == entry.Link && oldTitle == entry.Title {
		res.Skipped++
		_, _ = pool.Exec(context.Background(),
			`UPDATE rss_items SET last_seen=$1 WHERE feed_id=$2 AND guid=$3`,
			now, feed.ID, entry.GUID)
		return
	}
	// Collect magnets: directly in the item, then from its page.
	source := "RSS · " + feed.Name
	magnets := extractMagnets(entry.Description+" "+entry.Content, source, entry.Link)
	pageErr := error(nil)
	links := []string{}
	if entry.Link != "" {
		links = append(links, entry.Link)
	}
	links = append(links, entry.Enclosures...)
	seenLink := map[string]bool{}
	for _, link := range links {
		if link == "" || seenLink[link] {
			continue
		}
		seenLink[link] = true
		if strings.HasPrefix(strings.ToLower(link), "magnet:") {
			magnets = append(magnets, extractMagnets(link, source, entry.Link)...)
			continue
		}
		page, _, ferr := rssFetchPage("RSS「"+feed.Name+"」", link)
		if ferr != nil {
			pageErr = ferr
			continue
		}
		found := extractRSSMagnets(page, source, link)
		if len(found) == 0 {
			// Follow a few likely detail/download links on the page.
			followed := 0
			for _, a := range anchors(page, link) {
				if followed >= 5 {
					break
				}
				low := strings.ToLower(a.URL + " " + a.Text)
				if !(strings.Contains(low, "magnet") || strings.Contains(low, "torrent") ||
					strings.Contains(low, "download") || strings.Contains(low, "detail") ||
					strings.Contains(a.Text, "磁力") || strings.Contains(a.Text, "下载")) {
					continue
				}
				if seenLink[a.URL] || !strings.HasPrefix(a.URL, "http") {
					continue
				}
				seenLink[a.URL] = true
				followed++
				sub, _, serr := rssFetchPage("RSS「"+feed.Name+"」", a.URL)
				if serr == nil {
					found = append(found, extractRSSMagnets(sub, source, a.URL)...)
				}
			}
		}
		if len(found) == 0 {
			for _, tu := range torrentURLRe.FindAllString(page, 5) {
				tu = html.UnescapeString(tu)
				if seenLink[tu] {
					continue
				}
				seenLink[tu] = true
				sub, _, serr := rssFetchPage("RSS「"+feed.Name+"」", tu)
				if serr == nil {
					found = append(found, extractRSSMagnets(sub, source, tu)...)
				}
				if len(found) > 0 {
					break
				}
			}
		}
		magnets = append(magnets, found...)
	}
	// Dedupe by hash; name fallback to the item title.
	byHash := map[string]Resource{}
	order := []string{}
	for _, r := range magnets {
		h := strings.ToLower(r.Hash)
		if h == "" {
			continue
		}
		if r.Name == "" || strings.HasPrefix(r.Name, "未命名资源") {
			if entry.Title != "" {
				r.Name = entry.Title
			}
		}
		r.Source = source
		r.Sources = []string{source}
		if _, dup := byHash[h]; !dup {
			byHash[h] = r
			order = append(order, h)
		}
	}
	magnets = magnets[:0]
	for _, h := range order {
		magnets = append(magnets, byHash[h])
	}
	sort.Slice(magnets, func(i, j int) bool { return magnets[i].Name < magnets[j].Name })

	record := rssItemRecord{FeedID: feed.ID, Title: entry.Title, Link: entry.Link,
		MagnetCount: len(magnets), ProcessedAt: now}
	if len(magnets) == 0 {
		record.Status = "failed"
		if pageErr != nil {
			record.Reason = "资源页打开失败：" + truncate(pageErr.Error(), 140)
		} else {
			record.Reason = "资源页里没找到磁力链接，也没有 .torrent 种子文件（该站可能要登录/过验证才给下载，或磁力靠页面脚本生成）"
		}
		res.Failed++
		res.FailLines = append(res.FailLines,
			fmt.Sprintf("• 《%s》%s", truncate(entry.Title, 60), record.Reason))
		logWarn("RSS 条目失败：%s《%s》，%s", feed.Name, truncate(entry.Title, 80), record.Reason)
		saveRSSItem(feed, entry, record, magnets)
		return
	}
	sc, matched, reason := matchRSSScene(entry, magnets)
	if len(matched) == 0 {
		record.Status = "unmatched"
		record.Reason = reason
		res.Unmatched++
		res.FailLines = append(res.FailLines,
			fmt.Sprintf("• 《%s》未匹配：%s", truncate(entry.Title, 60), truncate(reason, 100)))
		logInfo("RSS 条目未匹配：%s《%s》抓到 %d 条磁力，%s；已记收录记录，手动刷新会重试",
			feed.Name, truncate(entry.Title, 80), len(magnets), reason)
		saveRSSItem(feed, entry, record, magnets)
		return
	}
	for i := range matched {
		matched[i].MatchStatus = "ok"
		matched[i].Imported = true
		rankResource(&matched[i])
	}
	newCount := storeRSSMagnets(feed, sc, matched, entry.Link)
	record.Status = "matched"
	record.SceneSlug, record.SceneTitle = sc.Slug, sc.Title
	record.SceneSite, record.SceneDate = sc.Site, dateOnly(sc.Date)
	record.NewCount = newCount
	res.Matched++
	if newCount > 0 {
		res.NewMagnet += newCount
		if res.lineIdx == nil {
			res.lineIdx, res.lineCount, res.lineHead = map[string]int{}, map[string]int{}, map[string]string{}
		}
		if idx, dup := res.lineIdx[sc.Slug]; dup {
			res.lineCount[sc.Slug] += newCount
			res.Lines[idx] = fmt.Sprintf("%s新增 %d 条", res.lineHead[sc.Slug], res.lineCount[sc.Slug])
		} else {
			res.NewScenes++
			head := fmt.Sprintf("• %s %s《%s》", sc.Site, dateOnly(sc.Date), sc.Title)
			res.lineIdx[sc.Slug] = len(res.Lines)
			res.lineCount[sc.Slug] = newCount
			res.lineHead[sc.Slug] = head
			res.Lines = append(res.Lines, fmt.Sprintf("%s新增 %d 条", head, newCount))
		}
	}
	logInfo("RSS 收录：%s《%s》匹配到 %s，磁力 %d 条（新收录 %d 条，已在场景详情页显示，来源标 RSS）",
		feed.Name, truncate(entry.Title, 80), sceneLogLabel(sc), len(matched), newCount)
	saveRSSItem(feed, entry, record, magnets)
}

func saveRSSItem(feed rssFeed, entry rssEntry, rec rssItemRecord, magnets []Resource) {
	now := time.Now().Unix()
	mb, _ := json.Marshal(magnets)
	_, err := pool.Exec(context.Background(), `
INSERT INTO rss_items(feed_id,guid,link,title,pub_date,status,reason,scene_slug,
  scene_title,scene_site,scene_date,magnet_count,new_count,magnets,first_seen,last_seen,processed_at)
VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$15,$15)
ON CONFLICT(feed_id,guid) DO UPDATE SET link=excluded.link,title=excluded.title,
  pub_date=excluded.pub_date,status=excluded.status,reason=excluded.reason,
  scene_slug=excluded.scene_slug,scene_title=excluded.scene_title,
  scene_site=excluded.scene_site,scene_date=excluded.scene_date,
  magnet_count=excluded.magnet_count,new_count=excluded.new_count,
  magnets=excluded.magnets,last_seen=excluded.last_seen,processed_at=excluded.processed_at`,
		feed.ID, entry.GUID, entry.Link, entry.Title, entry.PubDate, rec.Status,
		rec.Reason, rec.SceneSlug, rec.SceneTitle, rec.SceneSite, rec.SceneDate,
		rec.MagnetCount, rec.NewCount, mb, now)
	if err != nil {
		logWarn("RSS 收录记录保存失败：%s《%s》，原因 %v", feed.Name, truncate(entry.Title, 60), err)
	}
}

// startRSSRefresh launches a refresh unless one is already running.
func startRSSRefresh(feed rssFeed, manual bool) bool {
	if rssProgressOf(feed.ID).Running {
		return false
	}
	rssSetProgress(feed.ID, func(p *rssProgress) {
		*p = rssProgress{Running: true, StartedAt: time.Now().Unix(), Message: "排队中…"}
	})
	go refreshRSSFeed(feed, manual)
	return true
}

// rssScheduler: cron auto-refresh per enabled feed (catches up
// once if the container was off at the slot, like other timers).
func rssScheduler() {
	for {
		time.Sleep(30 * time.Second)
		if pool == nil {
			continue
		}
		now := time.Now()
		for _, feed := range listRSSFeeds() {
			if !feed.Enabled || rssProgressOf(feed.ID).Running {
				continue
			}
			if cronDue(now, feed.LastRun, feed.Cron) {
				logInfo("RSS 自动刷新到点：%s（cron %s），走 NAS 流量", feed.Name, feed.Cron)
				startRSSRefresh(feed, false)
			}
		}
	}
}

// ---------- Telegram notification ----------

type notifyConfig struct {
	Enabled          bool
	Token            string
	ChatID           string
	ThreadID         string
	Success          bool
	Failure          bool
	Redirect         bool
	SuccessTemplate  string
	FailureTemplate  string
	RedirectTemplate string
}

func loadNotifyConfig() notifyConfig {
	cfg := notifyConfig{
		Enabled:  getSetting("notify_enabled", "") != "0",
		Token:    getSetting("tg_bot_token", ""),
		ChatID:   getSetting("tg_chat_id", ""),
		ThreadID: getSetting("tg_thread_id", ""),
		Success:  getSetting("notify_success", "") != "0",
		Failure:  getSetting("notify_failure", "") != "0",
		Redirect: getSetting("notify_redirect", "") != "0",
	}
	cfg.SuccessTemplate = getSetting("notify_success_template", "")
	if strings.TrimSpace(cfg.SuccessTemplate) == "" {
		cfg.SuccessTemplate = defaultNotifySuccessTemplate
	}
	cfg.FailureTemplate = getSetting("notify_failure_template", "")
	if strings.TrimSpace(cfg.FailureTemplate) == "" {
		cfg.FailureTemplate = defaultNotifyFailureTemplate
	}
	cfg.RedirectTemplate = getSetting("notify_redirect_template", "")
	if strings.TrimSpace(cfg.RedirectTemplate) == "" || strings.TrimSpace(cfg.RedirectTemplate) == oldDefaultNotifyRedirectTemplate || strings.TrimSpace(cfg.RedirectTemplate) == oldDefaultNotifyRedirectTemplate2 || strings.TrimSpace(cfg.RedirectTemplate) == oldDefaultNotifyRedirectTemplate3 || strings.TrimSpace(cfg.RedirectTemplate) == oldDefaultNotifyRedirectTemplate4 || strings.TrimSpace(cfg.RedirectTemplate) == oldDefaultNotifyRedirectTemplate5 {
		cfg.RedirectTemplate = defaultNotifyRedirectTemplate
	}
	return cfg
}

var notifyVarRe = regexp.MustCompile(`\{\{\s*([a-z_]+)(?:\s+or\s+'([^']*)')?(?:\s*\|\s*telegram_html\((\d+)\))?\s*\}\}`)

// renderNotifyTemplate fills {{var}} placeholders; values are
// HTML-escaped (the template itself may carry <b> etc. for
// Telegram HTML parse mode). Supports Yori-style
// {{ title or '未知' | telegram_html(128) }}.
func renderNotifyTemplate(tpl string, vars map[string]string) string {
	return renderNotifyTemplateRaw(tpl, vars, nil)
}

// renderNotifyTemplateRaw is renderNotifyTemplate plus rawKeys:
// variables named there are already-escaped Telegram HTML built by
// TPS itself (the redirect {{magnets}} block with 🧲/code)
// and must not be escaped again.
func renderNotifyTemplateRaw(tpl string, vars map[string]string, rawKeys map[string]bool) string {
	out := notifyVarRe.ReplaceAllStringFunc(tpl, func(m string) string {
		sub := notifyVarRe.FindStringSubmatch(m)
		v := vars[sub[1]]
		if v == "" {
			v = sub[2]
		}
		if sub[3] != "" {
			if n, err := strconv.Atoi(sub[3]); err == nil && n > 0 {
				if r := []rune(v); len(r) > n {
					v = string(r[:n]) + "…"
				}
			}
		}
		if rawKeys[sub[1]] {
			return v
		}
		return html.EscapeString(v)
	})
	// Drop lines left empty by an empty {{items}} etc.
	lines := []string{}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

// sendTelegram posts one message. The bot token travels in the
// URL path, so errors are scrubbed of it before returning/logging.
func sendTelegram(cfg notifyConfig, text string) error {
	if cfg.Token == "" {
		return fmt.Errorf("未填写机器人 Token")
	}
	if cfg.ChatID == "" {
		return fmt.Errorf("未填写聊天 ID")
	}
	payload := map[string]any{
		"chat_id": cfg.ChatID, "text": text,
		"parse_mode": "HTML", "disable_web_page_preview": true,
	}
	if tid, err := strconv.ParseInt(strings.TrimSpace(cfg.ThreadID), 10, 64); err == nil && tid > 0 {
		payload["message_thread_id"] = tid
	}
	b, _ := json.Marshal(payload)
	apiURL := "https://api.telegram.org/bot" + cfg.Token + "/sendMessage"
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", apiURL, bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("Telegram 请求构造失败")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := outboundClient(apiURL).Do(req)
	if err != nil {
		return fmt.Errorf("连不上 Telegram：%s", scrubTGToken(err.Error(), cfg.Token))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var d struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	_ = json.Unmarshal(body, &d)
	if !d.OK {
		desc := d.Description
		if desc == "" {
			desc = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return fmt.Errorf("Telegram 返回失败：%s", scrubTGToken(desc, cfg.Token))
	}
	return nil
}

// sendTelegramPhoto uploads the cover bytes with the rendered
// template as caption (Telegram caption limit 1024 chars) and
// has_spoiler=true: Telegram 防偷窥遮罩, the cover shows as
// animated starry particles until tapped.
func sendTelegramPhoto(cfg notifyConfig, photo []byte, caption string) error {
	if cfg.Token == "" {
		return fmt.Errorf("未填写机器人 Token")
	}
	if cfg.ChatID == "" {
		return fmt.Errorf("未填写聊天 ID")
	}
	if r := []rune(caption); len(r) > 1024 {
		caption = string(r[:1023]) + "…"
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("chat_id", cfg.ChatID)
	_ = mw.WriteField("caption", caption)
	_ = mw.WriteField("parse_mode", "HTML")
	_ = mw.WriteField("has_spoiler", "true")
	if tid, err := strconv.ParseInt(strings.TrimSpace(cfg.ThreadID), 10, 64); err == nil && tid > 0 {
		_ = mw.WriteField("message_thread_id", strconv.FormatInt(tid, 10))
	}
	fw, err := mw.CreateFormFile("photo", "cover.jpg")
	if err != nil {
		return fmt.Errorf("Telegram 请求构造失败")
	}
	if _, err := fw.Write(photo); err != nil {
		return fmt.Errorf("Telegram 请求构造失败")
	}
	_ = mw.Close()
	apiURL := "https://api.telegram.org/bot" + cfg.Token + "/sendPhoto"
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", apiURL, &buf)
	if err != nil {
		return fmt.Errorf("Telegram 请求构造失败")
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := outboundClient(apiURL).Do(req)
	if err != nil {
		return fmt.Errorf("连不上 Telegram：%s", scrubTGToken(err.Error(), cfg.Token))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var d struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
	}
	_ = json.Unmarshal(body, &d)
	if !d.OK {
		desc := d.Description
		if desc == "" {
			desc = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return fmt.Errorf("Telegram 返回失败：%s", scrubTGToken(desc, cfg.Token))
	}
	return nil
}

// sceneShareLabel is the canonical head: 片商.YY.MM.DD 片名
// (site spaces removed), e.g. Blacked.25.08.01 片名.
func sceneShareLabel(sc Scene) string {
	site := strings.ReplaceAll(strings.TrimSpace(firstNonEmpty(sc.Site, sc.SiteShort)), " ", "")
	date := strings.TrimSpace(sc.Date)
	if len(date) >= 10 {
		parts := strings.Split(date[:10], "-")
		if len(parts) == 3 && len(parts[0]) == 4 {
			date = parts[0][2:] + "." + parts[1] + "." + parts[2]
		}
	}
	head := site
	if date != "" {
		if head != "" {
			head += "."
		}
		head += date
	}
	if head == "" {
		return strings.TrimSpace(sc.Title)
	}
	return head + " " + strings.TrimSpace(sc.Title)
}

// redirectMagnetEntries formats each redirected magnet as
// "🧲 名称" with the magnet link itself in a <pre> code block on the
// next line, so in Telegram it can be tap-copied and pasted into
// a downloader. Deduped by magnet link (name fallback).
func redirectMagnetEntries(magnets []Resource) []string {
	sorted := append([]Resource{}, magnets...)
	sortResources(sorted)
	entries := []string{}
	seen := map[string]bool{}
	for _, r := range sorted {
		name := strings.TrimSpace(r.Name)
		link := strings.TrimSpace(r.Magnet)
		key := link
		if key == "" {
			key = name
		}
		if key == "" || seen[key] {
			continue
		}
		seen[key] = true
		if name == "" {
			name = link
		}
		entry := "🧲 " + html.EscapeString(name)
		if link != "" {
			entry += "\n<pre>" + html.EscapeString(link) + "</pre>"
		}
		entries = append(entries, entry)
	}
	return entries
}

// redirectMagnetsBlock shows only the best magnet (entries are
// best-first): 🧲 name + code-block link, no fold/blockquote —
// the total count is in the template summary line.
func redirectMagnetsBlock(entries []string) string {
	if len(entries) == 0 {
		return ""
	}
	return entries[0]
}

// redirectNotifyTexts splits an oversize redirect message into
// Telegram-sized texts (4096 chars) at magnet boundaries, each
// chunk keeping the fold. Header is the template rendered with
// {{magnets}} empty; later chunks get a （续） marker.
func redirectNotifyTexts(header string, entries []string) []string {
	texts := []string{}
	var group []string
	head := header
	flush := func() {
		if len(group) == 0 {
			return
		}
		text := head
		if text != "" {
			text += "\n"
		}
		text += redirectMagnetsBlock(group)
		texts = append(texts, text)
		group = nil
		head = "（续）"
	}
	for _, e := range entries {
		trial := append(append([]string{}, group...), e)
		if len(group) > 0 && len([]rune(head+"\n"+redirectMagnetsBlock(trial))) > 4000 {
			flush()
		}
		group = append(group, e)
	}
	flush()
	return texts
}

// sceneDetailURL builds the TPS detail-page URL for a scene from
// the origin captured when the user last opened TPS in a browser
// (site_origin setting). Empty until TPS has been opened once.
func sceneDetailURL(sc Scene) string {
	origin := siteOrigin()
	slug := firstNonEmpty(sc.Slug, sc.ID)
	if origin == "" || slug == "" {
		return ""
	}
	return origin + "/scenes/" + url.PathEscape(slug)
}

// sceneLinkHTML is the redirect title line: 片商.日期 片名 as a
// Telegram link to the TPS scene detail page; plain text when no
// origin is known yet.
func sceneLinkHTML(sc Scene) string {
	label := html.EscapeString(sceneShareLabel(sc))
	if u := sceneDetailURL(sc); u != "" {
		return `<a href="` + html.EscapeString(u) + `">` + label + `</a>`
	}
	return label
}

// siteOrigin is the TPS origin captured when the user last
// opened TPS in a browser (site_origin setting).
func siteOrigin() string {
	return strings.TrimRight(strings.TrimSpace(getSetting("site_origin", "")), "/")
}

// performerDetailURL builds the TPS performer detail-page URL;
// empty until TPS has been opened once in a browser.
func performerDetailURL(p Performer) string {
	origin := siteOrigin()
	key := strings.TrimSpace(p.Slug)
	if key == "" && p.ID != 0 {
		key = strconv.FormatInt(p.ID, 10)
	}
	if key == "" {
		key = strings.TrimSpace(p.Name)
	}
	if origin == "" || key == "" {
		return ""
	}
	return origin + "/performers/" + url.PathEscape(key)
}

// tgGenderIcon maps every TPS gender value to the icon shown
// before a performer in the Telegram redirect block (approved
// preview, 2027-01-02): female ♀️ / male ♂️ / transgender
// (female and male) ⚧️ / non-binary ◐ / intersex ⚥ / unknown ?.
// Telegram text cannot be coloured, so these are symbols only.
func tgGenderIcon(gender string) string {
	g := strings.ToUpper(strings.NewReplacer(" ", "_", "-", "_").Replace(strings.TrimSpace(gender)))
	switch {
	case strings.Contains(g, "TRANS") || g == "MTF" || g == "FTM":
		return "⚧️"
	case strings.Contains(g, "NON_BINARY") || g == "NB" || strings.Contains(g, "NONBINARY"):
		return "◐"
	case strings.Contains(g, "INTERSEX"):
		return "⚥"
	case g == "FEMALE" || strings.HasSuffix(g, "_FEMALE") || g == "F" || g == "WOMAN":
		return "♀️"
	case g == "MALE" || strings.HasSuffix(g, "_MALE") || g == "M" || g == "MAN":
		return "♂️"
	default:
		return "?"
	}
}

// performersBlockHTML is the performer block under the redirect
// title (user, 2027-01-02): one line per performer, gender icon
// + name linking to the TPS performer detail page. Everyone sits
// in ONE expandable blockquote so the block never breaks in two
// and the rest folds away (not spoiler-masked). Telegram folds
// an expandable blockquote to its first 3 lines, so line 3 is a
// zero-width placeholder: collapsed, only the first 2 performers
// show; expanding reveals everyone else below the blank line.
// The block carries its own leading newline so the default
// template can sit it right after {{scene_link}} with no blank
// line when a scene has no performers.
func performersBlockHTML(sc Scene) string {
	list := sc.PerformerList
	if len(list) == 0 {
		for _, name := range sc.Performers {
			list = append(list, Performer{Name: name})
		}
	}
	lines := []string{}
	seen := map[string]bool{}
	for _, p := range list {
		name := strings.TrimSpace(p.Name)
		if name == "" {
			continue
		}
		key := strings.ToLower(firstNonEmpty(strings.TrimSpace(p.Slug), name))
		if seen[key] {
			continue
		}
		seen[key] = true
		line := tgGenderIcon(p.Gender) + " " + html.EscapeString(name)
		if u := performerDetailURL(p); u != "" {
			line = tgGenderIcon(p.Gender) + ` <a href="` + html.EscapeString(u) + `">` + html.EscapeString(name) + `</a>`
		}
		lines = append(lines, line)
	}
	if len(lines) == 0 {
		return ""
	}
	if len(lines) <= 2 {
		return "\n<blockquote>" + strings.Join(lines, "\n") + "</blockquote>"
	}
	return "\n<blockquote expandable>" + strings.Join(lines[:2], "\n") +
		"\n\u200b\n" + strings.Join(lines[2:], "\n") + "</blockquote>"
}

// ensurePerformersBlock puts the performer block under the
// title line when a customised redirect template does not
// place {{performers_block}} itself, so the block the user
// asked for never silently disappears.
func ensurePerformersBlock(tpl, rendered, block string) string {
	if block == "" || strings.Contains(tpl, "performers_block") {
		return rendered
	}
	if i := strings.Index(rendered, "\n"); i >= 0 {
		return rendered[:i] + block + rendered[i:]
	}
	return rendered + block
}

// originLinkHTML is the 原场景 segment after ✅转投成功:
// " · 原场景：片商.日期 片名" as a link to the scene the
// resource was found under (the mismatch origin); plain text
// when no origin URL is known, empty when the origin scene
// itself is unknown (history sweep without a recorded origin).
func originLinkHTML(from Scene) string {
	label := strings.TrimSpace(sceneShareLabel(from))
	if label == "" && sceneSlugOf(from) == "" {
		return ""
	}
	if label == "" {
		label = sceneSlugOf(from)
	}
	text := "原场景：" + html.EscapeString(label)
	if u := sceneDetailURL(from); u != "" {
		return ` · <a href="` + html.EscapeString(u) + `">` + text + `</a>`
	}
	return " · " + text
}

// lookupRedirectOrigin recovers the origin scene for a history
// sweep notification from mismatch_redirects (a non-history
// from_slug recorded for one of the magnets) + scene_cache.
func lookupRedirectOrigin(magnets []Resource) Scene {
	if pool == nil {
		return Scene{}
	}
	for _, r := range magnets {
		var slug string
		err := pool.QueryRow(context.Background(),
			`SELECT from_slug FROM mismatch_redirects
			 WHERE hash=$1 AND from_slug<>'' AND from_slug<>$2
			 LIMIT 1`, strings.ToLower(r.Hash), historyRedirectFrom).Scan(&slug)
		if err != nil || slug == "" {
			continue
		}
		sc := Scene{Slug: slug}
		var data []byte
		if pool.QueryRow(context.Background(),
			`SELECT data FROM scene_cache WHERE slug=$1`, slug).Scan(&data) == nil {
			var cached Scene
			if json.Unmarshal(data, &cached) == nil {
				cached.Slug = slug
				return cached
			}
		}
		return sc
	}
	// Fallback: find a resource_cache row where this magnet sits
	// as mismatch and resolve that row's scene — every redirect
	// notification must carry 原场景 (user, 2027-01-02).
	for _, r := range magnets {
		h := strings.ToLower(strings.TrimSpace(r.Hash))
		if h == "" {
			continue
		}
		rows, err := pool.Query(context.Background(), `
SELECT code FROM resource_cache
WHERE EXISTS (SELECT 1 FROM jsonb_array_elements(
  CASE WHEN jsonb_typeof(data->'items')='array' THEN data->'items' ELSE '[]'::jsonb END) e
  WHERE lower(COALESCE(e->>'hash',''))=$1 AND e->>'match_status'='mismatch')`, h)
		if err != nil {
			continue
		}
		for rows.Next() {
			var code string
			if rows.Scan(&code) == nil {
				if o := resolveOriginScene(code); sceneSlugOf(o) != "" {
					rows.Close()
					return o
				}
			}
		}
		rows.Close()
	}
	return Scene{}
}

// notifyRedirect sends one Telegram message per redirected
// scene: cover photo on top, then the redirect template
// (default: 片商.日期 片名 / 演员块（同一块最多露2位、其余折叠）/ ✅转投成功 / 共转投N条 /
// 最优一条🧲名称+代码块磁力). Gated by the master switch and its own
// 转投通知 switch.
func notifyRedirect(sc Scene, from Scene, magnets []Resource, source string) {
	if len(magnets) == 0 {
		return
	}
	cfg := loadNotifyConfig()
	if !cfg.Redirect {
		return
	}
	if !cfg.Enabled || cfg.Token == "" || cfg.ChatID == "" {
		logWarn("TG 转投通知未发送：%s 转投了 %d 条，但%s；到设置 → 通知里检查",
			sceneLogLabel(sc), len(magnets), map[bool]string{
				true:  "通知总开关关着",
				false: "机器人 Token 或聊天 ID 没填",
			}[!cfg.Enabled])
		return
	}
	if sceneSlugOf(from) == "" {
		from = lookupRedirectOrigin(magnets)
	}
	if sceneSlugOf(from) == "" {
		// Every redirect notification carries 原场景 (user,
		// 2027-01-02); if the origin truly cannot be resolved
		// say so in the message and log it, never silently omit.
		logWarn("TG 转投通知原场景未解析到：%s 转投了 %d 条，磁力原来挂在哪部场景没查到", sceneLogLabel(sc), len(magnets))
		from = Scene{Title: "未知（原来挂的场景没查到）"}
	}
	entries := redirectMagnetEntries(magnets)
	vars := map[string]string{
		"scene_label":      sceneShareLabel(sc),
		"scene_link":       sceneLinkHTML(sc),
		"performers_block": performersBlockHTML(sc),
		"origin_link":      originLinkHTML(from),
		"origin_label":     sceneShareLabel(from),
		"origin_url":       sceneDetailURL(from),
		"scene_url":        sceneDetailURL(sc),
		"title":            sc.Title, "site": firstNonEmpty(sc.Site, sc.SiteShort),
		"date": sc.Date, "performers": strings.Join(sc.Performers, ", "),
		"magnets": redirectMagnetsBlock(entries),
		"count":   strconv.Itoa(len(entries)),
		"source":  source,
		"time":    time.Now().Format("2006-01-02 15:04"),
	}
	text := renderNotifyTemplateRaw(cfg.RedirectTemplate, vars, map[string]bool{"magnets": true, "scene_link": true, "performers_block": true, "origin_link": true})
	text = ensurePerformersBlock(cfg.RedirectTemplate, text, vars["performers_block"])
	if vars["origin_link"] != "" && !strings.Contains(text, "原场景") {
		text += "\n" + strings.TrimSpace(vars["origin_link"])
	}
	poster := posterLargeURL(strings.TrimSpace(sc.Poster))
	// A photo caption caps at 1024 chars; name+code-block magnets
	// blow past that fast. Oversize: cover with a short caption,
	// then the magnet as a text message — never truncate
	// a magnet link mid-way.
	headerVars := map[string]string{}
	for k, v := range vars {
		headerVars[k] = v
	}
	headerVars["magnets"] = ""
	header := renderNotifyTemplateRaw(cfg.RedirectTemplate, headerVars, map[string]bool{"magnets": true, "scene_link": true, "performers_block": true, "origin_link": true})
	header = ensurePerformersBlock(cfg.RedirectTemplate, header, vars["performers_block"])
	sendTexts := func() error {
		if len([]rune(text)) <= 4000 {
			return sendTelegram(cfg, text)
		}
		for _, chunk := range redirectNotifyTexts(header, entries) {
			if err := sendTelegram(cfg, chunk); err != nil {
				return err
			}
		}
		return nil
	}
	// Cover goes out with Telegram spoiler （防偷窥）: starry
	// particles until tapped, then the real cover shows.
	var masked []byte
	if poster != "" {
		var merr error
		if masked, merr = fetchCoverJPEG(poster); merr != nil {
			logWarn("TG 转投通知封面下载失败：%s，原因 %v；改发纯文字", sceneLogLabel(sc), merr)
		}
	}
	var err error
	if masked != nil && len([]rune(text)) <= 1024 {
		err = sendTelegramPhoto(cfg, masked, text)
		if err != nil {
			logWarn("TG 转投通知封面发送失败：%s，原因 %v；改发纯文字", sceneLogLabel(sc), err)
			err = sendTexts()
		}
	} else if masked != nil {
		if err = sendTelegramPhoto(cfg, masked, header); err != nil {
			logWarn("TG 转投通知封面发送失败：%s，原因 %v；改发纯文字", sceneLogLabel(sc), err)
		}
		err = sendTexts()
	} else {
		err = sendTexts()
	}
	if err != nil {
		logWarn("TG 转投通知发送失败：%s 转投 %d 条，原因 %v；先检查机器人 Token、聊天 ID 和 NAS 代理", sceneLogLabel(sc), len(magnets), err)
	} else {
		logInfo("TG 转投通知已发送：%s 转投成功 %d 条磁力（防偷窥封面+模板），走 NAS 流量", sceneLogLabel(sc), len(magnets))
	}
}

func scrubTGToken(s, token string) string {
	if token != "" {
		s = strings.ReplaceAll(s, token, "***")
	}
	return s
}

// notifyRSSBatch sends the per-refresh summary when this feed's
// own 启用通知 switch is on: after processing finishes a summary
// always goes out, even when nothing new was collected or every
// item was unmatched (previously success needed new magnets and
// failure needed failed items, so an all-unmatched batch sent
// nothing at all). The global 通知 settings (master switch,
// token/chat, success/failure type switches) still apply.
func notifyRSSBatch(res rssBatchResult) {
	if !res.Feed.Notify {
		logInfo("TG 通知未发送：RSS「%s」自己的「启用通知」开关关着，处理完不发汇总", res.Feed.Name)
		return
	}
	cfg := loadNotifyConfig()
	if !cfg.Enabled || cfg.Token == "" || cfg.ChatID == "" {
		logWarn("TG 通知未发送：RSS「%s」处理完本应发汇总，但%s；到设置 → 通知里检查",
			res.Feed.Name, map[bool]string{
				true:  "通知总开关关着",
				false: "机器人 Token 或聊天 ID 没填",
			}[!cfg.Enabled])
		return
	}
	capLines := func(lines []string) string {
		seen := map[string]bool{}
		uniq := lines[:0]
		for _, l := range lines {
			if !seen[l] {
				seen[l] = true
				uniq = append(uniq, l)
			}
		}
		lines = uniq
		if len(lines) > 10 {
			return strings.Join(lines[:10], "\n") +
				fmt.Sprintf("\n…等共 %d 条，详情看收录记录", len(lines))
		}
		return strings.Join(lines, "\n")
	}
	vars := map[string]string{
		"feed_name": res.Feed.Name, "total": strconv.Itoa(res.Total),
		"new_scenes": strconv.Itoa(res.NewScenes), "new_magnets": strconv.Itoa(res.NewMagnet),
		"matched": strconv.Itoa(res.Matched), "unmatched": strconv.Itoa(res.Unmatched),
		"failed": strconv.Itoa(res.Failed), "skipped": strconv.Itoa(res.Skipped),
		"items": capLines(res.Lines), "reason": res.Reason,
		"time": time.Now().Format("2006-01-02 15:04"),
	}
	failure := res.Err != nil || res.Failed > 0
	// Summary (success template): always when there is no failure
	// to report, and also alongside a failure when new magnets
	// were collected.
	if cfg.Success && (res.NewMagnet > 0 || !failure) {
		if res.NewMagnet == 0 && res.Unmatched > 0 {
			vars["items"] = capLines(res.FailLines)
		}
		text := renderNotifyTemplate(cfg.SuccessTemplate, vars)
		if err := sendTelegram(cfg, text); err != nil {
			logWarn("TG 通知发送失败：RSS「%s」处理汇总，原因 %v；先检查机器人 Token、聊天 ID 和 NAS 代理", res.Feed.Name, err)
		} else {
			logInfo("TG 通知已发送：RSS「%s」处理汇总（共 %d 条，新收录 %d 部 / %d 条磁力，未匹配 %d 条，失败 %d 条），走 NAS 流量",
				res.Feed.Name, res.Total, res.NewScenes, res.NewMagnet, res.Unmatched, res.Failed)
		}
	} else if !cfg.Success {
		logInfo("TG 通知未发送：RSS「%s」处理汇总属于成功通知，设置 → 通知里「收录成功」开关关着", res.Feed.Name)
	}
	if cfg.Failure && failure {
		vars["items"] = capLines(res.FailLines)
		if vars["reason"] == "" {
			vars["reason"] = fmt.Sprintf("%d 条失败，详情见上面逐条", res.Failed)
		}
		text := renderNotifyTemplate(cfg.FailureTemplate, vars)
		if err := sendTelegram(cfg, text); err != nil {
			logWarn("TG 通知发送失败：RSS「%s」失败汇总，原因 %v；先检查机器人 Token、聊天 ID 和 NAS 代理", res.Feed.Name, err)
		} else {
			logInfo("TG 通知已发送：RSS「%s」失败汇总（失败 %d 条），走 NAS 流量", res.Feed.Name, res.Failed)
		}
	} else if failure && !cfg.Failure {
		logInfo("TG 通知未发送：RSS「%s」失败汇总属于失败通知，设置 → 通知里「收录失败」开关关着", res.Feed.Name)
	}
}

// ---------- HTTP handlers ----------

func rssHandler(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == "GET":
		feeds := listRSSFeeds()
		progress := map[string]rssProgress{}
		for _, f := range feeds {
			progress[strconv.FormatInt(f.ID, 10)] = rssProgressOf(f.ID)
		}
		sendJSON(w, 200, map[string]any{
			"feeds": feeds, "progress": progress,
			"items": recentRSSItems(100), "default_cron": defaultRSSFeedCron,
		})
	case r.Method == "POST":
		var f rssFeed
		if err := bodyJSON(r, &f); err != nil {
			sendErr(w, err)
			return
		}
		saved, err := saveRSSFeed(f)
		if err != nil {
			sendErr(w, err)
			return
		}
		logInfo("RSS 已保存：%s，地址 %s，%s，通知%s，自动刷新 cron %s（下次 %s）",
			saved.Name, logHostPath(saved.URL), logOnOff(saved.Enabled), logOnOff(saved.Notify), saved.Cron, saved.NextRun)
		sendJSON(w, 200, saved)
	case r.Method == "DELETE":
		id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
		feed, _ := getRSSFeed(id)
		if _, err := pool.Exec(context.Background(), `DELETE FROM rss_feeds WHERE id=$1`, id); err != nil {
			sendErr(w, err)
			return
		}
		_, _ = pool.Exec(context.Background(), `DELETE FROM rss_items WHERE feed_id=$1`, id)
		logInfo("RSS 已删除：%s（已收录进场景的资源保留，不受影响）", feed.Name)
		sendJSON(w, 200, map[string]any{"ok": true})
	default:
		sendJSON(w, 405, map[string]any{"error": "方法不支持"})
	}
}

func rssRefreshHandler(w http.ResponseWriter, r *http.Request) {
	var d struct {
		ID int64 `json:"id"` // 0 = all enabled feeds
	}
	_ = bodyJSON(r, &d)
	started := []string{}
	if d.ID > 0 {
		feed, ok := getRSSFeed(d.ID)
		if !ok {
			sendErr(w, fmt.Errorf("RSS 不存在"))
			return
		}
		if startRSSRefresh(feed, true) {
			started = append(started, feed.Name)
		}
	} else {
		for _, feed := range listRSSFeeds() {
			if feed.Enabled && startRSSRefresh(feed, true) {
				started = append(started, feed.Name)
			}
		}
	}
	if len(started) == 0 {
		sendJSON(w, 200, map[string]any{"ok": true, "started": started,
			"message": "没有可刷新的 RSS（都在刷新中，或没有启用的 RSS）"})
		return
	}
	logInfo("RSS 手动刷新已开始：%s，后台逐条抓磁力匹配，关掉页面也不停", strings.Join(started, "、"))
	sendJSON(w, 200, map[string]any{"ok": true, "started": started})
}

func notifyHandler(w http.ResponseWriter, r *http.Request) {
	cfg := loadNotifyConfig()
	switch {
	case r.Method == "GET":
		sendJSON(w, 200, map[string]any{
			"enabled": cfg.Enabled, "token_set": cfg.Token != "",
			"chat_id": cfg.ChatID, "thread_id": cfg.ThreadID,
			"success": cfg.Success, "failure": cfg.Failure, "redirect": cfg.Redirect,
			"success_template":          cfg.SuccessTemplate,
			"failure_template":          cfg.FailureTemplate,
			"default_success_template":  defaultNotifySuccessTemplate,
			"default_failure_template":  defaultNotifyFailureTemplate,
			"redirect_template":         cfg.RedirectTemplate,
			"default_redirect_template": defaultNotifyRedirectTemplate,
			"variables":                 notifyVariables,
		})
	case r.Method == "POST":
		var d map[string]any
		if err := bodyJSON(r, &d); err != nil {
			sendErr(w, err)
			return
		}
		boolSetting := func(key string) {
			if v, ok := d[key].(bool); ok {
				setSetting(key, map[bool]string{true: "1", false: "0"}[v])
			}
		}
		boolSetting("notify_enabled")
		boolSetting("notify_success")
		boolSetting("notify_failure")
		boolSetting("notify_redirect")
		if v, ok := d["tg_token"].(string); ok && strings.TrimSpace(v) != "" {
			setSetting("tg_bot_token", strings.TrimSpace(v))
		}
		if v, ok := d["clear_token"].(bool); ok && v {
			setSetting("tg_bot_token", "")
		}
		for _, k := range []string{"tg_chat_id", "tg_thread_id",
			"notify_success_template", "notify_failure_template", "notify_redirect_template"} {
			if v, ok := d[k].(string); ok {
				setSetting(k, v)
			}
		}
		saved := loadNotifyConfig()
		logInfo("通知设置已保存：TG 通知%s，机器人 Token %s，聊天 ID %s，话题 ID %s，成功通知%s，失败通知%s，转投通知%s；Token 只记录已更新，不记录内容",
			logOnOff(saved.Enabled), logConfigured(saved.Token != ""),
			logConfigured(saved.ChatID != ""), logConfigured(saved.ThreadID != ""),
			logOnOff(saved.Success), logOnOff(saved.Failure), logOnOff(saved.Redirect))
		sendJSON(w, 200, map[string]any{"ok": true, "token_set": saved.Token != ""})
	default:
		sendJSON(w, 405, map[string]any{"error": "方法不支持"})
	}
}

func notifyTestHandler(w http.ResponseWriter, r *http.Request) {
	cfg := loadNotifyConfig()
	var d map[string]string
	_ = bodyJSON(r, &d)
	if v := strings.TrimSpace(d["tg_token"]); v != "" {
		cfg.Token = v
	}
	if v := strings.TrimSpace(d["tg_chat_id"]); v != "" {
		cfg.ChatID = v
	}
	if v, ok := d["tg_thread_id"]; ok {
		cfg.ThreadID = strings.TrimSpace(v)
	}
	tpl := cfg.SuccessTemplate
	if d["kind"] == "redirect" {
		tpl = cfg.RedirectTemplate
	}
	if v := strings.TrimSpace(d["template"]); v != "" {
		tpl = v
	}
	vars := map[string]string{
		"feed_name": "示例 RSS", "total": "12", "new_scenes": "2",
		"new_magnets": "5", "matched": "9", "unmatched": "2",
		"failed": "1", "skipped": "3",
		"items":  "• Vixen 2027-01-01《示例场景》新增 3 条\n• Brazzers 2027-01-01《另一个示例》新增 2 条",
		"reason": "示例原因", "time": time.Now().Format("2006-01-02 15:04"),
		"title": "示例场景", "site": "Vixen", "date": "2027-01-01",
		"performers": "示例演员 A, 示例演员 B, 示例演员 C",
		"performers_block": performersBlockHTML(Scene{PerformerList: []Performer{
			{Name: "示例演员 A", Slug: "example-performer-a", Gender: "FEMALE"},
			{Name: "示例演员 B", Slug: "example-performer-b", Gender: "MALE"},
			{Name: "示例演员 C", Slug: "example-performer-c", Gender: "TRANSGENDER_FEMALE"},
		}}),
		"scene_label": "Blacked.25.08.01 示例片名", "count": "4",
		"scene_link":   sceneLinkHTML(Scene{Site: "Blacked", Date: "2025-08-01", Title: "示例片名", Slug: "example-title"}),
		"scene_url":    sceneDetailURL(Scene{Slug: "example-title"}),
		"origin_link":  originLinkHTML(Scene{Site: "Blacked", Date: "2025-07-01", Title: "原示例片名", Slug: "example-origin"}),
		"origin_label": "Blacked.25.07.01 原示例片名",
		"origin_url":   sceneDetailURL(Scene{Slug: "example-origin"}),
		"source":       "转投 · ThePirateBay",
		"magnets": redirectMagnetsBlock(redirectMagnetEntries([]Resource{
			{Name: "Blacked.25.08.01.Example.XXX.2160p", Magnet: "magnet:?xt=urn:btih:0123456789ABCDEF0123456789ABCDEF01234567&dn=Blacked.25.08.01.Example.XXX.2160p"},
			{Name: "Blacked.25.08.01.Example.XXX.1080p", Magnet: "magnet:?xt=urn:btih:1123456789ABCDEF0123456789ABCDEF01234567&dn=Blacked.25.08.01.Example.XXX.1080p"},
			{Name: "Blacked.25.08.01.Example.XXX.720p", Magnet: "magnet:?xt=urn:btih:2123456789ABCDEF0123456789ABCDEF01234567&dn=Blacked.25.08.01.Example.XXX.720p"},
			{Name: "Blacked.25.08.01.Example.XXX.SD", Magnet: "magnet:?xt=urn:btih:3123456789ABCDEF0123456789ABCDEF01234567&dn=Blacked.25.08.01.Example.XXX.SD"},
		})),
	}
	text := "🧪 <b>TPS 通知测试</b>\n" + renderNotifyTemplateRaw(tpl, vars, map[string]bool{"magnets": true, "scene_link": true, "performers_block": true, "origin_link": true})
	var sendErr error
	if d["kind"] == "redirect" && strings.TrimSpace(d["poster"]) != "" {
		masked, merr := fetchCoverJPEG(strings.TrimSpace(d["poster"]))
		if merr == nil {
			sendErr = sendTelegramPhoto(cfg, masked, text)
		}
		if sendErr != nil || masked == nil {
			sendErr = sendTelegram(cfg, text)
		}
	} else {
		sendErr = sendTelegram(cfg, text)
	}
	if err := sendErr; err != nil {
		logWarn("TG 通知测试失败：原因 %v；先检查机器人 Token、聊天 ID（机器人要先被拉进群/被私聊过）和 NAS 代理", err)
		sendJSON(w, 200, map[string]any{"ok": false, "message": err.Error()})
		return
	}
	logInfo("TG 通知测试成功：测试消息已发到聊天，走 NAS 流量")
	sendJSON(w, 200, map[string]any{"ok": true, "message": "测试消息已发送，去 Telegram 看看"})
}
