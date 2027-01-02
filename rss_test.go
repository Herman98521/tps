package main

import (
	"crypto/sha1"
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

func TestParseRSSFeed(t *testing.T) {
	raw := `<?xml version="1.0"?><rss version="2.0" xmlns:content="http://purl.org/rss/1.0/modules/content/"><channel>
	<title>Example</title>
	<item><title>BrazzersExxtra.21.02.01 Some Title</title><link>https://example.com/v/1</link>
	<guid>guid-1</guid><pubDate>Mon, 01 Feb 2021 00:00:00 GMT</pubDate>
	<description>desc magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567</description></item>
	<item><title>[Vixen] 2027-01-01 Another One</title><link>https://example.com/v/2</link></item>
	</channel></rss>`
	entries, err := parseRSSFeed(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].GUID != "guid-1" ||
		entries[0].Link != "https://example.com/v/1" ||
		!strings.Contains(entries[0].Description, "magnet:") {
		t.Fatalf("entries = %+v", entries)
	}
	atom := `<feed xmlns="http://www.w3.org/2005/Atom"><entry><title>Atom One</title>
	<link rel="alternate" href="https://example.com/a/1"/><id>urn:1</id>
	<summary>s</summary></entry></feed>`
	entries, err = parseRSSFeed(atom)
	if err != nil || len(entries) != 1 || entries[0].Link != "https://example.com/a/1" {
		t.Fatalf("atom entries = %+v err=%v", entries, err)
	}
	if _, err := parseRSSFeed("<html><body>no feed</body></html>"); err == nil {
		t.Fatal("non-feed should error")
	}
}

func TestGuessRSSIdentity(t *testing.T) {
	id := guessRSSIdentity("BrazzersExxtra.21.02.01 Jumping For Jizz 1080p")
	if id.Site != "BrazzersExxtra" || id.Date != "2021-02-01" || id.Title != "Jumping For Jizz" {
		t.Fatalf("western identity = %+v", id)
	}
	id = guessRSSIdentity("[Vixen] 2027-01-01 Some Title 2160p")
	if id.Site != "Vixen" || id.Date != "2027-01-01" || id.Title != "Some Title" {
		t.Fatalf("bracket identity = %+v", id)
	}
	id = guessRSSIdentity("ABC-123 Some Movie")
	if id.Code != "ABC-123" {
		t.Fatalf("code identity = %+v", id)
	}
	// pornrips naming: Site.YY.MM.DD.Performer...PRT — the
	// release-group tag must not survive into the title segment.
	id = guessRSSIdentity("GirlsOutWest.26.12.29.Eden.Creed.XXX.720p.HEVC.x265.PRT")
	if id.Site != "GirlsOutWest" || id.Date != "2026-12-29" || id.Title != "Eden Creed" {
		t.Fatalf("pornrips identity = %+v", id)
	}
	id = guessRSSIdentity("LegalPorno.26.10.30.Kitty.Li.XXX.1080p.HEVC.x265.PRT")
	if id.Site != "LegalPorno" || id.Date != "2026-10-30" || id.Title != "Kitty Li" {
		t.Fatalf("pornrips identity = %+v", id)
	}
	if got := rssCamelSplit("GirlsOutWest"); got != "Girls Out West" {
		t.Fatalf("camel split = %q", got)
	}
	if got := rssCamelSplit("LegalPorno"); got != "Legal Porno" {
		t.Fatalf("camel split = %q", got)
	}
	if got := rssCamelSplit("X-Art"); got != "X-Art" {
		t.Fatalf("camel split = %q", got)
	}
}

func TestNotifyTemplatesDefaultAndRender(t *testing.T) {
	if !strings.Contains(defaultNotifySuccessTemplate, "{{feed_name}}") ||
		!strings.Contains(defaultNotifySuccessTemplate, "{{items}}") {
		t.Fatal("success default template missing variables")
	}
	if !strings.Contains(defaultNotifyFailureTemplate, "{{reason}}") {
		t.Fatal("failure default template missing reason")
	}
	out := renderNotifyTemplate(defaultNotifySuccessTemplate, map[string]string{
		"feed_name": "示例<站>", "total": "3", "new_scenes": "1",
		"new_magnets": "2", "matched": "2", "unmatched": "1",
		"failed": "0", "skipped": "0",
		"items": "• Vixen 2027-01-01《T》新增 2 条", "time": "2027-01-02 00:00",
	})
	if !strings.Contains(out, "示例&lt;站&gt;") || !strings.Contains(out, "新收录 1 部") {
		t.Fatalf("rendered = %q", out)
	}
	out = renderNotifyTemplate("{{ title or '未知' | telegram_html(4) }}",
		map[string]string{"title": "123456"})
	if out != "1234…" {
		t.Fatalf("yori-style variable = %q", out)
	}
	out = renderNotifyTemplate("{{ title or '未知' }}", map[string]string{})
	if out != "未知" {
		t.Fatalf("default value = %q", out)
	}
	// 转投默认模板：第一行片商.日期 片名、第二行转投成功、磁力逐行
	label := sceneShareLabel(Scene{Site: "Blacked", Date: "2025-08-01", Title: "Example Title"})
	if label != "Blacked.25.08.01 Example Title" {
		t.Fatalf("sceneShareLabel = %q", label)
	}
	out = renderNotifyTemplateRaw(defaultNotifyRedirectTemplate, map[string]string{
		"scene_label": label, "count": "4",
		"scene_link":       `<a href="https://tps.example:555/scenes/example-title">` + label + `</a>`,
		"performers_block": "\n<blockquote expandable>♀️ 示例演员 A\n♂️ 示例演员 B\n\u200b\n⚧️ 示例演员 C</blockquote>",
		"origin_link":      ` · <a href="https://tps.example:555/scenes/example-origin">原场景：Blacked.25.07.01 Origin Title</a>`,
		"magnets":          "🧲 a.2160p\n<pre>magnet:?xt=urn:btih:AAA</pre>",
	}, map[string]bool{"magnets": true, "scene_link": true, "performers_block": true, "origin_link": true})
	want := `<a href="https://tps.example:555/scenes/example-title">Blacked.25.08.01 Example Title</a>` + "\n<blockquote expandable>♀️ 示例演员 A\n♂️ 示例演员 B\n\u200b\n⚧️ 示例演员 C</blockquote>\n✅ <b>转投成功</b> · <a href=\"https://tps.example:555/scenes/example-origin\">原场景：Blacked.25.07.01 Origin Title</a>\n共转投 4 条磁力链接，下面是最优一条\n🧲 a.2160p\n<pre>magnet:?xt=urn:btih:AAA</pre>"
	if out != want {
		t.Fatalf("redirect template = %q want %q", out, want)
	}
	if scrubTGToken("bot123:secret/sendMessage", "123:secret") != "bot***/sendMessage" {
		t.Fatal("token scrub failed")
	}
}

// 转投磁力格式：只显示最优一条 🧲 名称 + 代码块链接（TG 点按
// 复制），无折叠引用竖线；同磁力去重、& 转义、最优按排序。
func TestRedirectMagnetsBlock(t *testing.T) {
	mk := func(name, hash string) Resource {
		return Resource{Name: name, Magnet: "magnet:?xt=urn:btih:" + hash + "&dn=" + name}
	}
	entries := redirectMagnetEntries([]Resource{mk("a.720p", "CCC"), mk("a.2160p", "AAA"), mk("a.1080p", "BBB"), mk("a.2160p", "AAA")})
	if len(entries) != 3 {
		t.Fatalf("dedupe entries = %d", len(entries))
	}
	block := redirectMagnetsBlock(entries)
	want := "🧲 a.2160p\n<pre>magnet:?xt=urn:btih:AAA&amp;dn=a.2160p</pre>"
	if block != want {
		t.Fatalf("best-only block = %q want %q", block, want)
	}
	out := renderNotifyTemplateRaw(defaultNotifyRedirectTemplate, map[string]string{
		"scene_label": "Blacked.25.08.01 Example Title", "count": "4", "magnets": block,
		"scene_link": sceneLinkHTML(Scene{Site: "Blacked", Date: "2025-08-01", Title: "Example Title", Slug: "example-title"}),
	}, map[string]bool{"magnets": true, "scene_link": true})
	if !strings.HasPrefix(out, "Blacked.25.08.01 Example Title\n") && !strings.Contains(out, "/scenes/example-title") {
		t.Fatalf("scene_link line = %q", out)
	}
	if strings.Contains(out, "blockquote") || !strings.Contains(out, "✅ <b>转投成功</b>\n共转投 4 条磁力链接") {
		// no origin known: origin_link empty, no dangling separator
		t.Fatalf("raw render = %q", out)
	}
	if got := originLinkHTML(Scene{}); got != "" {
		t.Fatalf("originLinkHTML empty = %q", got)
	}
	if got := originLinkHTML(Scene{Site: "Blacked", Date: "2025-07-01", Title: "Origin Title", Slug: "example-origin"}); !strings.Contains(got, "原场景：Blacked.25.07.01 Origin Title") {
		t.Fatalf("originLinkHTML = %q", got)
	}
}

// TG 演员块（李总 2027-01-02 预览批准「演员折叠最多显示2个」，
// 1436 遮住版被纠正「不是遮住，是折叠起来」）：标题下每行
// 性别图标+演员名链接跳演员详情页，全部性别都有图标；全部
// 演员进同一个折叠引用块不断开，TG 折叠固定露前 3 行，
// 第 3 行放零宽空行占位，所以折叠时只露前 2 位演员，
// 其余展开看全部，不用 spoiler 遮住。
func TestTGPerformersBlockOneBlockMaxTwoFoldRest(t *testing.T) {
	for gender, icon := range map[string]string{
		"FEMALE": "♀️", "Female": "♀️", "MALE": "♂️", "Male": "♂️",
		"TRANSGENDER_FEMALE": "⚧️", "Transgender Female": "⚧️",
		"TRANSGENDER_MALE": "⚧️", "Transgender Male": "⚧️",
		"NON_BINARY": "◐", "Non-Binary": "◐", "INTERSEX": "⚥",
		"": "?", "UNKNOWN": "?",
	} {
		if got := tgGenderIcon(gender); got != icon {
			t.Fatalf("tgGenderIcon(%q) = %q, want %q", gender, got, icon)
		}
	}
	prevOrigin := getSetting("site_origin", "")
	setSetting("site_origin", "https://tps.example:555")
	defer setSetting("site_origin", prevOrigin)
	sc := Scene{PerformerList: []Performer{
		{Name: "Maitland Ward", Slug: "maitland-ward", Gender: "FEMALE"},
		{Name: "Jason Luv", Slug: "jason-luv", Gender: "MALE"},
		{Name: "示例演员 C", Slug: "example-c", Gender: "TRANSGENDER_FEMALE"},
		{Name: "示例演员 D", Slug: "example-d", Gender: "TRANSGENDER_MALE"},
		{Name: "示例演员 E", Slug: "example-e", Gender: "NON_BINARY"},
		{Name: "示例演员 F", Slug: "example-f", Gender: "INTERSEX"},
		{Name: "示例演员 G", Slug: "example-g", Gender: ""},
	}}
	block := performersBlockHTML(sc)
	// 同一块不断开：只有一个折叠引用块、没有 spoiler 遮住
	if strings.Count(block, "<blockquote") != 1 ||
		!strings.HasPrefix(block, "\n<blockquote expandable>") ||
		strings.Contains(block, "tg-spoiler") ||
		!strings.HasSuffix(block, "</blockquote>") {
		t.Fatalf("performers must be one expandable blockquote, rest folded: %q", block)
	}
	// 折叠露前 3 行：第 1、2 行是前两位演员，第 3 行零宽空行
	// 占位，后五位全在占位行之后（折叠时看不到）
	visible, folded, ok := strings.Cut(block, "\n\u200b\n")
	if !ok {
		t.Fatalf("block has no placeholder line for folding: %q", block)
	}
	if got := strings.Count(visible, "\n"); got != 2 {
		t.Fatalf("collapsed part should be 2 performer lines, got %d newlines: %q", got, block)
	}
	for _, name := range []string{"Maitland Ward", "Jason Luv"} {
		if !strings.Contains(visible, name) {
			t.Fatalf("visible part missing %q: %q", name, block)
		}
	}
	for _, name := range []string{"示例演员 C", "示例演员 D", "示例演员 E", "示例演员 F", "示例演员 G"} {
		if strings.Contains(visible, name) || !strings.Contains(folded, name) {
			t.Fatalf("%q should be folded only: %q", name, block)
		}
	}
	for _, want := range []string{
		`♀️ <a href="https://tps.example:555/performers/maitland-ward">Maitland Ward</a>`,
		`♂️ <a href="https://tps.example:555/performers/jason-luv">Jason Luv</a>`,
		"⚧️", "◐", "⚥", "? <a href=",
	} {
		if !strings.Contains(block, want) {
			t.Fatalf("block missing %q: %q", want, block)
		}
	}
	// 两位及以下不折叠；没有演员整块为空（标题下不留空行）
	two := performersBlockHTML(Scene{PerformerList: sc.PerformerList[:2]})
	if strings.Contains(two, "expandable") || strings.Contains(two, "tg-spoiler") || strings.Count(two, "<blockquote") != 1 || !strings.HasPrefix(two, "\n<blockquote>") {
		t.Fatalf("two-performer block = %q", two)
	}
	if got := performersBlockHTML(Scene{}); got != "" {
		t.Fatalf("empty block = %q", got)
	}
	// 只有演员名没有详情列表时也能出块（未知图标）
	if got := performersBlockHTML(Scene{Performers: []string{"Solo Name"}}); !strings.Contains(got, "? ") || !strings.Contains(got, "Solo Name") {
		t.Fatalf("names-only block = %q", got)
	}
	// 自定义模板没放变量时自动补到标题下；放了就不重复
	custom := ensurePerformersBlock("{{scene_link}}\n✅ 转投成功", "标题\n✅ 转投成功", block)
	if !strings.HasPrefix(custom, "标题\n<blockquote expandable>") || strings.Count(custom, "Maitland Ward") != 1 {
		t.Fatalf("ensurePerformersBlock custom = %q", custom)
	}
	placed := ensurePerformersBlock(defaultNotifyRedirectTemplate, "标题"+block, block)
	if strings.Count(placed, "Maitland Ward") != 1 {
		t.Fatalf("ensurePerformersBlock duplicated: %q", placed)
	}
	// 旧默认模板（无演员块）自动迁移到新默认
	if !strings.Contains(defaultNotifyRedirectTemplate, "{{performers_block}}") ||
		strings.Contains(oldDefaultNotifyRedirectTemplate5, "performers_block") {
		t.Fatal("default template / old default migration wiring wrong")
	}
}

func TestRSSNotifyFrontend(t *testing.T) {
	b, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	html := string(b)
	for _, want := range []string{
		"['rss','RSS']", "['notify','通知']",
		"rss:[['feeds','RSS订阅'],['records','收录记录']]",
		"notify:[['telegram','Telegram通知']]",
		"rssSettingsHTML", "notifySettingsHTML", "恢复默认",
		"机器人 API Token", "聊天 ID", "话题 ID（可选）",
		"成功模板", "失败模板", "转投模板", "转投通知", "notify_redirect", "测试连接", "手动刷新", "刷新全部 RSS",
		".settabs .row1{display:flex", "overflow-x:auto",
		// 已添加 RSS 默认收起：编辑按钮 + 隐藏的设置区，点编辑才展开
		`onclick="toggleRSSEdit(${id},this)">编辑</button>`,
		`<div id="rssedit-${id}" style="display:none">`,
		"function toggleRSSEdit", "function toggleRSSEnabled",
		// RSS 行手机整齐两行：名称开关一组、三按钮一组，长文件名换行不溢出
		`class="rssmain"`, `class="rssbtns"`,
		".rssfeed .rsshead{flex-direction:column;align-items:stretch",
		".rssprogmsg{display:block;overflow-wrap:anywhere",
		// 每源「通知」开关：头部可见、点一下即保存，添加表单默认开
		`id="rss_notify_${id}"`, "function toggleRSSNotify",
		`id="rss_notify_0"`, "notify:nt",
		// 设置无感操作：变量插入 focus 不滚页、分类居中不滚页面、静默保滚动刷新
		"e.focus({preventScroll:true})", "_row.scrollLeft=Math.max(0,_on.offsetLeft",
		"const keepScroll=!!window._onSettingsPage",
		// TG 演员块：设置预览示例 + 说明同一块最多露 2 位、其余折叠
		"performers_block", "最多先露 2 位", "其余折叠", "演员块",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("frontend missing %q", want)
		}
	}
	if strings.Contains(html, `<div class="setgroup">设置</div>`) {
		t.Fatal("settings title row should be removed")
	}
}

