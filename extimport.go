package main

// External resource import: resources crawled from other sites
// (番号/片名/片商+日期/演员 + magnet) merged into the permanent
// resource cache. See IMPORT.md for the template and worked
// examples of what matches a scene and what cannot.
//
// Matching is by identity aliases, not by searching TPDB at import
// time: each imported scene is stored under every strong alias it
// carries (code, site+date, exact title, performer+title,
// site+title), and opening a scene looks up the same aliases
// derived from the TPDB scene. Any one strong alias hitting is
// enough; weak identity (performer only, site only, date only,
// magnet only) cannot be assigned to a scene and is skipped with
// a reason count. Imported items merge by hash with whatever is
// already cached for the scene — existing resources are kept.

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

//go:embed examples/import-template.json
var importTemplateJSON []byte

//go:embed examples/import-examples.json
var importExamplesJSON []byte

//go:embed examples/import-template.csv
var importTemplateCSV []byte

const (
	externalImportFormat  = "tps-external-resources"
	externalImportVersion = 1
)

// stringList accepts a JSON string or array of strings; a string is
// split on ; | / 、 and commas that are not part of a name list in
// CSV form (performers in JSON should prefer the array form).
type stringList []string

func (s *stringList) UnmarshalJSON(b []byte) error {
	var arr []string
	if json.Unmarshal(b, &arr) == nil {
		*s = arr
		return nil
	}
	var one string
	if err := json.Unmarshal(b, &one); err != nil {
		return err
	}
	*s = splitNameList(one)
	return nil
}

