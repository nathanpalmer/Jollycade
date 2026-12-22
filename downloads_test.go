package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var reHex64 = regexp.MustCompile(`^[0-9a-f]{64}$`)

func TestShippedPins(t *testing.T) {
	for _, name := range []string{"retroarch", "cores", "mame", "7zr"} {
		if _, ok := pinned[name]; !ok {
			t.Errorf("downloads.json has no %q entry", name)
		}
	}
	for name, d := range pinned {
		if !strings.HasPrefix(d.URL, "https://") || strings.Contains(d.URL, "/nightly/") || strings.Contains(d.URL, "/latest") {
			t.Errorf("%s: %q is not a fixed HTTPS version", name, d.URL)
		}
		if !reHex64.MatchString(d.SHA256) {
			t.Errorf("%s: sha256 %q is not 64 lower-case hex digits", name, d.SHA256)
		}
		if d.Version == "" || !strings.Contains(d.URL, d.Version) && !strings.Contains(d.URL, strings.ReplaceAll(d.Version, ".", "")) {
			t.Errorf("%s: version %q does not appear in %q", name, d.Version, d.URL)
		}
		if d.Source == "" {
			t.Errorf("%s: no record of where the hash was checked", name)
		}
	}
}

func TestPinLookupAndConfigMigration(t *testing.T) {
	a := &App{dir: t.TempDir()}
	os.WriteFile(a.p("config.json"), []byte(`{"coreDownloadUrl": "`+legacyNightlyCoreURL+`", "downloadSHA256": {"https://example.com/x.zip": "`+strings.Repeat("ab", 32)+`"}}`), 0o644)
	a.loadConfig()
	if a.cfg.CoreURL != "" {
		t.Fatalf("legacy nightly core URL kept: %q", a.cfg.CoreURL)
	}
	if a.cfg.RetroArchURL != pinned["retroarch"].URL {
		t.Fatalf("default RetroArch URL %q is not the pinned one", a.cfg.RetroArchURL)
	}
	if got := a.pinFor(pinned["mame"].URL); got != pinned["mame"].SHA256 {
		t.Fatalf("shipped pin not used: %q", got)
	}
	if got := a.pinFor("https://example.com/x.zip"); got != strings.Repeat("ab", 32) {
		t.Fatalf("config pin not used: %q", got)
	}
	if got := a.pinFor("https://example.com/unknown.zip"); got != "" {
		t.Fatalf("unknown URL got a pin: %q", got)
	}
	a.cfg.DownloadSHA256[pinned["mame"].URL] = strings.Repeat("cd", 32)
	if got := a.pinFor(pinned["mame"].URL); got != strings.Repeat("cd", 32) {
		t.Fatal("a config pin must override the shipped one")
	}
}

// A verified archive from an earlier run is reused; anything else is fetched again.
func TestFetchPinnedReusesVerifiedFile(t *testing.T) {
	a := &App{dir: t.TempDir()}
	body := []byte("archive bytes")
	sum := sha256.Sum256(body)
	url := "https://127.0.0.1:1/never-reached.7z" // nothing listens: reaching the network fails the test
	a.cfg.DownloadSHA256 = map[string]string{url: hex.EncodeToString(sum[:])}
	dst := filepath.Join(a.dir, "x.7z")
	os.WriteFile(dst, body, 0o644)
	if err := a.fetchPinned(url, dst, nil); err != nil {
		t.Fatalf("verified file not reused: %v", err)
	}
	os.WriteFile(dst, []byte("tampered"), 0o644)
	if err := a.fetchPinned(url, dst, nil); err == nil {
		t.Fatal("a file that does not match the pin was accepted")
	}
}

func TestImportedRetroArchUpgradeChoice(t *testing.T) {
	a := &App{dir: t.TempDir()}
	a.loadConfig()
	if a.importedRetroArchIsOld() {
		t.Fatal("no RetroArch copied yet: nothing to upgrade")
	}
	os.MkdirAll(a.retroArchDir(), 0o755)
	os.WriteFile(a.raExe(), []byte("exe"), 0o644)
	os.MkdirAll(a.p("data"), 0o755)
	if !a.importedRetroArchIsOld() {
		t.Fatal("a copy whose version is not known yet is upgraded")
	}
	log := a.p("data", "last-run.log")
	os.WriteFile(log, []byte("[INFO] RetroArch 1.8.5 (Git 532fd88e2f)\n"), 0o644)
	if !a.importedRetroArchIsOld() {
		t.Fatal("Polycade's 1.8.5 is upgraded")
	}
	os.WriteFile(log, []byte("[INFO] RetroArch "+pinned["retroarch"].Version+" (Git x)\n"), 0o644)
	if a.importedRetroArchIsOld() {
		t.Fatal("a copy as new as the pinned release is kept")
	}
	os.WriteFile(log, []byte("[INFO] RetroArch 1.8.5 (Git 532fd88e2f)\n"), 0o644)
	a.setRetroArchDir(a.p("emulators", "my-retroarch"))
	os.MkdirAll(a.retroArchDir(), 0o755)
	os.WriteFile(a.raExe(), []byte("exe"), 0o644)
	if a.importedRetroArchIsOld() {
		t.Fatal("a RetroArch the owner chose is never replaced")
	}
}