func TestTorrentFileMagnet(t *testing.T) {
	info := bencode(map[string]any{
		"name":         []byte("Example.27.01.01.Title.1080p"),
		"piece length": int64(262144),
		"pieces":       []byte("01234567890123456789"),
		"files": []any{
			map[string]any{"length": int64(1000), "path": []any{[]byte("a.mp4")}},
			map[string]any{"length": int64(500), "path": []any{[]byte("b.nfo")}},
		},
	})
	body := "d8:announce13:http://x/ann4:info" + string(info) + "e"
	r, ok := torrentFileMagnet(body, "RSS · t", "https://example.com/x.torrent")
	if !ok {
		t.Fatal("torrent body not parsed")
	}
	sum := sha1.Sum(info)
	if r.Hash != hex.EncodeToString(sum[:]) || r.SizeBytes != 1500 ||
		r.Name != "Example.27.01.01.Title.1080p" ||
		!strings.HasPrefix(r.Magnet, "magnet:?xt=urn:btih:"+r.Hash) {
		t.Fatalf("resource = %+v", r)
	}
	if _, ok := torrentFileMagnet("<html>no magnet here</html>", "s", "u"); ok {
		t.Fatal("html mistaken for torrent")
	}
	if got := extractRSSMagnets(body, "RSS · t", "u"); len(got) != 1 {
		t.Fatalf("extractRSSMagnets = %+v", got)
	}
}

