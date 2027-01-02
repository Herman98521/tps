package main

// Magnet preview: list the files inside a magnet link without downloading
// the content. Peers are found via DHT (BEP5 get_peers) plus any trackers
// carried in the magnet (BEP15 UDP / HTTP announce), then the torrent
// metadata (info dict) is pulled from a peer with BEP9 ut_metadata.
// Standard library only. Results are cached permanently in Postgres
// (preview_cache, keyed by infohash); only successes are cached.
//
// Fetching can take tens of seconds, so the HTTP handler is async like the
// plugin test: a cache miss returns 202 + job_id and the frontend polls,
// which keeps the reverse proxy from returning a bare 504.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type previewFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

type previewResult struct {
	InfoHash  string        `json:"infohash"`
	Name      string        `json:"name"`
	Files     []previewFile `json:"files"`
	FileCount int           `json:"file_count"`
	TotalSize int64         `json:"total_size"`
	Truncated bool          `json:"truncated,omitempty"`
	Cached    bool          `json:"cached,omitempty"`
	CachedAt  int64         `json:"cached_at,omitempty"`
	// Match verification vs the target scene, recomputed per
	// request from file names (not stored in preview_cache).
	// Channel names how the file list was got （代理中继找种 /
	// NAS 直连找种 / HTTPS 缓存源 / qBittorrent), folded into the
	// one success log line. Transient: not stored in preview_cache.
	Channel         string   `json:"-"`
	MatchStatus     string   `json:"match_status,omitempty"`
	MismatchReasons []string `json:"mismatch_reasons,omitempty"`
	DateNote        string   `json:"date_note,omitempty"`
}

type previewError struct {
	Code string
	Msg  string
}

func (e *previewError) Error() string { return e.Msg }

const (
	previewMaxMetadata = 16 << 20 // 16 MiB info dict cap
	previewMaxFiles    = 5000
	previewPieceSize   = 16384 // BEP9 metadata piece
	previewFetchBudget = 90 * time.Second
	// First background attempt gets 20s: a dead magnet must not
	// hold a worker for the full budget while others queue. It
	// then goes to the back of the retry queue; retries and
	// manual 预览 get the full budget.
	previewFirstTryBudget = 20 * time.Second
)

// ---------- magnet parsing ----------

type parsedMagnet struct {
	InfoHash []byte // 20 bytes
	Hex      string
	Trackers []string
	Name     string
	Raw      string // original magnet (persisted in the unpack backlog)
	// SceneLabel is "片商 日期《片名》" for log lines, so a
	// 磁力预览 log says which scene it belongs to instead of a
	// bare hash. Persisted in preview_backlog.scene_label so
	// background unpack after a restart still logs the scene.
	SceneLabel string
	// Prio is the backlog tier: detail-page best-3 = 3, detail
	// rest = 2, crawl best-3 = 1, crawl rest = 0.
	Prio int
}

// sceneLogLabel renders a scene for one log line:
// "MILFY 2025-07-02《Hot Housewife…》". Missing parts are
// omitted; an all-empty scene yields "".
func sceneLogLabel(sc Scene) string {
	site := strings.TrimSpace(sc.SiteShort)
	if site == "" {
		site = strings.TrimSpace(sc.Site)
	}
	date := strings.TrimSpace(sc.Date)
	if len(date) > 10 {
		date = date[:10]
	}
	parts := []string{}
	if site != "" {
		parts = append(parts, site)
	}
	if date != "" {
		parts = append(parts, date)
	}
	label := strings.Join(parts, " ")
	if title := strings.TrimSpace(sc.Title); title != "" {
		label += "《" + title + "》"
	}
	return label
}

// previewSceneLabels remembers hash -> scene label for this
// process, so a job started without scene context (old backlog
// row, manual click joining a background job) still logs the
// scene once any path registered it.
var (
	previewLabelsMu sync.Mutex
	previewLabels   = map[string]string{}
)

func registerPreviewSceneLabel(pm *parsedMagnet) {
	if pm == nil || pm.SceneLabel == "" {
		return
	}
	previewLabelsMu.Lock()
	previewLabels[pm.Hex] = pm.SceneLabel
	previewLabelsMu.Unlock()
}

// previewLogSubject is what a 磁力预览 log line calls the
// magnet: scene label plus short hash (several resources of
// one scene unpack side by side), or the short hash alone
// when the scene is unknown (e.g. cache import rows).
func previewLogSubject(pm *parsedMagnet) string {
	label := pm.SceneLabel
	if label == "" {
		previewLabelsMu.Lock()
		label = previewLabels[pm.Hex]
		previewLabelsMu.Unlock()
	}
	if label == "" {
		return pm.Hex[:8]
	}
	return label + "（" + pm.Hex[:8] + "）"
}

func parseMagnet(s string) (*parsedMagnet, error) {
	s = strings.TrimSpace(s)
	pm := &parsedMagnet{Raw: s}
	if strings.HasPrefix(strings.ToLower(s), "magnet:?") {
		u, err := url.Parse(s)
		if err != nil {
			return nil, &previewError{"bad_magnet", "磁力链接格式不对"}
		}
		q := u.Query()
		xt := ""
		for _, v := range q["xt"] {
			if strings.HasPrefix(strings.ToLower(v), "urn:btih:") {
				xt = v[len("urn:btih:"):]
				break
			}
		}
		if xt == "" {
			return nil, &previewError{"bad_magnet", "磁力链接里没有 btih 哈希（xt=urn:btih:…）"}
		}
		h, err := decodeInfoHash(xt)
		if err != nil {
			return nil, err
		}
		pm.InfoHash = h
		pm.Trackers = q["tr"]
		pm.Name = q.Get("dn")
	} else {
		// bare hash is accepted too
		h, err := decodeInfoHash(s)
		if err != nil {
			return nil, err
		}
		pm.InfoHash = h
	}
	pm.Hex = hex.EncodeToString(pm.InfoHash)
	return pm, nil
}

func decodeInfoHash(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	if len(s) == 40 {
		if b, err := hex.DecodeString(s); err == nil && len(b) == 20 {
			return b, nil
		}
	}
	if len(s) == 32 { // base32 form
		dec := base32.StdEncoding.WithPadding(base32.NoPadding)
		if b, err := dec.DecodeString(strings.ToUpper(s)); err == nil && len(b) == 20 {
			return b, nil
		}
	}
	return nil, &previewError{"bad_magnet", "磁力哈希不对（应为 40 位十六进制或 32 位 base32）"}
}

// ---------- bencode ----------

func bencode(v any) []byte {
	var buf bytes.Buffer
	bencodeInto(&buf, v)
	return buf.Bytes()
}

