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
		"scene_link":  `<a href="https://tps.example:555/scenes/example-title">` + label + `</a>`,
		"origin_link": ` · <a href="https://tps.example:555/scenes/example-origin">原场景：Blacked.25.07.01 Origin Title</a>`,
		"magnets":     "🧲 a.2160p\n<pre>magnet:?xt=urn:btih:AAA</pre>",
	}, map[string]bool{"magnets": true, "scene_link": true, "origin_link": true})
	want := `<a href="https://tps.example:555/scenes/example-title">Blacked.25.08.01 Example Title</a>` + "\n✅ <b>转投成功</b> · <a href=\"https://tps.example:555/scenes/example-origin\">原场景：Blacked.25.07.01 Origin Title</a>\n共转投 4 条磁力链接，下面是最优一条\n🧲 a.2160p\n<pre>magnet:?xt=urn:btih:AAA</pre>"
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
