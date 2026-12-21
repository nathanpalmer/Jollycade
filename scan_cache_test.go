package main

import (
	"encoding/gob"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func touchInFuture(t *testing.T, p string) {
	t.Helper()
	future := time.Now().Add(time.Hour)
	if err := os.Chtimes(p, future, future); err != nil {
		t.Fatal(err)
	}
}

// An unchanged system folder must not be re-walked: its games come from the
// cache. A changed folder (here: a new ROM) must be scanned again.
func TestScanReusesUnchangedFolders(t *testing.T) {
	base := t.TempDir()
	roms := filepath.Join(base, "roms")
	nes := filepath.Join(roms, "nes")
	os.MkdirAll(nes, 0o755)
	os.WriteFile(filepath.Join(nes, "Game.nes"), []byte("x"), 0o644)

	a := &App{dir: base, subs: map[chan string]bool{}}
	first, _ := a.scanRoots([]string{roms}, nil)
	if len(first) != 1 || first[0].Title != "Game" {
		t.Fatalf("first scan: %+v", first)
	}
	if len(a.scanStamps) != 1 {
		t.Fatalf("stamps: %v", a.scanStamps)
	}

	// Pretend the cached copy says something else: if the folder is reused,
	// that value comes back; if it is rescanned, the real title does.
	a.scanGames = []*Game{{ID: "cached", Sys: "nes", Path: filepath.Join(nes, "Game.nes"), Title: "Cached Title"}}
	second, _ := a.scanRoots([]string{roms}, nil)
	if len(second) != 1 || second[0].Title != "Cached Title" {
		t.Fatalf("unchanged folder was rescanned: %+v", second)
	}

	// A new file changes the folder's mtime: it must be scanned again.
	os.WriteFile(filepath.Join(nes, "Other.nes"), []byte("y"), 0o644)
	touchInFuture(t, nes)
	third, _ := a.scanRoots([]string{roms}, nil)
	if len(third) != 2 {
		t.Fatalf("changed folder was not rescanned: %+v", third)
	}
}

func TestCacheVersionInvalidates(t *testing.T) {
	base := t.TempDir()
	a := &App{dir: base, subs: map[chan string]bool{}, byID: map[string]*Game{}}
	os.MkdirAll(a.p("data"), 0o755)
	a.setGames([]*Game{{ID: "g", Sys: "nes", Path: "/roms/nes/x.nes", Title: "X", Sort: "x"}}, nil)
	a.scanStamps = map[string]int64{"x|nes": 1}
	a.saveCache()

	b := &App{dir: base, byID: map[string]*Game{}}
	b.loadCache()
	if len(b.games) != 1 || b.scanStamps["x|nes"] != 1 {
		t.Fatalf("cache not loaded: %d %v", len(b.games), b.scanStamps)
	}

	// An old-format cache (different scan logic) must be ignored.
	f, err := os.OpenFile(b.p("data", "library.gob"), os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	c := cacheFile{Version: scanCacheVersion - 1, Games: []*Game{{ID: "old"}}}
	if err := gob.NewEncoder(f).Encode(&c); err != nil {
		t.Fatal(err)
	}
	f.Close()
	d := &App{dir: base, byID: map[string]*Game{}}
	d.loadCache()
	if len(d.games) != 0 {
		t.Fatalf("old cache was used: %+v", d.games)
	}
}
