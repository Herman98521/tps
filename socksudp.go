package main

// SOCKS5 UDP relay for magnet preview: when the NAS's direct UDP
// egress is blocked (DHT nodes never answer), DHT get_peers and UDP
// tracker announces can go through the configured proxy's SOCKS5 UDP
// ASSOCIATE instead. Clash-style mixed ports serve HTTP and SOCKS5
// on the same address, so an http:// proxy is retried as socks5://
// on the same host:port. Only discovery traffic is relayed; the
// metadata itself is pulled from peers over direct TCP.

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/url"
	"sync"
	"time"
)

// udpConn is the slice of *net.UDPConn the preview discovery uses;
// the SOCKS5 relay implements the same surface.
type udpConn interface {
	Write([]byte) (int, error)
	Read([]byte) (int, error)
	SetDeadline(time.Time) error
	Close() error
}

type udpDialer func(ctx context.Context, target *net.UDPAddr) (udpConn, error)

func directUDPDial(_ context.Context, target *net.UDPAddr) (udpConn, error) {
	return net.DialUDP("udp", nil, target)
}

// relayProxyURL derives the SOCKS5 endpoint for UDP relay from the
// configured proxy: socks5 proxies are used as-is, http/https
// proxies are retried as socks5 on the same host:port (Clash mixed
// port). Credentials from the settings page are injected.
func relayProxyURL(cfg netConfig) (*url.URL, error) {
	if cfg.ProxyURL == "" {
		return nil, fmt.Errorf("未填写代理地址")
	}
	u, err := parseProxyURL(cfg.ProxyURL, cfg.ProxyUser, cfg.ProxyPass)
	if err != nil {
		return nil, err
	}
	u.Scheme = "socks5"
	return u, nil
}

// socks5Handshake does greeting + optional username/password auth on
// an already-connected TCP control connection.
func socks5Handshake(conn net.Conn, proxy *url.URL) error {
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
		return err
	}
	buf := make([]byte, 2)
	if _, err := io.ReadFull(conn, buf); err != nil {
		return err
	}
	if buf[0] != 0x05 || buf[1] == 0xFF {
		return fmt.Errorf("socks5 代理拒绝连接（可能没开 UDP/混合端口）")
	}
	if buf[1] == 0x02 {
		req := []byte{0x01, byte(len(user))}
		req = append(req, user...)
		req = append(req, byte(len(pass)))
		req = append(req, pass...)
		if _, err := conn.Write(req); err != nil {
			return err
		}
		if _, err := io.ReadFull(conn, buf); err != nil {
			return err
		}
		if buf[1] != 0x00 {
			return fmt.Errorf("socks5 代理认证失败")
		}
	}
	return nil
}

// socks5UDPAssociate opens the TCP control connection and asks for a
// UDP relay endpoint. The control connection must stay open for the
// association's lifetime.
func socks5UDPAssociate(ctx context.Context, proxy *url.URL) (net.Conn, *net.UDPAddr, error) {
	d := net.Dialer{Timeout: 10 * time.Second}
	ctrl, err := d.DialContext(ctx, "tcp", proxy.Host)
	if err != nil {
		return nil, nil, fmt.Errorf("连不上代理 %s: %w", proxy.Host, err)
	}
	fail := func(err error) (net.Conn, *net.UDPAddr, error) {
		ctrl.Close()
		return nil, nil, err
	}
	_ = ctrl.SetDeadline(time.Now().Add(10 * time.Second))
	if err := socks5Handshake(ctrl, proxy); err != nil {
		return fail(err)
	}
	// CMD=UDP ASSOCIATE, DST 0.0.0.0:0 (relay from any source)
	if _, err := ctrl.Write([]byte{0x05, 0x03, 0x00, 0x01, 0, 0, 0, 0, 0, 0}); err != nil {
		return fail(err)
	}
	head := make([]byte, 4)
	if _, err := io.ReadFull(ctrl, head); err != nil {
		return fail(err)
	}
	if head[0] != 0x05 || head[1] != 0x00 {
		return fail(fmt.Errorf("代理不支持 UDP 中继（socks5 回复 code=%d，Clash 需开启 UDP 转发）", head[1]))
	}
	var ip net.IP
	switch head[3] {
	case 0x01:
		b := make([]byte, 4)
		if _, err := io.ReadFull(ctrl, b); err != nil {
			return fail(err)
		}
		ip = net.IP(b)
	case 0x04:
		b := make([]byte, 16)
		if _, err := io.ReadFull(ctrl, b); err != nil {
			return fail(err)
		}
		ip = net.IP(b)
	case 0x03:
		lb := make([]byte, 1)
		if _, err := io.ReadFull(ctrl, lb); err != nil {
			return fail(err)
		}
		b := make([]byte, int(lb[0]))
		if _, err := io.ReadFull(ctrl, b); err != nil {
			return fail(err)
		}
		resolved, err := net.ResolveIPAddr("ip", string(b))
		if err != nil {
			return fail(err)
		}
		ip = resolved.IP
	default:
		return fail(fmt.Errorf("socks5 中继回复地址类型不对"))
	}
	pb := make([]byte, 2)
	if _, err := io.ReadFull(ctrl, pb); err != nil {
		return fail(err)
	}
	port := int(binary.BigEndian.Uint16(pb))
	if ip.IsUnspecified() {
		// relay listens on the proxy host itself
		host, _, err := net.SplitHostPort(proxy.Host)
		if err != nil {
			return fail(err)
		}
		resolved, err := net.ResolveIPAddr("ip", host)
		if err != nil {
			return fail(err)
		}
		ip = resolved.IP
	}
	_ = ctrl.SetDeadline(time.Time{})
	return ctrl, &net.UDPAddr{IP: ip, Port: port}, nil
}

