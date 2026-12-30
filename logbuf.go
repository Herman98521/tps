package main

import (
	"fmt"
	"log"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"
)

type logEntry struct {
	Time   string `json:"time"`
	Level  string `json:"level"`
	Source string `json:"source"` // NAS流量 / 客户端流量 / NAS本机
	Msg    string `json:"msg"`
}

var (
	logMu  sync.Mutex
	logBuf []logEntry
)

const logCap = 1000

var secretParamRe = regexp.MustCompile(`(?i)(sign|token|key|cookie|password|passwd|uid|seid|cid|kid|authorization|apikey)=([^&\s"']+)`)
var bearerRe = regexp.MustCompile(`(?i)(bearer|apikey)\s+[A-Za-z0-9._\-]+`)
var urlCredRe = regexp.MustCompile(`(://[^:/@\s]+):([^@\s]+)@`)

// sanitizeLog masks secrets: URL params, bearer tokens, and known secret values.
func sanitizeLog(s string) string {
	s = secretParamRe.ReplaceAllString(s, "$1=***")
	s = bearerRe.ReplaceAllString(s, "$1 ***")
	s = urlCredRe.ReplaceAllString(s, "$1:***@")
	for _, v := range []string{appPassword, os.Getenv("TPDB_API_KEY"), os.Getenv("PROXY_PASSWORD"), os.Getenv("QBITTORRENT_PASSWORD")} {
		if len(v) >= 6 {
			s = strings.ReplaceAll(s, v, "***")
		}
	}
	if pool != nil {
		for _, v := range []string{getSetting("tpdb_key", ""), cookie115(), getSettingDB("proxy_pass"), getSettingDB("qb_pass")} {
			if len(v) >= 6 {
				s = strings.ReplaceAll(s, v, "***")
			}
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
	} {
		msg = strings.ReplaceAll(msg, old, plain)
	}
	return msg
}

// logSourceOf says whose traffic a log line is about, so the user can
// tell at a glance whether the NAS or their phone/browser did the work.
func logSourceOf(msg string) string {
	for _, k := range []string{"手机网络", "手机直连", "客户端", "浏览器直连", "浏览器网络"} {
		if strings.Contains(msg, k) {
			return "客户端流量"
		}
	}
	for _, k := range []string{"TPDB", "ThePornDB", "资源搜索", "资源站", "批量搜索", "自动获取", "磁力预览", "磁力资源", "插件", "代理", "trawl", "FlareSolverr", "Cloudflare", "115", "GitHub", "Similar Scenes", "筛选名字解析", "离线"} {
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
	if level == "INFO" || strings.Contains(msg, "请检查") || strings.Contains(msg, "重试") {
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
	if source == "客户端流量" {
		return msg + "。先检查手机代理"
	}
	return msg + "。先检查 NAS 代理（设置→网络→代理）"
}

func appLogSource(level, source, format string, args ...any) {
	msg := plainLog(sanitizeLog(fmt.Sprintf(format, args...)))
	if source == "" {
		source = logSourceOf(msg)
	}
	msg = networkHint(level, source, msg)
	e := logEntry{Time: time.Now().Format("2006-01-02 15:04:05"), Level: level, Source: source, Msg: msg}
	logMu.Lock()
	logBuf = append(logBuf, e)
	if len(logBuf) > logCap {
		logBuf = logBuf[len(logBuf)-logCap:]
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

func recentLogs() []logEntry {
	logMu.Lock()
	defer logMu.Unlock()
	out := make([]logEntry, len(logBuf))
	copy(out, logBuf)
	return out
}
