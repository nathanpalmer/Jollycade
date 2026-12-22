package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

func (a *App) saveConfig() {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	a.saveConfigLocked()
}

// saveConfigLocked writes config.json atomically. Caller holds cfgMu.
func (a *App) saveConfigLocked() {
	b, _ := json.MarshalIndent(a.cfg, "", "  ")
	p := a.p("config.json")
	tmp := p + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		os.Rename(tmp, p)
	}
}

func (a *App) status(msg string) {
	logf("update: %s", msg)
	a.emit("cores", map[string]any{"msg": msg})
}

func (a *App) extract(archive, dir string) error {
	if strings.HasSuffix(strings.ToLower(archive), ".zip") {
		return unzip(archive, dir)
	}
	return a.extractFiles(archive, dir, nil)
}

// extractFiles unpacks archive into dir with 7-Zip: everything, or only the
// named entries (archive paths with forward slashes).
func (a *App) extractFiles(archive, dir string, names []string) error {
	seven, err := a.sevenZip()
	if err != nil {
		return err
	}
	os.MkdirAll(dir, 0o755)
	args := []string{"x", archive, "-o" + dir, "-y"}
	for _, n := range names {
		args = append(args, filepath.FromSlash(n))
	}
	cmd := exec.Command(seven, args...)
	procAttr(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("7z: %v: %s", err, tailBytes(out, 300))
	}
	return nil
}

func tailBytes(b []byte, n int) string {
	if len(b) > n {
		b = b[len(b)-n:]
	}
	return string(b)
}

func findFile(root, name string, prefer string) string {
	best := ""
	filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && strings.EqualFold(info.Name(), name) {
			if best == "" || (prefer != "" && strings.Contains(strings.ToLower(p), prefer) && !strings.Contains(strings.ToLower(best), prefer)) {
				best = p
			}
		}
		return nil
	})
	return best
}

func copyTree(src, dst string, overwrite bool) {
	filepath.Walk(src, func(p string, info os.FileInfo, err error) error {
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(src, p)
		d := filepath.Join(dst, rel)
		if info.IsDir() {
			os.MkdirAll(d, 0o755)
			return nil
		}
		if !overwrite && exists(d) {
			return nil
		}
		copyFile(p, d)
		return nil
	})
}

var reRAVer = regexp.MustCompile(`/stable/([0-9.]+)/`)

// updateRetroArch installs the configured RetroArch build beside the old one, carries over
// cores, BIOS folder and settings, then switches to it. The old folder is left untouched.
func (a *App) updateRetroArch() error {
	url := a.cfg.RetroArchURL
	ver := "new"
	if m := reRAVer.FindStringSubmatch(url); m != nil {
		ver = m[1]
	}
	newDir := a.p("emulators", "retroarch-"+ver)
	if strings.EqualFold(a.retroArchDir(), newDir) && exists(filepath.Join(newDir, "retroarch.exe")) {
		return nil
	}
	arc := a.p("data", "dl", "RetroArch-"+ver+".7z")
	// An archive already on disk is reused only if it hashes to the pin.
	err := a.fetchPinned(url, arc, func(d, t int64) {
		a.emit("cores", map[string]any{"msg": fmt.Sprintf("Downloading RetroArch %s (%d of %d MB)", ver, d>>20, t>>20)})
	})
	if err != nil {
		return err
	}
	a.status("Unpacking RetroArch " + ver + "…")
	tmp := a.p("data", "dl", "ra-"+ver)
	if err := a.extract(arc, tmp); err != nil {
		return err
	}
	exe := findFile(tmp, "retroarch.exe", "")
	if exe == "" {
		return errors.New("retroarch.exe not found in the download")
	}
	a.status("Installing RetroArch " + ver + "…")
	copyTree(filepath.Dir(exe), newDir, true)
	old := a.retroArchDir()
	for _, d := range []string{"cores", "system", "config"} {
		copyTree(filepath.Join(old, d), filepath.Join(newDir, d), true)
	}
	for _, d := range []string{"shaders", "overlays", "autoconfig"} {
		copyTree(filepath.Join(old, d), filepath.Join(newDir, d), false)
	}
	copyFile(filepath.Join(old, "retroarch.cfg"), filepath.Join(newDir, "retroarch.cfg"))
	copyFile(filepath.Join(old, "retroarch-core-options.cfg"), filepath.Join(newDir, "retroarch-core-options.cfg"))
	if !exists(filepath.Join(newDir, "retroarch.exe")) {
		return errors.New("install failed: retroarch.exe missing in " + newDir)
	}
	a.setRetroArchDir(newDir)
	logf("update: RetroArch %s active in %s (previous kept in %s)", ver, newDir, old)
	return nil
}