func bencodeInto(buf *bytes.Buffer, v any) {
	switch t := v.(type) {
	case int:
		fmt.Fprintf(buf, "i%de", t)
	case int64:
		fmt.Fprintf(buf, "i%de", t)
	case string:
		fmt.Fprintf(buf, "%d:%s", len(t), t)
	case []byte:
		fmt.Fprintf(buf, "%d:", len(t))
		buf.Write(t)
	case []any:
		buf.WriteByte('l')
		for _, e := range t {
			bencodeInto(buf, e)
		}
		buf.WriteByte('e')
	case map[string]any:
		keys := make([]string, 0, len(t))
		for k := range t {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		buf.WriteByte('d')
		for _, k := range keys {
			bencodeInto(buf, k)
			bencodeInto(buf, t[k])
		}
		buf.WriteByte('e')
	}
}

// bdecode parses one bencoded value; returns the value and bytes consumed.
// Strings come back as []byte, ints as int64, lists []any, dicts
// map[string]any.
func bdecode(data []byte) (any, int, error) {
	return bdecodeAt(data, 0, 0)
}

func bdecodeAt(data []byte, off, depth int) (any, int, error) {
	if depth > 64 {
		return nil, 0, fmt.Errorf("bencode 嵌套太深")
	}
	if off >= len(data) {
		return nil, 0, fmt.Errorf("bencode 数据不完整")
	}
	switch c := data[off]; {
	case c == 'i':
		end := bytes.IndexByte(data[off:], 'e')
		if end < 0 {
			return nil, 0, fmt.Errorf("bencode 整数没结尾")
		}
		n, err := strconv.ParseInt(string(data[off+1:off+end]), 10, 64)
		if err != nil {
			return nil, 0, fmt.Errorf("bencode 整数不对: %w", err)
		}
		return n, off + end + 1, nil
	case c == 'l':
		var list []any
		pos := off + 1
		for {
			if pos >= len(data) {
				return nil, 0, fmt.Errorf("bencode 列表没结尾")
			}
			if data[pos] == 'e' {
				return list, pos + 1, nil
			}
			v, next, err := bdecodeAt(data, pos, depth+1)
			if err != nil {
				return nil, 0, err
			}
			list = append(list, v)
			pos = next
		}
	case c == 'd':
		dict := map[string]any{}
		pos := off + 1
		for {
			if pos >= len(data) {
				return nil, 0, fmt.Errorf("bencode 字典没结尾")
			}
			if data[pos] == 'e' {
				return dict, pos + 1, nil
			}
			kv, next, err := bdecodeAt(data, pos, depth+1)
			if err != nil {
				return nil, 0, err
			}
			key, ok := kv.([]byte)
			if !ok {
				return nil, 0, fmt.Errorf("bencode 字典键不是字符串")
			}
			v, next2, err := bdecodeAt(data, next, depth+1)
			if err != nil {
				return nil, 0, err
			}
			dict[string(key)] = v
			pos = next2
		}
	case c >= '0' && c <= '9':
		colon := bytes.IndexByte(data[off:], ':')
		if colon < 0 || colon > 12 {
			return nil, 0, fmt.Errorf("bencode 字符串长度不对")
		}
		n, err := strconv.Atoi(string(data[off : off+colon]))
		if err != nil || n < 0 {
			return nil, 0, fmt.Errorf("bencode 字符串长度不对")
		}
		start := off + colon + 1
		if start+n > len(data) {
			return nil, 0, fmt.Errorf("bencode 字符串不完整")
		}
		return data[start : start+n], start + n, nil
	default:
		return nil, 0, fmt.Errorf("bencode 未知类型 %q", c)
	}
}

func bdict(v any) map[string]any {
	d, _ := v.(map[string]any)
	return d
}
func bstr(v any) string {
	b, _ := v.([]byte)
	return string(b)
}
func bint(v any) int64 {
	n, _ := v.(int64)
	return n
}

// parseInfoFiles turns a torrent info dict into the preview file list.
func parseInfoFiles(info []byte, pm *parsedMagnet) (*previewResult, error) {
	v, _, err := bdecode(info)
	if err != nil {
		return nil, &previewError{"metadata_failed", "元数据解析失败：" + err.Error()}
	}
	d := bdict(v)
	if d == nil {
		return nil, &previewError{"metadata_failed", "元数据不是字典"}
	}
	res := &previewResult{InfoHash: pm.Hex}
	res.Name = bstr(d["name.utf-8"])
	if res.Name == "" {
		res.Name = bstr(d["name"])
	}
	if res.Name == "" {
		res.Name = pm.Name
	}
	if files, ok := d["files"].([]any); ok && len(files) > 0 {
		res.FileCount = len(files)
		for _, fv := range files {
			fd := bdict(fv)
			if fd == nil {
				continue
			}
			size := bint(fd["length"])
			parts := fd["path.utf-8"]
			if parts == nil {
				parts = fd["path"]
			}
			var segs []string
			if list, ok := parts.([]any); ok {
				for _, p := range list {
					if s := bstr(p); s != "" {
						segs = append(segs, s)
					}
				}
			}
			path := strings.Join(segs, "/")
			if path == "" {
				path = res.Name
			}
			res.TotalSize += size
			if len(res.Files) < previewMaxFiles {
				res.Files = append(res.Files, previewFile{Path: path, Size: size})
			} else {
				res.Truncated = true
			}
		}
	} else {
		size := bint(d["length"])
		res.FileCount = 1
		res.TotalSize = size
		res.Files = []previewFile{{Path: res.Name, Size: size}}
	}
	if res.Files == nil {
		res.Files = []previewFile{}
	}
	return res, nil
}

// ---------- peer discovery: DHT (BEP5) + trackers ----------

var dhtBootstrap = []string{
	"router.bittorrent.com:6881",
	"dht.transmissionbt.com:6881",
	"router.utorrent.com:6881",
	"dht.libtorrent.org:25401",
}

type dhtNode struct {
	id   []byte // may be nil for bootstrap
	addr *net.UDPAddr
}

type peerEvent struct {
	addr string
	via  string
}

type peerSet struct {
	mu     sync.Mutex
	m      map[string]bool
	onAdd  func(string) // streaming hook: fired once per new peer
	notify chan peerEvent
	via    string
}

func (p *peerSet) add(addr string) {
	p.mu.Lock()
	if p.m == nil {
		p.m = map[string]bool{}
	}
	isNew := !p.m[addr]
	p.m[addr] = true
	onAdd, notify, via := p.onAdd, p.notify, p.via
	p.mu.Unlock()
	if isNew && onAdd != nil {
		onAdd(addr)
	}
	if isNew && notify != nil {
		select {
		case notify <- peerEvent{addr, via}:
		default: // consumer caps attempts anyway; never block discovery
		}
	}
}

// addVia records a peer found by one discovery channel and
// streams it to the consumer immediately (first peer starts the
// metadata pull; later peers join while discovery continues).
func (p *peerSet) addVia(addr, via string) {
	p.mu.Lock()
	if p.m == nil {
		p.m = map[string]bool{}
	}
	isNew := !p.m[addr]
	p.m[addr] = true
	notify := p.notify
	p.mu.Unlock()
	if isNew && notify != nil {
		select {
		case notify <- peerEvent{addr, via}:
		default:
		}
	}
}

func (p *peerSet) list() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]string, 0, len(p.m))
	for a := range p.m {
		out = append(out, a)
	}
	sort.Strings(out)
	return out
}
func (p *peerSet) len() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.m)
}

// parseCompactPeers: 6 bytes each (4 IP + 2 port).
func parseCompactPeers(b []byte) []string {
	var out []string
	for len(b) >= 6 {
		ip := net.IPv4(b[0], b[1], b[2], b[3])
		port := binary.BigEndian.Uint16(b[4:6])
		if port != 0 && !ip.IsUnspecified() {
			out = append(out, net.JoinHostPort(ip.String(), strconv.Itoa(int(port))))
		}
		b = b[6:]
	}
	return out
}

// parseCompactNodes: 26 bytes each (20 id + 4 IP + 2 port).
func parseCompactNodes(b []byte) []dhtNode {
	var out []dhtNode
	for len(b) >= 26 {
		port := binary.BigEndian.Uint16(b[24:26])
		if port != 0 {
			id := make([]byte, 20)
			copy(id, b[:20])
			out = append(out, dhtNode{id: id, addr: &net.UDPAddr{
				IP:   net.IPv4(b[20], b[21], b[22], b[23]),
				Port: int(port),
			}})
		}
		b = b[26:]
	}
	return out
}

func xorDist(a, b []byte) []byte {
	out := make([]byte, len(a))
	for i := range a {
		out[i] = a[i] ^ b[i]
	}
	return out
}

// dhtGetPeers runs iterative get_peers lookups. Returns peers found and how
// many DHT nodes answered at all (0 usually means UDP egress is blocked).
// Warm DHT routing cache: nodes that answered before are kept
// (30 min) and seed the next lookup, so discovery does not cold
// start from the bootstrap routers every magnet. Bootstrap DNS
// resolutions are cached too.
var (
	dhtWarmMu    sync.Mutex
	dhtWarmNodes = map[string]dhtWarmNode{}
	dhtBootCache []dhtNode
)

type dhtWarmNode struct {
	node dhtNode
	at   time.Time
}

func dhtRememberNode(n dhtNode) {
	if n.addr == nil {
		return
	}
	dhtWarmMu.Lock()
	defer dhtWarmMu.Unlock()
	if len(dhtWarmNodes) >= 256 {
		for k, v := range dhtWarmNodes {
			if time.Since(v.at) > 10*time.Minute {
				delete(dhtWarmNodes, k)
			}
		}
		if len(dhtWarmNodes) >= 256 {
			return
		}
	}
	dhtWarmNodes[n.addr.String()] = dhtWarmNode{n, time.Now()}
}

func dhtSeedNodes() []dhtNode {
	dhtWarmMu.Lock()
	defer dhtWarmMu.Unlock()
	var out []dhtNode
	for k, v := range dhtWarmNodes {
		if time.Since(v.at) > 30*time.Minute {
			delete(dhtWarmNodes, k)
			continue
		}
		out = append(out, v.node)
	}
	if dhtBootCache == nil {
		for _, h := range dhtBootstrap {
			if addr, err := net.ResolveUDPAddr("udp", h); err == nil {
				dhtBootCache = append(dhtBootCache, dhtNode{addr: addr})
			}
		}
	}
	return append(out, dhtBootCache...)
}

func dhtGetPeers(ctx context.Context, infoHash []byte, peers *peerSet, dial udpDialer, noteErr func(error)) int {
	ownID := make([]byte, 20)
	_, _ = rand.Read(ownID)
	var nodes []dhtNode
	seen := map[string]bool{}
	for _, n := range dhtSeedNodes() {
		if !seen[n.addr.String()] {
			seen[n.addr.String()] = true
			nodes = append(nodes, n)
		}
	}
	queried := map[string]bool{}
	responded := 0
	var mu sync.Mutex
	for round := 0; round < 8; round++ {
		if ctx.Err() != nil || peers.len() >= 60 {
			break
		}
		// closest unqueried nodes first
		var todo []dhtNode
		for _, n := range nodes {
			if !queried[n.addr.String()] {
				todo = append(todo, n)
			}
		}
		if len(todo) == 0 {
			break
		}
		sort.Slice(todo, func(i, j int) bool {
			if todo[i].id == nil || todo[j].id == nil {
				return todo[j].id != nil
			}
			return bytes.Compare(xorDist(todo[i].id, infoHash), xorDist(todo[j].id, infoHash)) < 0
		})
		if len(todo) > 16 {
			todo = todo[:16]
		}
		var wg sync.WaitGroup
		for _, n := range todo {
			queried[n.addr.String()] = true
			wg.Add(1)
			go func(n dhtNode) {
				defer wg.Done()
				gotPeers, gotNodes, respID, ok := dhtQuery(ctx, n.addr, ownID, infoHash, dial, noteErr)
				if !ok {
					return
				}
				dhtRememberNode(dhtNode{id: respID, addr: n.addr})
				mu.Lock()
				responded++
				for _, gn := range gotNodes {
					if !seen[gn.addr.String()] {
						seen[gn.addr.String()] = true
						nodes = append(nodes, gn)
					}
				}
				mu.Unlock()
				for _, p := range gotPeers {
					peers.add(p)
				}
			}(n)
		}
		wg.Wait()
	}
	return responded
}

