package main

import (
	"os"
	"strings"
	"testing"
)

// 转投通知封面必须带 TG 防偷窥 spoiler（星点粒子遮罩、点开才
// 显示原封面），磁力链接必须是 <pre> 代码块（点按复制），不是
// 行内 <code> 普通文本。
func TestRedirectSpoilerAndPre(t *testing.T) {
	b, err := os.ReadFile("rss.go")
	if err != nil {
		t.Fatal(err)
	}
	s := string(b)
	for _, want := range []string{
		`mw.WriteField("has_spoiler", "true")`,
		"fetchCoverJPEG(poster)",
		`"\n<pre>" + html.EscapeString(link) + "</pre>"`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("rss.go missing %q", want)
		}
	}
	if strings.Contains(s, "maskedCoverJPEG") || strings.Contains(s, `"<code>" + html.EscapeString(link)`) {
		t.Fatal("old starry mask / inline code still present")
	}
}