// Space-separated western dates parse like dotted ones, and
// site+performer candidates are only pinned down by date or
// title keywords with every named performer in the scene
// (user, 2027-01-02: Slayed 25 04 29 Angel Youngs And Hazel
// Heart matched nothing; 片商加演员有可能出现多部，最后按
// 日期或者关键词判定，多个演员要全部匹配上).
func TestSpaceDateAndCandidateDistinction(t *testing.T) {
	name := "Slayed 25 04 29 Angel Youngs And Hazel Heart XXX 1080p MP4-NBQ"
	id := guessRSSIdentity(name)
	if id.Site != "Slayed" || id.Date != "2025-04-29" ||
		id.Title != "Angel Youngs And Hazel Heart" {
		t.Fatalf("space-date identity = %+v", id)
	}
	sc := Scene{Slug: "slayed-all-natural", Site: "Slayed", SiteShort: "Slayed",
		Date:       "2025-04-29",
		Title:      "All-Natural Babe Angel Youngs Devours Hazel Hearts Tasty Pussy",
		Performers: []string{"Angel Youngs", "Hazel Heart"}}
	if st, reasons := verifyMatch(sc, deriveCodes(sc), []string{name}); st != "ok" {
		t.Fatalf("space-date name want ok got %s %v", st, reasons)
	}
	// Site + both performers alone: many scenes, not this one.
	if st, _ := verifyMatch(sc, deriveCodes(sc),
		[]string{"Slayed Angel Youngs Hazel Heart 1080p"}); st != "mismatch" {
		t.Fatalf("site+performers alone want mismatch got %s", st)
	}
	// One of two performers + half the title: not this scene.
	if st, reasons := verifyMatch(sc, deriveCodes(sc),
		[]string{"Angel Youngs All Natural Babe 1080p"}); st != "mismatch" ||
		!strings.Contains(strings.Join(reasons, "、"), "演员不一致") {
		t.Fatalf("one-of-two performers want mismatch/演员不一致 got %s %v", st, reasons)
	}
	// Both performers + title keywords: pinned down.
	if st, reasons := verifyMatch(sc, deriveCodes(sc),
		[]string{"Angel Youngs Hazel Heart All Natural Babe 1080p"}); st != "ok" {
		t.Fatalf("both performers+keywords want ok got %s %v", st, reasons)
	}
	// Candidate gate: every named performer must be in scene.
	if namedPerformersAllInScene([]string{"Angel Youngs", "Hazel Heart"},
		Scene{Performers: []string{"Angel Youngs"}}) {
		t.Fatal("candidate missing a named performer accepted")
	}
	if !namedPerformersAllInScene([]string{"Angel Youngs", "Hazel Heart"}, sc) {
		t.Fatal("candidate with both named performers rejected")
	}
	// Distinction: date pins it; site+performers alone does not.
	if _, ok := rssDistinguishScore(sc, []rssIdentity{id}, nil, []string{name}); !ok {
		t.Fatal("date should distinguish the candidate")
	}
	other := sc
	other.Date = "2025-05-06"
	other.Title = "Completely Different Title Here"
	if _, ok := rssDistinguishScore(other, []rssIdentity{id}, nil,
		[]string{"Slayed Angel Youngs Hazel Heart 1080p"}); ok {
		t.Fatal("site+performers alone distinguished a candidate")
	}
	if _, ok := rssDistinguishScore(other, nil, []string{"Completely Different"},
		[]string{"Slayed Angel Youngs Hazel Heart Completely Different 1080p"}); !ok {
		t.Fatal("title keywords should distinguish the candidate")
	}
	// Keyword fallback query is wired into candidate search.
	raw, err := os.ReadFile("rss.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`addQ(Filters{Q: strings.TrimSpace(id.Site + " " + strings.Join(perfNames, " "))})`,
		"片商+演员搜到多部，日期/关键词还分不出具体哪一部，不猜",
		"namedPerformersAllInScene(namedPerformers, sc)",
	} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("rss.go missing %q", want)
		}
	}
}