func dhtQuery(ctx context.Context, addr *net.UDPAddr, ownID, infoHash []byte, dial udpDialer, noteErr func(error)) ([]string, []dhtNode, []byte, bool) {
	conn, err := dial(ctx, addr)
	if err != nil {
		if noteErr != nil {
			noteErr(err)
		}
		return nil, nil, nil, false
	}
	defer conn.Close()
	tid := make([]byte, 2)
	_, _ = rand.Read(tid)
	msg := bencode(map[string]any{
		"t": tid, "y": "q", "q": "get_peers",
		"a": map[string]any{"id": ownID, "info_hash": infoHash},
	})
	deadline := time.Now().Add(3 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	if _, err := conn.Write(msg); err != nil {
		return nil, nil, nil, false
	}
	buf := make([]byte, 65536)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			return nil, nil, nil, false
		}
		v, _, err := bdecode(buf[:n])
		if err != nil {
			continue
		}
		d := bdict(v)
		if d == nil || bstr(d["y"]) != "r" {
			continue
		}
		r := bdict(d["r"])
		if r == nil {
			return nil, nil, nil, true
		}
		var gotPeers []string
		if vals, ok := r["values"].([]any); ok {
			for _, val := range vals {
				if b, ok := val.([]byte); ok {
					gotPeers = append(gotPeers, parseCompactPeers(b)...)
				}
			}
		}
		var gotNodes []dhtNode
		if nb, ok := r["nodes"].([]byte); ok {
			gotNodes = parseCompactNodes(nb)
		}
		respID, _ := r["id"].([]byte)
		return gotPeers, gotNodes, respID, true
	}
}

// trackerPeers asks the magnet's own trackers (best effort, parallel).
func trackerPeers(ctx context.Context, pm *parsedMagnet, peers *peerSet, dial udpDialer, noteErr func(error)) {
	var wg sync.WaitGroup
	seen := map[string]bool{}
	for _, tr := range pm.Trackers {
		tr = strings.TrimSpace(tr)
		if tr == "" || seen[tr] || len(seen) >= 12 {
			continue
		}
		seen[tr] = true
		wg.Add(1)
		go func(tr string) {
			defer wg.Done()
			var got []string
			var err error
			if strings.HasPrefix(strings.ToLower(tr), "udp://") {
				got, err = udpTrackerAnnounce(ctx, tr, pm.InfoHash, dial, noteErr)
			} else if strings.HasPrefix(strings.ToLower(tr), "http") {
				got, err = httpTrackerAnnounce(ctx, tr, pm.InfoHash)
			}
			if err == nil {
				for _, p := range got {
					peers.add(p)
				}
			}
		}(tr)
	}
	wg.Wait()
}

func makePeerID() []byte {
	id := make([]byte, 20)
	copy(id, "-TPS1000-")
	_, _ = rand.Read(id[9:])
	return id
}

// BEP15 UDP tracker announce.
func udpTrackerAnnounce(ctx context.Context, raw string, infoHash []byte, dial udpDialer, noteErr func(error)) ([]string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("tracker 地址不对")
	}
	addr, err := net.ResolveUDPAddr("udp", u.Host)
	if err != nil {
		return nil, err
	}
	conn, err := dial(ctx, addr)
	if err != nil {
		if noteErr != nil {
			noteErr(err)
		}
		return nil, err
	}
	defer conn.Close()
	deadline := time.Now().Add(6 * time.Second)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetDeadline(deadline)
	buf := make([]byte, 65536)
	// connect
	tx := make([]byte, 4)
	_, _ = rand.Read(tx)
	req := make([]byte, 16)
	binary.BigEndian.PutUint64(req[0:8], 0x41727101980)
	binary.BigEndian.PutUint32(req[8:12], 0) // action connect
	copy(req[12:16], tx)
	if _, err := conn.Write(req); err != nil {
		return nil, err
	}
	n, err := conn.Read(buf)
	if err != nil || n < 16 || binary.BigEndian.Uint32(buf[0:4]) != 0 || !bytes.Equal(buf[4:8], tx) {
		return nil, fmt.Errorf("tracker connect 失败")
	}
	connID := buf[8:16]
	// announce
	_, _ = rand.Read(tx)
	req = make([]byte, 98)
	copy(req[0:8], connID)
	binary.BigEndian.PutUint32(req[8:12], 1) // action announce
	copy(req[12:16], tx)
	copy(req[16:36], infoHash)
	copy(req[36:56], makePeerID())
	// downloaded/left/uploaded = 0, event=0, ip=0
	_, _ = rand.Read(req[84:88])                       // key
	binary.BigEndian.PutUint32(req[88:92], 0xFFFFFFFF) // num_want -1
	binary.BigEndian.PutUint16(req[92:94], 6881)       // port
	if _, err := conn.Write(req); err != nil {
		return nil, err
	}
	n, err = conn.Read(buf)
	if err != nil || n < 20 || binary.BigEndian.Uint32(buf[0:4]) != 1 || !bytes.Equal(buf[4:8], tx) {
		return nil, fmt.Errorf("tracker announce 失败")
	}
	return parseCompactPeers(buf[20:n]), nil
}

func httpTrackerAnnounce(ctx context.Context, raw string, infoHash []byte) ([]string, error) {
	sep := "?"
	if strings.Contains(raw, "?") {
		sep = "&"
	}
	q := url.Values{}
	q.Set("peer_id", string(makePeerID()))
	q.Set("port", "6881")
	q.Set("uploaded", "0")
	q.Set("downloaded", "0")
	q.Set("left", "1")
	q.Set("compact", "1")
	q.Set("event", "started")
	// info_hash must be the raw 20 bytes, percent-escaped
	full := raw + sep + "info_hash=" + url.QueryEscape(string(infoHash)) + "&" + q.Encode()
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, "GET", full, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	v, _, err := bdecode(body)
	if err != nil {
		return nil, err
	}
	d := bdict(v)
	if d == nil {
		return nil, fmt.Errorf("tracker 响应不对")
	}
	if failure := bstr(d["failure reason"]); failure != "" {
		return nil, fmt.Errorf("tracker 拒绝: %s", failure)
	}
	switch p := d["peers"].(type) {
	case []byte:
		return parseCompactPeers(p), nil
	case []any:
		var out []string
		for _, pv := range p {
			pd := bdict(pv)
			if pd != nil && bstr(pd["ip"]) != "" {
				out = append(out, net.JoinHostPort(bstr(pd["ip"]), strconv.Itoa(int(bint(pd["port"])))))
			}
		}
		return out, nil
	}
	return nil, nil
}

// ---------- BEP9 ut_metadata from one peer ----------

func fetchMetadataFromPeer(ctx context.Context, addr string, infoHash []byte) ([]byte, error) {
	return fetchMetadataFromPeerVia(ctx, addr, infoHash, nil)
}