func splitNameList(s string) []string {
	parts := regexp.MustCompile(`[;|/、，]+`).Split(s, -1)
	out := []string{}
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// flexSize accepts a byte count or a human size ("2.1 GB").
type flexSize int64

func (f *flexSize) UnmarshalJSON(b []byte) error {
	var n int64
	if json.Unmarshal(b, &n) == nil {
		*f = flexSize(n)
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	*f = flexSize(parseSize(s))
	return nil
}

// externalEntry is one crawled resource (or one scene with several
// nested resources). Identity fields decide which TPDB scene it
// belongs to; magnet/hash is the resource itself. Note/Expect are
// documentation fields in the example file and are ignored.
type externalEntry struct {
	Code       string          `json:"code"`
	Title      string          `json:"title"`
	Site       string          `json:"site"`
	Studio     string          `json:"studio"`
	Date       string          `json:"date"`
	Performer  string          `json:"performer"`
	Performers stringList      `json:"performers"`
	Magnet     string          `json:"magnet"`
	Magnets    stringList      `json:"magnets"`
	Hash       string          `json:"hash"`
	Name       string          `json:"name"`
	Size       flexSize        `json:"size"`
	SizeBytes  int64           `json:"size_bytes"`
	Source     string          `json:"source"`
	PageURL    string          `json:"page_url"`
	URL        string          `json:"url"`
	Resources  []externalEntry `json:"resources"`
	Note       string          `json:"note"`
	Expect     string          `json:"expect"`
	// SceneSlug is internal only (never read from an import
	// file): RSS / plugin-test / mismatch-redirect collection
	// already knows the exact TPDB scene it matched, so its
	// magnets must be stored under that scene alone. Storing
	// them under the fuzzy identity aliases (title, site+date,
	// performer+title...) leaked them onto OTHER scenes that
	// share a title or a site+date: opening such a scene merged
	// the alias row in and migrateCachedResult marked the
	// imported row "ok" without re-verifying, so a different
	// film showed this magnet as a matched resource.
	SceneSlug string `json:"-"`
	// SceneID is the same pin by TPDB uuid, for scenes whose
	// slug is missing on one side (list card vs matched scene).
	SceneID string `json:"-"`
	// MatchNote is internal only: the weak-match label
	// （缺日期/缺标题/日期早一天…) a known-scene collection
	// matched under, carried onto the stored row so the
	// detail page shows the label and sorts it last among
	// the matched.
	MatchNote string `json:"-"`
}

type externalImport struct {
	Format  string          `json:"format"`
	Version int             `json:"version"`
	Source  string          `json:"source"`
	Items   []externalEntry `json:"items"`
}

// flatten expands nested resources, inheriting identity fields.
func (e externalEntry) flatten() []externalEntry {
	if len(e.Resources) == 0 {
		return []externalEntry{e}
	}
	out := []externalEntry{}
	for _, r := range e.Resources {
		if r.Code == "" {
			r.Code = e.Code
		}
		if r.Title == "" {
			r.Title = e.Title
		}
		if r.Site == "" {
			r.Site = e.Site
		}
		if r.Studio == "" {
			r.Studio = e.Studio
		}
		if r.Date == "" {
			r.Date = e.Date
		}
		if len(r.Performers) == 0 {
			r.Performers = e.Performers
		}
		if r.Performer == "" {
			r.Performer = e.Performer
		}
		if r.Source == "" {
			r.Source = e.Source
		}
		if r.SceneSlug == "" {
			r.SceneSlug = e.SceneSlug
		}
		if r.SceneID == "" {
			r.SceneID = e.SceneID
		}
		out = append(out, r.flatten()...)
	}
	return out
}

func (e externalEntry) site() string { return firstNonEmpty(e.Site, e.Studio) }

func (e externalEntry) performers() []string {
	out := []string{}
	seen := map[string]bool{}
	for _, p := range append([]string{e.Performer}, e.Performers...) {
		if p = strings.TrimSpace(p); p != "" && !seen[strings.ToLower(p)] {
			seen[strings.ToLower(p)] = true
			out = append(out, p)
		}
	}
	return out
}

// normalizeImportDate accepts YYYY-MM-DD, YYYY.MM.DD, YYYY/MM/DD,
// YYYYMMDD and YY.MM.DD / YY-MM-DD (western scene-code order,
// 20xx). Other orders (MM.DD.YY, DD.MM.YY) are NOT guessed: they
// parse as YY.MM.DD and will simply not match — see IMPORT.md.
func normalizeImportDate(s string) string {
	s = strings.TrimSpace(s)
	if m := regexp.MustCompile(`^(\d{4})[-./](\d{1,2})[-./](\d{1,2})$`).FindStringSubmatch(s); m != nil {
		return fmt.Sprintf("%s-%02s-%02s", m[1], pad2(m[2]), pad2(m[3]))
	}
	if m := regexp.MustCompile(`^(\d{4})(\d{2})(\d{2})$`).FindStringSubmatch(s); m != nil {
		return m[1] + "-" + m[2] + "-" + m[3]
	}
	if m := regexp.MustCompile(`^(\d{2})[-./](\d{1,2})[-./](\d{1,2})$`).FindStringSubmatch(s); m != nil {
		return fmt.Sprintf("20%s-%02s-%02s", m[1], pad2(m[2]), pad2(m[3]))
	}
	return ""
}

func pad2(s string) string {
	if len(s) == 1 {
		return "0" + s
	}
	return s
}

// identityAliases builds the strong alias keys for one identity.
// The same builder runs on imported entries and on TPDB scenes, so
// both sides meet on identical keys. Normalization removes case,
// spaces and punctuation (ABC-123 = abc_123 = ABC123), but does
// not remove leading zeros or translate names.
func identityAliases(code, title, site, date string, performers []string) []string {
	seen := map[string]bool{}
	out := []string{}
	add := func(kind, v string) {
		if v = normKey(v); len(v) >= 3 && !seen[kind+":"+v] {
			seen[kind+":"+v] = true
			out = append(out, "import:"+kind+":"+v)
		}
	}
	iso := normalizeImportDate(date)
	add("code", code)
	if site != "" && iso != "" {
		compact := strings.ReplaceAll(iso, "-", "")
		add("sitedate", site+compact)     // site + YYYYMMDD
		add("sitedate", site+compact[2:]) // site + YYMMDD
		add("code", site+"."+compact[2:4]+"."+compact[4:6]+"."+compact[6:8])
	}
	// A title that normalizes away (e.g. Chinese-only) must not
	// degrade site+title / performer+title into site-only or
	// performer-only keys, which would match unrelated scenes.
	if len(normKey(title)) >= 3 {
		add("title", title)
		if site != "" {
			add("sitetitle", site+" "+title)
		}
		for _, p := range performers {
			add("perftitle", p+" "+title)
		}
	}
	for _, p := range performers {
		if site != "" && iso != "" {
			add("perfsitedate", p+" "+site+" "+strings.ReplaceAll(iso, "-", ""))
		}
	}
	return out
}

// sceneSlugAliasKey is the one cache key for magnets collected
// for a known TPDB scene (RSS / plugin test / redirect). Only
// that scene's own slug/id derives it on the read side, so the
// magnet can never surface on a same-title or same-site+date
// scene the way the fuzzy identity aliases could.
func sceneSlugAliasKey(slug string) string {
	return "import:slug:" + strings.ToLower(strings.TrimSpace(slug))
}

// entryAliases: identity from the fields, plus a code extracted
// from the resource name when no identity field is given
// ("ABC-123 1080p" or "BrazzersExxtra.20.11.11 ..." in the name).
// An entry that already knows its exact scene (SceneSlug set by
// RSS/plugin-test/redirect collection) gets only that scene's
// slug key — never the fuzzy aliases.
func entryAliases(e externalEntry) []string {
	if strings.TrimSpace(e.SceneSlug) != "" || strings.TrimSpace(e.SceneID) != "" {
		keys := []string{}
		seen := map[string]bool{}
		for _, id := range []string{e.SceneSlug, e.SceneID} {
			if strings.TrimSpace(id) == "" {
				continue
			}
			if k := sceneSlugAliasKey(id); !seen[k] {
				seen[k] = true
				keys = append(keys, k)
			}
		}
		return keys
	}
	aliases := identityAliases(e.Code, e.Title, e.site(), e.Date, e.performers())
	if len(aliases) > 0 {
		return aliases
	}
	for _, m := range jpCodeRe.FindAllStringSubmatch(e.Name, -1) {
		if a := strings.ToLower(m[1]); a != "mp4" && a != "xxx" && a != "hd" && a != "4k" {
			aliases = append(aliases, identityAliases(strings.ToUpper(m[1])+"-"+m[2], "", "", "", nil)...)
		}
	}
	if m := regexp.MustCompile(`(?i)\b([A-Za-z][A-Za-z0-9]{2,})\.(\d{2})\.(\d{2})\.(\d{2})\b`).FindStringSubmatch(e.Name); m != nil {
		aliases = append(aliases, identityAliases(m[1]+"."+m[2]+"."+m[3]+"."+m[4], "", "", "", nil)...)
	}
	return aliases
}

// sceneImportAliases derives the same alias keys from a TPDB scene
// (both site short and full name, all performers, derived codes),
// plus the scene's own slug/id key that known-scene collection
// (RSS / plugin test / redirect) stores under.
func sceneImportAliases(sc Scene, codes []string) []string {
	seen := map[string]bool{}
	out := []string{}
	addAll := func(list []string) {
		for _, a := range list {
			if !seen[a] {
				seen[a] = true
				out = append(out, a)
			}
		}
	}
	for _, id := range []string{sc.Slug, sc.ID} {
		if strings.TrimSpace(id) != "" {
			addAll([]string{sceneSlugAliasKey(id)})
		}
	}
	for _, site := range []string{sc.SiteShort, sc.Site} {
		addAll(identityAliases(sc.Code, sc.Title, site, sc.Date, sc.Performers))
	}
	for _, c := range codes {
		addAll(identityAliases(c, "", "", "", nil))
	}
	return out
}

// entryResources converts one entry to Resource rows (one per
// magnet). Invalid magnets are reported as skipped.
func entryResources(e externalEntry, defaultSource string) (items []Resource, badMagnets int) {
	magnets := []string{}
	if strings.TrimSpace(e.Magnet) != "" {
		magnets = append(magnets, e.Magnet)
	}
	magnets = append(magnets, e.Magnets...)
	if e.Hash != "" {
		magnets = append(magnets, "magnet:?xt=urn:btih:"+strings.TrimSpace(e.Hash))
	}
	source := firstNonEmpty(firstNonEmpty(e.Source, defaultSource), "外部导入")
	name := strings.TrimSpace(e.Name)
	if name == "" {
		name = strings.TrimSpace(strings.Join(nonEmpty(e.Code, e.site(), e.Date, e.Title), " "))
	}
	if name == "" && len(e.performers()) > 0 {
		name = e.performers()[0]
	}
	size := e.SizeBytes
	if size == 0 {
		size = int64(e.Size)
	}
	for _, mg := range magnets {
		hash := magnetHash(mg)
		if hash == "" {
			badMagnets++
			continue
		}
		r := Resource{
			Magnet: strings.TrimSpace(mg), Hash: strings.ToLower(hash),
			Name: name, Source: source, Sources: []string{source},
			PageURL: firstNonEmpty(e.PageURL, e.URL), SizeBytes: size,
			MatchStatus: "ok", Imported: true, DateNote: e.MatchNote,
		}
		if r.Name == "" {
			r.Name = "外部导入资源 " + hash[:8]
		}
		rankResource(&r)
		items = append(items, r)
	}
	return items, badMagnets
}

func nonEmpty(vals ...string) []string {
	out := []string{}
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			out = append(out, strings.TrimSpace(v))
		}
	}
	return out
}