// User 2027-01-02: 番号/编码完全对上这一条去掉. A code/hash/
// sku/slug alone never matches; the other combinations decide.
func TestCodeAloneNotMatched(t *testing.T) {
	sc := Scene{Slug: "xyzzy-scene-98765", Site: "Slayed", SiteShort: "Slayed",
		Date: "2025-04-29", Title: "All Natural Babe", Code: "ABC-12345",
		ExternalID: "987654321", Hash: "abcdef1234567890",
		Performers: []string{"Angel Youngs", "Hazel Heart"}}
	for _, name := range []string{
		"ABC-12345 1080p", "987654321 1080p",
		"abcdef1234567890 1080p", "xyzzy-scene-98765 1080p",
	} {
		if st, _ := verifyMatch(sc, deriveCodes(sc), []string{name}); st == "ok" {
			t.Fatalf("code alone %q matched", name)
		}
		if _, ok := rssDistinguishScore(sc, nil, nil, []string{name}); ok {
			t.Fatalf("code alone %q distinguished candidate", name)
		}
	}
	// Performers + date (combination 13) still matches.
	if st, reasons := verifyMatch(sc, deriveCodes(sc),
		[]string{"Angel Youngs Hazel Heart 25.04.29 1080p"}); st != "ok" {
		t.Fatalf("performers+date want ok got %s %v", st, reasons)
	}
	// Code plus a real combination still matches via that combo.
	if st, reasons := verifyMatch(sc, deriveCodes(sc),
		[]string{"ABC-12345 Slayed 25.04.29 1080p"}); st != "ok" {
		t.Fatalf("code+site+date want ok got %s %v", st, reasons)
	}
}

