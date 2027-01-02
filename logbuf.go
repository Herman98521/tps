package main

import (
	"fmt"
	"log"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type logEntry struct {
	Time     string `json:"time"`
	Level    string `json:"level"`
	Source   string `json:"source"`   // NAS流量 / 客户端流量 / NAS本机
	Category string `json:"category"` // 资源搜索 / 转投匹配 / RSS / Emby / 115下载 / 通知 / 数据库 / TPDB数据 / 系统设置 / 其他
	Msg      string `json:"msg"`
}

// logCategoryOf sorts every log line into one plain category the
// log dialog can filter by. Rules run in order and mostly match
// the line prefix, so a scene title that merely contains a word
// like Emby or RSS does not pull the line into the wrong bucket.
// Overlaps resolve by what the line is about: a TG notice about
// a redirect is 通知, an RSS line about matching is RSS, the
// initial-database Emby table update is 数据库, and a global
// Emby filter scan is TPDB数据.
func logCategoryOf(msg string) string {
	rules := []struct {
		cat      string
		prefixes []string
		contains []string
	}{
		{"通知", []string{"TG ", "TG转投", "通知设置"}, nil},
		{"RSS", []string{"RSS "}, nil},
		{"数据库", []string{"初始数据库", "数据库", "GitHub ", "Postgres", "等待 Postgres"}, nil},
		{"115下载", []string{"115 "}, nil},
		{"Emby", []string{"Emby "}, nil},
		{"转投匹配", []string{"转投", "不匹配资源", "全量转投", "历史不匹配", "历史转投", "单条重新匹配", "未匹配资源", "收录资源归位", "最近收录", "本页资源匹配", "测试匹配", "资源匹配规则"}, nil},
		{"资源搜索", []string{"资源搜索", "资源缓存", "资源站", "批量搜索", "后台批量搜索", "自动获取", "插件测试", "磁力预览", "后台解包", "用户上传", "上传资源", "旧用户上传", "外部资源导入"}, []string{"被 Cloudflare", "过墙成功", "过墙没成功", "过墙全部失败", "尝试 FlareSolverr", "trawl 过墙"}},
		{"TPDB数据", []string{"TPDB ", "ThePornDB", "影片数据", "场景列表", "场景数据", "影片详情", "类似场景", "筛选名字", "全局筛选", "最近页"}, nil},
		{"系统设置", []string{"系统启动", "站点登录", "设置已保存", "插件已", "插件顺序", "插件删除", "网络测试", "首页", "已把", "影片标记", "日志已导出", "接口处理失败", "NAS 代理", "目录已", "规则已", "标记已", "头像已"}, nil},
	}
	for _, r := range rules {
		for _, pre := range r.prefixes {
			if strings.HasPrefix(msg, pre) {
				return r.cat
			}
		}
		for _, sub := range r.contains {
			if strings.Contains(msg, sub) {
				return r.cat
			}
		}
	}
	return "其他"
}

var (
	logMu  sync.Mutex
	logBuf []logEntry
)

// logCap bounds the in-memory ring: 5000 entries at a few hundred
// bytes each is only a few MB, and a 191-scene batch plus its
// unpacks no longer pushes the task/rate-limit/failure lines out
// before export. Logs still live in memory only (restart clears
// them); persisting every line to Postgres was left out on purpose
// — a DB write per log line adds load and failure modes for a
// diagnostic aid. The log dialog renders the newest 1000; export
// carries all 5000.
const logCap = 5000

// logTrimSlack amortizes trimming: the buffer may grow this far
// past logCap before the oldest entries are dropped in one copy,
// instead of copying 5000 entries on every line once full.
// recentLogs always returns at most logCap.
const logTrimSlack = 512

var secretParamRe = regexp.MustCompile(`(?i)(sign|token|key|cookie|password|passwd|uid|seid|cid|kid|authorization|apikey)=([^&\s"']+)`)
var bearerRe = regexp.MustCompile(`(?i)(bearer|apikey)\s+[A-Za-z0-9._\-]+`)
var urlCredRe = regexp.MustCompile(`(://[^:/@\s]+):([^@\s]+)@`)
var logMagnetRe = regexp.MustCompile(`(?i)magnet:\?[^\s"']+`)
var longHashRe = regexp.MustCompile(`\b[0-9a-fA-F]{32,64}\b`)

// Known secret values for sanitizeLog, cached in memory: the old
// code ran two synchronous DB queries (proxy_pass, qb_pass) on
// every single log line, which a 191-scene batch turned into
// thousands of pointless queries. The cache refreshes when a
// setting is saved (setSetting invalidates it) and at most once a
// minute otherwise, so a secret changed outside the settings page
// is still picked up quickly. Before the DB is up nothing is
// cached, so the first line after startup loads the real values.
var (
	logSecretMu    sync.Mutex
	logSecretVals  []string
	logSecretAt    time.Time
	logSecretDirty = true
)

func invalidateLogSecrets() {
	logSecretMu.Lock()
	logSecretDirty = true
	logSecretMu.Unlock()
}

func logSecrets() []string {
	logSecretMu.Lock()
	defer logSecretMu.Unlock()
	if !logSecretDirty && time.Since(logSecretAt) < time.Minute {
		return logSecretVals
	}
	vals := []string{appPassword, os.Getenv("TPDB_API_KEY"), os.Getenv("PROXY_PASSWORD"), os.Getenv("QBITTORRENT_PASSWORD")}
	if pool != nil {
		vals = append(vals, getSetting("tpdb_key", ""), cookie115(), getSettingDB("proxy_pass"), getSettingDB("qb_pass"), getSettingDB("tg_bot_token"))
		logSecretVals = vals
		logSecretAt = time.Now()
		logSecretDirty = false
	}
	return vals
}

// sanitizeLog masks secrets: URL params, bearer tokens, and known secret values.
func sanitizeLog(s string) string {
	s = secretParamRe.ReplaceAllString(s, "$1=***")
	s = bearerRe.ReplaceAllString(s, "$1 ***")
	s = urlCredRe.ReplaceAllString(s, "$1:***@")
	s = logMagnetRe.ReplaceAllString(s, "磁力链接（已隐藏）")
	s = longHashRe.ReplaceAllStringFunc(s, func(h string) string { return h[:8] + "…" })
	for _, v := range logSecrets() {
		if len(v) >= 6 {
			s = strings.ReplaceAll(s, v, "***")
		}
	}
	return s
}

// plainLog turns developer shorthand into plain words a non-technical
// user can read at a glance (条数=5 -> 共 5 条, EOF -> 连接被中途关掉).
var plainLogRes = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`条数=(\d+)`), "共 $1 条"},
	{regexp.MustCompile(`\bpage=(\d+)`), "第 $1 页"},
	{regexp.MustCompile(`\brun=(\d+)`), "任务 $1"},
	{regexp.MustCompile(`\bcode=`), "编号 "},
	{regexp.MustCompile(`\bstatus=`), "状态 "},
	{regexp.MustCompile(`\bprocessed=(\d+)`), "已处理 $1 部"},
	{regexp.MustCompile(`\bfound=(\d+)`), "找到 $1 部"},
	{regexp.MustCompile(`\bempty=(\d+)`), "没找到 $1 部"},
	{regexp.MustCompile(`\bskipped=(\d+)`), "跳过 $1 部"},
	{regexp.MustCompile(`\berrors=(\d+)`), "失败 $1 部"},
	{regexp.MustCompile(`\bsources=(\d+)`), "共 $1 个来源"},
	{regexp.MustCompile(`\bstart_date=`), "从 "},
	{regexp.MustCompile(`\benabled=true`), "已开启"},
	{regexp.MustCompile(`\benabled=false`), "已关闭"},
	{regexp.MustCompile(`\bforce=true`), "强制刷新"},
	{regexp.MustCompile(`\bforce=false`), "普通加载"},
	{regexp.MustCompile(`\badded=true`), "新增"},
	{regexp.MustCompile(`\badded=false`), "已存在、合并"},
	{regexp.MustCompile(`\bapp=`), "方式 "},
	{regexp.MustCompile(`\bkind=`), "类型 "},
	{regexp.MustCompile(`\bname=`), "名字 "},
	{regexp.MustCompile(`状态=found`), "已找到"},
	{regexp.MustCompile(`状态=cached`), "已有缓存"},
	{regexp.MustCompile(`状态=empty`), "没找到"},
	{regexp.MustCompile(`状态=error`), "失败"},
	{regexp.MustCompile(`状态=done`), "已完成"},
	{regexp.MustCompile(`状态=stopped`), "已停止"},
	{regexp.MustCompile(`资源=(\d+)`), "匹配 $1 条"},
	{regexp.MustCompile(`部数=(\d+)`), "$1 部"},
	{regexp.MustCompile(`尝试=(\d+)`), "第 $1 次尝试"},
	{regexp.MustCompile(`新增=(\d+)`), "新增 $1 条"},
	{regexp.MustCompile(`更新=(\d+)`), "更新 $1 条"},
	{regexp.MustCompile(`跳过=(\d+)`), "跳过 $1 条"},
	{regexp.MustCompile(`合并=(\d+)`), "合并 $1 条"},
	{regexp.MustCompile(`场景=(\d+)`), "$1 部场景"},
	{regexp.MustCompile(`无法匹配=(\d+)`), "无法匹配 $1 条"},
	{regexp.MustCompile(`坏磁力=(\d+)`), "坏磁力 $1 条"},
	{regexp.MustCompile(`重复hash=(\d+)`), "重复 $1 条"},
	{regexp.MustCompile(`\bvia=proxy\b`), "经 NAS 代理"},
	{regexp.MustCompile(`\bvia=direct\b`), "NAS 直连"},
	{regexp.MustCompile(`\bvia=client\b`), "经手机网络"},
	{regexp.MustCompile(`\bvia=trawl\b`), "经 trawl 过墙"},
	{regexp.MustCompile(`\bvia=flaresolverr\b`), "经 FlareSolverr 过墙"},
	{regexp.MustCompile(`状态=running`), "运行中"},
	{regexp.MustCompile(`状态=idle`), "空闲"},
	{regexp.MustCompile(`状态=ok`), "成功"},
	{regexp.MustCompile(`\bpreview_mode=auto\b`), "磁力预览方式 自动"},
	{regexp.MustCompile(`\bpreview_mode=qb\b`), "磁力预览方式 优先 qBittorrent"},
	{regexp.MustCompile(`\bpreview_mode=noqb\b`), "磁力预览方式 不用 qBittorrent"},
}