// externalGroup is one imported scene: alias keys + merged items.
type externalGroup struct {
	aliases []string
	codes   []string
	items   []Resource
	label   string // 片商 日期《片名》 for unpack logs
}

type externalImportResult struct {
	Format          string `json:"format"`
	Scenes          int    `json:"scenes"`           // identity groups stored
	Resources       int    `json:"resources"`        // magnets stored (after hash dedupe)
	Inserted        int    `json:"inserted"`         // new alias rows
	Updated         int    `json:"updated"`          // alias rows merged into existing
	Unmatched       int    `json:"unmatched"`        // entries with no strong identity
	BadMagnets      int    `json:"bad_magnets"`      // entries/magnets without a valid btih
	DuplicateHashes int    `json:"duplicate_hashes"` // same hash seen again in the file
	// Compatibility with the cache-import result shape for the UI.
	ResourceInserted int `json:"resource_inserted"`
	ResourceUpdated  int `json:"resource_updated"`
	ResourceSkipped  int `json:"resource_skipped"`
	PreviewInserted  int `json:"preview_inserted"`
	PreviewSkipped   int `json:"preview_skipped"`
}

// groupExternalEntries groups flattened entries by their alias set
// signature and dedupes magnets by hash inside a group.
func groupExternalEntries(entries []externalEntry, defaultSource string) (groups []externalGroup, unmatched, badMagnets, dupHashes int) {
	bySig := map[string]int{}
	for _, e := range entries {
		for _, fe := range e.flatten() {
			items, bad := entryResources(fe, defaultSource)
			badMagnets += bad
			if len(items) == 0 {
				if bad == 0 {
					badMagnets++ // entry carried no magnet at all
				}
				continue
			}
			aliases := entryAliases(fe)
			if len(aliases) == 0 {
				unmatched++
				continue
			}
			sorted := append([]string{}, aliases...)
			sort.Strings(sorted)
			sig := strings.Join(sorted, "|")
			idx, ok := bySig[sig]
			if !ok {
				site := fe.Site
				if site == "" {
					site = fe.Studio
				}
				groups = append(groups, externalGroup{aliases: aliases,
					codes: nonEmpty(fe.Code, fe.Title),
					label: sceneLogLabel(Scene{Site: site, Date: fe.Date, Title: fe.Title})})
				idx = len(groups) - 1
				bySig[sig] = idx
			}
			have := map[string]bool{}
			for _, r := range groups[idx].items {
				have[r.Hash] = true
			}
			for _, r := range items {
				if have[r.Hash] {
					dupHashes++
					continue
				}
				have[r.Hash] = true
				groups[idx].items = append(groups[idx].items, r)
			}
		}
	}
	return groups, unmatched, badMagnets, dupHashes
}