// User 2027-01-02: three MILFY resources that obviously match
// were left unmatched — truncated performer (Ellie Tay),
// dropped prefix (Heidi Haze / Hotwife Heidi Haze), and
// site+date+both performers with a TPDB datetime date.
func TestMatchMissedMilfyCases(t *testing.T) {
	cases := []struct {
		name  string
		sc    Scene
		named []string
	}{
		{"MILFY 24 04 17 Ellie Tay XXX 720p AV1-XLeech.mkv",
			Scene{Slug: "milfy-principal-ellie", Site: "MILFY", SiteShort: "MILFY",
				Date: "2024-04-17 00:34:43", Title: "Principal Ellie Teaches Her Student",
				Performers: []string{"Ellie Taylor", "Dan Damage"}},
			[]string{"Ellie Tay"}},
		{"Milfy 24 07 10 Heidi Haze Voluptuous Mom Heidi Cleans Up Her So",
			Scene{Slug: "milfy-voluptuous-mom", Site: "MILFY", SiteShort: "MILFY",
				Date: "2024-07-10 00:00:00", Title: "Voluptuous Mom Heidi Cleans Up Her Sons Dirty Friend",
				Performers: []string{"Hotwife Heidi Haze", "Vince Karter"}},
			[]string{"Heidi Haze"}},
		{"Milfy 24 11 12 Silvia Sylvia Saige Busty Cougar Loves Deep Anal",
			Scene{Slug: "milfy-busty-cougar", Site: "MILFY", SiteShort: "MILFY",
				Date: "2024-12-11 00:00:00", Title: "Busty Cougar Loves Deep Anal",
				Performers: []string{"Silvia Saige", "Dante Colle"}},
			[]string{"Silvia Saige"}},
		{"Milfy 26 08 26 Millie Morgan And Sky Wonderland XXX 1080p MP4-N",
			Scene{Slug: "milfy-sexy-milf-teaches", Site: "MILFY", SiteShort: "MILFY",
				Date: "2026-08-26 00:00:00", Title: "Sexy MILF Teaches Younger Hottie To Take Control",
				Performers: []string{"Millie Morgan", "Sky Wonderland", "Dan Damage"}},
			[]string{"Millie Morgan", "Sky Wonderland"}},
	}
	for _, c := range cases {
		if st, reasons := verifyMatch(c.sc, deriveCodes(c.sc), []string{c.name}); st != "ok" {
			t.Fatalf("%q want ok got %s %v", c.name, st, reasons)
		}
		if !namedPerformersAllInScene(c.named, c.sc) {
			t.Fatalf("%q named performers rejected", c.name)
		}
		id := guessRSSIdentity(c.name)
		if _, ok := rssDistinguishScore(c.sc, []rssIdentity{id}, nil, []string{c.name}); !ok {
			t.Fatalf("%q not distinguished (date %q vs %q)", c.name, id.Date, c.sc.Date)
		}
	}
	// A different performer still does not pass the gate.
	if namedPerformersAllInScene([]string{"Ellie Tay"},
		Scene{Performers: []string{"Ellie Smith"}}) {
		t.Fatal("Ellie Tay accepted for Ellie Smith")
	}
}

