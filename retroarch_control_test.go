package main

import (
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestRetroArchMenuConfirmsStateWithoutDoubleToggle(t *testing.T) {
	c, err := net.ListenPacket("udp", "127.0.0.1:55355")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var paused, invalid atomic.Bool
	var toggles atomic.Int32
	go func() {
		b := make([]byte, 1024)
		for {
			n, peer, err := c.ReadFrom(b)
			if err != nil {
				return
			}
			switch string(b[:n]) {
			case "GET_STATUS":
				status := "PLAYING nes,Batman,crc32=12345678"
				if paused.Load() {
					status = "PAUSED nes,Batman,crc32=12345678"
				}
				if invalid.Load() {
					status = "CONTENTLESS"
				}
				c.WriteTo([]byte("GET_STATUS "+status), peer)
			case "PAUSE_TOGGLE":
				paused.Store(!paused.Load())
				toggles.Add(1)
			}
		}
	}()
	a := &App{subs: map[chan string]bool{}}
	s := &Session{g: &Game{ID: "batman", Title: "Batman", Sys: "nes"}, sys: systemByID["nes"]}
	for i := 0; i < 3; i++ {
		if err = a.openMenu(s); err != nil {
			t.Fatal(err)
		}
	}
	if !paused.Load() || toggles.Load() != 1 || !s.isMenuOpen() {
		t.Fatal("duplicate menu request reversed pause")
	}
	for i := 0; i < 3; i++ {
		if err = a.closeMenu(s); err != nil {
			t.Fatal(err)
		}
	}
	if paused.Load() || toggles.Load() != 2 || s.isMenuOpen() {
		t.Fatal("duplicate Return request reversed resume")
	}
	// An emulator without content must not produce a false paused menu.
	invalid.Store(true)
	if err = a.openMenu(s); err == nil || s.isMenuOpen() {
		t.Fatal("unconfirmed pause opened the menu")
	}
	if toggles.Load() != 2 {
		t.Fatal("sent a toggle without valid status")
	}
}

// A RetroArch that never answers GET_STATUS still gets a working menu: one
// blind toggle to pause, one to resume, as Jollycade did before it could ask.
func TestRetroArchMenuWithoutStatus(t *testing.T) {
	c, err := net.ListenPacket("udp", "127.0.0.1:55355")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var toggles atomic.Int32
	go func() {
		b := make([]byte, 1024)
		for {
			n, _, err := c.ReadFrom(b)
			if err != nil {
				return
			}
			if string(b[:n]) == "PAUSE_TOGGLE" {
				toggles.Add(1)
			}
		}
	}()
	a := &App{subs: map[chan string]bool{}}
	s := &Session{g: &Game{ID: "batman", Title: "Batman", Sys: "nes"}, sys: systemByID["nes"]}
	if err := a.openMenu(s); err != nil || !s.isMenuOpen() {
		t.Fatalf("menu did not open without status: %v", err)
	}
	if err := a.closeMenu(s); err != nil || s.isMenuOpen() {
		t.Fatalf("menu did not close without status: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	if toggles.Load() != 2 {
		t.Fatalf("toggles = %d, want 2", toggles.Load())
	}
}

func TestRetroArchStatusWithoutDetails(t *testing.T) {
	c, err := net.ListenPacket("udp", "127.0.0.1:55355")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	go func() {
		b := make([]byte, 1024)
		for {
			_, peer, err := c.ReadFrom(b)
			if err != nil {
				return
			}
			c.WriteTo([]byte("GET_STATUS PAUSED\n"), peer)
		}
	}()
	if p, err := raPaused(); err != nil || !p {
		t.Fatalf("bare PAUSED not understood: %v %v", p, err)
	}
}

func TestRetroArchWindowedMenuVersion(t *testing.T) {
	p := filepath.Join(t.TempDir(), "last-run.log")
	os.WriteFile(p, []byte("[INFO] RetroArch 1.8.5 (Git 532fd88e2f)\n[INFO] === Build ===\n"), 0o644)
	v, ok := raLoggedVersion(p)
	if !ok || v != "1.8.5" || !raNeedsWindowedMenu(v) {
		t.Fatalf("1.8.5 log: got %q %v, windowed %v", v, ok, raNeedsWindowedMenu(v))
	}
	for v, want := range map[string]bool{"1.22.2": false, "1.21.0": true, "2.0": false, "x": false} {
		if got := raNeedsWindowedMenu(v); got != want {
			t.Errorf("raNeedsWindowedMenu(%q) = %v, want %v", v, got, want)
		}
	}
	for _, c := range []struct {
		v, want string
		older   bool
	}{{"1.8.5", "1.22.2", true}, {"1.22.2", "1.22.2", false}, {"1.22", "1.22.2", true}, {"1.22.10", "1.22.2", false}, {"2.0", "1.22.2", false}, {"1.x", "1.22.2", false}} {
		if got := raOlder(c.v, c.want); got != c.older {
			t.Errorf("raOlder(%q, %q) = %v, want %v", c.v, c.want, got, c.older)
		}
	}
	if _, ok := raLoggedVersion(filepath.Join(t.TempDir(), "none.log")); ok {
		t.Error("a missing log has no version")
	}
}