// humanSize renders bytes the way the UI does (5.2 GB, not
// 561691484), for log lines.
func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}

func plainLog(msg string) string {
	for _, r := range plainLogRes {
		msg = r.re.ReplaceAllString(msg, r.with)
	}
	for old, plain := range map[string]string{
		"EOF": "连接被中途关掉", "peer": "做种者", "Peer": "做种者",
		"DHT": "找种网络", "panic": "程序出错", "resource_cache": "资源缓存",
		"preview_cache": "磁力预览缓存", "Similar Scenes": "类似场景",
		"connection refused": "连接被拒绝", "connection reset": "连接被重置",
		"i/o timeout": "网络超时", "deadline exceeded": "等待超时",
		"no such host": "域名解析失败", "TLS handshake timeout": "TLS 握手超时",
	} {
		msg = strings.ReplaceAll(msg, old, plain)
	}
	return msg
}

// logSourceOf says whose traffic a log line is about, so the user can
// tell at a glance whether the NAS or their phone/browser did the work.
func logSourceOf(msg string) string {
	for _, k := range []string{"手机网络", "手机直连", "客户端流量", "浏览器直连", "浏览器网络", "手机搜索", "手机抓取"} {
		if strings.Contains(msg, k) {
			return "客户端流量"
		}
	}
	// Local administration/configuration stays NAS本机 even when it
	// mentions a network service; only actual outbound work is NAS流量.
	for _, k := range []string{"系统启动", "TPS ", "Postgres", "数据库连接", "登录成功", "登录失败", "设置已保存", "设置保存", "插件已保存", "插件已删除", "插件已开启", "插件已关闭", "插件已导出", "目录已", "规则已", "标记已", "头像已", "数据库预览", "缓存导入", "外部资源导入", "旧用户", "用户上传", "上传资源已删除", "日志已导出", "自动获取设置", "自动获取进度已清除"} {
		if strings.Contains(msg, k) {
			return "NAS本机"
		}
	}
	for _, k := range []string{"TPDB", "ThePornDB", "资源搜索", "资源站", "批量搜索", "自动获取", "磁力预览", "磁力资源", "插件测试", "代理", "trawl", "FlareSolverr", "Cloudflare", "115", "GitHub", "类似场景", "筛选名字解析", "离线", "数据库源", "qBittorrent", "网络测试", "连接测试"} {
		if strings.Contains(msg, k) {
			return "NAS流量"
		}
	}
	return "NAS本机"
}