// User 2027-01-02: "Milfy - Maitland Ward, Phoenix Marie,
// Brandi Love, Christy Canyon, Serenity Cox" has no date and
// no title, but the cast combination is unique under Milfy
// (American MILF Episode 5), so it matches — labelled
// 缺日期、缺标题 and sorted last among the matched, like
// 日期差一天. Wrong fields still disqualify: a conflicting
// date or a leftover title that fits another film is not
// "missing", it is wrong.
func TestWeakSiteCastUnique(t *testing.T) {
	cast := []string{"Maitland Ward", "Phoenix Marie", "Brandi Love",
		"Christy Canyon", "Serenity Cox"}
	for i, name := range cast {
		rssEntityCache.Store("performer|"+normKey(name),
			IndexItem{ID: int64(9100 + i), Name: name})
	}
	name := "Milfy - Maitland Ward, Phoenix Marie, Brandi Love, Christy Canyon, Serenity Cox"
	id := guessRSSIdentity(name)
	if id.Site != "Milfy" || id.Date != "" {
		t.Fatalf("identity = %+v, want site Milfy no date", id)
	}
	// The whole cast list is read, not just the first two, and
	// nothing is left over as a title.
	perfs, rest := rssPerformerSegment(id.Title)
	if len(perfs) != 5 || rest != "" {
		t.Fatalf("performer segment = %d performers rest %q, want 5 and empty", len(perfs), rest)
	}
	sc := Scene{Slug: "milfy-american-milf-episode-5", Site: "MILFY", SiteShort: "MILFY",
		Date: "2024-09-18", Title: "American MILF Episode 5",
		Performers: append(append([]string{}, cast...), "Jason Luv")}
	if !namedPerformersAllInScene(cast, sc) {
		t.Fatal("named cast rejected for its scene")
	}
	note, ok := weakSiteCastNote(sc, []rssIdentity{id}, nil, []string{name})
	if !ok || note != "缺日期、缺标题" {
		t.Fatalf("weak note = %q ok=%v, want 缺日期、缺标题", note, ok)
	}
	// Only one scene carries the cast, so it is this one even
	// when the date or leftover title does not fit (user,
	// 2027-01-02: 只有一部就是他）; uniqueness itself is
	// proven in matchRSSScene, several scenes go by title/date.
	badDate := id
	badDate.Date = "2024-01-01"
	if note, ok := weakSiteCastNote(sc, []rssIdentity{badDate}, nil, []string{name}); !ok ||
		!strings.Contains(note, "日期差") || !strings.Contains(note, "缺标题") {
		t.Fatalf("conflicting date weak note = %q ok=%v, want 日期差N天、缺标题", note, ok)
	}
	if note, ok := weakSiteCastNote(sc, []rssIdentity{id},
		[]string{"Completely Different Film"}, []string{name}); !ok ||
		note != "缺日期、片商+全部演员唯一" {
		t.Fatalf("conflicting title weak note = %q ok=%v", note, ok)
	}
	// Date present and fitting, title missing: label 缺标题.
	dated := id
	dated.Date = "2024-09-18"
	if note, ok := weakSiteCastNote(sc, []rssIdentity{dated}, nil, []string{name}); !ok || note != "缺标题" {
		t.Fatalf("dated weak note = %q ok=%v, want 缺标题", note, ok)
	}
	// Stored row carries the label, merges over a searched
	// mismatch row, and sorts last among the matched.
	items, bad := entryResources(externalEntry{
		Name: name, Magnet: "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567",
		Source: "转投 · ThePirateBay", MatchNote: "缺日期、缺标题",
	}, "")
	if bad != 0 || len(items) != 1 || items[0].DateNote != "缺日期、缺标题" {
		t.Fatalf("entryResources note lost: %+v bad=%d", items, bad)
	}
	existing := []Resource{
		{Name: "normal", MatchStatus: "ok", Unpacked: true},
		{Name: name, Hash: items[0].Hash, MatchStatus: "mismatch",
			MismatchReasons: []string{"片名不一致", "演员不一致"}},
		{Name: "other", MatchStatus: "mismatch"},
	}
	merged, _ := mergeResourceItems(existing, items)
	if merged[1].MatchStatus != "ok" || merged[1].DateNote != "缺日期、缺标题" {
		t.Fatalf("merge did not upgrade weak row: %+v", merged[1])
	}
	if merged[0].Name != "normal" || merged[2].MatchStatus != "mismatch" {
		t.Fatalf("weak row not last among matched: %+v", merged)
	}
	// A local re-verify must not flip it back: the name alone
	// cannot re-prove uniqueness.
	verifyResource(sc, deriveCodes(sc), &merged[1])
	if merged[1].MatchStatus != "ok" || merged[1].DateNote != "缺日期、缺标题" {
		t.Fatalf("re-verify flipped weak row: %+v", merged[1])
	}
	// Uniqueness proof is wired: total == 1 on the
	// site+all-cast query, no degraded response.
	raw, err := os.ReadFile("rss.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"siteCastProof = total == 1",
		"片商+全部演员搜到多部，片名/日期对不上分不出具体哪一部，不匹配",
		"weakSiteCastNote(sc, ids, restTitles, names)",
	} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("rss.go missing %q", want)
		}
	}
}