// socksUDPConn is one relayed UDP flow to a fixed target.
type socksUDPConn struct {
	udp    *net.UDPConn
	ctrl   net.Conn
	target *net.UDPAddr
}

func (c *socksUDPConn) Write(p []byte) (int, error) {
	hdr := []byte{0, 0, 0} // RSV + FRAG
	if ip4 := c.target.IP.To4(); ip4 != nil {
		hdr = append(hdr, 0x01)
		hdr = append(hdr, ip4...)
	} else {
		hdr = append(hdr, 0x04)
		hdr = append(hdr, c.target.IP.To16()...)
	}
	var pb [2]byte
	binary.BigEndian.PutUint16(pb[:], uint16(c.target.Port))
	hdr = append(hdr, pb[:]...)
	if _, err := c.udp.Write(append(hdr, p...)); err != nil {
		return 0, err
	}
	return len(p), nil
}

func (c *socksUDPConn) Read(p []byte) (int, error) {
	buf := make([]byte, len(p)+64)
	for {
		n, err := c.udp.Read(buf)
		if err != nil {
			return 0, err
		}
		if n < 4 || buf[2] != 0 { // too short or fragmented: skip
			continue
		}
		var off int
		switch buf[3] {
		case 0x01:
			off = 4 + 4 + 2
		case 0x04:
			off = 4 + 16 + 2
		case 0x03:
			if n < 5 {
				continue
			}
			off = 4 + 1 + int(buf[4]) + 2
		default:
			continue
		}
		if n <= off {
			continue
		}
		return copy(p, buf[off:n]), nil
	}
}

func (c *socksUDPConn) SetDeadline(t time.Time) error { return c.udp.SetDeadline(t) }

func (c *socksUDPConn) Close() error {
	c.udp.Close()
	return c.ctrl.Close()
}

// socksUDPDialer returns a udpDialer relaying through the proxy.
// Each flow gets its own association so replies demultiplex by
// local socket, same as direct DialUDP.
func socksUDPDialer(proxy *url.URL) udpDialer {
	return func(ctx context.Context, target *net.UDPAddr) (udpConn, error) {
		ctrl, relay, err := socks5UDPAssociate(ctx, proxy)
		if err != nil {
			return nil, err
		}
		udp, err := net.DialUDP("udp", nil, relay)
		if err != nil {
			ctrl.Close()
			return nil, err
		}
		return &socksUDPConn{udp: udp, ctrl: ctrl, target: target}, nil
	}
}

// previewDiscovery is one discovery channel attempt's outcome.
type previewDiscovery struct {
	via       string // "relay" | "direct"
	peers     *peerSet
	responded int    // DHT nodes that answered
	setupErr  string // relay association failure, if any
}

