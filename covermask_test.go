package main

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"strings"
	"testing"
)

// 转投通知封面必须遮罩：重模糊+压暗+星点，原图细节不保留，
// 且发送路径只上传遮罩字节、遮罩失败改纯文字不发原图。
func TestMaskedCover(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := 0; y < 720; y++ {
		for x := 0; x < 1280; x++ {
			if (x/40+y/40)%2 == 0 {
				src.SetRGBA(x, y, color.RGBA{240, 200, 180, 255})
			} else {
				src.SetRGBA(x, y, color.RGBA{30, 60, 200, 255})
			}
		}
	}
	out := maskCoverImage(src)
	if out.Bounds().Dx() != 640 || out.Bounds().Dy() != 360 {
		t.Fatalf("masked size = %v, want 640x360", out.Bounds())
	}
	// Darkened: average brightness far below the source.
	var sum, n int
	stars := 0
	for y := 0; y < 360; y++ {
		for x := 0; x < 640; x++ {
			r, g, b, _ := out.At(x, y).RGBA()
			sum += int(r>>8) + int(g>>8) + int(b>>8)
			n++
			if r>>8 > 200 && g>>8 > 200 && b>>8 > 200 {
				stars++
			}
		}
	}
	if avg := sum / n / 3; avg > 45 {
		t.Fatalf("masked avg brightness %d, want dark (<=45)", avg)
	}
	if stars == 0 {
		t.Fatal("masked cover has no star specks")
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, out, nil); err != nil || buf.Len() == 0 {
		t.Fatalf("masked jpeg encode: %v", err)
	}
	rss, _ := os.ReadFile("rss.go")
	for _, want := range []string{"maskedCoverJPEG(poster)", "改发纯文字，不发原图", "CreateFormFile(\"photo\""} {
		if !strings.Contains(string(rss), want) {
			t.Fatalf("rss.go missing %q", want)
		}
	}
	if strings.Contains(string(rss), "sendTelegramPhoto(cfg, poster") {
		t.Fatal("original cover URL still sent to Telegram")
	}
}