// socks5Connect opens a TCP connection to target through the proxy
// (Clash mixed port serves SOCKS5 on the proxy address).
func socks5Connect(ctx context.Context, proxy *url.URL, target string) (net.Conn, error) {
	d := net.Dialer{Timeout: 6 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", proxy.Host)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (net.Conn, error) { conn.Close(); return nil, err }
	_ = conn.SetDeadline(time.Now().Add(8 * time.Second))
	if err := socks5Handshake(conn, proxy); err != nil {
		return fail(err)
	}
	host, portStr, err := net.SplitHostPort(target)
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
	req = append(req, byte(port>>8), byte(port))
	if _, err := conn.Write(req); err != nil {
		return fail(err)
	}
	head := make([]byte, 4)
	if _, err := io.ReadFull(conn, head); err != nil {
		return fail(err)
	}
	if head[0] != 0x05 || head[1] != 0x00 {
		return fail(fmt.Errorf("代理连做种者被拒（socks5 code=%d）", head[1]))
	}
	var skip int
	switch head[3] {
	case 0x01:
		skip = 4 + 2
	case 0x04:
		skip = 16 + 2
	case 0x03:
		lb := make([]byte, 1)
		if _, err := io.ReadFull(conn, lb); err != nil {
			return fail(err)
		}
		skip = int(lb[0]) + 2
	default:
		return fail(fmt.Errorf("socks5 回复地址类型不对"))
	}
	if _, err := io.ReadFull(conn, make([]byte, skip)); err != nil {
		return fail(err)
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

// fetchMetadataFromPeerVia races NAS-direct TCP against the proxy
// SOCKS5 path (when a proxy is configured): discovery could find
// peers through the relay while direct TCP to them is blocked, so
// the metadata pull itself must not be direct-only. First
// connected path wins, the loser is closed.
func fetchMetadataFromPeerVia(ctx context.Context, addr string, infoHash []byte, proxy *url.URL) ([]byte, error) {
	type dialRes struct {
		conn net.Conn
		err  error
	}
	dialCh := make(chan dialRes, 2)
	d := net.Dialer{Timeout: 6 * time.Second}
	go func() {
		c, err := d.DialContext(ctx, "tcp", addr)
		dialCh <- dialRes{c, err}
	}()
	paths := 1
	if proxy != nil {
		paths++
		go func() {
			c, err := socks5Connect(ctx, proxy, addr)
			dialCh <- dialRes{c, err}
		}()
	}
	var conn net.Conn
	var dialErr error
	consumed := 0
	for consumed < paths && conn == nil {
		consumed++
		r := <-dialCh
		if r.err == nil {
			conn = r.conn
		} else {
			dialErr = r.err
		}
	}
	if conn == nil {
		return nil, dialErr
	}
	// close the losing path when it lands
	go func() {
		for i := consumed; i < paths; i++ {
			if r := <-dialCh; r.conn != nil {
				r.conn.Close()
			}
		}
	}()
	defer conn.Close()
	deadline := time.Now().Add(25 * time.Second)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)

	// handshake: pstrlen + pstr + reserved (extension bit) + infohash + peer id
	hs := make([]byte, 0, 68)
	hs = append(hs, 19)
	hs = append(hs, "BitTorrent protocol"...)
	reserved := make([]byte, 8)
	reserved[5] |= 0x10 // BEP10 extension protocol
	hs = append(hs, reserved...)
	hs = append(hs, infoHash...)
	hs = append(hs, makePeerID()...)
	if _, err := conn.Write(hs); err != nil {
		return nil, err
	}
	head := make([]byte, 1)
	if _, err := io.ReadFull(conn, head); err != nil {
		return nil, fmt.Errorf("对方没回握手: %w", err)
	}
	rest := make([]byte, int(head[0])+8+20+20)
	if _, err := io.ReadFull(conn, rest); err != nil {
		return nil, fmt.Errorf("握手不完整: %w", err)
	}
	pstrLen := int(head[0])
	if string(rest[:pstrLen]) != "BitTorrent protocol" {
		return nil, fmt.Errorf("对方不是 BT 协议")
	}
	if rest[pstrLen+5]&0x10 == 0 {
		return nil, fmt.Errorf("对方不支持扩展协议（无 ut_metadata）")
	}
	if !bytes.Equal(rest[pstrLen+8:pstrLen+28], infoHash) {
		return nil, fmt.Errorf("对方握手的 infohash 不一致")
	}

	// our extended handshake: ut_metadata = 1
	extHS := bencode(map[string]any{"m": map[string]any{"ut_metadata": 1}})
	if err := writePeerMsg(conn, 20, append([]byte{0}, extHS...)); err != nil {
		return nil, err
	}

	var theirUT int64 = -1
	var metadataSize int64 = -1
	var pieces [][]byte
	got := 0
	requested := false
	for {
		id, payload, err := readPeerMsg(conn)
		if err != nil {
			return nil, err
		}
		if id != 20 || len(payload) < 1 {
			continue // bitfield/have/keepalive etc.
		}
		extID := payload[0]
		v, consumed, err := bdecode(payload[1:])
		if err != nil {
			continue
		}
		dict := bdict(v)
		if dict == nil {
			continue
		}
		if extID == 0 {
			// their extended handshake
			m := bdict(dict["m"])
			if m == nil || bint(m["ut_metadata"]) == 0 {
				return nil, fmt.Errorf("对方不支持 ut_metadata")
			}
			theirUT = bint(m["ut_metadata"])
			metadataSize = bint(dict["metadata_size"])
			if metadataSize <= 0 || metadataSize > previewMaxMetadata {
				return nil, fmt.Errorf("元数据大小异常（%d 字节）", metadataSize)
			}
			nPieces := int((metadataSize + previewPieceSize - 1) / previewPieceSize)
			pieces = make([][]byte, nPieces)
			for i := 0; i < nPieces; i++ {
				reqDict := bencode(map[string]any{"msg_type": 0, "piece": i})
				if err := writePeerMsg(conn, 20, append([]byte{byte(theirUT)}, reqDict...)); err != nil {
					return nil, err
				}
			}
			requested = true
			continue
		}
		if extID != 1 || !requested {
			continue
		}
		switch bint(dict["msg_type"]) {
		case 1: // data
			piece := int(bint(dict["piece"]))
			data := payload[1+consumed:]
			if piece < 0 || piece >= len(pieces) || pieces[piece] != nil {
				continue
			}
			cp := make([]byte, len(data))
			copy(cp, data)
			pieces[piece] = cp
			got++
			if got == len(pieces) {
				info := bytes.Join(pieces, nil)
				if int64(len(info)) != metadataSize {
					return nil, fmt.Errorf("元数据长度对不上（%d != %d）", len(info), metadataSize)
				}
				sum := sha1.Sum(info)
				if !bytes.Equal(sum[:], infoHash) {
					return nil, fmt.Errorf("元数据 sha1 校验不过")
				}
				return info, nil
			}
		case 2: // reject
			return nil, fmt.Errorf("对方拒绝提供元数据")
		}
	}
}

func writePeerMsg(conn net.Conn, id byte, payload []byte) error {
	msg := make([]byte, 4+1+len(payload))
	binary.BigEndian.PutUint32(msg[0:4], uint32(1+len(payload)))
	msg[4] = id
	copy(msg[5:], payload)
	_, err := conn.Write(msg)
	return err
}

func readPeerMsg(conn net.Conn) (byte, []byte, error) {
	lenBuf := make([]byte, 4)
	if _, err := io.ReadFull(conn, lenBuf); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(lenBuf)
	if n == 0 {
		return 0xFF, nil, nil // keepalive
	}
	if n > previewMaxMetadata+65536 {
		return 0, nil, fmt.Errorf("对方消息过大（%d）", n)
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(conn, buf); err != nil {
		return 0, nil, err
	}
	return buf[0], buf[1:], nil
}

// ---------- HTTPS torrent-cache fallback ----------
// When DHT/tracker find no peers (e.g. NAS UDP outbound blocked),
// pull the .torrent from public metadata caches over HTTPS through
// the configured proxy (outboundClient). Binary payload, so the
// HTML bypass channels (trawl/FlareSolverr) do not apply here.
var previewCacheSources = []string{
	"https://itorrents.org/torrent/%s.torrent",
	"https://torrage.info/torrent.php?h=%s",
	"https://btcache.me/torrent/%s",
}

// parseTorrentFile extracts the raw info dict from a .torrent file,
// verifies its sha1 equals the magnet infohash, and lists files.
func parseTorrentFile(data []byte, pm *parsedMagnet) (*previewResult, error) {
	if len(data) == 0 || data[0] != 'd' {
		return nil, fmt.Errorf("不是 torrent 文件")
	}
	pos := 1
	for pos < len(data) && data[pos] != 'e' {
		kv, next, err := bdecodeAt(data, pos, 0)
		if err != nil {
			return nil, err
		}
		key, _ := kv.([]byte)
		_, vend, err := bdecodeAt(data, next, 0)
		if err != nil {
			return nil, err
		}
		if string(key) == "info" {
			raw := data[next:vend]
			sum := sha1.Sum(raw)
			if !bytes.Equal(sum[:], pm.InfoHash) {
				return nil, fmt.Errorf("torrent infohash 与磁力不一致")
			}
			return parseInfoFiles(raw, pm)
		}
		pos = vend
	}
	return nil, fmt.Errorf("torrent 文件里没有 info")
}

// fetchTorrentCache tries each cache source in order. found=false
// with a detail distinguishing "cache has no such torrent" (404)
// from network/parse failures.
func fetchTorrentCache(ctx context.Context, pm *parsedMagnet) (*previewResult, bool, string) {
	hash := strings.ToUpper(pm.Hex)
	type outcome struct {
		res      *previewResult
		notFound bool
		failed   string
	}
	// All sources race in parallel: serial 15s-per-source waits
	// made this fallback slower than DHT itself.
	results := make(chan outcome, len(previewCacheSources))
	for _, tmpl := range previewCacheSources {
		go func(tmpl string) {
			target := fmt.Sprintf(tmpl, hash)
			reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			req, err := http.NewRequestWithContext(reqCtx, "GET", target, nil)
			if err != nil {
				results <- outcome{failed: "网络错误"}
				return
			}
			req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0 Safari/537.36")
			resp, err := outboundClient(target).Do(req)
			if err != nil {
				if msg, ok := classifyNetError(err); ok {
					results <- outcome{failed: msg}
				} else {
					results <- outcome{failed: "网络错误"}
				}
				return
			}
			body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
			resp.Body.Close()
			if resp.StatusCode == 404 {
				results <- outcome{notFound: true}
				return
			}
			if err != nil || resp.StatusCode != 200 {
				results <- outcome{failed: fmt.Sprintf("HTTP %d", resp.StatusCode)}
				return
			}
			res, err := parseTorrentFile(body, pm)
			if err != nil {
				results <- outcome{failed: err.Error()}
				return
			}
			res.Channel = "HTTPS 缓存源"
			results <- outcome{res: res}
		}(tmpl)
	}
	notFound, failed := 0, []string{}
	for range previewCacheSources {
		o := <-results
		if o.res != nil {
			return o.res, true, ""
		}
		if o.notFound {
			notFound++
		} else if o.failed != "" {
			failed = append(failed, o.failed)
		}
	}
	if notFound > 0 && len(failed) == 0 {
		return nil, false, "公开 torrent 缓存服务里没有这个种子"
	}
	return nil, false, "torrent 缓存服务拉取失败：" + strings.Join(failed, "；")
}

// ---------- fetch orchestration ----------

// previewFetch is a var so tests can stub the network part.
var previewFetch = fetchPreviewNetwork

// fetchPreviewNetwork applies the preview mode setting:
//   - auto: relay/direct DHT + HTTPS cache, qBittorrent in parallel
//   - qb:   qBittorrent first, then the auto chain
//   - noqb: never hand the magnet to qBittorrent
//
// Successful results are cached permanently by the job runner
// (preview_cache), whichever channel produced them.
func fetchPreviewNetwork(ctx context.Context, pm *parsedMagnet) (*previewResult, error) {
	cfg := loadNetConfig()
	mode := normalizePreviewMode(cfg.PreviewMode)
	qbConfigured := strings.TrimSpace(cfg.QBURL) != ""
	var qbFirstErr string
	if mode == "qb" {
		if !qbConfigured {
			qbFirstErr = "未填写 qBittorrent 地址"
		} else if res, err := fetchPreviewViaQB(ctx, cfg, pm); err == nil {
			return res, nil
		} else {
			qbFirstErr = err.Error()
			logWarn("磁力预览 %s 优先 qBittorrent 失败：%s；自动回退代理中继、直连找种和 HTTPS 缓存源", previewLogSubject(pm), qbFirstErr)
		}
	}
	if mode == "auto" && qbConfigured {
		// qB races the classic chain instead of waiting as the
		// last fallback: whichever produces the file list first
		// wins, the loser is cancelled (qB task cleanup runs on
		// its own background context).
		raceCtx, raceCancel := context.WithCancel(ctx)
		defer raceCancel()
		type raceRes struct {
			res *previewResult
			err error
			qb  bool
		}
		raceCh := make(chan raceRes, 2)
		go func() {
			res, err := previewClassicFetch(raceCtx, pm, cfg)
			raceCh <- raceRes{res, err, false}
		}()
		go func() {
			res, err := fetchPreviewViaQB(raceCtx, cfg, pm)
			raceCh <- raceRes{res, err, true}
		}()
		var classicErr, qbErr error
		for i := 0; i < 2; i++ {
			r := <-raceCh
			if r.err == nil {
				return r.res, nil
			}
			if r.qb {
				qbErr = r.err
			} else {
				classicErr = r.err
			}
		}
		return nil, &previewError{previewErrCode(classicErr),
			classicErr.Error() + "；qBittorrent 并行也失败：" + qbErr.Error()}
	}
	res, err := previewClassicFetch(ctx, pm, cfg)
	if err == nil {
		return res, nil
	}
	if qbFirstErr != "" {
		return nil, &previewError{previewErrCode(err),
			"优先 qB 失败：" + qbFirstErr + "；" + err.Error()}
	}
	return nil, err
}

func previewErrCode(err error) string {
	if pe, ok := err.(*previewError); ok {
		return pe.Code
	}
	return "metadata_failed"
}

// previewClassicFetch is a var so mode tests can stub the DHT chain.
var previewClassicFetch = fetchPreviewClassic

func fetchPreviewClassic(ctx context.Context, pm *parsedMagnet, cfg netConfig) (*previewResult, error) {
	// Everything races in parallel — relay discovery, direct
	// discovery and the HTTPS torrent cache. Peers stream in:
	// the metadata pull starts on the FIRST seeder found (direct
	// TCP and proxy SOCKS5 raced per peer), later seeders join
	// while discovery continues, and a cache hit wins at once.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cacheCtx, cacheCancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cacheCancel()
	type cacheOutcome struct {
		res    *previewResult
		found  bool
		detail string
	}
	cacheCh := make(chan cacheOutcome, 1)
	go func() {
		res, found, detail := fetchTorrentCache(cacheCtx, pm)
		cacheCh <- cacheOutcome{res, found, detail}
	}()

	var proxy *url.URL
	if cfg.ProxyURL != "" {
		proxy, _ = relayProxyURL(cfg) // SOCKS5 endpoint on the proxy address
	}
	shared := &peerSet{notify: make(chan peerEvent, 128)}
	type discOutcome struct{ d previewDiscovery }
	discCh := make(chan discOutcome, 2)
	channels := 0
	if cfg.PreviewUDPRelay && proxy != nil {
		channels++
		go func() {
			discCh <- discOutcome{discoverPeers(ctx, pm, "relay", socksUDPDialer(proxy), 10*time.Second, shared)}
		}()
	}
	channels++
	go func() {
		discCh <- discOutcome{discoverPeers(ctx, pm, "direct", directUDPDial, 10*time.Second, shared)}
	}()

	type outcome struct {
		info []byte
		err  error
	}
	results := make(chan outcome, 64)
	sem := make(chan struct{}, 16)
	peerVias := map[string]bool{}
	var attempts []previewDiscovery
	var cacheRes *cacheOutcome
	launched, tried := 0, 0
	var lastErr error
	for {
		// Done when discovery ended, every launched peer was
		// tried, and the cache answered.
		if len(attempts) >= channels && tried >= launched && cacheRes != nil {
			break
		}
		select {
		case ev := <-shared.notify:
			peerVias[ev.via] = true
			if launched >= 40 {
				continue
			}
			launched++
			go func(addr string) {
				sem <- struct{}{}
				defer func() { <-sem }()
				info, err := fetchMetadataFromPeerVia(ctx, addr, pm.InfoHash, proxy)
				results <- outcome{info, err}
			}(ev.addr)
		case o := <-discCh:
			attempts = append(attempts, o.d)
		case o := <-results:
			tried++
			if o.err == nil {
				res, perr := parseInfoFiles(o.info, pm)
				if perr == nil {
					n := launched
					switch {
					case peerVias["relay"] && peerVias["direct"]:
						res.Channel = fmt.Sprintf("代理中继+NAS 直连并行找种（%d 个做种者）", n)
					case peerVias["relay"]:
						res.Channel = fmt.Sprintf("代理 UDP 中继找种（%d 个做种者）", n)
					case peerVias["direct"]:
						res.Channel = fmt.Sprintf("NAS 直连找种（%d 个做种者）", n)
					default:
						res.Channel = fmt.Sprintf("找种网络（%d 个做种者）", n)
					}
				}
				return res, perr
			}
			lastErr = o.err
		case c := <-cacheCh:
			cacheRes = &c
			if c.found {
				return c.res, nil
			}
			cacheCh = nil
		case <-ctx.Done():
			return nil, &previewError{"timeout", fmt.Sprintf("预览超时：已试 %d/%d 个 peer 还没拉到元数据，稍后重试", tried, launched)}
		}
	}
	if launched == 0 {
		msg := "没找到 peer：" + discoveryFailDetail(attempts) + "；已改走 HTTPS torrent 缓存：" + cacheRes.detail
		return nil, &previewError{"no_peers", msg}
	}
	return nil, &previewError{"metadata_failed",
		fmt.Sprintf("元数据拉取失败：%d 个 peer 都没给（最后错误：%v），HTTPS torrent 缓存也未拿到：%s", launched, lastErr, cacheRes.detail)}
}

// ---------- permanent cache (preview_cache) ----------

var previewCacheGet = func(hexHash string) (*previewResult, bool) {
	if pool == nil {
		return nil, false
	}
	var data []byte
	var created int64
	err := pool.QueryRow(context.Background(),
		`SELECT data,created FROM preview_cache WHERE infohash=$1`, hexHash).Scan(&data, &created)
	if err != nil {
		return nil, false
	}
	var res previewResult
	if json.Unmarshal(data, &res) != nil {
		return nil, false
	}
	res.Cached = true
	res.CachedAt = created
	return &res, true
}

var previewCachePut = func(res *previewResult) {
	if pool == nil {
		return
	}
	b, err := json.Marshal(res)
	if err != nil {
		return
	}
	_, _ = pool.Exec(context.Background(),
		`INSERT INTO preview_cache(infohash,data,created) VALUES($1,$2,$3)
		 ON CONFLICT(infohash) DO UPDATE SET data=excluded.data, created=excluded.created`,
		res.InfoHash, b, time.Now().Unix())
}

// previewCacheGetMany batch-reads preview_cache for a result set
// (one query per scene load, not one per resource). Var so tests
// can stub it without a DB.
var previewCacheGetMany = func(hexHashes []string) map[string]*previewResult {
	out := map[string]*previewResult{}
	if pool == nil || len(hexHashes) == 0 {
		return out
	}
	rows, err := pool.Query(context.Background(),
		`SELECT infohash,data,created FROM preview_cache WHERE infohash = ANY($1)`, hexHashes)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var h string
		var data []byte
		var created int64
		if rows.Scan(&h, &data, &created) != nil {
			continue
		}
		var res previewResult
		if json.Unmarshal(data, &res) != nil {
			continue
		}
		res.Cached = true
		res.CachedAt = created
		out[strings.ToLower(h)] = &res
	}
	return out
}

// ---------- unpack failure reasons (preview_failures) ----------
//
// Every matched resource pulled in is queued for background
// unpack (mismatch rows never are); when unpack cannot get the
// file list, the reason is stored per
// infohash (DB + memory) and shown on the resource row, instead
// of the row sitting at 后台解包中 forever with the cause only in
// the log. Success clears the record. Restart keeps the DB copy.

type previewFailure struct {
	Reason   string
	FailedAt int64
	Attempts int // failed attempts in this sequence (first try + retries)
}

var (
	previewFailuresMu  sync.Mutex
	previewFailuresMem = map[string]previewFailure{}
)

// previewFailurePut records one failed attempt and returns how
// many failed attempts this hash has now (first try = 1, then up
// to previewUnpackMaxRetries automatic retries).
var previewFailurePut = func(hexHash, reason string) int {
	now := time.Now().Unix()
	previewFailuresMu.Lock()
	attempts := previewFailuresMem[hexHash].Attempts + 1
	previewFailuresMem[hexHash] = previewFailure{reason, now, attempts}
	previewFailuresMu.Unlock()
	if pool == nil {
		return attempts
	}
	var dbAttempts int
	err := pool.QueryRow(context.Background(),
		`INSERT INTO preview_failures(infohash,reason,failed,attempts) VALUES($1,$2,$3,1)
		 ON CONFLICT(infohash) DO UPDATE SET reason=excluded.reason, failed=excluded.failed,
		   attempts=preview_failures.attempts+1
		 RETURNING attempts`,
		hexHash, reason, now).Scan(&dbAttempts)
	if err == nil && dbAttempts > 0 {
		// DB count survives restarts; memory may have started at 0.
		previewFailuresMu.Lock()
		previewFailuresMem[hexHash] = previewFailure{reason, now, dbAttempts}
		previewFailuresMu.Unlock()
		return dbAttempts
	}
	return attempts
}

var previewFailureDelete = func(hexHash string) {
	previewFailuresMu.Lock()
	delete(previewFailuresMem, hexHash)
	previewFailuresMu.Unlock()
	previewPrefetchMu.Lock()
	delete(previewRetryAt, hexHash)
	previewPrefetchMu.Unlock()
	if pool == nil {
		return
	}
	_, _ = pool.Exec(context.Background(),
		`DELETE FROM preview_failures WHERE infohash=$1`, hexHash)
}

// previewFailureGetMany batch-reads failure reasons (DB merged
// with the in-memory copy, memory wins as it is never older).
var previewFailureGetMany = func(hexHashes []string) map[string]previewFailure {
	out := map[string]previewFailure{}
	if pool != nil && len(hexHashes) > 0 {
		rows, err := pool.Query(context.Background(),
			`SELECT infohash,reason,failed,attempts FROM preview_failures WHERE infohash = ANY($1)`, hexHashes)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var h, reason string
				var failed int64
				var attempts int
				if rows.Scan(&h, &reason, &failed, &attempts) == nil {
					out[strings.ToLower(h)] = previewFailure{reason, failed, attempts}
				}
			}
		}
	}
	previewFailuresMu.Lock()
	for _, h := range hexHashes {
		if f, ok := previewFailuresMem[h]; ok {
			out[h] = f
		}
	}
	previewFailuresMu.Unlock()
	return out
}

