package main

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ---------- emulator discovery ----------

func (a *App) raExe() string   { return filepath.Join(a.retroArchDir(), "retroarch.exe") }
func (a *App) mameExe() string { return filepath.Join(a.cfg.MameDir, "mame.exe") }
func (a *App) corePath(c string) string {
	return filepath.Join(a.retroArchDir(), "cores", c+"_libretro.dll")
}

// errCopying says an emulator is missing only because it is still being copied
// from Polycade's folder, which takes a few minutes on first start.
type errCopying struct{ name string }

func (e errCopying) Error() string {
	return e.name + " is still being copied from Polycade's folder and will be ready in a few minutes"
}

// emuFor returns the core (or emulator) that will run a system, or why it can't run.
func (a *App) emuFor(s *System) (string, error) {
	switch s.Emu {
	case "retroarch":
		if !exists(a.raExe()) && a.isImporting("RetroArch") {
			return "", errCopying{"RetroArch"}
		}
		if !exists(a.raExe()) {
			return "", errors.New("RetroArch is not installed in " + a.retroArchDir())
		}
		for _, c := range s.Cores {
			if exists(a.corePath(c)) {
				return c, nil
			}
		}
		return "", fmt.Errorf("No emulator core installed for %s (needs %s)", s.Name, s.Cores[0])
	case "mame":
		if !exists(a.mameExe()) && a.isImporting("MAME") {
			return "", errCopying{"MAME"}
		}
		if !exists(a.mameExe()) {
			return "", errors.New("MAME is not installed in " + a.cfg.MameDir)
		}
		return "MAME", nil
	case "pc":
		return "installed on this PC", nil
	case "openbor":
		if exe := a.openborExe(); !exists(exe) {
			return "", errors.New("OpenBOR.exe is not installed (" + exe + ")")
		}
		return "OpenBOR", nil
	}
	return "", errors.New("no emulator configured")
}

func (a *App) missingBIOS(s *System) []string {
	miss := []string{}
	for _, group := range s.BIOS {
		alts := strings.Split(group, "|")
		ok := false
		for _, f := range alts {
			if exists(filepath.Join(a.retroArchDir(), "system", filepath.FromSlash(f))) {
				ok = true
				break
			}
		}
		if !ok {
			miss = append(miss, alts[0])
		}
	}
	return miss
}

func (a *App) health() map[string]any {
	a.mu.RLock()
	counts := map[string]int{}
	for _, g := range a.games {
		counts[g.Sys]++
	}
	unk := append([]string{}, a.unk...)
	a.mu.RUnlock()
	var rows []map[string]any
	var needCores []string
	ready, total := 0, 0
	for i := range systems {
		s := &systems[i]
		if counts[s.ID] == 0 {
			continue
		}
		total++
		core, err := a.emuFor(s)
		bios := a.missingBIOS(s)
		var copying errCopying
		if errors.As(err, &copying) {
			bios = []string{} // the BIOS folder arrives with the copy
		}
		row := map[string]any{"id": s.ID, "name": s.Name, "files": counts[s.ID], "core": core, "bios": bios, "note": s.Note, "ok": err == nil && len(bios) == 0, "copying": copying.name != ""}
		if err != nil {
			row["problem"] = err.Error()
			if s.Emu == "retroarch" && exists(a.raExe()) {
				needCores = append(needCores, s.Cores[0])
			}
		} else if len(bios) == 0 {
			ready++
		}
		rows = append(rows, row)
	}
	return map[string]any{"systems": rows, "ready": ready, "total": total, "missingCores": uniq(needCores), "unknownFolders": unk,
		"pads": padsConnected(), "retroarchDir": a.retroArchDir(), "retroarch": exists(a.raExe()), "mame": exists(a.mameExe()), "systemDir": filepath.Join(a.retroArchDir(), "system"), "coreUrl": a.cfg.CoreURL,
		"nightlyCores": a.nightlyCores(), "coreVersion": pinned["cores"].Version,
		"importFrom": a.cfg.ImportFrom, "mameDir": a.cfg.MameDir,
		"importRetroArch": a.cfg.ImportFrom != "" && exists(filepath.Join(a.cfg.ImportFrom, "retroarch", "retroarch.exe")),
		"importMame":      a.cfg.ImportFrom != "" && exists(filepath.Join(a.cfg.ImportFrom, "mame", "mame.exe"))}
}

