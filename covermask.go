package main

// Cover for Telegram redirect notifications: downloaded on the
// NAS and uploaded as bytes with has_spoiler=true, so Telegram
// shows its own 防偷窥 starry-particle mask until tapped.

import (
	"bytes"
	"context"
	"fmt"
	"image"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"time"
)

// fetchCoverJPEG fetches posterURL and returns it as JPEG bytes.
func fetchCoverJPEG(posterURL string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", posterURL, nil)
	if err != nil {
		return nil, fmt.Errorf("封面请求构造失败")
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; TPS)")
	resp, err := outboundClient(posterURL).Do(req)
	if err != nil {
		return nil, fmt.Errorf("封面下载失败：%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("封面下载失败：HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("封面读取失败：%v", err)
	}
	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("封面解码失败：%v", err)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, src, &jpeg.Options{Quality: 82}); err != nil {
		return nil, fmt.Errorf("封面编码失败：%v", err)
	}
	return buf.Bytes(), nil
}