// mergeResourceItems merges imported items into existing ones by
// hash: existing rows win, sources are unioned, missing size/name
// are filled. Returns merged list and how many were new.
func mergeResourceItems(existing, imported []Resource) ([]Resource, int) {
	out := append([]Resource{}, existing...)
	byHash := map[string]int{}
	for i, r := range out {
		byHash[strings.ToLower(r.Hash)] = i
	}
	added := 0
	for _, r := range imported {
		if i, ok := byHash[strings.ToLower(r.Hash)]; ok {
			for _, s := range r.Sources {
				found := false
				for _, x := range out[i].Sources {
					if x == s {
						found = true
					}
				}
				if !found {
					out[i].Sources = append(out[i].Sources, s)
				}
			}
			if out[i].SizeBytes == 0 {
				out[i].SizeBytes = r.SizeBytes
			}
			// A known-scene collection (RSS / redirect /
			// plugin test) already matched this magnet to
			// this exact scene — e.g. the site+cast-unique
			// rule, which the name alone cannot re-verify.
			// Its verdict wins over a searched row still
			// marked mismatch, label included, so the row
			// shows 已匹配 with 缺日期/缺标题 and sorts last
			// among the matched instead of staying red.
			knownScene := knownSceneCollectedSource(r)
			for _, s := range append([]string{r.Source}, r.Sources...) {
				if strings.HasPrefix(s, "插件测试 · ") {
					knownScene = true
				}
			}
			if r.Imported && r.MatchStatus == "ok" && knownScene {
				if out[i].MatchStatus == "mismatch" {
					out[i].MatchStatus = "ok"
					out[i].MismatchReasons = nil
					out[i].Imported = true
				}
				if r.DateNote != "" && out[i].DateNote == "" {
					out[i].DateNote = r.DateNote
				}
			}
			continue
		}
		byHash[strings.ToLower(r.Hash)] = len(out)
		out = append(out, r)
		added++
	}
	sortResources(out)
	return out, added
}

