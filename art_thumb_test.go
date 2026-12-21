package main

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func bigPNG(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 128, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestImageThumbnails(t *testing.T) {
	dir := t.TempDir()
	big := filepath.Join(dir, "big.png")
	os.WriteFile(big, bigPNG(t, 1600, 1200), 0o644)
	small := filepath.Join(dir, "small.png")
	smallData := bigPNG(t, 64, 64)
	os.WriteFile(small, smallData, 0o644)
	video := filepath.Join(dir, "clip.mp4")
	os.WriteFile(video, []byte("\x00\x00\x00\x18ftypmp42"), 0o644)
	a := &App{dir: dir, byID: map[string]*Game{
		"big":   {ID: "big", Sys: "nes", Image: big},
		"small": {ID: "small", Sys: "nes", Image: small},
		"video": {ID: "video", Sys: "nes", Video: video},
	}}

	serve := func(id, k string) (*httptest.ResponseRecorder, []byte) {
		rr := httptest.NewRecorder()
		u := "/img?id=" + id
		if k != "" {
			u += "&k=" + k
		}
		a.hImg(rr, httptest.NewRequest(http.MethodGet, u, nil))
		return rr, rr.Body.Bytes()
	}

	rr, body := serve("big", "")
	if rr.Code != 200 || rr.Header().Get("Content-Type") != "image/jpeg" {
		t.Fatalf("big image: %d %s", rr.Code, rr.Header().Get("Content-Type"))
	}
	img, err := jpeg.Decode(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 640 || b.Dy() != 480 {
		t.Fatalf("scaled to %dx%d, want 640x480", b.Dx(), b.Dy())
	}
	// Cached: the second request is the same bytes.
	if _, again := serve("big", ""); !bytes.Equal(again, body) {
		t.Fatal("thumbnail was not reused")
	}
	// Small images and videos are served untouched.
	if _, body := serve("small", ""); !bytes.Equal(body, smallData) {
		t.Fatal("small image was altered")
	}
	if rr, body := serve("video", "video"); rr.Code != 200 || !bytes.HasPrefix(body, []byte("\x00\x00\x00\x18ftyp")) {
		t.Fatalf("video was altered: %d", rr.Code)
	}
}

func TestScaleToFitKeepsAspectRatio(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 300, 100))
	out := scaleToFit(src, 640)
	if b := out.Bounds(); b.Dx() != 300 || b.Dy() != 100 {
		t.Fatalf("small image was resized: %v", b)
	}
	out = scaleToFit(image.NewRGBA(image.Rect(0, 0, 3000, 1000)), 640)
	if b := out.Bounds(); b.Dx() != 640 || b.Dy() != 213 {
		t.Fatalf("got %v, want 640x213", b)
	}
}