// resourceHexHash normalises a resource to its hex infohash
// (magnet or bare hash, hex or base32), "" when not a magnet.
func resourceHexHash(r Resource) string {
	magnet := strings.TrimSpace(r.Magnet)
	if magnet == "" && r.Hash != "" {
		magnet = "magnet:?xt=urn:btih:" + r.Hash
	}
	pm, err := parseMagnet(magnet)
	if err != nil || !validBtihHash(pm.Hex) {
		return ""
	}
	return pm.Hex
}

// applyPreviewToResource matches one unpacked preview back to its
// resource: real total size (overrides any source-reported size),
// file count, and the unpacked names as rank/match hints.
func applyPreviewToResource(r *Resource, res *previewResult) {
	if res == nil {
		return
	}
	r.Unpacked = true
	r.FileCount = res.FileCount
	if res.TotalSize > 0 {
		r.SizeBytes = res.TotalSize
	}
	// Hint = torrent name + largest file paths (resolution /
	// subtitle markers live there, e.g. "...2160p...mkv"), capped
	// so a many-file pack cannot bloat rank/verify scans.
	files := append([]previewFile{}, res.Files...)
	sort.Slice(files, func(i, j int) bool { return files[i].Size > files[j].Size })
	parts := []string{res.Name}
	for i, f := range files {
		if i >= 8 {
			break
		}
		parts = append(parts, f.Path)
	}
	r.PreviewHint = strings.Join(parts, " ")
	if len(r.PreviewHint) > 600 {
		r.PreviewHint = r.PreviewHint[:600]
	}
}