// User 2027-01-02: 月日写反也排已匹配最后，写明原因标签.
func TestSwappedDateNoteAndSortLastOfMatched(t *testing.T) {
	sc := Scene{Title: "Busty Cougar Loves Deep Anal", Date: "2024-12-11", Site: "MILFY",
		Performers: []string{"Silvia Saige", "Dante Colle"}}
	r := Resource{Name: "Milfy 24 11 12 Silvia Saige Busty Cougar Loves Deep Anal"}
	verifyResource(sc, deriveCodes(sc), &r)
	if r.MatchStatus != "ok" || r.DateNote != "月日写反" {
		t.Fatalf("swapped: status=%s note=%q reasons=%v", r.MatchStatus, r.DateNote, r.MismatchReasons)
	}
	items := []Resource{{Name: "x", MatchStatus: "mismatch"}, r,
		{Name: "y", MatchStatus: "ok", Unpacked: true}}
	sortResources(items)
	if items[0].Name != "y" || items[1].DateNote != "月日写反" ||
		items[2].MatchStatus != "mismatch" {
		t.Fatalf("want ok, 月日写反, mismatch; got %+v", items)
	}
	if !isMatchNote("月日写反") || !isMatchNote("月日写反、缺标题") {
		t.Fatal("月日写反 not recognised as match note")
	}
}

// User 2027-01-02: the 12 unmatched groups — bracket short
// European dates, truncated/variant performer names, and
// dates off by many days with the title matching. Variant
// matches carry the 演员名不全 label and sort last among the
// matched, like 日期差N天.
func TestTwelveUnmatchedCases(t *testing.T) {
	cases := []struct {
		name string
		sc   Scene
		note string // expected DateNote ("" = plain match)
	}{
		{"Vixen - Ava Amira - Petite Tanned Bosslady Enjoys A Hard Working Cock (16.06.26)",
			Scene{Site: "Vixen", Date: "2026-06-16", Title: "Petite Tanned Bosslady Enjoys A Hard Working Cock",
				Performers: []string{"Ava Amira", "Parker Ambrose"}}, ""},
		{"Milfy 23 11 15 Charlie Phoenix And Rachael Cavalli XXX 480p MP4",
			Scene{Site: "MILFY", Date: "2023-11-15", Title: "Sexy MILF Models Charli and Rachael Share Fans BBC",
				Performers: []string{"Charli Phoenix", "Rachael Cavalli", "Anton Harden"}}, "演员名不全"},
		{"Milfy - Lauren Phillips - Anal Obsessed Housewife Has A Taste For BBC (31.05.23)",
			Scene{Site: "MILFY", Date: "2023-05-31", Title: "Anal Obsessed Housewife Has A Taste For BBC",
				Performers: []string{"Lauren Phillips", "Isiah Maxwell"}}, ""},
		{"Milfy.23.05.22.Lauren.Phillips.Anal.Obsessed.Housewife.Has.A.Tas",
			Scene{Site: "MILFY", Date: "2023-05-31", Title: "Anal Obsessed Housewife Has A Taste For BBC",
				Performers: []string{"Lauren Phillips", "Isiah Maxwell"}}, "日期差9天"},
		{"Vixen 26 06 21 Megan Longoria And Avrora Meey Euro Hotties Love",
			Scene{Site: "Vixen", Date: "2026-06-21", Title: "Euro Hotties Love Groupsex",
				Performers: []string{"Megan Murkovski", "Avrora Meey"}}, "演员名不全"},
		{"HotMilfsFuck 26 06 14 Kate Vixen I Said I Wanted It Rough XXX",
			Scene{Site: "Hot MILFs Fuck", Date: "2026-06-14", Title: "I Said I Wanted It Rough",
				Performers: []string{"Kate", "Tyler"}}, "演员名不全"},
		{"Milfy 26 01 21 Taylor Vixxen Foxy Blonde MILF Gets Her Pussy Wo",
			Scene{Site: "MILFY", Date: "2026-01-21", Title: "Foxy Blonde MILF Gets Her Pussy Worked Out In Hot Threesome",
				Performers: []string{"Taylor", "Dan Damage"}}, "演员名不全"},
		{"MILFY 24 04 17 Ellie Tay XXX 720p AV1-XLeech.mkv",
			Scene{Site: "MILFY", Date: "2024-04-17", Title: "Principal Ellie Teaches Naughty Student A Lesson",
				Performers: []string{"Ellie Taylor", "Dan Damage"}}, "演员名不全"},
		{"Milfy.23.05.15.Penny.Barber.Cock.Hungry.Realtor.Cant.Resist.Hard",
			Scene{Site: "MILFY", Date: "2023-05-24", Title: "Cock Hungry Realtor Can't Resist Hard Dick",
				Performers: []string{"Penny Barber", "Chris Diamond"}}, "日期差9天"},
		{"Milfy - Alexis Malone - Dream Mom Sucks College Kids Cock Dry (22.08.2023)",
			Scene{Site: "MILFY", Date: "2023-08-02", Title: "Dream Mom Sucks College Kids Cock Dry",
				Performers: []string{"Alexis Malone", "Alex Jones"}}, "日期差20天"},
	}
	for _, c := range cases {
		r := Resource{Name: c.name}
		verifyResource(c.sc, deriveCodes(c.sc), &r)
		if r.MatchStatus != "ok" || r.DateNote != c.note {
			t.Fatalf("%q: status=%s note=%q want ok/%q reasons=%v",
				c.name, r.MatchStatus, r.DateNote, c.note, r.MismatchReasons)
		}
		if c.note != "" && !isMatchNote(c.note) {
			t.Fatalf("note %q not a match note", c.note)
		}
	}
	// Bracket short dates parse European in identity too.
	if id := guessRSSIdentity(cases[0].name); id.Date != "2026-06-16" || id.Site != "Vixen" {
		t.Fatalf("bracket identity = %+v", id)
	}
	if id := guessRSSIdentity(cases[2].name); id.Date != "2023-05-31" {
		t.Fatalf("bracket identity = %+v", id)
	}
	// Variant / date-far rows sort last among the matched.
	items := []Resource{
		{Name: "bad", MatchStatus: "mismatch"},
		{Name: "variant", MatchStatus: "ok", DateNote: "演员名不全"},
		{Name: "plain", MatchStatus: "ok", Unpacked: true},
		{Name: "far", MatchStatus: "ok", DateNote: "日期差9天"},
	}
	sortResources(items)
	if items[0].Name != "plain" || items[3].MatchStatus != "mismatch" {
		t.Fatalf("weak rows not last among matched: %+v", items)
	}
	// Named gate: mononym and spelling variants pass.
	if !namedPerformersAllInScene([]string{"Kate Vixen", "Maitland Ward"},
		Scene{Performers: []string{"Kate", "Maiitland Ward"}}) {
		t.Fatal("mononym/spelling variant gate rejected")
	}
}

