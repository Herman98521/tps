package main

import (
	"os"
	"strings"
	"testing"
)

// 115 已下载 (user, 2027-01-02): submission accepted by 115
// turns the button 已下载 (hover 再次下载, click re-submits),
// the record lives in tasks, past downloads are recognized.
func TestDownloaded115ButtonAndRecord(t *testing.T) {
	hexHash := "23d1d7d8d9bd686788f860705b60ed85d63a92d3"
	magnet := "magnet:?xt=urn:btih:" + hexHash + "&dn=Example"
	if got := normalizedInfoHash(magnet); got != hexHash {
		t.Fatalf("normalizedInfoHash(magnet) = %q, want %q", got, hexHash)
	}
	// Base32 spelling of the same hash normalizes to the hex.
	spellings := hashSpellings(hexHash)
	if len(spellings) != 2 || spellings[0] != hexHash {
		t.Fatalf("hashSpellings = %v, want [hex base32]", spellings)
	}
	if got := normalizedInfoHash(spellings[1]); got != hexHash {
		t.Fatalf("normalizedInfoHash(base32 %q) = %q, want %q", spellings[1], got, hexHash)
	}
	if got := normalizedInfoHash("magnet:?xt=urn:btih:notahash"); got != "" {
		t.Fatalf("normalizedInfoHash(bad) = %q, want empty", got)
	}
	// No DB: annotate must clear stale flags, never invent one.
	items := []Resource{{Magnet: magnet, Downloaded: true, DownloadCount: 3}}
	annotateDownloaded(items)
	if items[0].Downloaded || items[0].DownloadCount != 0 {
		t.Fatalf("annotateDownloaded without DB kept stale flag: %+v", items[0])
	}

	html, err := os.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`class="dl-done"`,
		`<span class="dl-label">已下载</span><span class="dl-hover">再次下载</span>`,
		`.res .resbtns button.dl-done:hover .dl-label{display:none}`,
		`.res .resbtns button.dl-done:hover .dl-hover{display:inline}`,
		`downloadOne(${i},this)`,
		`r.downloaded?1:0`,
		`115 已接受离线任务`,
	} {
		if !strings.Contains(string(html), want) {
			t.Fatalf("web/index.html missing %q", want)
		}
	}
	main, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"ALTER TABLE tasks ADD COLUMN IF NOT EXISTS infohash",
		"ALTER TABLE tasks ADD COLUMN IF NOT EXISTS scene_slug",
		"ALTER TABLE tasks ADD COLUMN IF NOT EXISTS resource_name",
		"UPDATE tasks SET infohash=COALESCE(lower(substring(lower(magnet)",
	} {
		if !strings.Contains(string(main), want) {
			t.Fatalf("main.go missing %q", want)
		}
	}
	res, err := os.ReadFile("resources.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"INSERT INTO tasks(created,title,magnet,dir_name,status,message,infohash,scene_slug,resource_name)",
		`out["downloaded"] = true`,
		"annotateDownloaded(d.Items)",
		"annotateDownloaded(result.Items)",
	} {
		if !strings.Contains(string(res), want) {
			t.Fatalf("resources.go missing %q", want)
		}
	}
}