// discoverPeers runs DHT + tracker discovery over one channel.
func discoverPeers(ctx context.Context, pm *parsedMagnet, via string, dial udpDialer, budget time.Duration) previewDiscovery {
	peers := &peerSet{}
	dctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	var responded int
	var setupErr string
	var mu = make(chan struct{}, 1)
	noteErr := func(err error) {
		select {
		case mu <- struct{}{}:
			if setupErr == "" && err != nil {
				setupErr = err.Error()
			}
		default:
		}
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); responded = dhtGetPeers(dctx, pm.InfoHash, peers, dial, noteErr) }()
	go func() { defer wg.Done(); trackerPeers(dctx, pm, peers, dial, noteErr) }()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	var firstPeerAt time.Time
	for {
		select {
		case <-done:
			return previewDiscovery{via, peers, responded, setupErr}
		case <-tick.C:
			// Early exit: waiting the full budget for a handful
			// of peers was the main unpack delay (15s x2 channels
			// before metadata even starts). A few peers are
			// enough for BEP9; take them and go.
			if n := peers.len(); n >= 4 {
				cancel()
				return previewDiscovery{via, peers, responded, setupErr}
			} else if n >= 1 {
				if firstPeerAt.IsZero() {
					firstPeerAt = time.Now()
				} else if time.Since(firstPeerAt) >= 2500*time.Millisecond {
					cancel()
					return previewDiscovery{via, peers, responded, setupErr}
				}
			}
		case <-ctx.Done():
			cancel()
			return previewDiscovery{via, peers, responded, setupErr}
		}
	}
}

// testUDPRelay probes the relay with a DHT ping to a bootstrap node.
func testUDPRelay(cfg netConfig) (bool, string) {
	start := time.Now()
	elapsed := func() string { return fmtElapsed(time.Since(start)) }
	proxy, err := relayProxyURL(cfg)
	if err != nil {
		return false, err.Error()
	}
	dial := socksUDPDialer(proxy)
	ownID := make([]byte, 20)
	for i := range ownID {
		ownID[i] = byte(i + 1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var lastErr error
	for _, h := range dhtBootstrap {
		addr, err := net.ResolveUDPAddr("udp", h)
		if err != nil {
			continue
		}
		conn, err := dial(ctx, addr)
		if err != nil {
			return false, "不通: UDP 中继建不起来: " + err.Error() + "（耗时 " + elapsed() + "）"
		}
		tid := []byte{0x74, 0x70}
		msg := bencode(map[string]any{
			"t": tid, "y": "q", "q": "ping",
			"a": map[string]any{"id": ownID},
		})
		_ = conn.SetDeadline(time.Now().Add(4 * time.Second))
		if _, err := conn.Write(msg); err != nil {
			lastErr = err
			conn.Close()
			continue
		}
		buf := make([]byte, 4096)
		n, err := conn.Read(buf)
		conn.Close()
		if err != nil {
			lastErr = err
			continue
		}
		if v, _, err := bdecode(buf[:n]); err == nil {
			if d := bdict(v); d != nil && bstr(d["y"]) == "r" {
				return true, fmt.Sprintf("通（经 %s 中继 ping 到 DHT 节点 %s，耗时 %s）",
					proxy.Host, h, elapsed())
			}
		}
		lastErr = fmt.Errorf("DHT 回复无法解析")
	}
	return false, "不通: 中继已建立但 DHT 节点没回应（代理出口 UDP 可能被拦或 Clash 未开 UDP 转发）: " +
		fmt.Sprint(lastErr) + "（耗时 " + elapsed() + "）"
}

// discoveryFailDetail distinguishes relay-down / direct-blocked /
// nobody-seeding in the preview failure message.
func discoveryFailDetail(attempts []previewDiscovery) string {
	var parts []string
	for _, a := range attempts {
		switch {
		case a.via == "relay" && a.setupErr != "":
			parts = append(parts, "代理 UDP 中继不通（"+a.setupErr+"）")
		case a.via == "relay" && a.responded == 0:
			parts = append(parts, "经代理中继 DHT 节点也没回应（代理出口 UDP 可能被拦或 Clash 未开 UDP 转发）")
		case a.via == "direct" && a.responded == 0:
			parts = append(parts, "直连 DHT 节点一个都没回应（NAS UDP 出站可能被拦）")
		}
	}
	if len(parts) == 0 {
		return "DHT 和磁力自带 Tracker 都没返回做种者，可能这个种子现在无人做种"
	}
	out := parts[0]
	for _, p := range parts[1:] {
		out += "；" + p
	}
	return out
}