// importExternalEntries stores each group under all its alias keys,
// merging with any row already there. Nothing is deleted.
func importExternalEntries(ctx context.Context, entries []externalEntry, defaultSource string) (externalImportResult, error) {
	groups, unmatched, badMagnets, dupHashes := groupExternalEntries(entries, defaultSource)
	res := externalImportResult{Format: externalImportFormat, Scenes: len(groups),
		Unmatched: unmatched, BadMagnets: badMagnets, DuplicateHashes: dupHashes}
	if len(groups) == 0 {
		res.ResourceSkipped = unmatched + badMagnets
		return res, nil
	}
	tx, err := pool.Begin(ctx)
	if err != nil {
		return res, err
	}
	defer tx.Rollback(ctx)
	now := time.Now().Unix()
	for _, g := range groups {
		res.Resources += len(g.items)
		for _, key := range g.aliases {
			var data []byte
			var created int64
			err := tx.QueryRow(ctx, `SELECT data,created FROM resource_cache WHERE code=$1`, key).Scan(&data, &created)
			merged := g.items
			existed := err == nil
			if existed {
				var old resourceResult
				if json.Unmarshal(data, &old) == nil && len(old.Items) > 0 {
					merged, _ = mergeResourceItems(old.Items, g.items)
				}
			}
			result := resourceResult{Codes: g.codes, Items: merged,
				Errors: []string{}, Cached: true, CachedAt: now,
				Notes: []string{"外部导入资源（按番号/片名/片商+日期/演员匹配合并）"}}
			b, merr := json.Marshal(result)
			if merr != nil {
				return res, merr
			}
			if _, err := tx.Exec(ctx, `
INSERT INTO resource_cache(code,data,created) VALUES($1,$2,$3)
ON CONFLICT(code) DO UPDATE SET data=excluded.data, created=excluded.created`,
				key, b, now); err != nil {
				return res, err
			}
			if existed {
				res.Updated++
			} else {
				res.Inserted++
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return res, err
	}
	// Every resource pulled in gets background-unpacked (low
	// priority: bulk import must not block the scene on screen);
	// failures record their reason on the resource row.
	queued := 0
	for _, g := range groups {
		queued += prefetchPreviewResourcesPrio(g.items, false, g.label)
	}
	res.ResourceInserted = res.Inserted
	res.ResourceUpdated = res.Updated
	res.ResourceSkipped = res.Unmatched + res.BadMagnets + res.DuplicateHashes
	logInfo("外部资源导入完成：文件里 %d 条，识别出 %d 部影片、%d 条资源；新增缓存行 %d 行，合并到已有缓存 %d 行，无法匹配影片 %d 条，坏磁力 %d 条，重复磁力 %d 条。导入只合并、不删除已有资源，已排队解包 %d 条", len(entries), res.Scenes, res.Resources, res.Inserted, res.Updated, res.Unmatched, res.BadMagnets, res.DuplicateHashes, queued)
	return res, nil
}

// knownSceneCollectedSource reports whether a cached resource was
// collected for one exact known scene by RSS or mismatch
// redirect (the two flows that also recorded hash -> scene slug,
// so old alias rows can be migrated). Plugin-test rows carry no
// such record and external-import rows assert identity by file;
// both stay where they are.
func knownSceneCollectedSource(r Resource) bool {
	for _, s := range append([]string{r.Source}, r.Sources...) {
		if strings.HasPrefix(s, "RSS · ") || s == "转投" ||
			strings.HasPrefix(s, "转投 · ") {
			return true
		}
	}
	return false
}

// splitKnownSceneItems partitions one old alias row's items into
// those that stay and those that move to their recorded scene's
// slug key. An item moves only when its source is RSS/redirect
// AND slugByHash knows exactly which scene it was collected for.
func splitKnownSceneItems(items []Resource, slugByHash map[string]string) (keep []Resource, moved map[string][]Resource) {
	keep = []Resource{}
	moved = map[string][]Resource{}
	for _, r := range items {
		slug := slugByHash[strings.ToLower(r.Hash)]
		if slug != "" && knownSceneCollectedSource(r) {
			moved[slug] = append(moved[slug], r)
			continue
		}
		keep = append(keep, r)
	}
	return keep, moved
}

// migrateKnownSceneAliasRows is a one-time upgrade fix: before
// SceneSlug pinning, RSS/redirect magnets were stored under the
// fuzzy identity aliases (title, site+date, performer+title...),
// so a different scene sharing that title or site+date showed
// the magnet as its own matched resource. This moves those rows'
// RSS/redirect items onto their recorded scene's slug key (hash
// -> slug from rss_magnets / mismatch_redirects) and removes
// them from the alias rows, in one transaction: any failure
// rolls everything back and the next start retries. Items whose
// scene is not recorded (plugin test, external import) are left
// untouched, and no resource is deleted without first landing
// on its scene's slug row in the same transaction.
func migrateKnownSceneAliasRows() {
	if pool == nil {
		return
	}
	var done string
	if err := pool.QueryRow(context.Background(),
		`SELECT v FROM settings WHERE k='known_scene_slug_alias_v1'`).Scan(&done); err == nil && done == "1" {
		return
	}
	slugByHash := map[string]string{}
	ambiguous := map[string]bool{}
	note := func(hash, slug string) {
		hash = strings.ToLower(strings.TrimSpace(hash))
		slug = strings.TrimSpace(slug)
		if hash == "" || slug == "" {
			return
		}
		if prev, ok := slugByHash[hash]; ok && prev != slug {
			ambiguous[hash] = true
			return
		}
		slugByHash[hash] = slug
	}
	for _, q := range []string{
		`SELECT hash,scene_slug FROM rss_magnets WHERE scene_slug<>''`,
		`SELECT hash,to_slug FROM mismatch_redirects WHERE status='matched' AND to_slug<>''`,
	} {
		rows, err := pool.Query(context.Background(), q)
		if err != nil {
			logWarn("收录资源归位迁移未执行：读取收录记录失败，原因 %v；旧数据不动，下次启动再试", err)
			return
		}
		for rows.Next() {
			var hash, slug string
			if rows.Scan(&hash, &slug) == nil {
				note(hash, slug)
			}
		}
		rows.Close()
	}
	for hash := range ambiguous {
		delete(slugByHash, hash)
	}
	ctx := context.Background()
	tx, err := pool.Begin(ctx)
	if err != nil {
		logWarn("收录资源归位迁移未执行：开启事务失败，原因 %v；旧数据不动，下次启动再试", err)
		return
	}
	defer tx.Rollback(ctx)
	type aliasRow struct {
		key     string
		data    resourceResult
		keep    []Resource
		created int64
	}
	changed := []aliasRow{}
	movedBySlug := map[string][]Resource{}
	movedCreated := map[string]int64{}
	rows, err := tx.Query(ctx, `
SELECT code,data,created FROM resource_cache
WHERE code LIKE 'import:%' AND code NOT LIKE 'import:slug:%'`)
	if err != nil {
		logWarn("收录资源归位迁移未执行：读取旧收录行失败，原因 %v；旧数据不动，下次启动再试", err)
		return
	}
	for rows.Next() {
		var key string
		var data []byte
		var created int64
		if rows.Scan(&key, &data, &created) != nil {
			continue
		}
		var d resourceResult
		if json.Unmarshal(data, &d) != nil || len(d.Items) == 0 {
			continue
		}
		keep, moved := splitKnownSceneItems(d.Items, slugByHash)
		if len(moved) == 0 {
			continue
		}
		changed = append(changed, aliasRow{key: key, data: d, keep: keep, created: created})
		for slug, items := range moved {
			movedBySlug[slug] = append(movedBySlug[slug], items...)
			if created > movedCreated[slug] {
				movedCreated[slug] = created
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		logWarn("收录资源归位迁移未执行：读取旧收录行失败，原因 %v；旧数据不动，下次启动再试", err)
		return
	}
	movedCount := 0
	// Land every moved magnet on its scene's slug row first.
	for slug, items := range movedBySlug {
		key := sceneSlugAliasKey(slug)
		result := resourceResult{Codes: []string{slug}, Items: []Resource{},
			Errors: []string{}, Cached: true,
			Notes: []string{"外部导入资源（按番号/片名/片商+日期/演员匹配合并）"}}
		created := movedCreated[slug]
		var data []byte
		var oldCreated int64
		err := tx.QueryRow(ctx,
			`SELECT data,created FROM resource_cache WHERE code=$1`, key).Scan(&data, &oldCreated)
		if err == nil {
			var old resourceResult
			if json.Unmarshal(data, &old) == nil {
				result = old
			}
			if oldCreated > created {
				created = oldCreated
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			logWarn("收录资源归位迁移未执行：读取场景收录行失败，原因 %v；旧数据不动，下次启动再试", err)
			return
		}
		if result.Items == nil {
			result.Items = []Resource{}
		}
		if result.Errors == nil {
			result.Errors = []string{}
		}
		result.Items, _ = mergeResourceItems(result.Items, items)
		result.Cached = true
		result.CachedAt = created
		b, merr := json.Marshal(result)
		if merr != nil {
			logWarn("收录资源归位迁移未执行：整理收录数据失败，原因 %v；旧数据不动，下次启动再试", merr)
			return
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO resource_cache(code,data,created) VALUES($1,$2,$3)
ON CONFLICT(code) DO UPDATE SET data=excluded.data, created=excluded.created`,
			key, b, created); err != nil {
			logWarn("收录资源归位迁移未执行：写入场景收录行失败，原因 %v；旧数据不动，下次启动再试", err)
			return
		}
		seen := map[string]bool{}
		for _, r := range items {
			if h := strings.ToLower(r.Hash); !seen[h] {
				seen[h] = true
				movedCount++
			}
		}
	}
	// Then take the moved items out of the fuzzy alias rows.
	for _, row := range changed {
		if len(row.keep) == 0 {
			if _, err := tx.Exec(ctx,
				`DELETE FROM resource_cache WHERE code=$1`, row.key); err != nil {
				logWarn("收录资源归位迁移未执行：清理旧收录行失败，原因 %v；旧数据不动，下次启动再试", err)
				return
			}
			continue
		}
		d := row.data
		d.Items = row.keep
		b, merr := json.Marshal(d)
		if merr != nil {
			logWarn("收录资源归位迁移未执行：整理收录数据失败，原因 %v；旧数据不动，下次启动再试", merr)
			return
		}
		if _, err := tx.Exec(ctx,
			`UPDATE resource_cache SET data=$2 WHERE code=$1`, row.key, b); err != nil {
			logWarn("收录资源归位迁移未执行：清理旧收录行失败，原因 %v；旧数据不动，下次启动再试", err)
			return
		}
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO settings(k,v) VALUES('known_scene_slug_alias_v1','1')
		 ON CONFLICT(k) DO UPDATE SET v='1'`); err != nil {
		logWarn("收录资源归位迁移未执行：记录迁移状态失败，原因 %v；旧数据不动，下次启动再试", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		logWarn("收录资源归位迁移未执行：提交失败，原因 %v；旧数据不动，下次启动再试", err)
		return
	}
	settingCache.Store("known_scene_slug_alias_v1", "1")
	if movedCount > 0 {
		logInfo("收录资源归位：%d 条 RSS/转投收录的磁力已从片名/片商+日期等模糊行移到各自场景名下（共 %d 部），同名或同片商同日期的其他场景不会再显示这些磁力、卡片标记也不会再串", movedCount, len(movedBySlug))
	}
}

// ---------- parsing ----------
// decompressImport unwraps gzip when present (shared by cache and
// external imports).
func decompressImport(raw []byte) ([]byte, error) {
	if len(raw) >= 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		gz, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, fmt.Errorf("导入文件不是有效的 gzip: %v", err)
		}
		raw, err = io.ReadAll(io.LimitReader(gz, maxImportBytes+1))
		if err != nil {
			return nil, fmt.Errorf("解压导入文件失败: %v", err)
		}
		if len(raw) > maxImportBytes {
			return nil, fmt.Errorf("导入文件过大（解压后超过 %d MB）", maxImportBytes>>20)
		}
	}
	return raw, nil
}

var csvHeaderAliases = map[string]string{
	"code": "code", "番号": "code", "sku": "code",
	"title": "title", "片名": "title", "name_title": "title",
	"site": "site", "studio": "site", "片商": "site", "站点": "site",
	"date": "date", "日期": "date", "release_date": "date",
	"performer": "performers", "performers": "performers", "演员": "performers",
	"magnet": "magnet", "磁力": "magnet", "磁力链接": "magnet",
	"hash": "hash", "哈希": "hash", "infohash": "hash",
	"name": "name", "资源名": "name", "filename": "name",
	"size": "size", "大小": "size",
	"source": "source", "来源": "source",
	"page_url": "page_url", "url": "page_url", "链接": "page_url", "原站链接": "page_url",
}

func parseExternalCSV(raw []byte) ([]externalEntry, bool) {
	r := csv.NewReader(bytes.NewReader(raw))
	r.FieldsPerRecord = -1
	r.TrimLeadingSpace = true
	records, err := r.ReadAll()
	if err != nil || len(records) < 2 {
		return nil, false
	}
	header := map[int]string{}
	hasMagnet := false
	for i, h := range records[0] {
		h = strings.TrimSpace(strings.TrimPrefix(h, "\ufeff"))
		if field, ok := csvHeaderAliases[strings.ToLower(h)]; ok {
			header[i] = field
			if field == "magnet" || field == "hash" {
				hasMagnet = true
			}
		}
	}
	if !hasMagnet || len(header) < 2 {
		return nil, false
	}
	entries := []externalEntry{}
	for _, rec := range records[1:] {
		var e externalEntry
		empty := true
		for i, v := range rec {
			v = strings.TrimSpace(v)
			if v == "" {
				continue
			}
			empty = false
			switch header[i] {
			case "code":
				e.Code = v
			case "title":
				e.Title = v
			case "site":
				e.Site = v
			case "date":
				e.Date = v
			case "performers":
				e.Performers = splitNameList(v)
			case "magnet":
				e.Magnet = v
			case "hash":
				e.Hash = v
			case "name":
				e.Name = v
			case "size":
				e.Size = flexSize(parseSize(v))
				if n, err := strconv.ParseInt(v, 10, 64); err == nil {
					e.SizeBytes = n
				}
			case "source":
				e.Source = v
			case "page_url":
				e.PageURL = v
			}
		}
		if !empty {
			entries = append(entries, e)
		}
	}
	return entries, len(entries) > 0
}

// parseExternalImport detects the external format: envelope JSON
// (format=tps-external-resources), a bare JSON array, JSONL (one
// object per line), or CSV with a magnet/hash header. Returns
// ok=false when the file is none of those (e.g. a TPS cache
// export), so the caller can fall through to the cache importer.
func parseExternalImport(raw []byte) (entries []externalEntry, source string, ok bool, err error) {
	raw, err = decompressImport(raw)
	if err != nil {
		return nil, "", false, err
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, "", false, fmt.Errorf("导入文件为空")
	}
	switch trimmed[0] {
	case '{':
		var env struct {
			Format    string          `json:"format"`
			Version   int             `json:"version"`
			Source    string          `json:"source"`
			Items     []externalEntry `json:"items"`
			Resources []externalEntry `json:"resources"`
			Data      []externalEntry `json:"data"`
		}
		if json.Unmarshal(trimmed, &env) == nil && env.Format == externalImportFormat {
			if env.Version > externalImportVersion {
				return nil, "", true, fmt.Errorf("外部导入文件版本 %d 比当前 TPS 支持的 %d 新，请先升级 TPS", env.Version, externalImportVersion)
			}
			items := env.Items
			if len(items) == 0 {
				items = env.Resources
			}
			if len(items) == 0 {
				items = env.Data
			}
			return items, env.Source, true, nil
		}
		// JSONL: one entry object per line.
		lines := strings.Split(string(trimmed), "\n")
		if len(lines) > 1 {
			entries := []externalEntry{}
			for _, line := range lines {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				var e externalEntry
				if json.Unmarshal([]byte(line), &e) != nil {
					return nil, "", false, nil
				}
				entries = append(entries, e)
			}
			if len(entries) > 0 {
				return entries, "", true, nil
			}
		}
		// A single entry object.
		var e externalEntry
		if json.Unmarshal(trimmed, &e) == nil && (e.Magnet != "" || e.Hash != "" || len(e.Magnets) > 0 || len(e.Resources) > 0) {
			return []externalEntry{e}, e.Source, true, nil
		}
		return nil, "", false, nil
	case '[':
		var arr []externalEntry
		if json.Unmarshal(trimmed, &arr) == nil && len(arr) > 0 {
			return arr, "", true, nil
		}
		return nil, "", false, nil
	default:
		if entries, ok := parseExternalCSV(trimmed); ok {
			return entries, "", true, nil
		}
		return nil, "", false, nil
	}
}

// serveImportTemplate downloads the embedded template/example files.
func serveImportTemplate(w http.ResponseWriter, name string, data []byte, contentType string) {
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", "attachment; filename="+name)
	_, _ = w.Write(data)
}