// networkHint appends what to check when a network operation fails:
// NAS-side failures point at the NAS proxy, client-side at the phone
// proxy; both mention the other side so nothing is missed.
func networkHint(level, source, msg string) string {
	if level == "INFO" || strings.Contains(msg, "请检查") || strings.Contains(msg, "先检查") || strings.Contains(msg, "重试") {
		return msg
	}
	netFail := false
	for _, k := range []string{"失败", "超时", "不通", "拦截", "被拒", "连不上", "连接被", "DNS", "TLS", "HTTP 5", "错误"} {
		if strings.Contains(msg, k) {
			netFail = true
			break
		}
	}
	if !netFail || source == "NAS本机" {
		return msg
	}
	if strings.Contains(msg, "HTTP 401") || strings.Contains(msg, "HTTP 403") {
		if strings.Contains(msg, "TPDB") || strings.Contains(msg, "ThePornDB") {
			return msg + "。先检查 TPDB API Key 是否正确、是否过期"
		}
	}
	if strings.Contains(msg, "HTTP 429") {
		return msg + "。对方限流了，先停一停，不要连续重试"
	}
	if source == "客户端流量" {
		return msg + "。先检查手机代理是否开着、节点能不能打开目标站"
	}
	if loadNetConfig().ProxyURL == "" {
		return msg + "。NAS 代理未填写，这次是 NAS 直连被拦/超时；批量搜索和自动获取走 NAS 网络（单部详情走手机网络能搜不代表 NAS 能搜），请到设置→网络→代理填写代理地址（如 http://10.10.10.1:7890）后重新搜索"
	}
	return msg + "。先检查 NAS 代理（设置→网络→代理）是否开着、地址和节点是否正常"
}

