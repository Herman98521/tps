package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ---------- local image cache (/img?u=<encoded url>) ----------
// Posters are downloaded once into CACHE_DIR (default /cache, a compose volume)
// and served from disk afterwards with long-lived cache headers.

func cacheDir() string {
	if d := os.Getenv("CACHE_DIR"); d != "" {
		return d
	}
	return "/cache"
}

func ensureCacheDir() string {
	d := cacheDir()
	if err := os.MkdirAll(d, 0o755); err == nil {
		return d
	}
	fallback := filepath.Join(os.TempDir(), "tps-cache")
	_ = os.MkdirAll(fallback, 0o755)
	logWarn("图片缓存目录 %s 不可写，改用 %s", d, fallback)
	return fallback
}

// validateImageURL: only http/https, and the host must not resolve to a
// private / loopback / link-local / multicast / unspecified address (SSRF guard).
func validateImageURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("图片地址无效")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("图片地址只允许 http/https")
	}
	host := u.Hostname()
	if host == "" {
		return nil, fmt.Errorf("图片地址缺少主机名")
	}
	if ip := net.ParseIP(host); ip != nil {
		if isBlockedIP(ip) {
			return nil, fmt.Errorf("图片地址指向内网，已拒绝")
		}
		return u, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupIP(ctx, "ip", host)
	if err != nil || len(ips) == 0 {
		// DNS may be handled by the outbound proxy; a lookup failure here is not
		// proof of an internal target, so let the fetch attempt decide.
		return u, nil
	}
	for _, ip := range ips {
		if isBlockedIP(ip) {
			return nil, fmt.Errorf("图片地址指向内网，已拒绝")
		}
	}
	return u, nil
}

func isBlockedIP(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified()
}

func imageCacheName(rawurl, contentType string) string {
	sum := sha256.Sum256([]byte(rawurl))
	ext := ".img"
	if exts, err := mime.ExtensionsByType(contentType); err == nil && len(exts) > 0 {
		ext = exts[0]
		if ext == ".jpe" {
			ext = ".jpg"
		}
	}
	return hex.EncodeToString(sum[:]) + ext
}

// findCachedImage returns the cached file for a URL regardless of extension.
func findCachedImage(dir, rawurl string) (string, bool) {
	sum := sha256.Sum256([]byte(rawurl))
	base := hex.EncodeToString(sum[:])
	matches, _ := filepath.Glob(filepath.Join(dir, base+".*"))
	for _, m := range matches {
		if !strings.HasSuffix(m, ".tmp") {
			return m, true
		}
	}
	return "", false
}

var imageClient = &http.Client{
	Timeout: 8 * time.Second, // fail fast: a slow CDN must not drag the page
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return fmt.Errorf("图片重定向过多")
		}
		_, err := validateImageURL(req.URL.String())
		return err
	},
}

// Negative cache: a URL that just failed (e.g. cdn.theporndb.net timeout)
// is not retried for 10 minutes, so pages fail fast and logs stay clean.
var (
	imgFailMu sync.Mutex
	imgFailed = map[string]time.Time{}
)

func markImgFailed(raw string, now time.Time) {
	imgFailMu.Lock()
	imgFailed[raw] = now.Add(10 * time.Minute)
	imgFailMu.Unlock()
}

func imgFailRecently(raw string, now time.Time) bool {
	imgFailMu.Lock()
	defer imgFailMu.Unlock()
	exp, ok := imgFailed[raw]
	if !ok {
		return false
	}
	if now.After(exp) {
		delete(imgFailed, raw)
		return false
	}
	return true
}

func serveCachedImage(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("u")
	if raw == "" {
		sendJSON(w, 400, map[string]any{"error": "缺少图片地址"})
		return
	}
	if _, err := validateImageURL(raw); err != nil {
		sendJSON(w, 400, map[string]any{"error": err.Error()})
		return
	}
	dir := ensureCacheDir()
	if path, ok := findCachedImage(dir, raw); ok {
		serveImageFile(w, r, path)
		return
	}
	if imgFailRecently(raw, time.Now()) {
		sendJSON(w, 404, map[string]any{"error": "图片暂时下载失败"})
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", raw, nil)
	if err != nil {
		sendJSON(w, 400, map[string]any{"error": "图片地址无效"})
		return
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", "image/*,*/*;q=0.8")
	resp, err := imageClient.Do(req)
	if err != nil {
		markImgFailed(raw, time.Now())
		logWarn("海报下载失败（10分钟内不再重试）: %v", err)
		sendJSON(w, 404, map[string]any{"error": "海报下载失败"})
		return
	}
	defer resp.Body.Close()
	ct := resp.Header.Get("Content-Type")
	if resp.StatusCode != 200 || !strings.HasPrefix(ct, "image/") {
		markImgFailed(raw, time.Now())
		logWarn("海报下载失败 HTTP %d type=%s（10分钟内不再重试）", resp.StatusCode, ct)
		sendJSON(w, 404, map[string]any{"error": "海报下载失败"})
		return
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 15<<20))
	if err != nil || len(data) == 0 {
		markImgFailed(raw, time.Now())
		sendJSON(w, 404, map[string]any{"error": "海报下载失败"})
		return
	}
	path := filepath.Join(dir, imageCacheName(raw, ct))
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err == nil {
		_ = os.Rename(tmp, path)
		serveImageFile(w, r, path)
		return
	}
	// Cache dir unwritable: still serve the bytes.
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=2592000, immutable")
	_, _ = w.Write(data)
}

func serveImageFile(w http.ResponseWriter, r *http.Request, path string) {
	f, err := os.Open(path)
	if err != nil {
		sendJSON(w, 404, map[string]any{"error": "图片不存在"})
		return
	}
	defer f.Close()
	st, _ := f.Stat()
	ct := mime.TypeByExtension(filepath.Ext(path))
	if ct == "" {
		ct = "image/jpeg"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "public, max-age=2592000, immutable")
	w.Header().Set("ETag", `"`+filepath.Base(path)+`"`)
	http.ServeContent(w, r, filepath.Base(path), st.ModTime(), f)
}
