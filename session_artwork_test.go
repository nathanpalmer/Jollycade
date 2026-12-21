package main

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type testMAMEWriter struct{ bytes.Buffer }

func (w *testMAMEWriter) Close() error { return nil }
func TestMAMEMenuUsesCooperativePause(t *testing.T) {
	a := &App{subs: map[chan string]bool{}}
	w := &testMAMEWriter{}
	s := &Session{g: &Game{Sys: "mame", Title: "Test game"}, sys: &System{Emu: "mame"}, mameWriter: w}
	a.sess = s
	done := make(chan struct{})
	go func() { a.onPad("menu"); a.onPad("menu"); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("opening menu blocked")
	}
	if s.suspended {
		t.Fatal("game process suspended")
	}
	if got := w.String(); got != "emu.pause()\n" {
		t.Fatalf("repeated Exit must not resume: %q", got)
	}
	s.pc = true
	if err := a.closeMenu(s); err != nil {
		t.Fatal(err)
	}
	if got := w.String(); got != "emu.pause()\nemu.unpause()\n" {
		t.Fatal(got)
	}
	if err := s.mameCommand("arbitrary_code()"); err == nil {
		t.Fatal("accepted arbitrary command")
	}
}
func TestMAMEMenuRequiresAcknowledgement(t *testing.T) {
	dir := t.TempDir()
	w := &mameFileControl{path: filepath.Join(dir, "command.txt"), ackTimeout: 25 * time.Millisecond}
	s := &Session{g: &Game{Sys: "mame", Title: "Test"}, sys: &System{Emu: "mame"}, mameWriter: w}
	a := &App{subs: map[chan string]bool{}}
	if err := a.openMenu(s); err == nil {
		t.Fatal("pause succeeded without acknowledgement")
	}
	if s.isMenuOpen() {
		t.Fatal("displayed Paused before emulator confirmed it")
	}
}

func TestMAMEArtworkUsesLocalArchive(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "avsp")
	os.MkdirAll(dir, 0755)
	path := filepath.Join(dir, "avsp.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	lay, _ := z.Create("default.lay")
	lay.Write([]byte(`<mamelayout version="2"><view name="Bezel Artwork"><screen index="0"/></view></mamelayout>`))
	z.Close()
	f.Close()
	g := &Game{Path: filepath.Join(root, "roms", "avsp.zip"), Bezel: polyBezelFile(root, path)}
	a := &App{}
	a.cfg.MameDir = filepath.Join(root, "mame")
	args := a.mameArtworkArgs(g)
	if !strings.Contains(strings.Join(args, "|"), "-view|Bezel Artwork") {
		t.Fatalf("layout missing: %q", args)
	}
	if !strings.Contains(strings.Join(args, "|"), dir) {
		t.Fatal("local artwork path missing")
	}
	g.Path = "different.zip"
	if len(a.mameArtworkArgs(g)) != 0 {
		t.Fatal("mismatched ROM artwork accepted")
	}
	if polyBezelFile(filepath.Join(root, "other"), path) != "" {
		t.Fatal("accepted asset outside root")
	}
}

func TestMarqueeUsesImageFallbackAndProtectsSelection(t *testing.T) {
	a := &App{byID: map[string]*Game{"one": {ID: "one", Title: "Game", Image: "cover.png"}}, subs: map[chan string]bool{}}
	mux := http.NewServeMux()
	a.marqueeRoutes(func(path string, f http.HandlerFunc) { mux.HandleFunc(path, protectAPI(path, f)) })
	a.setMarquee("one")
	r := httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest("GET", "/api/marquee", nil))
	if !strings.Contains(r.Body.String(), "img?id=one") {
		t.Fatal(r.Body.String())
	}
	r = httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest("GET", "/api/marquee/select?id=one", nil))
	if r.Code != 405 {
		t.Fatal("unprotected selection route")
	}
	r = httptest.NewRecorder()
	clear := httptest.NewRequest("POST", "/api/marquee/select?id=", nil)
	clear.Header.Set("X-Jollycade-Request", "1")
	mux.ServeHTTP(r, clear)
	r = httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest("GET", "/api/marquee", nil))
	if strings.Contains(r.Body.String(), "img?id=") {
		t.Fatal("index did not clear marquee")
	}
	a.setMarquee("one")
	a.sess = &Session{}
	r = httptest.NewRecorder()
	clear = httptest.NewRequest("POST", "/api/marquee/select?id=", nil)
	clear.Header.Set("X-Jollycade-Request", "1")
	mux.ServeHTTP(r, clear)
	r = httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest("GET", "/api/marquee", nil))
	if !strings.Contains(r.Body.String(), "img?id=one") {
		t.Fatal("playing game artwork was cleared")
	}
	d, ok := marqueeDisplay([]DisplayArea{{Width: 1920, Height: 1080, Primary: true}, {Width: 1920, Height: 360, Top: -360}})
	if !ok || d.Height != 360 {
		t.Fatal("wrong marquee display")
	}
}

func TestPolycadeDefaultMarquee(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDATA", root)
	t.Setenv("XDG_CONFIG_HOME", root) // os.UserConfigDir ignores APPDATA outside Windows
	p := filepath.Join(root, "Polycade AGS", "Second Screen Background", "Polycade Marquee Background.png")
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, png1, 0600); err != nil {
		t.Fatal(err)
	}
	a := &App{}
	mux := http.NewServeMux()
	a.marqueeRoutes(func(path string, f http.HandlerFunc) { mux.HandleFunc(path, f) })
	r := httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest("GET", "/api/marquee", nil))
	if !strings.Contains(r.Body.String(), `"image":"marquee-default"`) {
		t.Fatal(r.Body.String())
	}
	r = httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest("GET", "/marquee-default", nil))
	if r.Code != 200 || !bytes.Equal(r.Body.Bytes(), png1) {
		t.Fatal("default artwork not served")
	}
	if err := os.WriteFile(p, []byte("<html>not artwork</html>"), 0600); err != nil {
		t.Fatal(err)
	}
	r = httptest.NewRecorder()
	mux.ServeHTTP(r, httptest.NewRequest("GET", "/marquee-default", nil))
	if r.Code != 404 {
		t.Fatal("non-image served")
	}
}