// enrichResourcesFromPreview matches every already-unpacked
// resource in items with its preview_cache entry (real size +
// file names), re-verifies match status from the unpacked names
// (same rules as manual 预览; imported/uploaded identity is not
// re-marked), re-sorts by priority then volume desc, and returns
// (unpacked, pending, failed) counts. Pending = matched magnet
// resources queued/awaiting background unpack; failed = unpack
// was tried and could not get the file list, with the reason
// attached to the row (UnpackError) so the UI states why instead
// of showing 后台解包中 forever. A failure with automatic retries
// left counts pending (quick retry, no 5-minute wait) and keeps
// its reason; once the retries are exhausted it counts failed
// and is never auto-queued again (manual 预览 starts a fresh
// sequence). Mismatch rows are never background-unpacked (user,
// 2026-12-30: 只解包匹配的上的资源）, so they count neither
// pending nor failed and carry no unpack error; one already
// unpacked earlier (or matched on another scene) still shows
// its real size.
func enrichResourcesFromPreview(items []Resource, sc Scene, codes []string) (int, int, int) {
	hexes := make([]string, len(items))
	var lookup []string
	seen := map[string]bool{}
	for i, r := range items {
		hexes[i] = resourceHexHash(r)
		if hexes[i] != "" && !seen[hexes[i]] {
			seen[hexes[i]] = true
			lookup = append(lookup, hexes[i])
		}
	}
	cached := previewCacheGetMany(lookup)
	failures := previewFailureGetMany(lookup)
	unpacked, pending, failed := 0, 0, 0
	for i := range items {
		if hexes[i] == "" {
			continue // ed2k/http upload: nothing to unpack
		}
		res, ok := cached[hexes[i]]
		if !ok {
			if items[i].MatchStatus == "mismatch" {
				continue // not matched: never queued, no unpack state
			}
			if f, has := failures[hexes[i]]; has && f.Reason != "" {
				items[i].UnpackError = f.Reason
				items[i].UnpackAttempts = f.Attempts
				if f.Attempts > previewUnpackMaxRetries {
					failed++ // first try + 3 retries all failed: stop
				} else {
					items[i].UnpackRetrying = true
					pending++
				}
			} else {
				pending++
			}
			continue
		}
		unpacked++
		applyPreviewToResource(&items[i], res)
		if !items[i].Imported && !items[i].Uploaded {
			names := []string{items[i].Name, res.Name, hexes[i]}
			for _, f := range res.Files {
				names = append(names, f.Path)
			}
			st, rs := verifyMatch(sc, codes, names)
			if st != "ok" && items[i].MatchStatus == "ok" &&
				isMatchNote(items[i].DateNote) &&
				(strings.Contains(items[i].DateNote, "缺日期") ||
					strings.Contains(items[i].DateNote, "缺标题")) {
				// Site+cast-unique verdict (see
				// verifyResource): file names missing the
				// same fields cannot re-verify it; keep
				// the matched label instead of flipping
				// the row to mismatch after unpack.
				items[i].MismatchReasons = nil
			} else {
				applyMatchVerdict(&items[i], st, rs)
			}
		}
	}
	sortResources(items)
	return unpacked, pending, failed
}

// ---------- async jobs: same hash reuses, limited concurrency ----------

type previewJob struct {
	id     string
	hash   string
	done   chan struct{}
	result *previewResult
	err    error
}

var (
	previewJobsMu sync.Mutex
	previewJobs   = map[string]*previewJob{} // by infohash
	previewJobIDs = map[string]*previewJob{} // by job id
	previewSem    = make(chan struct{}, 16)  // max concurrent fetches (12 workers + manual slots)
)

// previewSuccessLogLine is the ONE success line per unpacked
// magnet: scene label, the channel that produced the file list,
// file count/size/elapsed. The old per-channel lines （中继找到
// 做种者 / HTTPS 缓存源拿到 / qB 拿到 / 找到 N 个做种者） are
// folded in here; failures still log per attempt with reasons.
func previewSuccessLogLine(pm *parsedMagnet, res *previewResult, elapsed time.Duration) string {
	channel := res.Channel
	if channel == "" {
		channel = "找种网络"
	}
	line := fmt.Sprintf("磁力预览 %s 经%s成功：%d 个文件，共 %s，耗时 %s；文件清单已永久缓存，真实大小已匹配回资源排序",
		previewLogSubject(pm), channel, res.FileCount, humanSize(res.TotalSize), fmtElapsed(elapsed))
	if channel == "qBittorrent" {
		line += "；只读元数据，不下载文件内容"
	}
	return line
}

// startPreviewJob starts (or joins) the unpack job for a hash.
// manual=true is a user clicking 预览: a fresh job then resets
// the failure count, so an exhausted hash gets a new sequence of
// up to previewUnpackMaxRetries automatic retries. Joining a
// running background job never resets anything. high keeps
// detail-page retries ahead of the auto-crawl backlog.
func startPreviewJob(pm *parsedMagnet, manual, high bool) (*previewJob, bool) {
	registerPreviewSceneLabel(pm)
	previewJobsMu.Lock()
	if job, ok := previewJobs[pm.Hex]; ok {
		select {
		case <-job.done:
			// finished (failed) job: allow a fresh retry
			delete(previewJobs, pm.Hex)
		default:
			previewJobsMu.Unlock()
			return job, true
		}
	}
	idBytes := make([]byte, 8)
	_, _ = rand.Read(idBytes)
	job := &previewJob{id: hex.EncodeToString(idBytes), hash: pm.Hex, done: make(chan struct{})}
	previewJobs[pm.Hex] = job
	previewJobIDs[job.id] = job
	previewJobsMu.Unlock()
	if manual {
		previewFailureDelete(pm.Hex)
		previewBacklogDelete(pm.Hex)
	}

	go func() {
		jobStart := time.Now()
		defer close(job.done)
		previewSem <- struct{}{}
		defer func() { <-previewSem }()
		budget := previewFetchBudget
		if !manual {
			if f, has := previewFailureGetMany([]string{pm.Hex})[pm.Hex]; !has || f.Attempts == 0 {
				budget = previewFirstTryBudget
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), budget)
		defer cancel()
		res, err := previewFetch(ctx, pm)
		if err == nil {
			previewCachePut(res)
			previewFailureDelete(pm.Hex)
			previewBacklogDelete(pm.Hex)
			logInfo("%s", previewSuccessLogLine(pm, res, time.Since(jobStart)))
		} else {
			// Record why, so the resource row states the reason
			// (无人做种/超时/...) instead of 后台解包中 forever.
			// Retry rule (user, 2026-12-30): retry 3 times, quickly
			// (seconds, not a 5-minute cooldown); after the 3rd
			// retry also fails, stop auto-retrying for good.
			attempts := previewFailurePut(pm.Hex, err.Error())
			if attempts <= previewUnpackMaxRetries {
				logWarn("磁力预览 %s 失败（第 %d 次，耗时 %s），%s 后自动重试（最多重试 %d 次）：%v",
					previewLogSubject(pm), attempts, fmtElapsed(time.Since(jobStart)), previewUnpackRetryDelay, previewUnpackMaxRetries, err)
				schedulePreviewRetry(pm, previewUnpackRetryDelay, high)
			} else {
				previewBacklogDelete(pm.Hex)
				logWarn("磁力预览 %s 已重试 %d 次仍失败（本次耗时 %s），不再自动重试：%v。想再试点资源上的「预览」手动重试", previewLogSubject(pm), previewUnpackMaxRetries, fmtElapsed(time.Since(jobStart)), err)
			}
		}
		job.result, job.err = res, err
		// keep the finished job briefly for polling, then forget it
		go func() {
			time.Sleep(2 * time.Minute)
			previewJobsMu.Lock()
			if previewJobs[job.hash] == job {
				delete(previewJobs, job.hash)
			}
			delete(previewJobIDs, job.id)
			previewJobsMu.Unlock()
		}()
	}()
	return job, false
}