// User 2027-01-02: LANewGirl Episode names (date 1-2 days
// early, performer after the episode number), site written
// as another brand (RickysResort/DigitalPlayground), and
// Bellesa bracket date read YY.MM.DD with a short site name.
// All match, labelled, sorted last among the matched.
func TestEpisodeSiteMismatchBellesaCases(t *testing.T) {
	cases := []struct {
		name string
		sc   Scene
		note string
	}{
		{"LANewGirl 26 11 10 Episode 478 Sakura Lin XXX 1080p MP4-WRB [XC]",
			Scene{Site: "LA New Girl", Date: "2026-11-12", Title: "Ep478 Sakura Lin Shot",
				Performers: []string{"Sakura Lin"}}, "日期早两天"},
		{"LANewGirl 26 10 27 Episode 476 Phoebe Kalib XXX 1080p MP4-WRB",
			Scene{Site: "LA New Girl", Date: "2026-10-28", Title: "Ep476 Phoebe Kalib Shot",
				Performers: []string{"Elle"}}, "日期早一天、演员名不全"},
		{"LANewGirl 26 10 20 Episode 475 Erica Canfield XXX 1080p MP4-WRB",
			Scene{Site: "LA New Girl", Date: "2026-10-21", Title: "Ep475 Erica Canfield Shot",
				Performers: []string{"Erica Candfield"}}, "日期早一天、演员名不全"},
		{"LANewGirl 25 10 28 Episode 438 Mira Luv XXX 1080p MP4-WRB [XC]",
			Scene{Site: "LA New Girl", Date: "2025-10-29", Title: "Ep438 Mira Luv Shot",
				Performers: []string{"Ep Mira Luv"}}, "日期早一天、演员名不全"},
		{"LANewGirl 26 10 06 Episode 473 Chris Sinister XXX 1080p MP4-WRB",
			Scene{Site: "LA New Girl", Date: "2026-10-07", Title: "Ep473 Chris Sinister Shot",
				Performers: []string{"Chris Sinister"}}, "日期早一天"},
		{"RickysResort 26 09 10 Roxie Sinner Episode XXX 1080p MP4-P2P",
			Scene{Site: "Ricky's Room", Date: "2026-09-10", Title: "Roxie Sinner Episode",
				Performers: []string{"Princess Emily", "Roxie Sinner", "Chocolate God", "Ricky Johnson"}}, "片商不一致"},
		{"DigitalPlayground 26 09 10 Emma Rosie The Tribunal Episode 2 XXX",
			Scene{Site: "Blockbuster", Date: "2026-09-10", Title: "The Tribunal - Episode 2",
				Performers: []string{"Emma Rosie", "Mick Blue"}}, "片商不一致"},
		{"[Bellesa] Sky Pierce Episode 211 (26.10.23) [720p][x264][xFans].mp4",
			Scene{Site: "Bellesa Blind Date", Date: "2026-10-23", Title: "Episode 211: Sky & Joey",
				Performers: []string{"Sky Pierce", "Joey Avalon"}}, "片商不全"},
	}
	for _, c := range cases {
		r := Resource{Name: c.name}
		verifyResource(c.sc, deriveCodes(c.sc), &r)
		if r.MatchStatus != "ok" || r.DateNote != c.note {
			t.Fatalf("%q: status=%s note=%q want ok/%q reasons=%v",
				c.name, r.MatchStatus, r.DateNote, c.note, r.MismatchReasons)
		}
		if !isMatchNote(c.note) {
			t.Fatalf("note %q not a match note", c.note)
		}
	}
	// Bracket date carries both readings; identity keeps the
	// European primary and the caller adds the alternate.
	dates := explicitNameDates("[Bellesa] Sky Pierce Episode 211 (26.10.23)")
	found := false
	for _, d := range dates {
		if d == "2026-10-23" {
			found = true
		}
	}
	if !found {
		t.Fatalf("bracket alternate reading missing: %v", dates)
	}
	// Episode performer parses out of the title segment.
	if num, name := episodePerformerName([]string{"Episode 478 Sakura Lin"}); num != "478" || name != "Sakura Lin" {
		t.Fatalf("episode performer = %q %q", num, name)
	}
	// Labelled rows sort last among the matched.
	items := []Resource{
		{Name: "bad", MatchStatus: "mismatch"},
		{Name: "site", MatchStatus: "ok", DateNote: "片商不一致"},
		{Name: "plain", MatchStatus: "ok", Unpacked: true},
		{Name: "ep", MatchStatus: "ok", DateNote: "日期早两天"},
	}
	sortResources(items)
	if items[0].Name != "plain" || items[3].MatchStatus != "mismatch" {
		t.Fatalf("labelled rows not last among matched: %+v", items)
	}
}
