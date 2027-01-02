package main

import "testing"

// TestLogCategoryOf guards the log-dialog category filter: every
// real log line shape lands in exactly one plain category, and
// overlaps resolve by what the line is about (TG redirect notice
// is 通知, RSS matching is RSS, initial-db Emby table is 数据库).
func TestLogCategoryOf(t *testing.T) {
	cases := []struct{ msg, want string }{
		{"转投标签标注失败：读取转投记录出错，原因 ERROR: column sc.slug does not exist", "转投匹配"},
		{"资源缓存 tushy 2026-09-27《Hotel Vixen》命中：共 121 条，匹配 16 条", "资源搜索"},
		{"资源搜索 slayed 2022-03-08《Subbing》：共 10 条，匹配 2 条", "资源搜索"},
		{"后台批量搜索 slayed 2022-03-08《Subbing》完成：共 10 条，匹配 2 条", "资源搜索"},
		{"自动获取 slayed 2022-03-08《Subbing》完成：共 10 条，匹配 2 条", "资源搜索"},
		{"插件测试搜索完成：某插件 v1，测试词《Subbing》", "资源搜索"},
		{"磁力预览 Subbing 经找种网络成功：3 个文件", "资源搜索"},
		{"某站 被 Cloudflare 拦住，尝试 trawl 过墙：目标 example.com", "资源搜索"},
		{"不匹配资源转投：vixen 里搜到的 2 条资源已转投", "转投匹配"},
		{"单条重新匹配成功：《Subbing》已匹配到 slayed 2022-03-08", "转投匹配"},
		{"收录资源归位：5 条 RSS/转投收录的磁力已归位", "转投匹配"},
		{"RSS 收录：pornrips《Subbing》匹配到 slayed，磁力 2 条", "RSS"},
		{"RSS 刷新完成：pornrips，共 100 条，新收录 3 条", "RSS"},
		{"Emby 同步完成：已入库 10920 部；走 NAS 局域网流量", "Emby"},
		{"115 离线下载已提交：Subbing，资源《Slayed.22.03.08》", "115下载"},
		{"TG 转投通知已发送：slayed 转投成功 2 条", "通知"},
		{"TG 通知已发送：RSS「pornrips」处理汇总（共 100 条）", "通知"},
		{"通知设置已保存：TG 通知已开启", "通知"},
		{"初始数据库 Emby 已有表已更新：本地共 10920 部", "数据库"},
		{"初始数据库全量拉取完成：共 8441327 部场景", "数据库"},
		{"GitHub 导出成功：仓库 Herman98521/tps-cache", "数据库"},
		{"数据库缓存导入完成：文件来自 TPS 2027.01.02-2337", "数据库"},
		{"TPDB 场景列表读取成功：第 1 页，每页 25 条", "TPDB数据"},
		{"影片数据由手机/浏览器网络直连 TPDB 加载成功：本页 25 条", "TPDB数据"},
		{"全局筛选：资源=有资源 Emby=Emby已有，本地初始数据库查表", "TPDB数据"},
		{"系统启动完成：TPS 2027.01.02-2337，监听端口 8080", "系统设置"},
		{"设置已保存：本次更新 NAS 代理地址", "系统设置"},
		{"插件已保存：某插件 v1，当前已开启", "系统设置"},
		{"日志已导出：共 5000 条，包含时间、分类", "系统设置"},
		{"某条没见过的日志", "其他"},
	}
	for _, c := range cases {
		if got := logCategoryOf(c.msg); got != c.want {
			t.Errorf("logCategoryOf(%q)=%q want %q", c.msg, got, c.want)
		}
	}
}
