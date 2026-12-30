package main

// qBittorrent magnet-preview fallback: hand the magnet to the user's
// own qBittorrent (Web API), let it resolve the metadata, read the
// file list, then delete the task again (never the files). The task
// is added paused/stopped and tagged tps-preview so no content is
// downloaded; a torrent that already existed in qB before we added
// it (the user's own download) is only read, never deleted.

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const qbPreviewTag = "tps-preview"

// qbPollInterval is a var so tests don't wait real seconds.
var qbPollInterval = time.Second

// normalizePreviewMode: auto (relay DHT -> HTTPS cache -> qB fallback)
// | qb (qB first) | noqb (never use qB). Anything else means auto.
func normalizePreviewMode(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "qb", "noqb":
		return strings.ToLower(strings.TrimSpace(s))
	}
	return "auto"
}

// normalizeQBBase validates a qBittorrent Web UI address; a missing
// scheme means http:// (the usual LAN setup, e.g. 10.10.10.10:8080).
func normalizeQBBase(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", fmt.Errorf("未填写 qBittorrent 地址")
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("qBittorrent 地址无效: %s（填 http://NAS的IP:端口）", raw)
	}
	return strings.TrimRight(u.String(), "/"), nil
}

type qbClient struct {
	base   string
	cookie string // SID=... from login, "" when auth is bypassed
}

func (c *qbClient) do(ctx context.Context, method, path string, form url.Values) (int, []byte, error) {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, method, c.base+path, body)
	if err != nil {
		return 0, nil, err
	}
	// qBittorrent's CSRF/host check wants Referer (and Origin) to
	// match its own address, otherwise login/API calls get 403.
	req.Header.Set("Referer", c.base+"/")
	req.Header.Set("Origin", c.base)
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if c.cookie != "" {
		req.Header.Set("Cookie", c.cookie)
	}
	resp, err := directClient.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if c.cookie == "" {
		for _, ck := range resp.Cookies() {
			if ck.Name == "SID" {
				c.cookie = "SID=" + ck.Value
			}
		}
	}
	return resp.StatusCode, b, nil
}

// qbLogin logs in (when credentials are set) and returns a client
// carrying the SID cookie. Empty username = rely on qB's local auth
// bypass; the version probe in testQB / first API call then decides.
func qbLogin(ctx context.Context, cfg netConfig) (*qbClient, error) {
	base, err := normalizeQBBase(cfg.QBURL)
	if err != nil {
		return nil, err
	}
	c := &qbClient{base: base}
	if strings.TrimSpace(cfg.QBUser) == "" {
		return c, nil
	}
	status, body, err := c.do(ctx, "POST", "/api/v2/auth/login", url.Values{
		"username": {cfg.QBUser},
		"password": {cfg.QBPass},
	})
	if err != nil {
		if msg, ok := classifyNetError(err); ok {
			return nil, fmt.Errorf("连不上 qBittorrent：%s（检查地址/端口，qB Web UI 要开启）", msg)
		}
		return nil, fmt.Errorf("连不上 qBittorrent：%v", err)
	}
	if status == 403 {
		return nil, fmt.Errorf("qBittorrent 登录被拒（HTTP 403）：用户名/密码不对，或失败次数太多被临时封禁，稍等再试")
	}
	if status != 200 || !strings.Contains(string(body), "Ok") {
		return nil, fmt.Errorf("qBittorrent 登录失败（HTTP %d）：%s", status, truncate(strings.TrimSpace(string(body)), 80))
	}
	return c, nil
}

// testQB is the settings-page 测试连接: login + app version.
func testQB(cfg netConfig) (bool, string) {
	start := time.Now()
	elapsed := func() string { return fmtElapsed(time.Since(start)) }
	if strings.TrimSpace(cfg.QBURL) == "" {
		return false, "未填写 qBittorrent 地址"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, err := qbLogin(ctx, cfg)
	if err != nil {
		return false, "不通: " + err.Error() + "（耗时 " + elapsed() + "）"
	}
	status, body, err := c.do(ctx, "GET", "/api/v2/app/version", nil)
	if err != nil {
		if msg, ok := classifyNetError(err); ok {
			return false, "不通: 连不上 qBittorrent：" + msg + "（耗时 " + elapsed() + "）"
		}
		return false, "不通: " + err.Error() + "（耗时 " + elapsed() + "）"
	}
	if status == 403 {
		return false, "不通: qBittorrent 拒绝访问（HTTP 403）：用户名/密码不对，或 Web UI 未开启本地免认证（耗时 " + elapsed() + "）"
	}
	if status != 200 {
		return false, fmt.Sprintf("不通: qBittorrent 返回 HTTP %d，地址可能不是 qB Web UI（耗时 %s）", status, elapsed())
	}
	return true, fmt.Sprintf("通（qBittorrent %s，耗时 %s）", strings.TrimSpace(string(body)), elapsed())
}

type qbTorrentInfo struct {
	Hash      string `json:"hash"`
	Name      string `json:"name"`
	TotalSize int64  `json:"total_size"`
	State     string `json:"state"`
	Tags      string `json:"tags"`
}

func (c *qbClient) torrentInfo(ctx context.Context, hash string) (*qbTorrentInfo, error) {
	status, body, err := c.do(ctx, "GET", "/api/v2/torrents/info?hashes="+url.QueryEscape(hash), nil)
	if err != nil {
		return nil, err
	}
	if status != 200 {
		return nil, fmt.Errorf("qBittorrent 查询任务失败（HTTP %d）", status)
	}
	var list []qbTorrentInfo
	if json.Unmarshal(body, &list) != nil || len(list) == 0 {
		return nil, nil // not in qB (yet)
	}
	return &list[0], nil
}

func (c *qbClient) torrentFiles(ctx context.Context, hash string) ([]previewFile, error) {
	status, body, err := c.do(ctx, "GET", "/api/v2/torrents/files?hash="+url.QueryEscape(hash), nil)
	if err != nil {
		return nil, err
	}
	if status != 200 {
		return nil, fmt.Errorf("qBittorrent 读文件清单失败（HTTP %d）", status)
	}
	var raw []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("qBittorrent 文件清单无法解析")
	}
	files := make([]previewFile, 0, len(raw))
	for _, f := range raw {
		files = append(files, previewFile{Path: f.Name, Size: f.Size})
	}
	return files, nil
}

