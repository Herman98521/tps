package main

// Masked cover for Telegram redirect notifications: the scene
// cover is downloaded on the NAS, heavily blurred, darkened and
// dusted with star specks (星空遮罩感), then uploaded to Telegram
// as bytes. The original cover URL is never sent to Telegram; if
// masking fails the notification goes out as text only.

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"math/rand"
	"net/http"
	"time"
)

// maskedCoverJPEG fetches posterURL and returns the masked JPEG.
func maskedCoverJPEG(posterURL string) ([]byte, error) {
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
	if err := jpeg.Encode(&buf, maskCoverImage(src), &jpeg.Options{Quality: 82}); err != nil {
		return nil, fmt.Errorf("遮罩封面编码失败：%v", err)
	}
	return buf.Bytes(), nil
}

// maskCoverImage downscales to at most 640 wide (box averaging =
// strong blur), pixelates in 14px blocks, darkens/desaturates,
// adds a vignette and deterministic white star specks so no
// detail of the original cover survives.
func maskCoverImage(src image.Image) image.Image {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return src
	}
	w := sw
	if w > 640 {
		w = 640
	}
	h := sh * w / sw
	if h < 1 {
		h = 1
	}
	// Box-average downscale (also the blur base).
	small := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		y0 := b.Min.Y + y*sh/h
		y1 := b.Min.Y + (y+1)*sh/h
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < w; x++ {
			x0 := b.Min.X + x*sw/w
			x1 := b.Min.X + (x+1)*sw/w
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, bl, n uint64
			for yy := y0; yy < y1; yy++ {
				for xx := x0; xx < x1; xx++ {
					cr, cg, cb, _ := src.At(xx, yy).RGBA()
					r += uint64(cr >> 8)
					g += uint64(cg >> 8)
					bl += uint64(cb >> 8)
					n++
				}
			}
			small.SetRGBA(x, y, color.RGBA{uint8(r / n), uint8(g / n), uint8(bl / n), 255})
		}
	}
	// Pixelate + darken + desaturate + vignette.
	const block = 22
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	cx, cy := float64(w)/2, float64(h)/2
	maxD := cx*cx + cy*cy
	for by := 0; by < h; by += block {
		for bx := 0; bx < w; bx += block {
			var r, g, bl, n int
			for y := by; y < by+block && y < h; y++ {
				for x := bx; x < bx+block && x < w; x++ {
					c := small.RGBAAt(x, y)
					r += int(c.R)
					g += int(c.G)
					bl += int(c.B)
					n++
				}
			}
			r, g, bl = r/n, g/n, bl/n
			gray := (r*299 + g*587 + bl*114) / 1000
			// 75% desaturate, darken to 22% (starry mask).
			r = int(float64(r+(gray-r)*75/100) * 0.22)
			g = int(float64(g+(gray-g)*75/100) * 0.22)
			bl = int(float64(bl+(gray-bl)*75/100) * 0.22)
			for y := by; y < by+block && y < h; y++ {
				for x := bx; x < bx+block && x < w; x++ {
					dx, dy := float64(x)-cx, float64(y)-cy
					v := 1 - 0.45*(dx*dx+dy*dy)/maxD
					out.SetRGBA(x, y, color.RGBA{
						uint8(float64(r) * v), uint8(float64(g) * v), uint8(float64(bl) * v), 255})
				}
			}
		}
	}
	// Star specks, deterministic so the same cover masks alike.
	rng := rand.New(rand.NewSource(int64(sw*1000003 + sh)))
	stars := w * h / 90
	for i := 0; i < stars; i++ {
		x, y := rng.Intn(w), rng.Intn(h)
		a := 90 + rng.Intn(166)
		c := out.RGBAAt(x, y)
		out.SetRGBA(x, y, color.RGBA{
			uint8(min(255, int(c.R)+a)), uint8(min(255, int(c.G)+a)), uint8(min(255, int(c.B)+a)), 255})
		if rng.Intn(6) == 0 && x+1 < w { // occasional brighter 2px star
			c = out.RGBAAt(x+1, y)
			out.SetRGBA(x+1, y, color.RGBA{
				uint8(min(255, int(c.R)+a/2)), uint8(min(255, int(c.G)+a/2)), uint8(min(255, int(c.B)+a/2)), 255})
		}
	}
	return out
}
