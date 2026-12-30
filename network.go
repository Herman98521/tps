package main

// Network settings: outbound proxy + Cloudflare bypass (trawl /
// FlareSolverr). Stored in the settings table (survives restarts);
// HTTP_PROXY env is the default, the settings page wins.

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// bypassTimeout: trawl/FlareSolverr solving a Cloudflare challenge is
// slow by nature (trawl logs show tier=3 successes at 13-48s with its
// own timeoutMs=60000), so bypass fetches and their settings-page
// tests get 75s instead of the 12s direct-fetch budget.
const bypassTimeout = 75 * time.Second

type netConfig struct {
	ProxyURL  string
	ProxyUser string
	ProxyPass string
	FlareURL  string // FlareSolverr base, e.g. http://10.10.10.10:8191
	TrawlURL  string // trawl MITM proxy, e.g. http://10.10.10.10:8192
	// PreviewUDPRelay: magnet preview DHT/tracker UDP goes through
	// the proxy's SOCKS5 UDP ASSOCIATE first (default on).
	PreviewUDPRelay bool
	// qBittorrent preview fallback (see qbittorrent.go).
	QBURL       string // Web UI base, e.g. http://10.10.10.10:8080
	QBUser      string
	QBPass      string
	PreviewMode string // auto | qb | noqb
}

func getSettingDB(k string) string {
	if pool == nil {
		return ""
	}
	var v string
	if err := pool.QueryRow(context.Background(),
		`SELECT v FROM settings WHERE k=$1`, k).Scan(&v); err != nil {
		return ""
	}
	return v
}

// settingDBFirst: settings page value wins, env is the default.
func settingDBFirst(k string, envs ...string) string {
	if v := strings.TrimSpace(getSettingDB(k)); v != "" {
		return v
	}
	for _, e := range envs {
		if v := strings.TrimSpace(os.Getenv(e)); v != "" {
			return v
		}
	}
	return ""
}

var (
	netCfgMu    sync.Mutex
	netCfgCache netConfig
	netCfgAt    time.Time
)

func invalidateNetConfig() {
	netCfgMu.Lock()
	netCfgAt = time.Time{}
	netCfgMu.Unlock()
}

func loadNetConfig() netConfig {
	netCfgMu.Lock()
	defer netCfgMu.Unlock()
	if time.Since(netCfgAt) < 5*time.Second {
		return netCfgCache
	}
	netCfgCache = netConfig{
		ProxyURL:        settingDBFirst("proxy_url", "HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy"),
		ProxyUser:       settingDBFirst("proxy_user", "PROXY_USERNAME", "PROXY_USER"),
		ProxyPass:       settingDBFirst("proxy_pass", "PROXY_PASSWORD", "PROXY_PASS"),
		FlareURL:        strings.TrimRight(settingDBFirst("flaresolverr_url", "FLARESOLVERR_URL"), "/"),
		TrawlURL:        strings.TrimRight(settingDBFirst("trawl_url", "TRAWL_URL"), "/"),
		PreviewUDPRelay: getSettingDB("preview_udp_relay") != "0",
		QBURL:           strings.TrimRight(settingDBFirst("qb_url", "QBITTORRENT_URL", "QB_URL"), "/"),
		QBUser:          settingDBFirst("qb_user", "QBITTORRENT_USERNAME", "QB_USERNAME"),
		QBPass:          settingDBFirst("qb_pass", "QBITTORRENT_PASSWORD", "QB_PASSWORD"),
		PreviewMode:     normalizePreviewMode(settingDBFirst("preview_mode", "PREVIEW_MODE")),
	}
	netCfgAt = time.Now()
	return netCfgCache
}

func (c netConfig) hasBypass() bool { return c.TrawlURL != "" || c.FlareURL != "" }

// parseProxyURL normalizes a proxy address and injects credentials.
func parseProxyURL(raw, user, pass string) (*url.URL, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("代理地址为空")
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("代理地址无效: %s", raw)
	}
	switch u.Scheme {
	case "http", "https", "socks5", "socks5h":
	default:
		return nil, fmt.Errorf("不支持的代理协议 %s（用 http:// 或 socks5://）", u.Scheme)
	}
	if user != "" && u.User == nil {
		if pass != "" {
			u.User = url.UserPassword(user, pass)
		} else {
			u.User = url.User(user)
		}
	}
	return u, nil
}

