package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type artRoundTrip func(*http.Request) (*http.Response, error)

func (f artRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestArtworkDownloadRetriesAndValidates(t *testing.T) {
	a := &App{dir: t.TempDir()}
	g := &Game{Sys: "snes", Path: "Super Mario World (USA).sfc", Title: "Super Mario World"}
	count := 0
	status := 500
	payload := "<html>server error</html>"
	cl := &http.Client{Transport: artRoundTrip(func(req *http.Request) (*http.Response, error) {
		count++
		if !strings.Contains(req.URL.String(), "raw.githubusercontent.com/libretro-thumbnails/Nintendo_-_Super_Nintendo_Entertainment_System/") {
			t.Fatalf("bad URL: %s", req.URL)
		}
		return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(payload)), Request: req}, nil
	})}
	if a.fetchArtUsingClient(g, cl) != "" {
		t.Fatal("accepted HTTP failure")
	}
	status = 200
	if a.fetchArtUsingClient(g, cl) != "" {
		t.Fatal("accepted HTML as artwork")
	}
	payload = string(png1)
	p := a.fetchArtUsingClient(g, cl)
	if p == "" {
		t.Fatal("transient failure poisoned cache")
	}
	if a.fetchArtUsingClient(g, cl) != p || count != 3 {
		t.Fatal("successful image not cached")
	}
}

func TestPolycadeArtworkUsesExactMetadataAndCommunityFiles(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("APPDATA", cfg)
	t.Setenv("XDG_CONFIG_HOME", cfg)
	root := filepath.Join(cfg, "polycade", "assets")
	old := filepath.Join(root, "arcade", "a-different-slug", "123", "header-original.png")
	custom := filepath.Join(root, "arcade", "a-different-slug", "header-community.png")
	os.MkdirAll(filepath.Dir(old), 0755)
	os.WriteFile(old, png1, 0644)
	os.WriteFile(custom, png1, 0644)
	rom := filepath.Join(cfg, "ROMs", "arcade", "shortname.zip")
	lib := polyArtLibrary{}
	lib.Games = map[string]struct {
		ScanPath string `json:"scanPath"`
		FilePath string `json:"filePath"`
	}{"id": {ScanPath: rom}}
	lib.Metadata = map[string]polyArtRecord{"id": {Images: map[string]string{"header": old}}}
	b, _ := json.Marshal(lib)
	os.MkdirAll(filepath.Join(cfg, "Polycade AGS"), 0755)
	os.WriteFile(filepath.Join(cfg, "Polycade AGS", "games.json"), b, 0644)
	original := &Game{Sys: "mame", Path: rom, Title: "Different Title"}
	games := []*Game{original}
	a := &App{dir: t.TempDir()}
	a.applyPolycadeArt(games)
	if games[0].Image != custom {
		t.Fatalf("did not select community image: %s", games[0].Image)
	}
	if original.Image != "" {
		t.Fatal("mutated existing library snapshot")
	}
	outside := filepath.Join(cfg, "private.png")
	os.WriteFile(outside, png1, 0644)
	if polyArtFile(root, outside, false) != "" {
		t.Fatal("allowed file outside artwork directory")
	}
	html := filepath.Join(root, "header-bad.png")
	os.WriteFile(html, []byte("<script>bad()</script>"), 0644)
	if polyArtFile(root, html, false) != "" {
		t.Fatal("allowed active content as artwork")
	}
}

func TestCabinetArtworkReadOnly(t *testing.T) {
	if os.Getenv("JOLLYCADE_TEST_REAL_ART") != "1" {
		t.Skip("opt-in read-only cabinet artwork integration check")
	}
	cfg, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	a := &App{dir: t.TempDir()}
	games, _ := a.scanRoots([]string{filepath.Join(cfg, "polycade", "games")}, nil)
	if len(games) == 0 {
		t.Fatal("no real ROMs found")
	}
	games = a.withPC(games)
	art := 0
	for _, g := range games {
		if g.Image != "" && exists(g.Image) {
			art++
		}
	}
	t.Logf("Existing local artwork: %d of %d games", art, len(games))
	if art < len(games)/2 {
		t.Fatal("expected local artwork for most cabinet games")
	}
}

func TestArtworkPublicDownload(t *testing.T) {
	if os.Getenv("JOLLYCADE_TEST_ONLINE_ART") != "1" {
		t.Skip("opt-in download of a public example cover")
	}
	a := &App{dir: t.TempDir()}
	g := &Game{Sys: "snes", Path: "Super Mario World (USA).sfc", Title: "Super Mario World"}
	if p := a.fetchArt(g); p == "" || !artworkCacheFile(p) {
		t.Fatal("public sample cover could not be downloaded and validated")
	}
}
