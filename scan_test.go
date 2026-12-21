package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// A gamelist.xml arrives with ROM packs, so its media paths must not be able to
// point outside the system folder that was scanned.
func TestGamelistCannotEscapeSystemFolder(t *testing.T) {
	base := t.TempDir()
	roms := filepath.Join(base, "roms", "nes")
	if err := os.MkdirAll(roms, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(base, "roms", "secret.png"), png1, 0o644)
	os.WriteFile(filepath.Join(roms, "inside.png"), png1, 0o644)
	os.WriteFile(filepath.Join(roms, "Game.nes"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(roms, "gamelist.xml"), []byte(`<?xml version="1.0"?><gameList>
 <game><path>./Game.nes</path><image>./../secret.png</image></game>
</gameList>`), 0o644)
	gs := scanSystem(roms, systemByID["nes"])
	if len(gs) != 1 {
		t.Fatalf("games: %d", len(gs))
	}
	if gs[0].Image != "" {
		t.Fatalf("gamelist image escaped the system folder: %q", gs[0].Image)
	}

	os.WriteFile(filepath.Join(roms, "gamelist.xml"), []byte(`<?xml version="1.0"?><gameList>
 <game><path>./Game.nes</path><image>./inside.png</image></game>
</gameList>`), 0o644)
	gs = scanSystem(roms, systemByID["nes"])
	if len(gs) != 1 || gs[0].Image != filepath.Join(roms, "inside.png") {
		t.Fatalf("a normal image inside the folder was rejected: %+v", gs)
	}
}

// Symlinks inside a trusted folder must not be usable to reach files outside it.
func TestContainedPathRejectsSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	root, outside := filepath.Join(base, "root"), filepath.Join(base, "outside")
	os.MkdirAll(root, 0o755)
	os.MkdirAll(outside, 0o755)
	secret := filepath.Join(outside, "secret.txt")
	os.WriteFile(secret, []byte("secret"), 0o644)
	inside := filepath.Join(root, "inside.txt")
	os.WriteFile(inside, []byte("ok"), 0o644)
	if err := os.Symlink(secret, filepath.Join(root, "link.txt")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if p := containedPath(root, inside); p == "" {
		t.Fatal("a real file inside the root was rejected")
	}
	if p := containedPath(root, filepath.Join(root, "link.txt")); p != "" {
		t.Fatalf("symlink escape allowed: %q", p)
	}
	if p := containedPath(root, secret); p != "" {
		t.Fatalf("path outside the root allowed: %q", p)
	}
}

// The state-slot name is part of a file path, so only known slots are served.
func TestStateImageRejectsUnknownSlot(t *testing.T) {
	a := &App{dir: t.TempDir(), byID: map[string]*Game{"g": {ID: "g", Sys: "nes", Path: "/roms/nes/x.zip"}}}
	for _, tc := range []struct {
		slot string
		want int
	}{{`\..\..\..\Windows\win.ini`, 404}, {"../x", 404}, {"5", 404}, {"1", 404}, {"auto", 404}} {
		rr := httptest.NewRecorder()
		a.hImg(rr, httptest.NewRequest(http.MethodGet, "/img?id=g&k=state&slot="+tc.slot, nil))
		if rr.Code != tc.want {
			t.Fatalf("slot %q: got %d, want %d", tc.slot, rr.Code, tc.want)
		}
	}
}

// Two subfolders with their own media folders and a ROM of the same name each:
// each ROM gets the picture beside it, not whichever folder was walked first.
func TestMediaPrefersFolderBesideROM(t *testing.T) {
	roms := filepath.Join(t.TempDir(), "n64")
	for _, sub := range []string{"Europe", "USA"} {
		os.MkdirAll(filepath.Join(roms, sub, "images"), 0o755)
		os.WriteFile(filepath.Join(roms, sub, "Tetris.z64"), []byte("x"), 0o644)
		os.WriteFile(filepath.Join(roms, sub, "images", "Tetris.png"), png1, 0o644)
	}
	os.MkdirAll(filepath.Join(roms, "Japan"), 0o755)
	os.WriteFile(filepath.Join(roms, "Japan", "Tetris.z64"), []byte("x"), 0o644) // no media of its own
	gs := scanSystem(roms, systemByID["n64"])
	if len(gs) != 3 {
		t.Fatalf("games: %d", len(gs))
	}
	for _, g := range gs {
		dir := filepath.Dir(g.Path)
		want := filepath.Join(dir, "images", "Tetris.png")
		if filepath.Base(dir) == "Japan" {
			if g.Image == "" {
				t.Fatal("a ROM without its own media should still fall back to a match elsewhere")
			}
			continue
		}
		if g.Image != want {
			t.Fatalf("%s: image %q, want %q", g.Path, g.Image, want)
		}
	}
}