func uniq(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// ---------- first-run setup: copy the emulators Polycade already has ----------

func (a *App) setupEmulators() {
	src := a.cfg.ImportFrom
	if src == "" {
		logf("setup: no folder to import emulators from (importEmulatorsFrom is empty)")
		return
	}
	jobs := []struct{ name, from, to, probe string }{
		{"RetroArch", filepath.Join(src, "retroarch"), a.retroArchDir(), "retroarch.exe"},
		{"MAME", filepath.Join(src, "mame"), a.cfg.MameDir, "mame.exe"},
	}
	copied := false
	skip := map[string]bool{"retroarch_debug.exe": true, "mame.sym": true, "logs": true, "recordings": true, "screenshots": true, ".ds_store": true, "retroarch.cfg-old": true}
	for _, j := range jobs {
		if exists(filepath.Join(j.to, j.probe)) {
			logf("setup: %s already in %s", j.name, j.to)
			continue
		}
		if !exists(filepath.Join(j.from, j.probe)) {
			logf("setup: no %s to copy: %s not found", j.name, filepath.Join(j.from, j.probe))
			continue
		}
		logf("setup: copying %s from %s", j.name, j.from)
		a.setImporting(j.name)
		msg := "Copying Polycade's " + j.name + "…"
		a.setSetupMsg(msg)
		a.emit("setup", map[string]any{"msg": msg})
		n := 0
		tmpProbe := filepath.Join(j.to, j.probe)
		err := filepath.Walk(j.from, func(p string, info os.FileInfo, err error) error {
			if err != nil {
				return nil
			}
			if skip[strings.ToLower(info.Name())] {
				if info.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			rel, _ := filepath.Rel(j.from, p)
			dst := filepath.Join(j.to, rel)
			if info.IsDir() {
				return os.MkdirAll(dst, 0o755)
			}
			if strings.EqualFold(rel, j.probe) {
				return nil // copied last, so a half-finished copy is retried next start
			}
			n++
			if n%200 == 0 {
				msg := fmt.Sprintf("Copying Polycade's %s (%d files)…", j.name, n)
				a.setSetupMsg(msg)
				a.emit("setup", map[string]any{"msg": msg})
			}
			return copyFile(p, dst)
		})
		if err == nil {
			err = copyFile(filepath.Join(j.from, j.probe), tmpProbe)
		}
		a.setImporting("")
		if err != nil {
			logf("setup: %s copy failed: %v", j.name, err)
		} else {
			logf("setup: %s ready (%d files)", j.name, n)
		}
		copied = true
	}
	a.setSetupMsg("")
	a.emit("setup", map[string]any{"msg": ""})
	if copied { // systems that said "still being copied" can play now: refresh what the screen shows
		a.emit("library", map[string]any{})
	}
}

// ---------- save states ----------

func stem(p string) string { b := filepath.Base(p); return strings.TrimSuffix(b, filepath.Ext(b)) }

func (a *App) stateDir(g *Game) string { return a.p("saves", "states", g.Sys) }

// Save slots are Jollycade's own files. RetroArch only ever writes its "current slot" file, whose name depends on
// the RetroArch version and on a slot number it restores by itself, so that file is treated as scratch:
// a save is RetroArch writing scratch and Jollycade copying it into "<rom>.<pathhash>.slotN.state"; a load is the reverse.
// The path hash keeps two ROMs with the same file name (say in different subfolders of one system) from sharing
// slots. The auto and scratch files keep RetroArch's own "<rom>.state..." names, which RetroArch picks itself.
func (a *App) statePath(g *Game, slot string) string {
	base := filepath.Join(a.stateDir(g), stem(g.Path))
	switch slot {
	case "auto":
		return base + ".state.auto"
	case "", "0":
		return base + ".state"
	}
	return base + "." + gameID(g.Path) + ".slot" + slot + ".state"
}

// slotRead is the file to read a numbered slot from: Jollycade's own, else one written by an older Jollycade
// ("<rom>.slotN.state" up to 1.6.0, "<rom>.stateN" up to 1.3.0). The older names carry no path hash, so a ROM
// that shares its file name with another still sees their old slots until it saves over them.
func (a *App) slotRead(g *Game, slot string) string {
	p := a.statePath(g, slot)
	if exists(p) || slot == "auto" || slot == "" || slot == "0" {
		return p
	}
	dir, st := a.stateDir(g), stem(g.Path)
	for _, old := range []string{st + ".slot" + slot + ".state", st + ".state" + slot} {
		if o := filepath.Join(dir, old); exists(o) {
			return o
		}
	}
	return p
}

func (a *App) listStates(g *Game) []map[string]any {
	out := []map[string]any{}
	s := systemByID[g.Sys]
	if s.Emu == "mame" {
		if st, err := os.Stat(filepath.Join(a.cfg.MameDir, "sta", stem(g.Path), "auto.sta")); err == nil {
			out = append(out, map[string]any{"slot": "auto", "time": st.ModTime().Unix()})
		}
		return out
	}
	for _, slot := range []string{"auto", "1", "2", "3", "4"} {
		p := a.slotRead(g, slot)
		if st, err := os.Stat(p); err == nil {
			thumb := false
			if ts, err := os.Stat(p + ".png"); err == nil { // a picture older than the save belongs to an earlier save
				thumb = ts.ModTime().After(st.ModTime().Add(-15 * time.Second))
			}
			out = append(out, map[string]any{"slot": slot, "time": st.ModTime().Unix(), "thumb": thumb})
		}
	}
	return out
}

type fstamp struct {
	mod  time.Time
	size int64
}

// scratchFiles lists RetroArch's own state files for a game (never Jollycade's slot files, never pictures).
func scratchFiles(dir, stem string) map[string]fstamp {
	m := map[string]fstamp{}
	es, _ := os.ReadDir(dir)
	for _, e := range es {
		n := e.Name()
		if e.IsDir() || !strings.HasPrefix(n, stem+".state") || strings.HasSuffix(n, ".png") {
			continue
		}
		if fi, err := e.Info(); err == nil {
			m[n] = fstamp{fi.ModTime(), fi.Size()}
		}
	}
	return m
}

// raSave asks RetroArch to save and returns the file it wrote, once that file has stopped changing.
func (a *App) raSave(g *Game) (string, error) {
	dir, st := a.stateDir(g), stem(g.Path)
	before := scratchFiles(dir, st)
	for try := 0; try < 2; try++ {
		ra("SAVE_STATE")
		deadline := time.Now().Add(2500 * time.Millisecond)
		for time.Now().Before(deadline) {
			time.Sleep(60 * time.Millisecond)
			for n, f := range scratchFiles(dir, st) {
				if old, ok := before[n]; ok && old == f {
					continue
				}
				p := filepath.Join(dir, n)
				last, same := f, 0
				for end := time.Now().Add(3 * time.Second); time.Now().Before(end) && same < 2; {
					time.Sleep(80 * time.Millisecond)
					fi, err := os.Stat(p)
					if err != nil {
						continue
					}
					cur := fstamp{fi.ModTime(), fi.Size()}
					if cur == last && cur.size > 0 {
						same++
					} else {
						last, same = cur, 0
					}
				}
				if same < 2 {
					return "", errors.New("the save file never finished writing")
				}
				return p, nil
			}
		}
	}
	return "", errors.New("the emulator did not write a save state (this system may not support them)")
}

// saveSlot / loadSlot run with the game in front.
func (a *App) saveSlot(s *Session, slot string) error {
	started := time.Now()
	scratch, err := a.raSave(s.g)
	if err != nil {
		return err
	}
	s.scratch = scratch
	dst := a.statePath(s.g, slot)
	tmp := dst + ".tmp"
	if err := copyFile(scratch, tmp); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return err
	}
	now := time.Now()
	os.Chtimes(dst, now, now)
	for end := time.Now().Add(1500 * time.Millisecond); time.Now().Before(end); time.Sleep(80 * time.Millisecond) { // its screenshot lands a moment later
		if fi, err := os.Stat(scratch + ".png"); err == nil && fi.ModTime().After(started.Add(-time.Second)) && fi.Size() > 0 {
			time.Sleep(120 * time.Millisecond)
			if copyFile(scratch+".png", dst+".png.tmp") == nil && os.Rename(dst+".png.tmp", dst+".png") == nil {
				os.Chtimes(dst+".png", now, now)
			} else {
				os.Remove(dst + ".png.tmp")
			}
			break
		}
	}
	return nil
}

func (a *App) loadSlot(s *Session, slot string) error {
	src := a.slotRead(s.g, slot)
	if !exists(src) {
		return errors.New("nothing is saved in that slot")
	}
	if s.scratch == "" { // find out which file RetroArch reads by having it write one
		p, err := a.raSave(s.g)
		if err != nil {
			return err
		}
		s.scratch = p
	}
	if src != s.scratch {
		if err := copyFile(src, s.scratch); err != nil {
			return err
		}
	}
	time.Sleep(80 * time.Millisecond)
	ra("LOAD_STATE")
	return nil
}

// ---------- sessions ----------

// session returns the running session, if any. Always read a.sess through this
// (or under seMu) so the watcher goroutines that clear it cannot race.
func (a *App) session() *Session {
	a.seMu.Lock()
	defer a.seMu.Unlock()
	return a.sess
}

type Session struct {
	g          *Game
	sys        *System
	cmd        *exec.Cmd
	started    time.Time
	menu       bool
	suspended  bool
	raBlind    bool   // RetroArch was paused without a confirmed state; resume must not insist on one
	raWindowed bool   // RetroArch was taken out of fullscreen for the menu; resume puts it back
	scratch    string // the state file RetroArch itself writes this session
	pc         bool   // a store game: no child process of ours, followed by its install folder
	pids       []int
	pidMu      sync.Mutex
	cancel     chan struct{}
	cancelOne  sync.Once
	busy       sync.Mutex
	done       chan struct{}
	logPath    string
	mameWriter io.WriteCloser
	mameMu     sync.Mutex
	menuMu     sync.Mutex
}

func (s *Session) info() map[string]any {
	return map[string]any{"id": s.g.ID, "title": s.g.Title, "sys": s.sys.Name, "emu": s.sys.Emu, "menu": s.isMenuOpen()}
}

func (s *Session) isMenuOpen() bool { s.menuMu.Lock(); defer s.menuMu.Unlock(); return s.menu }

// ownsForeground reports whether the window in front belongs to the game itself.
func (s *Session) ownsForeground() bool {
	pid := foregroundPID()
	if pid == 0 {
		return false
	}
	if s.cmd != nil && s.cmd.Process != nil && s.cmd.Process.Pid == pid {
		return true
	}
	for _, p := range s.livePIDs() {
		if p == pid {
			return true
		}
	}
	return false
}

func ra(cmd string) {
	c, err := net.Dial("udp", "127.0.0.1:55355")
	if err != nil {
		return
	}
	c.Write([]byte(cmd))
	c.Close()
}

func (a *App) launch(id, mode string) error {
	a.mu.RLock()
	g := a.byID[id]
	a.mu.RUnlock()
	if g == nil {
		return errors.New("game not found")
	}
	a.seMu.Lock()
	defer a.seMu.Unlock()
	if a.sess != nil {
		return errors.New("a game is already running")
	}
	sys := systemByID[g.Sys]
	core, err := a.emuFor(sys)
	if err != nil {
		return err
	}
	if sys.Emu == "pc" {
		return a.launchPC(g, sys)
	}
	if !exists(g.Path) {
		return errors.New("file is missing: " + g.Path)
	}
	var exe, cwd string
	var args []string
	resume := mode != "fresh"
	switch sys.Emu {
	case "retroarch":
		sd := a.stateDir(g)
		sv := a.p("saves", "battery", g.Sys)
		os.MkdirAll(sd, 0o755)
		os.MkdirAll(sv, 0o755)
		if strings.HasPrefix(mode, "slot") { // load a manual slot: make it the resume point
			if err := copyFile(a.slotRead(g, mode[4:]), a.statePath(g, "auto")); err != nil {
				return errors.New("that save state is missing")
			}
		}
		autoLoad := resume && exists(a.statePath(g, "auto"))
		ov := a.p("data", "retroarch-override.cfg")
		var b bytes.Buffer
		kv := func(k, v string) { fmt.Fprintf(&b, "%s = \"%s\"\n", k, v) }
		kv("network_cmd_enable", "true")
		kv("network_cmd_port", "55355")
		kv("savestate_auto_save", "true")
		kv("savestate_auto_load", strconv.FormatBool(autoLoad))
		kv("savestate_directory", sd)
		kv("savefile_directory", sv)
		kv("savestate_thumbnail_enable", "true")
		kv("savestate_auto_index", "false")
		kv("sort_savestates_enable", "false")
		kv("sort_savefiles_enable", "false")
		kv("savestates_in_content_dir", "false")
		kv("savefiles_in_content_dir", "false")
		kv("state_slot", "0")
		kv("notification_show_save_state", "false")
		kv("quit_press_twice", "false")
		// The cabinet Exit button also emits Escape. Jollycade owns that signal;
		// RetroArch must not quit the game before the Guide handler can pause it.
		kv("input_exit_emulator", "nul")
		// Pause explicitly through RetroArch, independently of browser focus.
		kv("pause_nonactive", "false")
		kv("config_save_on_exit", "false")
		kv("video_fullscreen", "true")
		kv("video_windowed_fullscreen", "true")
		if err := os.WriteFile(ov, b.Bytes(), 0o644); err != nil {
			return err
		}
		exe, cwd = a.raExe(), a.retroArchDir()
		args = []string{"-L", a.corePath(core), g.Path, "--appendconfig", ov, "-v"}
	case "mame":
		exe, cwd = a.mameExe(), a.cfg.MameDir
		rom := stem(g.Path)
		args = []string{rom, "-rompath", filepath.Dir(g.Path), "-skip_gameinfo"}
		args = append(args, "-window", "-nomaximize", "-screen", "auto", "-screen0", "auto")
		args = append(args, a.mameArtworkArgs(g)...)
		if resume {
			args = append(args, "-autosave", "-state", "")
		} else if !exists(filepath.Join(a.cfg.MameDir, "sta", rom, "1.sta")) {
			args = append(args, "-state", "")
		}
	case "openbor":
		exe = a.openborExe()
		cwd = filepath.Dir(exe)
		args = []string{g.Path}
	}
	var control io.WriteCloser
	if sys.Emu == "mame" {
		var script string
		control, script, err = a.prepareMAMEControl()
		if err != nil {
			return err
		}
		args = append(args, "-autoboot_script", script, "-autoboot_delay", "0")
	}
	cmd := exec.Command(exe, args...)
	cmd.Dir = cwd
	procAttr(cmd)
	logPath := a.p("data", "last-run.log")
	if lf, err := os.Create(logPath); err == nil {
		cmd.Stdout, cmd.Stderr = lf, lf
		defer lf.Close()
	}
	logf("launch: %s %q", exe, args)
	if err := cmd.Start(); err != nil {
		if control != nil {
			control.Close()
		}
		return err
	}
	s := &Session{g: g, sys: sys, cmd: cmd, started: time.Now(), done: make(chan struct{}), logPath: logPath}
	a.sess = s
	// Hand the foreground to the game once its window exists. Jollycade is not
	// the foreground process (the browser is), so Windows may otherwise open
	// the game behind the menu: the sound plays but the screen shows Jollycade.
	go func() {
		pid := cmd.Process.Pid
		for i := 0; i < 150; i++ { // up to 15 s for a slow core or a big ROM
			select {
			case <-s.done:
				return
			default:
			}
			up := false
			if sys.Emu == "mame" {
				up = fullscreenGame(pid)
			} else {
				up = processHasWindow(pid)
			}
			if up {
				a.focusSessionGame(s)
				// RetroArch replaces its window when it switches to fullscreen; check again once it settles.
				time.AfterFunc(1500*time.Millisecond, func() {
					if uiIsForeground() {
						a.focusSessionGame(s)
					}
				})
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		logf("launch: %s never showed a window", g.Title)
	}()
	if control != nil {
		s.mameWriter = control
	}
	a.setMarquee(g.ID)
	a.countPlay(id)
	a.emit("session", map[string]any{"state": "running", "session": s.info()})
	if sys.Emu == "retroarch" {
		a.watchFirewall(s)
	}
	go func() {
		err := cmd.Wait()
		s.mameMu.Lock()
		if s.mameWriter != nil {
			s.mameWriter.Close() // removes the per-session MAME control folder
			s.mameWriter = nil
		}
		s.mameMu.Unlock()
		close(s.done)
		a.seMu.Lock()
		if a.sess == s {
			a.sess = nil
		}
		a.seMu.Unlock()
		dur := time.Since(s.started)
		logf("exit: %s after %s (%v)", g.Title, dur.Round(time.Second), err)
		ev := map[string]any{"state": "ended", "id": g.ID}
		if dur < 5*time.Second {
			ev["failed"] = true
			ev["log"] = tailFile(logPath, 600)
		}
		setUITopmost(false)
		focusUI()
		a.emit("session", ev)
	}()
	return nil
}

func tailFile(p string, n int) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	if len(b) > n {
		b = b[len(b)-n:]
	}
	return string(b)
}

// onPad is called by the controller watcher: "menu" = guide button, or Back+Start held.
func (a *App) onPad(ev string) {
	a.seMu.Lock()
	s := a.sess
	a.seMu.Unlock()
	if strings.HasPrefix(ev, "nav:") {
		// Stick and buttons drive Jollycade whenever its window is in front, and
		// always while the pause menu is open: the menu is kept on top and the
		// game is paused, so the controller belongs to the menu even if another
		// program (Steam) holds the keyboard focus.
		if uiIsForeground() || (s != nil && s.isMenuOpen()) {
			a.emit("pad", map[string]any{"a": ev[4:]})
		}
		return
	}
	if ev != "menu" {
		return
	}
	defer a.reclaimFromSteam(s)
	if s == nil {
		a.seMu.Lock()
		tool := a.tool
		a.seMu.Unlock()
		if tool != nil { // Exit while RetroArch's menu is open: close it, keeping what was changed
			ra("QUIT")
			return
		}
		focusUI() // Exit button with no game running: bring Jollycade back to the front
		a.emit("pad", map[string]any{"a": "exit"})
		return
	}
	if err := a.openMenu(s); err != nil {
		logf("menu: %v", err)
		// The game may be paused or still fullscreen even though the menu could not
		// open; get it out of the way so the error and Show/Close Game are visible.
		if s.sys.Emu == "retroarch" && s.cmd != nil && s.cmd.Process != nil {
			minimizeProcessForMenu(s.cmd.Process.Pid)
		}
		focusUI()
		a.emit("sessionerror", map[string]string{"error": err.Error()})
	}
}

// Once Steam has run (a Steam game was played), Steam treats the controller's
// Guide button as its own and jumps to the front, which on a cabinet is the same
// press as Exit. Unless a Steam game is what is being played, take the front
// back for a few seconds after each Exit press. Asking Windows for the front is
// not enough: Steam takes it straight back, so its window is minimized. Turning
// off "Guide Button Focuses Steam" in Steam's controller settings stops it at
// the source, and the player is told so once.
func (a *App) reclaimFromSteam(s *Session) {
	if s != nil && s.g.Sys == "steam" {
		return
	}
	if !a.steamWatch.CompareAndSwap(false, true) {
		return // one watch at a time, however often Exit is pressed
	}
	go func() {
		defer a.steamWatch.Store(false)
		took := 0
		for end := time.Now().Add(4 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
			if s != nil && !s.isMenuOpen() { // back in the game: the game owns the front now
				return
			}
			exe := foregroundExe()
			if exe != "steam.exe" && exe != "steamwebhelper.exe" {
				continue
			}
			took++
			if took == 1 {
				logf("pad: Steam (%s) took the front after Exit; minimizing it and bringing Jollycade back", exe)
			}
			minimizeForeground()
			focusUI()
			if !uiIsForeground() {
				takeFrontFrom()
			}
		}
		if took > 0 && a.steamHinted.CompareAndSwap(false, true) {
			a.emit("sessionerror", map[string]string{"error": "Steam grabbed the Exit button. In Steam, open Settings > Controller and turn off \"Guide Button Focuses Steam\" to stop this."})
		}
	}()
}

// watchFirewall looks after Windows Defender Firewall's prompt. Windows asks once
// for every new copy of RetroArch, because RetroArch listens for Jollycade's
// commands on all network interfaces. The prompt opens behind the fullscreen
// game, and Jollycade's own focus handling would cover it again, so the screen
// looks frozen with the game still running. For the first 30 seconds of a
// session, and for as long as a prompt is open, Jollycade raises the prompt and
// takes an older RetroArch (which draws over every window) out of fullscreen.
// Once the prompt is answered, the game goes back to fullscreen and to the
// front. Either answer works: Jollycade only talks to RetroArch on this PC,
// and the firewall does not block that.
func (a *App) watchFirewall(s *Session) {
	go func() {
		open := false
		for end := time.Now().Add(30 * time.Second); open || time.Now().Before(end); time.Sleep(250 * time.Millisecond) {
			select {
			case <-s.done:
				return
			default:
			}
			h := firewallAlert()
			if h != 0 {
				if !open {
					open = true
					logf("firewall: Windows is asking whether RetroArch may use the network; bringing the prompt to the front")
					s.menuMu.Lock()
					if v, ok := raLoggedVersion(s.logPath); ok && raNeedsWindowedMenu(v) && !s.raWindowed {
						ra("FULLSCREEN_TOGGLE")
						s.raWindowed = true
					}
					s.menuMu.Unlock()
					if a.firewallHinted.CompareAndSwap(false, true) {
						a.emit("notice", map[string]any{"msg": "Windows Firewall asked about RetroArch. Jollycade only talks to RetroArch on this PC, so Cancel is fine. Windows asks once for each new copy of RetroArch."})
					}
				}
				raiseWindow(h)
				continue
			}
			if open {
				open = false
				logf("firewall: prompt answered; back to the game")
				if s.isMenuOpen() {
					focusUI()
				} else {
					a.focusSessionGame(s)
				}
			}
		}
	}()
}

func (a *App) openMenu(s *Session) error {
	s.menuMu.Lock()
	if s.menu {
		s.menuMu.Unlock()
		a.presentSessionMenu(s)
		return nil
	}
	if s.sys.Emu == "retroarch" {
		toggled, err := raSetPaused(true)
		switch {
		case err == nil:
		case toggled: // it took the toggle but never said so: it is almost certainly paused
			logf("menu: %v; opening the menu anyway", err)
			s.raBlind = true
		case errors.Is(err, errRANoReply): // no status at all: pause blind, as Jollycade did before it could ask
			logf("menu: %v; pausing without confirmation", err)
			ra("PAUSE_TOGGLE")
			s.raBlind = true
		default: // RetroArch answered that nothing is running
			s.menuMu.Unlock()
			return err
		}
		if v, ok := raLoggedVersion(s.logPath); ok && raNeedsWindowedMenu(v) && !s.raWindowed {
			// Older RetroArch (Polycade ships 1.8.5) keeps its fullscreen picture on
			// the display even when its window is minimized and Jollycade is on top,
			// so the menu is never seen. A window can be covered: leave fullscreen
			// for the menu, and go back to it on resume.
			logf("menu: RetroArch %s: leaving fullscreen while the menu is open", v)
			ra("FULLSCREEN_TOGGLE")
			s.raWindowed = true
			time.Sleep(400 * time.Millisecond) // let it rebuild its window before it is minimized
		}
	}
	if s.sys.Emu == "mame" {
		if err := s.mameCommand("emu.pause()"); err != nil {
			s.menuMu.Unlock()
			return err
		}
	}
	s.menu = true
	s.menuMu.Unlock()
	logf("menu: opening for %s (no process suspension)", s.g.Title)
	a.emit("menu", map[string]any{"open": true, "session": s.info(), "states": a.listStates(s.g)})
	a.presentSessionMenu(s)
	return nil
}

func (a *App) presentSessionMenu(s *Session) {
	s.menuMu.Lock()
	defer s.menuMu.Unlock()
	if !s.menu {
		return
	}
	if s.sys.Emu == "retroarch" && s.cmd != nil && s.cmd.Process != nil {
		logf("menu: windows before: %s", describeMenuWindows(s.cmd.Process.Pid))
		minimizeProcessForMenu(s.cmd.Process.Pid)
	}
	setUITopmost(true)
	focusUI()
	go func() { // say in the log whether the menu really reached the front, and by whom it was blocked
		if s.cmd != nil && s.cmd.Process != nil {
			pid := s.cmd.Process.Pid
			time.AfterFunc(700*time.Millisecond, func() { logf("menu: windows after 0.7s: %s", describeMenuWindows(pid)) })
		}
		for try := 0; try < 3; try++ {
			time.Sleep(300 * time.Millisecond)
			if uiIsForeground() || !s.isMenuOpen() || firewallAlert() != 0 {
				return // never take the front from Windows' firewall prompt: it would look like a frozen screen
			}
			exe := foregroundExe()
			logf("menu: Jollycade is not in front (%q, window %q, is); trying again", exe, foregroundTitle())
			focusUI()
			if exe != "" && !uiIsForeground() && !s.ownsForeground() {
				takeFrontFrom()
			}
		}
	}()
}

func (a *App) closeMenu(s *Session) error {
	logf("menu: close requested for %s", s.g.Title)
	s.menuMu.Lock()
	if s.sys.Emu == "retroarch" {
		toggled, err := raSetPaused(false)
		blind := s.raBlind
		s.raBlind = false
		switch {
		case err == nil:
		case blind || toggled || errors.Is(err, errRANoReply):
			// Never leave the player stuck in the menu over a status RetroArch cannot report.
			logf("menu: %v; returning to the game anyway", err)
			if blind && !toggled && errors.Is(err, errRANoReply) {
				ra("PAUSE_TOGGLE") // undo the blind pause
			}
		default:
			s.menuMu.Unlock()
			return err
		}
	}
	if !s.menu {
		s.menuMu.Unlock()
		a.focusSessionGame(s)
		return nil
	}
	if s.sys.Emu == "mame" {
		if err := s.mameCommand("emu.unpause()"); err != nil {
			s.menuMu.Unlock()
			return err
		}
	}
	if s.suspended {
		resumeProcess(s.cmd.Process.Pid)
		s.suspended = false
	}
	s.menu = false
	s.menuMu.Unlock()
	setUITopmost(false)
	a.emit("menu", map[string]any{"open": false})
	a.focusSessionGame(s)
	return nil
}

// Let the browser finish replacing/focusing its overlay before handing keyboard
// focus back to the emulator. Ignore a stale request if the menu reopened.
func (a *App) focusSessionGame(s *Session) {
	time.AfterFunc(200*time.Millisecond, func() {
		if s.done != nil {
			select {
			case <-s.done:
				return
			default:
			}
		}
		a.seMu.Lock()
		active := a.sess == s
		a.seMu.Unlock()
		if !active || s.isMenuOpen() {
			return
		}
		if firewallAlert() != 0 {
			return // the player has to answer Windows first; watchFirewall brings the game back after
		}
		if s.pc {
			for _, p := range s.livePIDs() {
				if focusProcess(p) {
					break
				}
			}
			return
		}
		if s.cmd != nil && s.cmd.Process != nil {
			if s.sys.Emu == "mame" {
				fullscreenGame(s.cmd.Process.Pid)
			}
			s.menuMu.Lock()
			back := s.raWindowed
			s.raWindowed = false
			s.menuMu.Unlock()
			if !back {
				focusProcess(s.cmd.Process.Pid)
				return
			}
			// Back to fullscreen. RetroArch replaces its window when it switches,
			// and the new one opens behind Jollycade: keep handing it the front
			// until it has held it for a moment.
			ra("FULLSCREEN_TOGGLE")
			pid, held := s.cmd.Process.Pid, 0
			for end := time.Now().Add(4 * time.Second); time.Now().Before(end) && held < 3; time.Sleep(150 * time.Millisecond) {
				if s.isMenuOpen() {
					return
				}
				if s.ownsForeground() {
					held++
					continue
				}
				held = 0
				focusProcess(pid)
			}
			if held < 3 {
				logf("menu: RetroArch did not take the front back after fullscreen (%q is in front)", foregroundExe())
			}
		}
	})
}

func (a *App) sessionCmd(cmd string, slot int) error {
	a.seMu.Lock()
	s := a.sess
	a.seMu.Unlock()
	if s == nil {
		return errors.New("no game is running")
	}
	switch cmd {
	case "resume":
		return a.closeMenu(s)
	case "menu":
		return a.openMenu(s)
	case "save", "load", "reset":
		if s.sys.Emu != "retroarch" {
			return errors.New("not available for this emulator")
		}
		if cmd != "reset" && (slot < 1 || slot > 4) {
			return errors.New("pick a slot from 1 to 4")
		}
		if cmd == "load" && !exists(a.slotRead(s.g, strconv.Itoa(slot))) {
			return errors.New("nothing is saved in that slot")
		}
		if err := a.closeMenu(s); err != nil {
			return err
		}
		go func() {
			s.busy.Lock()
			defer s.busy.Unlock()
			time.Sleep(450 * time.Millisecond)
			n := strconv.Itoa(slot)
			var err error
			msg := ""
			switch cmd {
			case "save":
				err, msg = a.saveSlot(s, n), "Saved to slot "+n
			case "load":
				err, msg = a.loadSlot(s, n), "Loaded slot "+n
			case "reset":
				ra("RESET")
				return
			}
			if err != nil {
				msg = "Could not " + cmd + ": " + err.Error()
				logf("%s slot %s of %s failed: %v", cmd, n, s.g.Title, err)
			} else {
				logf("%s slot %s of %s (emulator file %s)", cmd, n, s.g.Title, filepath.Base(s.scratch))
			}
			time.Sleep(250 * time.Millisecond)
			ra("SHOW_MSG " + msg)
			a.emit("state", map[string]any{"cmd": cmd, "slot": n, "ok": err == nil, "msg": msg})
		}()
	case "exit":
		go a.exitGame()
	default:
		return errors.New("unknown command")
	}
	return nil
}

// exitGame closes the running emulator cleanly (so it writes its resume state), then forcibly if it must.
func (a *App) exitGame() {
	a.seMu.Lock()
	s := a.sess
	a.seMu.Unlock()
	if s == nil {
		return
	}
	if s.pc {
		a.exitPC(s)
		return
	}
	pid := s.cmd.Process.Pid
	if s.sys.Emu == "mame" {
		s.mameCommand("emu.unpause(); manager.machine:exit()")
	}
	if s.suspended {
		resumeProcess(pid)
		s.suspended = false
	}
	wait := func(d time.Duration) bool {
		select {
		case <-s.done:
			return true
		case <-time.After(d):
			return false
		}
	}
	if s.sys.Emu == "mame" && wait(2*time.Second) {
		return
	}
	if s.sys.Emu == "retroarch" {
		ra("QUIT")
		if wait(1500 * time.Millisecond) {
			return
		}
		focusProcess(pid) // a paused RetroArch may ignore commands until it has focus again
		time.Sleep(300 * time.Millisecond)
		ra("QUIT")
		if wait(4 * time.Second) {
			return
		}
	}
	closeProcessWindow(pid)
	if wait(4 * time.Second) {
		return
	}
	logf("exit: killing pid %d", pid)
	s.cmd.Process.Kill()
}

// ---------- core installer (runs only when asked from Settings) ----------

func (a *App) installMissingCores() {
	ok, want := a.installCores()
	a.emit("cores", map[string]any{"msg": "", "done": true, "installed": ok, "wanted": want})
}

// legacyNightlyCoreURL was the default coreDownloadUrl up to 1.6.0. Nightly
// builds change daily, so no pin can cover them; configs holding it move to
// the pinned stable cores bundle.
const legacyNightlyCoreURL = "https://buildbot.libretro.com/nightly/windows/x86_64/latest/"

// corePrefs is each missing core's system preference list (first choice first).
func (a *App) corePrefs() [][]string {
	h := a.health()
	need, _ := h["missingCores"].([]string)
	out := make([][]string, 0, len(need))
	for _, first := range need {
		prefs := []string{first}
		for _, s := range systems {
			if len(s.Cores) > 0 && s.Cores[0] == first {
				prefs = s.Cores
				break
			}
		}
		out = append(out, prefs)
	}
	return out
}

func (a *App) installCores() (int, int) {
	wanted := a.corePrefs()
	if len(wanted) == 0 {
		return 0, 0
	}
	// Where cores come from: a coreDownloadUrl the owner set (one zip per core,
	// pinned in config.json), else nightly builds if chosen in Settings (not
	// verifiable), else the pinned stable bundle.
	base, unpinned := a.cfg.CoreURL, false
	if base == "" {
		if !a.nightlyCores() {
			return a.installCoresFromBundle(wanted), len(wanted)
		}
		base, unpinned = legacyNightlyCoreURL, true
	}
	okN := 0
	for i, prefs := range wanted {
		done := false
		for _, c := range prefs {
			a.emit("cores", map[string]any{"msg": fmt.Sprintf("Downloading %s (%d of %d)", c, i+1, len(wanted))})
			if err := a.installCore(base, c, unpinned); err != nil {
				logf("core %s: %v", c, err)
				continue
			}
			done = true
			break
		}
		if done {
			okN++
		}
	}
	return okN, len(wanted)
}

// installCoresFromBundle unpacks the wanted cores from the pinned RetroArch
// stable cores archive: one download with one checked hash, instead of a
// nightly zip per core that nobody can pin.
func (a *App) installCoresFromBundle(wanted [][]string) int {
	b, ok := pinned["cores"]
	if !ok {
		logf("cores: no pinned cores download in this build")
		a.status("This build has no verified core download. Copy cores into RetroArch's cores folder by hand.")
		return 0
	}
	arc := a.p("data", "dl", "RetroArch_cores-"+b.Version+".7z")
	err := a.fetchPinned(b.URL, arc, func(d, t int64) {
		a.emit("cores", map[string]any{"msg": fmt.Sprintf("Downloading RetroArch %s cores (%d of %d MB)", b.Version, d>>20, t>>20)})
	})
	if err != nil {
		logf("cores: %v", err)
		a.status("Core download failed: " + err.Error())
		return 0
	}
	tmp := a.p("data", "dl", "cores-"+b.Version)
	os.RemoveAll(tmp)
	defer os.RemoveAll(tmp)
	var names []string
	for _, prefs := range wanted {
		for _, c := range prefs {
			names = append(names, path.Join(b.Inner, c+"_libretro.dll"))
		}
	}
	a.status("Unpacking cores…")
	if err := a.extractFiles(arc, tmp, names); err != nil {
		logf("cores: %v", err) // some names may be absent from the bundle; use whatever was unpacked
	}
	okN := 0
	for _, prefs := range wanted {
		for _, c := range prefs {
			src := filepath.Join(tmp, filepath.FromSlash(b.Inner), c+"_libretro.dll")
			if !exists(src) {
				continue
			}
			dst := a.corePath(c)
			os.MkdirAll(filepath.Dir(dst), 0o755)
			if err := copyFile(src, dst+".part"); err != nil {
				logf("core %s: %v", c, err)
				os.Remove(dst + ".part")
				continue
			}
			if err := os.Rename(dst+".part", dst); err != nil {
				logf("core %s: %v", c, err)
				continue
			}
			logf("core %s installed from RetroArch %s cores", c, b.Version)
			okN++
			break
		}
	}
	return okN
}

func (a *App) installCore(base, core string, unpinned bool) error {
	url := base + core + "_libretro.dll.zip"
	arc := a.p("data", "dl", core+"_libretro.dll.zip")
	fetch := a.downloadFile
	if unpinned {
		fetch = a.downloadUnpinned
	}
	if err := fetch(url, arc, nil); err != nil {
		return err
	}
	zr, err := zip.OpenReader(arc)
	if err != nil {
		return err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if strings.EqualFold(filepath.Base(f.Name), core+"_libretro.dll") {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			defer rc.Close()
			dst := a.corePath(core)
			os.MkdirAll(filepath.Dir(dst), 0o755)
			out, err := os.Create(dst + ".part")
			if err != nil {
				return err
			}
			_, err = io.Copy(out, rc)
			out.Close()
			if err != nil {
				return err
			}
			logf("core %s installed from %s", core, url)
			return os.Rename(dst+".part", dst)
		}
	}
	return errors.New("core dll not found in archive")
}