// ---------- background prefetch: unpack as soon as resources are found ----------
//
// When a search (detail page or auto-crawl) returns resources, the
// magnets of the matched ones (match_status != mismatch; unknown /
// imported / uploaded count as matched, same口径 as the UI's
// 匹配 N 条） are queued here so the metadata is unpacked in the
// background and stored in preview_cache before anyone clicks
// 预览 — the click then reads the cache and opens instantly
// instead of waiting seconds for DHT/BEP9. Prefetch is strictly
// best-effort: enqueueing never blocks the search. The backlog is
// persisted in Postgres (preview_backlog), so a full in-memory
// queue, a bulk import, an auto-crawl flood or a restart never
// drops a resource silently; failures re-queue themselves a few
// seconds later (max 3 retries, then stop) with the reason kept
// on the row.
//
// Concurrency: 12 prefetch workers through startPreviewJob/
// previewSem (16) shared with manual clicks, so manual clicks
// always have slots; detail-page resources queue high-priority
// ahead of the auto-crawl backlog. Same-hash jobs are shared with
// manual clicks, so clicking a magnet that is being prefetched
// joins the running job instead of starting a second fetch.

const (
	previewPrefetchWorkers   = 12
	previewPrefetchQueueSize = 4096
	// Unpack retry rule: after the first failure, retry at most
	// 3 more times, a few seconds apart (never a 5-minute wait);
	// if the 3rd retry also fails, no more automatic retries.
	previewUnpackMaxRetries = 3
	previewUnpackRetryDelay = 3 * time.Second
)

var (
	previewPrefetchOnce    sync.Once
	previewPrefetchQueue   = make(chan *parsedMagnet, previewPrefetchQueueSize)
	previewPrefetchQueueHi = make(chan *parsedMagnet, previewPrefetchQueueSize)
	previewPrefetchMu      sync.Mutex
	previewPrefetchPending = map[string]bool{}      // queued or running
	previewRetryAt         = map[string]time.Time{} // scheduled quick retry (dedupe page-load re-queues)
)

// schedulePreviewRetry queues one automatic retry after delay
// (persisted in preview_backlog with Postgres, in-memory timer
// without) and remembers when, so the detail page polling every
// 1.5s does not bypass the short delay or queue duplicates.
func schedulePreviewRetry(pm *parsedMagnet, delay time.Duration, high bool) {
	startPreviewPrefetchWorkers()
	previewPrefetchMu.Lock()
	previewRetryAt[pm.Hex] = time.Now().Add(delay)
	previewPrefetchMu.Unlock()
	previewBacklogRetry(pm, delay, high)
}

// prefetchPreviewResources queues found matched resources for
// background unpacking and returns how many were queued. It never
// blocks: mismatch rows (never background-unpacked; a manual
// 预览 click still works), duplicates, placeholder hashes, hashes
// whose quick retry is already scheduled, and hashes that
// exhausted their 3 retries are skipped. Already-cached hashes are filtered by the worker (a DB
// check per resource would slow the search).
// prefetchPreviewResources queues at high priority (detail page /
// upload): what the user is looking at unpacks first.
func prefetchPreviewResources(items []Resource) int {
	return prefetchPreviewResourcesPrio(items, true, "")
}

func startPreviewPrefetchWorkers() {
	previewPrefetchOnce.Do(func() {
		for i := 0; i < previewPrefetchWorkers; i++ {
			go previewPrefetchWorker()
		}
	})
}

// prefetchPreviewResourcesPrio: high=false is the auto-crawl /
// bulk-import backlog, which must never block the scene on screen.
// With Postgres available every matched resource lands in
// preview_backlog
// (deduped by infohash, priority raised on re-queue) and workers
// claim from there, so nothing is dropped when thousands queue up
// and a restart resumes where it left off. The in-memory channels
// remain only as the no-DB fallback.
func prefetchPreviewResourcesPrio(items []Resource, high bool, sceneLabel string) int {
	if len(items) == 0 {
		return 0
	}
	startPreviewPrefetchWorkers()
	// Best 3 matched resources of the scene unpack first (they
	// decide the ranking the user sees); the rest follow behind.
	sortedItems := append([]Resource{}, items...)
	sortResources(sortedItems)
	topHashes := map[string]bool{}
	for _, r := range sortedItems {
		if len(topHashes) >= 3 {
			break
		}
		if r.MatchStatus == "mismatch" || r.Unpacked {
			continue
		}
		if h := resourceHexHash(r); h != "" {
			topHashes[h] = true
		}
	}
	var pms []*parsedMagnet
	seen := map[string]bool{}
	for _, r := range items {
		if r.MatchStatus == "mismatch" {
			continue // 只解包匹配的上的资源：不匹配的不排队
		}
		magnet := strings.TrimSpace(r.Magnet)
		if magnet == "" && r.Hash != "" {
			magnet = "magnet:?xt=urn:btih:" + r.Hash
		}
		pm, err := parseMagnet(magnet)
		if err != nil || !validBtihHash(pm.Hex) || seen[pm.Hex] {
			continue
		}
		seen[pm.Hex] = true
		pm.SceneLabel = sceneLabel
		switch {
		case high && topHashes[pm.Hex]:
			pm.Prio = 3
		case high:
			pm.Prio = 2
		case topHashes[pm.Hex]:
			pm.Prio = 1
		}
		registerPreviewSceneLabel(pm)
		pms = append(pms, pm)
	}
	if len(pms) == 0 {
		return 0
	}
	// Never auto-queue a hash that already used up its 3 retries,
	// and don't bypass a quick retry that is already scheduled.
	hashes := make([]string, len(pms))
	for i, pm := range pms {
		hashes[i] = pm.Hex
	}
	failures := previewFailureGetMany(hashes)
	kept := pms[:0]
	now := time.Now()
	previewPrefetchMu.Lock()
	for _, pm := range pms {
		if f, has := failures[pm.Hex]; has && f.Attempts > previewUnpackMaxRetries {
			continue // retries exhausted: manual 预览 only
		}
		if at, ok := previewRetryAt[pm.Hex]; ok && now.Before(at) {
			continue // quick retry already scheduled
		}
		kept = append(kept, pm)
	}
	previewPrefetchMu.Unlock()
	pms = kept
	if len(pms) == 0 {
		return 0
	}
	sort.SliceStable(pms, func(i, j int) bool { return pms[i].Prio > pms[j].Prio })
	// No queue log line here: every caller folds the returned
	// count into its own summary line as 已排队解包 N 条. Queue
	// failures below （队列已满/存数据库失败） still log, with reasons.
	if n, ok := previewBacklogPut(pms, high); ok {
		return n
	}
	queued := 0
	for _, pm := range pms {
		previewPrefetchMu.Lock()
		if previewPrefetchPending[pm.Hex] {
			previewPrefetchMu.Unlock()
			continue
		}
		previewPrefetchPending[pm.Hex] = true
		previewPrefetchMu.Unlock()
		queue := previewPrefetchQueue
		if high {
			queue = previewPrefetchQueueHi
		}
		select {
		case queue <- pm:
			queued++
		default: // no DB and queue full: never block the search
			previewPrefetchMu.Lock()
			delete(previewPrefetchPending, pm.Hex)
			previewPrefetchMu.Unlock()
			logWarn("磁力预览后台提前解包队列已满：%s本批已排队 %d 条，剩余 %d 条这次跳过；数据库不可用时只能用内存队列", func() string {
				if sceneLabel != "" {
					return sceneLabel + " "
				}
				return ""
			}(), queued, len(pms)-queued)
			return queued
		}
	}
	return queued
}

// ---------- persistent unpack backlog (preview_backlog) ----------
//
// Every pulled-in matched resource must eventually unpack or
// state why it could not. An in-memory-only queue broke that under auto-crawl /
// bulk import (queue full = silently dropped, scene already marked
// seen) and on restart. Rows are claimed oldest-first within
// priority (detail page before crawl backlog), failures put
// themselves back with not_before = now + a few seconds (max 3
// retries, then the row is deleted for good), and success
// deletes the row.

