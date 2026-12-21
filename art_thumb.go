package main

// Artwork thumbnails: tiles are about 300px and the detail view about 640px,
// but the source images (libretro box art, Steam headers, Polycade assets) are
// often far larger. Serving them whole wastes memory and decode time in the
// browser, so each image is scaled down once and cached on disk.

import (
	"bytes"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

const (
	thumbMaxSide  = 640
	thumbMaxBytes = 256 << 10
)

var thumbMu sync.Mutex

// artThumb returns a cached, smaller copy of an image file, or "" when the
// file is already small enough or is not a still image (videos, webp and
// unknown formats are served unchanged).
func (a *App) artThumb(p string) string {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png", ".jpg", ".jpeg", ".gif":
	default:
		return ""
	}
	st, err := os.Stat(p)
	if err != nil || !st.Mode().IsRegular() {
		return ""
	}
	f, err := os.Open(p)
	if err != nil {
		return ""
	}
	cfg, _, err := image.DecodeConfig(f)
	f.Close()
	if err != nil {
		return ""
	}
	if cfg.Width <= thumbMaxSide && cfg.Height <= thumbMaxSide && st.Size() <= thumbMaxBytes {
		return "" // small enough already
	}
	h := fnv.New64a()
	fmt.Fprintf(h, "%s|%d|%d", p, st.Size(), st.ModTime().UnixNano())
	dst := a.p("data", "art-thumbs", strconv.FormatUint(h.Sum64(), 36)+".jpg")
	if exists(dst) {
		return dst
	}
	thumbMu.Lock() // one image at a time: each takes milliseconds
	defer thumbMu.Unlock()
	if exists(dst) {
		return dst
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return ""
	}
	src, err := os.Open(p)
	if err != nil {
		return ""
	}
	img, _, err := image.Decode(src)
	src.Close()
	if err != nil {
		return ""
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, scaleToFit(img, thumbMaxSide), &jpeg.Options{Quality: 85}); err != nil {
		return ""
	}
	if err := writeFileSync(dst, buf.Bytes(), 0o644); err != nil {
		return ""
	}
	return dst
}

// scaleToFit shrinks an image so its longest side is at most maxSide, using an
// area average (each destination pixel is the mean of its source block). That
// is good quality for downscaling and needs no extra dependency.
func scaleToFit(src image.Image, maxSide int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 || (w <= maxSide && h <= maxSide) {
		return src
	}
	nw, nh := w*maxSide/max(w, h), h*maxSide/max(w, h)
	if nw < 1 {
		nw = 1
	}
	if nh < 1 {
		nh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		y0, y1 := y*h/nh, (y+1)*h/nh
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < nw; x++ {
			x0, x1 := x*w/nw, (x+1)*w/nw
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, bl, al, n uint64
			for yy := y0; yy < y1; yy++ {
				for xx := x0; xx < x1; xx++ {
					cr, cg, cb, ca := src.At(b.Min.X+xx, b.Min.Y+yy).RGBA()
					r, g, bl, al, n = r+uint64(cr), g+uint64(cg), bl+uint64(cb), al+uint64(ca), n+1
				}
			}
			dst.Set(x, y, color.RGBA{uint8(r / n >> 8), uint8(g / n >> 8), uint8(bl / n >> 8), uint8(al / n >> 8)})
		}
	}
	return dst
}