func (c *qbClient) deleteTorrent(hash string) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// deleteFiles=false: remove the task only, never touch content.
	_, _, _ = c.do(ctx, "POST", "/api/v2/torrents/delete", url.Values{
		"hashes":      {hash},
		"deleteFiles": {"false"},
	})
}

// magnetURI rebuilds a magnet link from the parsed parts (the
// original string is not retained after parseMagnet).
func magnetURI(pm *parsedMagnet) string {
	// xt stays unescaped (urn:btih:HASH) like real magnet links;
	// only dn/tr values are query-escaped.
	parts := []string{"xt=urn:btih:" + strings.ToUpper(pm.Hex)}
	if pm.Name != "" {
		parts = append(parts, "dn="+url.QueryEscape(pm.Name))
	}
	for _, tr := range pm.Trackers {
		parts = append(parts, "tr="+url.QueryEscape(tr))
	}
	return "magnet:?" + strings.Join(parts, "&")
}

// fetchPreviewViaQB resolves one magnet through qBittorrent. It is a
// var so mode-orchestration tests can stub it.
var fetchPreviewViaQB = func(ctx context.Context, cfg netConfig, pm *parsedMagnet) (*previewResult, error) {
	c, err := qbLogin(ctx, cfg)
	if err != nil {
		return nil, err
	}
	hash := strings.ToLower(pm.Hex)

	// Already in qB? Read it, but only delete afterwards if it is a
	// leftover of our own (tagged); the user's own task stays.
	ours := false
	existing, _ := c.torrentInfo(ctx, hash)
	if existing != nil {
		ours = strings.Contains(existing.Tags, qbPreviewTag)
	} else {
		// Add paused/stopped (both spellings: qB 4.x paused, 5.x
		// stopped) so metadata resolves but no content downloads.
		status, body, err := c.do(ctx, "POST", "/api/v2/torrents/add", url.Values{
			"urls":    {magnetURI(pm)},
			"paused":  {"true"},
			"stopped": {"true"},
			"tags":    {qbPreviewTag},
		})
		if err != nil {
			if msg, ok := classifyNetError(err); ok {
				return nil, fmt.Errorf("qBittorrent 添加磁力失败：%s", msg)
			}
			return nil, fmt.Errorf("qBittorrent 添加磁力失败：%v", err)
		}
		if status != 200 || strings.Contains(string(body), "Fails") {
			return nil, fmt.Errorf("qBittorrent 添加磁力被拒（HTTP %d）：%s", status, truncate(strings.TrimSpace(string(body)), 80))
		}
		ours = true
	}
	if ours {
		defer c.deleteTorrent(hash)
	}

	deadline := time.Now().Add(60 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	lastState := ""
	for {
		files, err := c.torrentFiles(ctx, hash)
		if err == nil && len(files) > 0 {
			res := &previewResult{InfoHash: pm.Hex, Name: pm.Name, FileCount: len(files)}
			for _, f := range files {
				res.TotalSize += f.Size
				if len(res.Files) < previewMaxFiles {
					res.Files = append(res.Files, f)
				} else {
					res.Truncated = true
				}
			}
			if info, err := c.torrentInfo(ctx, hash); err == nil && info != nil {
				if info.Name != "" {
					res.Name = info.Name
				}
				if info.TotalSize > 0 {
					res.TotalSize = info.TotalSize
				}
			}
			logInfo("磁力预览 %s 经 qBittorrent 拿到文件清单：%d 个文件，共 %s；只读元数据，不下载文件内容", previewLogSubject(pm), res.FileCount, humanSize(res.TotalSize))
			return res, nil
		}
		if info, err := c.torrentInfo(ctx, hash); err == nil && info != nil {
			lastState = info.State
			if info.State == "error" || info.State == "missingFiles" {
				return nil, fmt.Errorf("qBittorrent 任务出错（状态 %s），读不到文件清单", info.State)
			}
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			state := lastState
			if state == "" {
				state = "未知"
			}
			return nil, fmt.Errorf("qBittorrent 等元数据超时（任务状态 %s）：可能无人做种，或 qB 的 DHT/Tracker 也连不上，稍后重试", state)
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("qBittorrent 预览超时（任务状态 %s）", lastState)
		case <-time.After(qbPollInterval):
		}
	}
}