// installOpenBOR installs OpenBOR only from a pinned download. Its releases are
// RAR archives with no published checksum, so builds ship without a pin and an
// owner who wants OpenBOR sets openborExe in config.json to their own copy.
func (a *App) installOpenBOR() error {
	if exists(a.openborExe()) {
		return nil
	}
	d, ok := pinned["openbor"]
	if !ok {
		return errors.New("no verified OpenBOR download; install OpenBOR yourself and set openborExe in config.json")
	}
	a.status("Downloading OpenBOR " + d.Version + "…")
	arc := a.p("data", "dl", path.Base(d.URL))
	if err := a.fetchPinned(d.URL, arc, nil); err != nil {
		return err
	}
	dir := a.p("emulators", "openbor")
	if err := a.extract(arc, dir); err != nil {
		return err
	}
	exe := findFile(dir, "OpenBOR.exe", "win")
	if exe == "" {
		return errors.New("OpenBOR.exe not found in " + path.Base(d.URL))
	}
	a.setOpenborExe(exe)
	logf("update: OpenBOR %s installed at %s", d.Version, exe)
	return nil
}

// updateEverything: RetroArch, then missing cores, then OpenBOR. Runs only when asked from Settings.
func (a *App) updateEverything() {
	var problems []string
	a.status("Downloading RetroArch…")
	if err := a.updateRetroArch(); err != nil {
		logf("update: RetroArch failed: %v", err)
		problems = append(problems, "RetroArch: "+err.Error())
	}
	if err := a.installMAME(); err != nil {
		logf("update: MAME failed: %v", err)
		problems = append(problems, "MAME: "+err.Error())
	}
	ok, want := a.installCores()
	if ok < want {
		problems = append(problems, fmt.Sprintf("cores: %d of %d installed", ok, want))
	}
	if err := a.installOpenBOR(); err != nil {
		logf("update: OpenBOR failed: %v", err)
		problems = append(problems, "OpenBOR: "+err.Error())
	}
	logf("update: finished, problems: %v", problems)
	a.emit("cores", map[string]any{"msg": "", "done": true, "installed": ok, "wanted": want, "problems": problems})
}

// upgradeImportedRetroArch moves a RetroArch copied from Polycade to the pinned
// release. Polycade ships RetroArch 1.8.5, whose fullscreen picture stays on the
// display over Jollycade's pause menu and over Windows' own prompts. The copy is
// replaced like Settings > Update Emulators does it: cores, BIOS files and
// settings come along and the old folder is kept. It runs at every start until it
// succeeds, and leaves alone a RetroArch the owner pointed Jollycade at, or one
// already known to be as new as the pinned release.
func (a *App) upgradeImportedRetroArch() {
	if !a.importedRetroArchIsOld() {
		return
	}
	want := pinned["retroarch"].Version
	started := a.startExclusive("update", func() {
		logf("update: upgrading the RetroArch copied from Polycade to %s", want)
		err := a.updateRetroArch()
		a.emit("cores", map[string]any{"msg": ""})
		if err != nil {
			logf("update: RetroArch upgrade failed, still using Polycade's copy (tried again next start): %v", err)
			return
		}
		a.emit("notice", map[string]any{"msg": "RetroArch is updated to " + want + ". Your cores and settings came along."})
	})
	if !started {
		logf("update: an update is already running; RetroArch is upgraded by it or at the next start")
	}
}

// importedRetroArchIsOld: the active RetroArch is the copy taken from Polycade,
// and the last run did not show it to be as new as the pinned release.
func (a *App) importedRetroArchIsOld() bool {
	want := pinned["retroarch"].Version
	if want == "" || !strings.EqualFold(filepath.Clean(a.retroArchDir()), filepath.Clean(a.p("emulators", "retroarch"))) || !exists(a.raExe()) {
		return false
	}
	v, ok := raLoggedVersion(a.p("data", "last-run.log"))
	return !ok || raOlder(v, want)
}