var previewBacklogPut = func(pms []*parsedMagnet, high bool) (int, bool) {
	if pool == nil || len(pms) == 0 {
		return 0, false
	}
	hashes := make([]string, len(pms))
	magnets := make([]string, len(pms))
	labels := make([]string, len(pms))
	prios := make([]int, len(pms))
	for i, pm := range pms {
		hashes[i] = pm.Hex
		magnets[i] = pm.Raw
		labels[i] = pm.SceneLabel
		prios[i] = pm.Prio
		if prios[i] == 0 && high {
			prios[i] = 2
		}
		if magnets[i] == "" {
			magnets[i] = "magnet:?xt=urn:btih:" + pm.Hex
		}
	}
	_, err := pool.Exec(context.Background(),
		`INSERT INTO preview_backlog(infohash,magnet,priority,queued,not_before,scene_label)
		 SELECT h,m,pr,$4,0,l FROM unnest($1::text[],$2::text[],$5::text[],$3::int[]) AS t(h,m,l,pr)
		 ON CONFLICT(infohash) DO UPDATE SET magnet=excluded.magnet,
		   priority=GREATEST(preview_backlog.priority,excluded.priority),
		   scene_label=CASE WHEN excluded.scene_label<>'' THEN excluded.scene_label ELSE preview_backlog.scene_label END`,
		hashes, magnets, prios, time.Now().Unix(), labels)
	if err != nil {
		logWarn("磁力预览解包队列存数据库失败：本批 %d 条，原因 %v；退回内存队列，容器重启后这批可能要重新排队", len(pms), err)
		return 0, false
	}
	return len(pms), true
}

var previewBacklogClaim = func() (*parsedMagnet, bool) {
	if pool == nil {
		return nil, false
	}
	var hash, magnet, label string
	var prio int
	err := pool.QueryRow(context.Background(),
		`DELETE FROM preview_backlog WHERE infohash=(
		   SELECT infohash FROM preview_backlog WHERE not_before<=$1
		   ORDER BY priority DESC, queued ASC LIMIT 1
		   FOR UPDATE SKIP LOCKED)
		 RETURNING infohash,magnet,priority,scene_label`, time.Now().Unix()).Scan(&hash, &magnet, &prio, &label)
	if err != nil {
		return nil, false
	}
	pm, perr := parseMagnet(magnet)
	if perr != nil || !validBtihHash(pm.Hex) {
		return nil, false
	}
	pm.SceneLabel = label
	pm.Prio = prio
	registerPreviewSceneLabel(pm)
	return pm, prio >= 2
}

var previewBacklogRetry = func(pm *parsedMagnet, delay time.Duration, high bool) {
	if pool == nil {
		// No-DB fallback: in-memory timer back into the queues.
		time.AfterFunc(delay, func() {
			previewPrefetchMu.Lock()
			if previewPrefetchPending[pm.Hex] {
				previewPrefetchMu.Unlock()
				return
			}
			previewPrefetchPending[pm.Hex] = true
			previewPrefetchMu.Unlock()
			queue := previewPrefetchQueue
			if high {
				queue = previewPrefetchQueueHi
			}
			select {
			case queue <- pm:
			default:
				previewPrefetchMu.Lock()
				delete(previewPrefetchPending, pm.Hex)
				previewPrefetchMu.Unlock()
			}
		})
		return
	}
	magnet := pm.Raw
	if magnet == "" {
		magnet = "magnet:?xt=urn:btih:" + pm.Hex
	}
	prio := pm.Prio
	if prio == 0 && high {
		prio = 2
	}
	now := time.Now().Unix()
	_, _ = pool.Exec(context.Background(),
		`INSERT INTO preview_backlog(infohash,magnet,priority,queued,not_before,scene_label)
		 VALUES($1,$2,$3,$4,$5,$6)
		 ON CONFLICT(infohash) DO UPDATE SET not_before=excluded.not_before,
		   priority=GREATEST(preview_backlog.priority,excluded.priority),
		   queued=excluded.queued,
		   scene_label=CASE WHEN excluded.scene_label<>'' THEN excluded.scene_label ELSE preview_backlog.scene_label END`,
		pm.Hex, magnet, prio, now, now+int64(delay/time.Second), pm.SceneLabel)
}

var previewBacklogDelete = func(hexHash string) {
	if pool == nil {
		return
	}
	_, _ = pool.Exec(context.Background(),
		`DELETE FROM preview_backlog WHERE infohash=$1`, hexHash)
}

func previewPrefetchWorker() {
	for {
		// Drain the high queue first whenever anything is in it.
		select {
		case pm := <-previewPrefetchQueueHi:
			runPreviewPrefetch(pm, true, false)
			continue
		default:
		}
		if pm, high := previewBacklogClaim(); pm != nil {
			runPreviewPrefetch(pm, high, true)
			continue
		}
		select {
		case pm := <-previewPrefetchQueueHi:
			runPreviewPrefetch(pm, true, false)
		case pm := <-previewPrefetchQueue:
			runPreviewPrefetch(pm, false, false)
		case <-time.After(time.Second):
		}
	}
}

// fromBacklog: claimed from preview_backlog (not yet marked
// pending); channel jobs were marked pending at enqueue time.
func runPreviewPrefetch(pm *parsedMagnet, high, fromBacklog bool) {
	previewPrefetchMu.Lock()
	if fromBacklog && previewPrefetchPending[pm.Hex] {
		previewPrefetchMu.Unlock()
		// Same hash already unpacking: check back in a few
		// seconds instead of running a duplicate fetch.
		schedulePreviewRetry(pm, previewUnpackRetryDelay, high)
		return
	}
	previewPrefetchPending[pm.Hex] = true
	delete(previewRetryAt, pm.Hex)
	previewPrefetchMu.Unlock()
	defer func() {
		previewPrefetchMu.Lock()
		delete(previewPrefetchPending, pm.Hex)
		previewPrefetchMu.Unlock()
	}()
	if _, ok := previewCacheGet(pm.Hex); ok {
		previewBacklogDelete(pm.Hex)
		previewFailureDelete(pm.Hex)
		return // already unpacked: clicking 预览 reads the cache
	}
	// Success is stored in preview_cache; failure records the
	// reason and schedules the next quick retry (max 3) or stops
	// for good — all inside startPreviewJob, shared with manual
	// 预览 clicks joining this job.
	job, _ := startPreviewJob(pm, false, high)
	<-job.done
}

// handlePreview serves GET /api/preview?magnet=... (202 + job_id on a
// cache miss) and GET /api/preview?job_id=... for polling.

// applyPreviewVerify re-verifies by unpacked file names when the
// frontend passes the target scene (v_* params). Returns a copy so
// the cached result is never mutated.
func applyPreviewVerify(res *previewResult, q map[string][]string) *previewResult {
	get := func(k string) string {
		if v := q[k]; len(v) > 0 {
			return v[0]
		}
		return ""
	}
	if res == nil || get("v_title") == "" && get("v_date") == "" {
		return res
	}
	sc := Scene{Title: get("v_title"), Site: get("v_site"), SiteShort: get("v_site"), Date: get("v_date"),
		Code: get("v_sku"), ExternalID: get("v_ext"), Slug: get("v_slug")}
	if p := get("v_perf"); p != "" {
		sc.Performers = strings.Split(p, "|")
	}
	if p := get("v_dir"); p != "" {
		sc.Directors = strings.Split(p, "|")
	}
	if p := get("v_hashes"); p != "" {
		sc.Hashes = strings.Split(p, "|")
	}
	if p := get("v_dur"); p != "" {
		sc.Duration = atoi2(p)
	}
	codes := []string{}
	if c := get("v_codes"); c != "" {
		codes = strings.Split(c, "|")
	}
	names := []string{}
	if n := get("v_name"); n != "" {
		names = append(names, n)
	}
	for _, f := range res.Files {
		names = append(names, f.Path)
	}
	if res.InfoHash != "" {
		names = append(names, res.InfoHash)
	}
	cp := *res
	st, rs := verifyMatch(sc, codes, names)
	cp.MatchStatus, cp.MismatchReasons, cp.DateNote = st, nil, ""
	for _, x := range rs {
		if st == "ok" && isMatchNote(x) {
			cp.DateNote = x
		} else {
			cp.MismatchReasons = append(cp.MismatchReasons, x)
		}
	}
	return &cp
}

func handlePreview(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if jobID := q.Get("job_id"); jobID != "" {
		previewJobsMu.Lock()
		job := previewJobIDs[jobID]
		previewJobsMu.Unlock()
		if job == nil {
			sendJSON(w, 404, map[string]any{"error": "预览任务不存在或已过期，请重新点预览", "code": "job_gone"})
			return
		}
		select {
		case <-job.done:
			if job.err != nil {
				code := "metadata_failed"
				if pe, ok := job.err.(*previewError); ok {
					code = pe.Code
				}
				sendJSON(w, 200, map[string]any{"status": "error", "error": job.err.Error(), "code": code})
				return
			}
			sendJSON(w, 200, map[string]any{"status": "done", "result": applyPreviewVerify(job.result, q)})
		default:
			sendJSON(w, 200, map[string]any{"status": "running", "job_id": job.id})
		}
		return
	}
	pm, err := parseMagnet(q.Get("magnet"))
	if err != nil {
		code := "bad_magnet"
		if pe, ok := err.(*previewError); ok {
			code = pe.Code
		}
		sendJSON(w, 400, map[string]any{"error": err.Error(), "code": code})
		return
	}
	pm.SceneLabel = sceneLogLabel(Scene{Title: q.Get("v_title"),
		Site: q.Get("v_site"), Date: q.Get("v_date")})
	if res, ok := previewCacheGet(pm.Hex); ok {
		logInfo("磁力预览 %s 命中永久缓存：%d 个文件，共 %s，秒开不重新找种", previewLogSubject(pm), res.FileCount, humanSize(res.TotalSize))
		sendJSON(w, 200, map[string]any{"status": "done", "result": applyPreviewVerify(res, q)})
		return
	}
	logInfo("磁力预览 %s 手动开始：没有缓存，后台找做种者/缓存源/qBittorrent 拉文件清单；失败会自动重试 3 次", previewLogSubject(pm))
	job, _ := startPreviewJob(pm, true, true) // manual click: fresh retry sequence
	sendJSON(w, 202, map[string]any{"status": "running", "job_id": job.id, "infohash": pm.Hex})
}