func appLogSource(level, source, format string, args ...any) {
	msg := plainLog(sanitizeLog(fmt.Sprintf(format, args...)))
	if source == "" {
		source = logSourceOf(msg)
	}
	msg = networkHint(level, source, msg)
	e := logEntry{Time: time.Now().Format("2006-01-02 15:04:05"), Level: level, Source: source, Category: logCategoryOf(msg), Msg: msg}
	logMu.Lock()
	logBuf = append(logBuf, e)
	if len(logBuf) > logCap+logTrimSlack {
		logBuf = append([]logEntry(nil), logBuf[len(logBuf)-logCap:]...)
	}
	logMu.Unlock()
	log.Printf("[%s][%s] %s", level, source, msg)
}

func appLog(level, format string, args ...any) { appLogSource(level, "", format, args...) }

func logInfo(format string, args ...any)  { appLog("INFO", format, args...) }
func logWarn(format string, args ...any)  { appLog("WARN", format, args...) }
func logError(format string, args ...any) { appLog("ERROR", format, args...) }

// logClient records a phone/browser-side event (client-network load or
// search) so the log shows client traffic too, not only NAS traffic.
func logClient(level, msg string) { appLogSource(level, "客户端流量", "%s", msg) }

// logHostPath keeps only scheme/host/path for diagnosis; query strings
// can carry keywords, tokens and signed parameters, so they never log.
func logHostPath(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "地址未填写"
	}
	out := u.Scheme + "://" + u.Host + u.EscapedPath()
	return strings.TrimSuffix(out, "/")
}

func logOnOff(ok bool) string {
	if ok {
		return "已开启"
	}
	return "已关闭"
}

func logConfigured(ok bool) string {
	if ok {
		return "已填写"
	}
	return "未填写"
}

// settingLogNames translates setting keys into the names shown on the
// settings page. Values themselves (especially secrets) are never logged.
var settingLogNames = map[string]string{
	"tpdb_key": "TPDB API Key", "cookie115": "115 登录信息",
	"proxy_url": "NAS 代理地址", "proxy_user": "NAS 代理用户名", "proxy_pass": "NAS 代理密码",
	"trawl_url": "trawl 地址", "flaresolverr_url": "FlareSolverr 地址",
	"preview_udp_relay": "磁力预览 UDP 中继", "preview_mode": "磁力预览方式",
	"qb_url": "qBittorrent 地址", "qb_user": "qBittorrent 用户名", "qb_pass": "qBittorrent 密码",
	"gh_export_enabled": "GitHub 自动导出开关", "gh_token": "GitHub Token",
	"gh_repo": "GitHub 仓库", "gh_branch": "GitHub 分支", "gh_path": "GitHub 导出文件路径",
	"gh_cron": "GitHub 自动导出时间", "db_source_url": "数据库源地址",
	"db_source_token": "数据库源 Token", "db_source_cron_enabled": "数据库源自动更新开关",
	"db_source_cron": "数据库源自动更新时间", "avatar": "头像",
}

func settingNamesLog(keys []string) string {
	seen := map[string]bool{}
	names := []string{}
	for _, k := range keys {
		name := settingLogNames[k]
		if name == "" {
			name = k
		}
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		return "没有实际改动"
	}
	return strings.Join(names, "、")
}

func recentLogs() []logEntry { return recentLogsLimit(logCap) }

// recentLogsLimit returns the newest n entries (the log dialog
// renders 1000 so a phone does not rebuild 5000 DOM rows every
// 5 seconds; export uses the full logCap).
func recentLogsLimit(n int) []logEntry {
	logMu.Lock()
	defer logMu.Unlock()
	if n <= 0 || n > logCap {
		n = logCap
	}
	src := logBuf
	if len(src) > n {
		src = src[len(src)-n:]
	}
	out := make([]logEntry, len(src))
	copy(out, src)
	return out
}