// redactProxy renders a proxy URL without its password, for logs/UI.
func redactProxy(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User == nil {
		return raw
	}
	if _, hasPass := u.User.Password(); hasPass {
		return u.Scheme + "://" + u.User.Username() + ":***@" + u.Host + u.Path
	}
	return raw
}

var clientCache sync.Map // proxy string -> *http.Client

func clientForProxy(proxyRaw, user, pass string, insecure bool) (*http.Client, error) {
	key := proxyRaw + "|" + user + "|" + pass + "|" + strconv.FormatBool(insecure)
	if v, ok := clientCache.Load(key); ok {
		return v.(*http.Client), nil
	}
	u, err := parseProxyURL(proxyRaw, user, pass)
	if err != nil {
		return nil, err
	}
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 15 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: bypassTimeout,
		MaxIdleConns:          20,
		MaxIdleConnsPerHost:   4,
		// Shorter than typical proxy idle-tunnel timeouts: reusing a
		// connection the proxy already closed is the classic EOF.
		IdleConnTimeout: 30 * time.Second,
	}
	if insecure {
		// trawl is a LAN MITM proxy with its own CA; the user configured
		// it explicitly, so accept its certificates on that hop only.
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec
	}
	if u.Scheme == "socks5" || u.Scheme == "socks5h" {
		tr.DialContext = socks5DialContext(u)
	} else {
		tr.Proxy = http.ProxyURL(u)
	}
	c := &http.Client{Transport: tr, Timeout: 90 * time.Second}
	clientCache.Store(key, c)
	return c, nil
}

// socks5DialContext is a minimal SOCKS5 CONNECT dialer (no x/net dep).
func socks5DialContext(proxy *url.URL) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		d := net.Dialer{Timeout: 15 * time.Second}
		conn, err := d.DialContext(ctx, "tcp", proxy.Host)
		if err != nil {
			return nil, err
		}
		fail := func(err error) (net.Conn, error) { conn.Close(); return nil, err }
		user, pass := "", ""
		if proxy.User != nil {
			user = proxy.User.Username()
			pass, _ = proxy.User.Password()
		}
		methods := []byte{0x00}
		if user != "" {
			methods = append(methods, 0x02)
		}
		if _, err := conn.Write(append([]byte{0x05, byte(len(methods))}, methods...)); err != nil {
			return fail(err)
		}
		buf := make([]byte, 2)
		if _, err := io.ReadFull(conn, buf); err != nil {
			return fail(err)
		}
		if buf[0] != 0x05 || buf[1] == 0xFF {
			return fail(fmt.Errorf("socks5 代理拒绝连接"))
		}
		if buf[1] == 0x02 {
			req := []byte{0x01, byte(len(user))}
			req = append(req, user...)
			req = append(req, byte(len(pass)))
			req = append(req, pass...)
			if _, err := conn.Write(req); err != nil {
				return fail(err)
			}
			if _, err := io.ReadFull(conn, buf); err != nil {
				return fail(err)
			}
			if buf[1] != 0x00 {
				return fail(fmt.Errorf("socks5 代理认证失败"))
			}
		}
		host, portStr, err := net.SplitHostPort(addr)
		if err != nil {
			return fail(err)
		}
		port, _ := strconv.Atoi(portStr)
		req := []byte{0x05, 0x01, 0x00}
		if ip := net.ParseIP(host); ip != nil && ip.To4() != nil {
			req = append(req, 0x01)
			req = append(req, ip.To4()...)
		} else if ip != nil {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		} else {
			req = append(req, 0x03, byte(len(host)))
			req = append(req, host...)
		}
		var pb [2]byte
		binary.BigEndian.PutUint16(pb[:], uint16(port))
		req = append(req, pb[:]...)
		if _, err := conn.Write(req); err != nil {
			return fail(err)
		}
		head := make([]byte, 4)
		if _, err := io.ReadFull(conn, head); err != nil {
			return fail(err)
		}
		if head[1] != 0x00 {
			return fail(fmt.Errorf("socks5 连接失败 code=%d", head[1]))
		}
		// consume bound address
		var skip int
		switch head[3] {
		case 0x01:
			skip = 4
		case 0x04:
			skip = 16
		case 0x03:
			lb := make([]byte, 1)
			if _, err := io.ReadFull(conn, lb); err != nil {
				return fail(err)
			}
			skip = int(lb[0])
		}
		if _, err := io.ReadFull(conn, make([]byte, skip+2)); err != nil {
			return fail(err)
		}
		return conn, nil
	}
}

func isPrivateHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".lan") {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
	}
	return false
}

func noProxyMatch(host string) bool {
	for _, p := range strings.Split(os.Getenv("NO_PROXY")+","+os.Getenv("no_proxy"), ",") {
		p = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(p, ".")))
		if p == "" {
			continue
		}
		if p == "*" || host == p || strings.HasSuffix(host, "."+p) {
			return true
		}
	}
	return false
}

// outboundClient picks the client for a target URL: settings proxy for
// public hosts (TPDB API, resource sites), direct for LAN/NO_PROXY
// (FlareSolverr/trawl themselves, 115 when excluded). Image CDN is
// fetched by the browser directly and never passes through here.
func outboundClient(target string) *http.Client {
	cfg := loadNetConfig()
	if cfg.ProxyURL == "" {
		return httpClient
	}
	u, err := url.Parse(target)
	if err != nil {
		return httpClient
	}
	host := strings.ToLower(u.Hostname())
	if isPrivateHost(host) || noProxyMatch(host) {
		return directClient
	}
	c, err := clientForProxy(cfg.ProxyURL, cfg.ProxyUser, cfg.ProxyPass, false)
	if err != nil {
		logWarn("NAS 代理配置无效：代理 %s，目标站 %s，原因 %v；这次改 NAS 直连，先检查设置→网络→代理的地址、协议和账号", redactProxy(cfg.ProxyURL), host, err)
		return httpClient
	}
	return c
}

var directClient = &http.Client{Transport: &http.Transport{
	Proxy: nil, ForceAttemptHTTP2: true, IdleConnTimeout: 30 * time.Second,
	MaxIdleConns: 20, MaxIdleConnsPerHost: 4,
}, Timeout: 90 * time.Second}

// ---------- Cloudflare bypass: trawl first, then FlareSolverr ----------

// bypassError carries the per-channel bypass outcome (trawl result +
// FlareSolverr result, each with reason and elapsed) so plugin tests,
// 搜索记录 and logs can show exactly why each channel failed instead
// of a generic "已尝试过墙".
type bypassError struct{ detail string }

func (e *bypassError) Error() string { return e.detail }

// bypassFailDetail renders one channel's failure: HTTP status /
// timeout / connection refused / still-a-challenge-page, with elapsed.
func bypassFailDetail(name string, err error, elapsed time.Duration) string {
	reason := ""
	var he *httpError
	switch {
	case errors.As(err, &he) && isChallengePage(he.Body):
		reason = fmt.Sprintf("仍是 CF 挑战页（HTTP %d）", he.Status)
	case errors.As(err, &he):
		reason = fmt.Sprintf("HTTP %d", he.Status)
	case err != nil && (strings.Contains(err.Error(), "返回页无磁力") ||
		strings.Contains(err.Error(), "返回的仍是 CF 挑战页")):
		// keep the returned-page diagnosis (title + bytes)
		reason = err.Error()
	default:
		reason = strings.TrimPrefix(shortSourceError(name, err), name+": ")
	}
	return fmt.Sprintf("%s 过墙失败：%s（耗时 %s）", name, reason, fmtElapsed(elapsed))
}

func fetchViaTrawl(cfg netConfig, target string, headers map[string]string) (string, error) {
	c, err := clientForProxy(cfg.TrawlURL, "", "", true)
	if err != nil {
		return "", err
	}
	return fetchWithClient(c, target, headers, bypassTimeout)
}

func fetchViaFlareSolverr(cfg netConfig, target string) (string, error) {
	payload, _ := json.Marshal(map[string]any{
		"cmd": "request.get", "url": target, "maxTimeout": 70000,
	})
	ctx, cancel := context.WithTimeout(context.Background(), bypassTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", cfg.FlareURL+"/v1", bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := directClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", &httpError{Status: resp.StatusCode, Body: string(b), URL: cfg.FlareURL + "/v1"}
	}
	var d struct {
		Status   string `json:"status"`
		Message  string `json:"message"`
		Solution struct {
			Response string `json:"response"`
			Status   int    `json:"status"`
		} `json:"solution"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		return "", fmt.Errorf("FlareSolverr 响应无法解析")
	}
	if d.Solution.Status >= 400 && d.Solution.Response != "" && isChallengePage(d.Solution.Response) {
		// e.g. FlareSolverr solved nothing and the target answered
		// 403 with a challenge page: surface status + body so the
		// caller can report 仍是 CF 挑战页（HTTP 403）. A >=400
		// response carrying actual content (magnets/result links)
		// is accepted below instead of misreported as blocked.
		return "", &httpError{Status: d.Solution.Status, Body: d.Solution.Response, URL: target}
	}
	if d.Status != "ok" || d.Solution.Response == "" {
		msg := d.Message
		if msg == "" {
			msg = d.Status
		}
		return "", fmt.Errorf("FlareSolverr 未过墙: %s", truncate(msg, 80))
	}
	return d.Solution.Response, nil
}

func fetchWithClient(c *http.Client, target string, headers map[string]string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", target, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "text/html,*/*")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// 403/503 carrying actual content is a usable page, not a
		// CF interstitial (normal pages embed CF scripts).
		if (resp.StatusCode == 403 || resp.StatusCode == 503) &&
			hasActualContent(string(b)) && !isChallengePage(string(b)) {
			return string(b), nil
		}
		return "", &httpError{Status: resp.StatusCode, Body: string(b), URL: target, RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())}
	}
	return string(b), nil
}

// bypassPageError describes a bypass channel returning a page that
// is not a usable result page, with its title and size for diagnosis.
func bypassPageError(page string) error {
	if isBlocked(nil, page) {
		return fmt.Errorf("返回的仍是 CF 挑战页（%s）", pageDiag(page))
	}
	return fmt.Errorf("返回页无磁力/详情链接，疑似挑战/中间页（%s）", pageDiag(page))
}

// bypassFetch tries trawl, then FlareSolverr, for the same URL.
// Returns the channel that worked; on failure a *bypassError lists
// BOTH channels item by item (result + elapsed, or 未配置), for the
// plugin test message, 搜索记录 reason cell and logs.
func bypassFetch(cfg netConfig, label, target string, headers map[string]string) (string, string, error) {
	fails := []string{}
	if cfg.TrawlURL == "" {
		fails = append(fails, "trawl 过墙失败：未配置")
	} else {
		logInfo("%s 被 Cloudflare 拦住，尝试 trawl 过墙：目标 %s，最长等 %s，走 NAS 流量", label, logHostPath(target), bypassTimeout)
		start := time.Now()
		page, err := fetchViaTrawl(cfg, target, headers)
		if err == nil && bypassPageOK(page) {
			logInfo("%s trawl 过墙成功：目标 %s，拿到页面 %s，耗时 %s", label, logHostPath(target), humanSize(int64(len(page))), fmtElapsed(time.Since(start)))
			return page, "trawl", nil
		}
		if err == nil {
			err = bypassPageError(page)
		}
		detail := bypassFailDetail("trawl", err, time.Since(start))
		fails = append(fails, detail)
		logWarn("%s 过墙没成功：目标 %s；%s", label, logHostPath(target), detail)
	}
	if cfg.FlareURL == "" {
		fails = append(fails, "FlareSolverr 过墙失败：未配置")
	} else {
		logInfo("%s 尝试 FlareSolverr 过墙：目标 %s，最长等 %s，走 NAS 流量", label, logHostPath(target), bypassTimeout)
		start := time.Now()
		page, err := fetchViaFlareSolverr(cfg, target)
		if err == nil && bypassPageOK(page) {
			logInfo("%s FlareSolverr 过墙成功：目标 %s，拿到页面 %s，耗时 %s", label, logHostPath(target), humanSize(int64(len(page))), fmtElapsed(time.Since(start)))
			return page, "flaresolverr", nil
		}
		if err == nil {
			err = bypassPageError(page)
		}
		detail := bypassFailDetail("FlareSolverr", err, time.Since(start))
		fails = append(fails, detail)
		logWarn("%s 过墙没成功：目标 %s；%s", label, logHostPath(target), detail)
	}
	return "", "", &bypassError{detail: strings.Join(fails, "；")}
}

// cfBypassFetcher wraps a pageFetcher: on a Cloudflare challenge/403 it
// immediately retries the same URL via trawl -> FlareSolverr instead of
// giving up. With preferBypass (known-CF sites like SkrBT) and a bypass
// configured, it goes through the bypass first and skips the 403.
func cfBypassFetcher(label string, preferBypass bool, base pageFetcher) pageFetcher {
	base = orFetcher(base)
	return func(target string, headers map[string]string) (string, string, error) {
		cfg := loadNetConfig()
		var bypassErr error
		if preferBypass && cfg.hasBypass() {
			if page, via, err := bypassFetch(cfg, label, target, headers); err == nil {
				return page, via, nil
			} else {
				bypassErr = err
			}
			// fall through to a normal fetch as last resort
		}
		page, via, err := base(target, headers)
		if isBlocked(err, page) && !cfg.hasBypass() {
			detail := "trawl 过墙失败：未配置；FlareSolverr 过墙失败：未配置"
			logWarn("%s 被 Cloudflare 拦截：目标 %s；%s。先在设置→网络里填写 trawl 或 FlareSolverr", label, logHostPath(target), detail)
			return "", via, &bypassError{detail: detail}
		}
		if isBlocked(err, page) && cfg.hasBypass() {
			if bypassErr == nil {
				logWarn("%s 被 Cloudflare 拦截：目标 %s，改走 trawl→FlareSolverr 过墙通道", label, logHostPath(target))
				if bp, bvia, berr := bypassFetch(cfg, label, target, headers); berr == nil {
					return bp, bvia, nil
				} else {
					bypassErr = berr
				}
			}
			// both bypasses failed: surface why, for 搜索记录
			logWarn("%s 过墙全部失败：目标 %s；%s。先检查 trawl/FlareSolverr 容器和 NAS 代理", label, logHostPath(target), bypassErr)
			return "", via, bypassErr
		}
		return page, via, err
	}
}

// ---------- connectivity tests (settings page buttons) ----------

// fmtElapsed renders a duration for test results / 搜索记录.
func fmtElapsed(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

// classifyNetError distinguishes the failure layer for test results
// and short source errors: DNS / connection refused / timeout / TLS.
func classifyNetError(err error) (string, bool) {
	if err == nil {
		return "", false
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "DNS 解析失败（" + dnsErr.Name + "）", true
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return "连接被拒绝（地址/端口不对或服务没起）", true
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "请求超时", true
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return "请求超时", true
	}
	msg := err.Error()
	switch {
	case strings.Contains(msg, "no such host"):
		return "DNS 解析失败", true
	case strings.Contains(msg, "connection refused"):
		return "连接被拒绝（地址/端口不对或服务没起）", true
	case strings.Contains(msg, "deadline") || strings.Contains(strings.ToLower(msg), "timeout"):
		return "请求超时", true
	case strings.Contains(msg, "tls:") || strings.Contains(msg, "certificate"):
		return "TLS 握手失败", true
	case strings.Contains(msg, "connection reset"):
		return "连接被中途关掉", true
	case strings.Contains(msg, "EOF") || strings.Contains(msg, "broken pipe") ||
		strings.Contains(msg, "server closed idle connection"):
		return "连接被中途关掉", true
	}
	return "", false
}

// probeHTTP GETs a URL directly (no proxy) and returns the HTTP
// status; any HTTP response proves the service is reachable.
func probeHTTP(rawurl string, timeout time.Duration) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", rawurl, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := directClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return resp.StatusCode, nil
}

func testNetwork(kind string, cfg netConfig) (bool, string) {
	start := time.Now()
	elapsed := func() string { return fmtElapsed(time.Since(start)) }
	switch kind {
	case "proxy":
		if cfg.ProxyURL == "" {
			return false, "未填写代理地址"
		}
		c, err := clientForProxy(cfg.ProxyURL, cfg.ProxyUser, cfg.ProxyPass, false)
		if err != nil {
			return false, err.Error()
		}
		_, err = fetchWithClient(c, "https://api.theporndb.net/scenes?per_page=1", nil, 20*time.Second)
		if err != nil {
			if he, ok := err.(*httpError); ok {
				return true, fmt.Sprintf("通（TPDB 返回 HTTP %d，耗时 %s）", he.Status, elapsed())
			}
			return false, "不通: " + shortSourceError("代理", err) + "（耗时 " + elapsed() + "）"
		}
		return true, fmt.Sprintf("通（耗时 %s）", elapsed())
	case "trawl":
		if cfg.TrawlURL == "" {
			return false, "未填写 trawl 地址"
		}
		// Prefer a health probe: scraping a real page through trawl
		// legitimately takes 13-48s, so testing against the TPDB API
		// made a healthy trawl look down. Any HTTP response from the
		// trawl address itself proves it is up.
		deadline := start.Add(bypassTimeout)
		var lastErr error
		for _, path := range []string{"/health", "/healthz", "/"} {
			remain := time.Until(deadline)
			if remain <= 0 {
				break
			}
			probeTimeout := 10 * time.Second
			if remain < probeTimeout {
				probeTimeout = remain
			}
			status, err := probeHTTP(cfg.TrawlURL+path, probeTimeout)
			if err == nil {
				if status >= 200 && status < 300 {
					return true, fmt.Sprintf("通（健康接口 %s 返回 HTTP %d，耗时 %s）", path, status, elapsed())
				}
				lastErr = &httpError{Status: status, URL: cfg.TrawlURL + path}
				continue
			}
			lastErr = err
			if _, classified := classifyNetError(err); classified &&
				!strings.Contains(err.Error(), "timeout") && !errors.Is(err, context.DeadlineExceeded) {
				// refused/DNS: retrying other paths won't help
				return false, "不通: " + shortSourceError("trawl", err) + "（耗时 " + elapsed() + "）"
			}
		}
		// No health endpoint answered 2xx: fall back to a simple HTTPS
		// page through trawl as proxy, with the rest of the 75s budget.
		if remain := time.Until(deadline); remain > 0 {
			c, err := clientForProxy(cfg.TrawlURL, "", "", true)
			if err != nil {
				return false, "不通: " + err.Error()
			}
			_, err = fetchWithClient(c, "https://example.com/", nil, remain)
			if err == nil {
				return true, fmt.Sprintf("通（经 trawl 打开 example.com，耗时 %s）", elapsed())
			}
			if he, ok := err.(*httpError); ok {
				return true, fmt.Sprintf("通（经 trawl 请求返回 HTTP %d，耗时 %s）", he.Status, elapsed())
			}
			return false, "不通: " + shortSourceError("trawl", err) + "（耗时 " + elapsed() + "）"
		}
		if lastErr != nil {
			return false, "不通: " + shortSourceError("trawl", lastErr) + "（耗时 " + elapsed() + "）"
		}
		return false, "不通: trawl: 请求超时（耗时 " + elapsed() + "）"
	case "flaresolverr":
		if cfg.FlareURL == "" {
			return false, "未填写 FlareSolverr 地址"
		}
		payload, _ := json.Marshal(map[string]any{"cmd": "sessions.list"})
		ctx, cancel := context.WithTimeout(context.Background(), bypassTimeout)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, "POST", cfg.FlareURL+"/v1", bytes.NewReader(payload))
		if err != nil {
			return false, err.Error()
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := directClient.Do(req)
		if err != nil {
			return false, "不通: " + shortSourceError("FlareSolverr", err) + "（耗时 " + elapsed() + "）"
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return false, fmt.Sprintf("不通: FlareSolverr: HTTP %d（耗时 %s）", resp.StatusCode, elapsed())
		}
		var d struct {
			Status  string `json:"status"`
			Message string `json:"message"`
		}
		if json.Unmarshal(b, &d) == nil && d.Status == "ok" {
			return true, fmt.Sprintf("通（耗时 %s）", elapsed())
		}
		if d.Message != "" {
			return false, fmt.Sprintf("不通: FlareSolverr: %s（耗时 %s）", truncate(d.Message, 80), elapsed())
		}
		return false, fmt.Sprintf("不通: FlareSolverr 响应无法解析（HTTP %d，耗时 %s）", resp.StatusCode, elapsed())
	case "udp_relay":
		return testUDPRelay(cfg)
	case "qbittorrent":
		return testQB(cfg)
	}
	return false, "未知测试类型"
}
