package main

import (
	"crypto/rand"
	"embed"
	"encoding/gob"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

//go:embed ui
var uiFS embed.FS

const version = "1.6.0-local.9"

// Populated by the build script from the included source-file manifest.
var buildSourceSHA = "development"

type Config struct {
	DownloadSHA256 map[string]string `json:"downloadSHA256,omitempty"`
	RomRoots       []string          `json:"romRoots"`
	RetroArchDir   string            `json:"retroarchDir"`
	MameDir        string            `json:"mameDir"`
	OpenBORExe     string            `json:"openborExe"`
	ImportFrom     string            `json:"importEmulatorsFrom"`
	PolycadeAPI    string            `json:"polycadeApi,omitempty"`
	Fullscreen     bool              `json:"fullscreen"`
	CoreURL        string            `json:"coreDownloadUrl,omitempty"` // empty: cores come from the pinned "cores" bundle
	NightlyCores   bool              `json:"nightlyCores,omitempty"`    // owner's choice: nightly cores, which cannot be verified
	RetroArchURL   string            `json:"retroarchDownloadUrl"`
	FolderMap      map[string]string `json:"folderSystems"` // full folder path (lower case) -> system id
	NoPC           bool              `json:"skipPcStores"`  // true: do not list Steam, Xbox and GOG games
}

type PlayStat struct {
	N    int   `json:"n"`
	Last int64 `json:"last"`
}

type State struct {
	Fav      map[string]bool      `json:"fav"`
	Plays    map[string]*PlayStat `json:"plays"`
	AllVers  bool                 `json:"allVersions"`
	LastView string               `json:"lastView"`
	Setup    bool                 `json:"setupDone"`
	Art      bool                 `json:"downloadArt"`
	Mute     bool                 `json:"muteSounds"`
	SysSort  string               `json:"systemSort"`   // "" or "name" = A to Z, "games" = most games first
	Saver    int                  `json:"saverMinutes"` // 0 = default, -1 = off
	// which screensaver: "" = automatic, "polycade" = one from Polycade's gallery (SaverID),
	// "current" = what Polycade itself has now, "folder" = the user's own files, "games" = game previews
	SaverMode  string `json:"saverMode,omitempty"`
	SaverID    int    `json:"saverId,omitempty"`
	SaverTitle string `json:"saverTitle,omitempty"`
}

type App struct {
	dir   string
	cfg   Config
	mu    sync.RWMutex
	games []*Game
	byID  map[string]*Game
	unk   []string
	st    State
	stMu  sync.Mutex

	scanning bool
	scanMsg  string

	subsMu sync.Mutex
	subs   map[chan string]bool

	sess      *Session
	tool      *exec.Cmd // RetroArch opened on its own menu from Settings
	seMu      sync.Mutex
	pcMu      sync.Mutex
	marqueeMu sync.RWMutex
	marqueeID string
	cfgMu     sync.Mutex
	setupMu   sync.Mutex
	setupMsg  string
	importing string // the emulator being copied from Polycade right now ("RetroArch", "MAME"), under setupMu
	jobsMu    sync.Mutex
	jobs      map[string]bool

	steamWatch     atomic.Bool // a reclaimFromSteam watch is running
	steamHinted    atomic.Bool // the "turn off Guide Button Focuses Steam" tip was shown
	firewallHinted atomic.Bool // the "Windows Firewall asked about RetroArch" note was shown

	// Scan cache, for folders whose contents did not change since the last
	// scan. Only touched by one scan at a time (see scanning).
	scanStamps map[string]int64
	scanGames  []*Game
}

var app *App
var logFile *os.File
var logMu sync.Mutex
var logBytes int64

// uiQuitRequested is set when something (the Quit button, install/uninstall)
// deliberately ends the UI, so the restart watchdog does not bring it back.
var uiQuitRequested atomic.Bool

const maxLogBytes = 1 << 20

// openLog rotates the log once it has grown past maxLogBytes and opens it for
// appending. Caller holds logMu (or is starting up).
func openLog(path string) {
	if logFile != nil {
		logFile.Close()
		logFile = nil
	}
	if st, err := os.Stat(path); err == nil && st.Size() > maxLogBytes {
		os.Rename(path, path+".old") // replaces the previous .old on Windows too
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	logFile = f
	logBytes = 0
	if st, err := f.Stat(); err == nil {
		logBytes = st.Size()
	}
}

func logf(format string, a ...any) {
	logMu.Lock()
	defer logMu.Unlock()
	line := time.Now().Format("2006-01-02 15:04:05 ") + fmt.Sprintf(format, a...) + "\n"
	if logFile != nil {
		n, _ := logFile.WriteString(line)
		logBytes += int64(n)
		if logBytes > maxLogBytes && logPath != "" { // keep a long-running cabinet's log bounded
			openLog(logPath)
		}
	} else {
		os.Stderr.WriteString(line)
	}
}

var logPath string

func main() {
	dev := flag.Bool("dev", false, "serve the UI on a fixed port without a window")
	dirFlag := flag.String("dir", "", "data directory (default: folder of the executable)")
	flag.Parse()

	exe, _ := os.Executable()
	dir := filepath.Dir(exe)
	if *dirFlag != "" {
		dir = *dirFlag
	}
	if err := os.MkdirAll(filepath.Join(dir, "data"), 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "cannot create the data folder in %s: %v\n", dir, err)
		os.Exit(1)
	}
	logPath = filepath.Join(dir, "data", "arcade.log")
	openLog(logPath)
	logf("---- arcade %s starting in %s", version, dir)

	logf("source manifest SHA-256: %s", buildSourceSHA)

	app = &App{dir: dir, byID: map[string]*Game{}, subs: map[chan string]bool{}}
	app.loadConfig()
	app.loadState()
	app.loadCache()
	if !app.st.Setup && len(app.games) > 0 { // an install from before the setup screens existed
		app.st.Setup = true
		app.saveState()
	}

	token := "dev"
	addr := "127.0.0.1:8777"
	if !*dev {
		b := make([]byte, 12)
		if _, err := rand.Read(b); err != nil {
			logf("cannot generate local API token: %v", err)
			os.Exit(1)
		}
		token = hex.EncodeToString(b)
		addr = "127.0.0.1:0"
	}
	inst := filepath.Join(dir, "data", "instance.txt")
	if old, err := os.ReadFile(inst); err == nil && !*dev { // ask an already-running copy to step aside
		cl := http.Client{Timeout: 2 * time.Second}
		req, _ := http.NewRequest("POST", strings.TrimSpace(string(old))+"api/quit", nil)
		if req != nil {
			req.Header.Set("X-Jollycade-Request", "1")
		}
		if req != nil {
			if resp, err := cl.Do(req); err == nil {
				resp.Body.Close()
				time.Sleep(1500 * time.Millisecond)
			}
		}
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		logf("listen: %v", err)
		os.Exit(1)
	}
	mux := http.NewServeMux()
	app.routes(mux, "/"+token)
	srv := &http.Server{Handler: loopbackOnly(mux), ReadHeaderTimeout: 10 * time.Second} // no WriteTimeout: /api/events streams
	go srv.Serve(ln)
	url := fmt.Sprintf("http://%s/%s/", ln.Addr().String(), token)
	logf("ui at %s", url)
	os.WriteFile(inst, []byte(url), 0o644)

	if n, src := app.tune(); true {
		logf("menu tones: %s (%d notes), sounds on: %v", src, len(n), !app.st.Mute)
	}
	if f, src := app.saverFiles(); true {
		logf("screensaver: %s (%d files), after %d min", src, len(f), app.saverMinutes())
	}
	go func() {
		app.setupEmulators()
		app.upgradeImportedRetroArch()
	}()
	go func() {
		app.refreshPC() // store games show up at once; the ROM folders take a few seconds longer
		app.rescan()
	}()
	go padWatcher(app.onPad)
	if app.st.Setup {
		go ensureShortcut()
	}

	if *dev {
		fmt.Println(url)
		select {}
	}
	// Keep the cabinet usable if the UI dies (a browser crash). Closing the
	// window on purpose (Alt+F4, Quit, install/uninstall) ends Jollycade; only
	// a crash restarts it, and only a couple of times.
	const maxUIRestarts = 2
	for attempt := 0; ; attempt++ {
		crashed := runUI(url, filepath.Join(dir, "data", "webview"), app.cfg.Fullscreen)
		if !crashed || uiQuitRequested.Load() || attempt >= maxUIRestarts {
			break
		}
		logf("ui: window closed unexpectedly, restarting (%d of %d)", attempt+1, maxUIRestarts)
		time.Sleep(time.Second)
	}
	if s := app.session(); s != nil && !s.pc { // an emulator is closed with Jollycade; a store game is left running
		app.exitGame()
	}
	logf("bye")
}

// ---------- config / state / cache ----------

func (a *App) p(parts ...string) string { return filepath.Join(append([]string{a.dir}, parts...)...) }

func (a *App) loadConfig() {
	a.cfg = Config{
		RomRoots:     defaultRoots(),
		RetroArchDir: a.p("emulators", "retroarch"),
		MameDir:      a.p("emulators", "mame"),
		OpenBORExe:   a.p("emulators", "openbor", "OpenBOR.exe"),
		ImportFrom:   defaultImportFrom(),
		Fullscreen:   true,
		RetroArchURL: pinned["retroarch"].URL,
	}
	path := a.p("config.json")
	if b, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(b, &a.cfg); err != nil {
			logf("config.json is invalid (%v), using defaults", err)
			// Keep the unreadable file: it may hold the user's ROM roots and
			// emulator paths, and saveConfig below would otherwise overwrite it.
			bad := path + ".bad-" + time.Now().Format("20060102-150405")
			if os.Rename(path, bad) == nil {
				logf("the unreadable config was kept as %s", bad)
			}
		}
	}
	if a.cfg.CoreURL == legacyNightlyCoreURL { // the old default: unpinnable, replaced by the pinned cores bundle
		a.cfg.CoreURL = ""
	}
	a.saveConfig() // also adds settings introduced by newer versions
}

// Config values that the settings screens and emulator updates change while
// the scanner, launcher and UI read them go through these accessors (cfgMu).
// Mutable field -> accessor:
//
//	RomRoots     -> romRoots / setRomRoots
//	FolderMap    -> folderSystem / setFolderSystem
//	RetroArchDir -> retroArchDir / setRetroArchDir
//	OpenBORExe   -> openborExe / setOpenborExe
//	NightlyCores -> nightlyCores / setNightlyCores
func (a *App) romRoots() []string {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	return append([]string{}, a.cfg.RomRoots...)
}

func (a *App) setRomRoots(roots []string) {
	a.cfgMu.Lock()
	a.cfg.RomRoots = roots
	a.saveConfigLocked()
	a.cfgMu.Unlock()
}

func (a *App) folderSystem(dir string) string {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	return a.cfg.FolderMap[strings.ToLower(dir)]
}

func (a *App) setFolderSystem(dir, sys string) {
	a.cfgMu.Lock()
	if a.cfg.FolderMap == nil {
		a.cfg.FolderMap = map[string]string{}
	}
	a.cfg.FolderMap[strings.ToLower(dir)] = sys
	a.saveConfigLocked()
	a.cfgMu.Unlock()
}

func (a *App) retroArchDir() string {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	return a.cfg.RetroArchDir
}

func (a *App) setRetroArchDir(dir string) {
	a.cfgMu.Lock()
	a.cfg.RetroArchDir = dir
	a.saveConfigLocked()
	a.cfgMu.Unlock()
}

func (a *App) openborExe() string {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	return a.cfg.OpenBORExe
}

func (a *App) setOpenborExe(exe string) {
	a.cfgMu.Lock()
	a.cfg.OpenBORExe = exe
	a.saveConfigLocked()
	a.cfgMu.Unlock()
}

func (a *App) nightlyCores() bool {
	a.cfgMu.Lock()
	defer a.cfgMu.Unlock()
	return a.cfg.NightlyCores
}

func (a *App) setNightlyCores(on bool) {
	a.cfgMu.Lock()
	a.cfg.NightlyCores = on
	a.saveConfigLocked()
	a.cfgMu.Unlock()
}

func (a *App) loadState() {
	p := a.p("data", "state.json")
	if b, err := os.ReadFile(p); err == nil {
		if err := json.Unmarshal(b, &a.st); err != nil {
			logf("state.json is invalid (%v), starting with empty state", err)
			if os.Rename(p, p+".bad-"+time.Now().Format("20060102-150405")) == nil {
				logf("the unreadable state was kept for recovery")
			}
		}
	}
	if a.st.Fav == nil {
		a.st.Fav = map[string]bool{}
	}
	if a.st.Plays == nil {
		a.st.Plays = map[string]*PlayStat{}
	}
}

// writeFileSync writes b to path atomically and flushes it to disk first. A
// cabinet can lose power at any moment, and a half-written state.json loses
// every favourite and play count.
func writeFileSync(path string, b []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, perm)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// saveState writes the small user-state file atomically. Caller holds stMu.
func (a *App) saveState() {
	b, err := json.Marshal(a.st)
	if err != nil {
		logf("state: cannot encode: %v", err)
		return
	}
	if err := writeFileSync(a.p("data", "state.json"), b, 0o644); err != nil {
		logf("state: cannot save: %v", err)
	}
}

type cacheFile struct {
	Version int
	Stamps  map[string]int64 // system folder|system id -> dirStamp at the last scan
	Games   []*Game
	Extra   []gameExtra
	Unknown []string
}

// scanCacheVersion guards against reusing a cache written by different scan
// logic. Bump it whenever scanSystem's output changes.
const scanCacheVersion = 2

type gameExtra struct {
	Sort, Key, Image, Marquee, Video string
	Score                            int
	PrimSys, PrimAll                 bool
}

func (a *App) loadCache() {
	f, err := os.Open(a.p("data", "library.gob"))
	if err != nil {
		return
	}
	defer f.Close()
	var c cacheFile
	if gob.NewDecoder(f).Decode(&c) != nil || c.Version != scanCacheVersion || len(c.Extra) != len(c.Games) {
		return
	}
	for i, g := range c.Games {
		e := c.Extra[i]
		g.Sort, g.Key, g.Image, g.Marquee, g.Video, g.Score, g.PrimSys, g.PrimAll = e.Sort, e.Key, e.Image, e.Marquee, e.Video, e.Score, e.PrimSys, e.PrimAll
	}
	a.scanStamps, a.scanGames = c.Stamps, c.Games
	if a.scanStamps == nil {
		a.scanStamps = map[string]int64{}
	}
	a.setGames(c.Games, c.Unknown)
	logf("cache: %d games", len(c.Games))
}

func (a *App) saveCache() {
	a.mu.RLock()
	c := cacheFile{Version: scanCacheVersion, Stamps: a.scanStamps, Unknown: a.unk}
	for _, g := range a.games {
		if isPC(g) { // store games are read fresh at every start
			continue
		}
		c.Games = append(c.Games, g)
		c.Extra = append(c.Extra, gameExtra{g.Sort, g.Key, g.Image, g.Marquee, g.Video, g.Score, g.PrimSys, g.PrimAll})
	}
	a.mu.RUnlock()
	tmp := a.p("data", "library.gob.tmp")
	f, err := os.Create(tmp)
	if err != nil {
		return
	}
	err = gob.NewEncoder(f).Encode(&c)
	if err == nil {
		err = f.Sync() // the cache is rebuilt if lost, but not if half-written
	}
	f.Close()
	if err == nil {
		os.Rename(tmp, a.p("data", "library.gob"))
	}
}

func (a *App) setGames(games []*Game, unk []string) {
	m := make(map[string]*Game, len(games))
	for _, g := range games {
		m[g.ID] = g
	}
	a.mu.Lock()
	a.games, a.byID, a.unk = games, m, unk
	a.mu.Unlock()
}

func (a *App) rescan() {
	a.mu.Lock()
	if a.scanning {
		a.mu.Unlock()
		return
	}
	a.scanning = true
	a.mu.Unlock()
	t0 := time.Now()
	games, unk := a.scanRoots(a.romRoots(), func(sys string, done, total int) {
		a.mu.Lock()
		a.scanMsg = fmt.Sprintf("Scanning %s (%d of %d)", sys, done+1, total)
		a.mu.Unlock()
		a.emit("scan", map[string]any{"msg": a.scanMsg})
	})
	a.scanGames = games // so a later rescan can reuse unchanged folders
	a.pcMu.Lock()
	a.setGames(a.withPC(games), unk)
	a.pcMu.Unlock()
	a.mu.Lock()
	a.scanning, a.scanMsg = false, ""
	a.mu.Unlock()
	logf("scan: %d games in %s (%d unknown folders)", len(games), time.Since(t0).Round(time.Millisecond), len(unk))
	a.saveCache()
	a.emit("library", map[string]any{"count": len(games)})
}

// ---------- events ----------

// emit sends an event to every open /api/events stream. A stream whose buffer
// is full has fallen behind; rather than silently lose this event, it is closed,
// and the page reconnects and reloads what it shows.
func (a *App) emit(typ string, data any) {
	b, _ := json.Marshal(map[string]any{"type": typ, "data": data})
	a.subsMu.Lock()
	for ch := range a.subs {
		select {
		case ch <- string(b):
		default:
			logf("events: a listener fell behind; closing it so it reconnects")
			delete(a.subs, ch)
			close(ch)
		}
	}
	a.subsMu.Unlock()
}

// ---------- http ----------

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func (a *App) routes(mux *http.ServeMux, pre string) {
	sub, _ := fs.Sub(uiFS, "ui")
	mux.Handle(pre+"/", http.StripPrefix(pre+"/", http.FileServer(http.FS(sub))))
	h := func(path string, f http.HandlerFunc) { mux.HandleFunc(pre+path, protectAPI(path, f)) }

	a.setupRoutes(h)
	a.extraRoutes(h)
	a.cabinetRoutes(h)
	a.marqueeRoutes(h)
	h("/sysimg", a.hSysImg)
	h("/api/boot", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, a.boot()) })
	h("/api/games", a.hGames)
	h("/api/game", a.hGame)
	h("/api/health", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, a.health()) })
	h("/img", a.hImg)
	h("/api/events", a.hEvents)
	h("/api/fav", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		on := r.URL.Query().Get("on") == "1"
		a.stMu.Lock()
		if on {
			a.st.Fav[id] = true
		} else {
			delete(a.st.Fav, id)
		}
		a.saveState()
		a.stMu.Unlock()
		writeJSON(w, map[string]any{"ok": true})
	})
	h("/api/pref", func(w http.ResponseWriter, r *http.Request) {
		a.stMu.Lock()
		if v := r.URL.Query().Get("allVersions"); v != "" {
			a.st.AllVers = v == "1"
		}
		if v := r.URL.Query().Get("art"); v != "" {
			a.st.Art = v == "1"
		}
		if v := r.URL.Query().Get("sysSort"); v == "name" || v == "games" {
			a.st.SysSort = v
		}
		if v := r.URL.Query().Get("sounds"); v != "" {
			a.st.Mute = v != "1"
		}
		if v := r.URL.Query().Get("saver"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= 120 {
				a.st.Saver = n
				if n == 0 {
					a.st.Saver = -1
				}
			}
		}
		a.saveState()
		a.stMu.Unlock()
		writeJSON(w, map[string]any{"ok": true})
	})
	h("/api/launch", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		err := a.launch(q.Get("id"), q.Get("mode"))
		res := map[string]any{"ok": err == nil}
		if err != nil {
			res["error"] = err.Error()
			logf("launch %s: %v", q.Get("id"), err)
		}
		writeJSON(w, res)
	})
	h("/api/session", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		logf("session request: cmd=%q slot=%q", q.Get("cmd"), q.Get("slot"))
		slot, _ := strconv.Atoi(q.Get("slot"))
		err := a.sessionCmd(q.Get("cmd"), slot)
		res := map[string]any{"ok": err == nil}
		if err != nil {
			res["error"] = err.Error()
		}
		writeJSON(w, res)
	})
	h("/api/rescan", func(w http.ResponseWriter, r *http.Request) { go a.rescan(); writeJSON(w, map[string]any{"ok": true}) })
	h("/api/update", func(w http.ResponseWriter, r *http.Request) {
		if !a.startExclusive("update", a.updateEverything) {
			writeJSON(w, map[string]any{"ok": false, "error": "an update is already running"})
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	})
	h("/api/cores/install", func(w http.ResponseWriter, r *http.Request) {
		if !a.startExclusive("cores", a.installMissingCores) {
			writeJSON(w, map[string]any{"ok": false, "error": "a core install is already running"})
			return
		}
		writeJSON(w, map[string]any{"ok": true})
	})
	h("/api/corechannel", func(w http.ResponseWriter, r *http.Request) {
		a.setNightlyCores(r.URL.Query().Get("nightly") == "1")
		writeJSON(w, map[string]any{"ok": true, "nightly": a.nightlyCores()})
	})
	h("/api/autostart", func(w http.ResponseWriter, r *http.Request) {
		err := setAutostart(r.URL.Query().Get("on") == "1")
		writeJSON(w, map[string]any{"ok": err == nil, "on": autostartOn()})
	})
	h("/api/quit", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"ok": true})
		uiQuitRequested.Store(true)
		go func() { time.Sleep(150 * time.Millisecond); quitUI() }()
	})
}

func (a *App) setSetupMsg(m string)  { a.setupMu.Lock(); a.setupMsg = m; a.setupMu.Unlock() }
func (a *App) getSetupMsg() string   { a.setupMu.Lock(); defer a.setupMu.Unlock(); return a.setupMsg }
func (a *App) setImporting(n string) { a.setupMu.Lock(); a.importing = n; a.setupMu.Unlock() }
func (a *App) isImporting(n string) bool {
	a.setupMu.Lock()
	defer a.setupMu.Unlock()
	return a.importing == n
}

// startExclusive runs fn in the background unless a job with the same name is
// already running. Two updates at once would download into the same files and
// save config.json from two goroutines.
func (a *App) startExclusive(name string, fn func()) bool {
	a.jobsMu.Lock()
	defer a.jobsMu.Unlock()
	if a.jobs == nil {
		a.jobs = map[string]bool{}
	}
	if a.jobs[name] {
		return false
	}
	a.jobs[name] = true
	go func() {
		defer func() {
			a.jobsMu.Lock()
			delete(a.jobs, name)
			a.jobsMu.Unlock()
		}()
		fn()
	}()
	return true
}

func (a *App) boot() map[string]any {
	a.mu.RLock()
	defer a.mu.RUnlock()
	counts := map[string][2]int{}
	total, uniq, roms := 0, 0, 0
	for _, g := range a.games {
		if g.Hidden {
			continue
		}
		if !isPC(g) {
			roms++
		}
		c := counts[g.Sys]
		c[0]++
		if g.PrimSys {
			c[1]++
		}
		counts[g.Sys] = c
		total++
		if g.PrimAll {
			uniq++
		}
	}
	sys := []map[string]any{}
	for _, s := range systems {
		if c, ok := counts[s.ID]; ok {
			sys = append(sys, map[string]any{"id": s.ID, "name": s.Name, "files": c[0], "games": c[1], "kind": sysKind(&s), "img": a.sysImage(s.ID) != ""})
		}
	}
	a.stMu.Lock()
	st := map[string]any{"allVersions": a.st.AllVers, "favs": len(a.st.Fav), "art": a.st.Art, "setup": !a.st.Setup, "sounds": !a.st.Mute, "saver": a.saverMinutesLocked(), "sysSort": a.st.SysSort}
	var all [][2]string
	for _, s := range systems {
		if s.Emu != "pc" {
			all = append(all, [2]string{s.ID, s.Name})
		}
	}
	a.stMu.Unlock()
	a.seMu.Lock()
	var sess any
	if a.sess != nil {
		sess = a.sess.info()
	}
	a.seMu.Unlock()
	return map[string]any{"version": version, "systems": sys, "total": total, "roms": roms, "unique": uniq, "state": st, "scanning": a.scanning, "scanMsg": a.scanMsg, "setupMsg": a.getSetupMsg(), "session": sess, "autostart": autostartOn(), "romRoots": a.romRoots(), "allSystems": all, "canInstall": a.canInstall(), "installDir": installDir, "dir": a.dir, "raVersion": pinned["retroarch"].Version}
}

// hGames returns a compact list: rows of [id, title, tags, sys, hasImage].
func (a *App) hGames(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	sys, view, all := q.Get("sys"), q.Get("view"), q.Get("all") == "1"
	terms := strings.Fields(strings.ToLower(q.Get("q")))
	a.stMu.Lock()
	fav := make(map[string]bool, len(a.st.Fav))
	for k := range a.st.Fav {
		fav[k] = true
	}
	plays := make(map[string]int64, len(a.st.Plays))
	for k, v := range a.st.Plays {
		plays[k] = v.Last
	}
	a.stMu.Unlock()

	a.mu.RLock()
	var list []*Game
	for _, g := range a.games {
		if sys != "" && g.Sys != sys {
			continue
		}
		switch view {
		case "fav":
			if !fav[g.ID] {
				continue
			}
		case "recent":
			if plays[g.ID] == 0 {
				continue
			}
		default:
			if g.Hidden && !all {
				continue
			}
			if !all {
				if sys != "" && !g.PrimSys {
					continue
				}
				if sys == "" && !g.PrimAll {
					continue
				}
			}
		}
		if len(terms) > 0 {
			t := strings.ToLower(g.Title + " " + g.Tags)
			ok := true
			for _, x := range terms {
				if !strings.Contains(t, x) {
					ok = false
					break
				}
			}
			if !ok {
				continue
			}
		}
		list = append(list, g)
	}
	a.mu.RUnlock()
	if view == "recent" {
		sort.SliceStable(list, func(i, j int) bool { return plays[list[i].ID] > plays[list[j].ID] })
		if len(list) > 60 {
			list = list[:60]
		}
	}
	rows := make([][5]any, len(list))
	for i, g := range list {
		img := 0
		if g.Image != "" {
			img = 1
		} else if a.artWanted(g) {
			img = 2
		}
		rows[i] = [5]any{g.ID, g.Title, g.Tags, g.Sys, img}
	}
	writeJSON(w, map[string]any{"rows": rows})
}

func (a *App) hGame(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	a.mu.RLock()
	g := a.byID[id]
	var vers []map[string]any
	if g != nil {
		fam := systemByID[g.Sys].Family
		for _, o := range a.games {
			if o.Key == g.Key && systemByID[o.Sys].Family == fam && o.ID != g.ID {
				vers = append(vers, map[string]any{"id": o.ID, "title": o.Title, "tags": o.Tags, "sys": systemByID[o.Sys].Name})
			}
		}
	}
	a.mu.RUnlock()
	if g == nil {
		http.NotFound(w, r)
		return
	}
	s := systemByID[g.Sys]
	a.stMu.Lock()
	fav := a.st.Fav[id]
	var plays *PlayStat
	if p := a.st.Plays[id]; p != nil {
		copied := *p // do not hand the live pointer to the JSON encoder
		plays = &copied
	}
	a.stMu.Unlock()
	core, emuErr := a.emuFor(s)
	var copying errCopying
	res := map[string]any{"game": g, "sysName": s.Name, "emu": s.Emu, "core": core, "fav": fav, "plays": plays, "versions": vers,
		"hasImage": g.Image != "" || a.artWanted(g), "hasMarquee": g.Marquee != "", "hasVideo": g.Video != "", "states": a.listStates(g), "canStates": s.Emu == "retroarch"}
	if errors.As(emuErr, &copying) {
		res["problem"], res["copying"] = emuErr.Error(), true
	} else if emuErr != nil {
		res["problem"] = emuErr.Error()
	} else if miss := a.missingBIOS(s); len(miss) > 0 {
		res["problem"] = "Missing BIOS: " + strings.Join(miss, ", ")
	}
	writeJSON(w, res)
}

func (a *App) hImg(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	a.mu.RLock()
	g := a.byID[q.Get("id")]
	a.mu.RUnlock()
	if g == nil {
		http.NotFound(w, r)
		return
	}
	p := g.Image
	switch q.Get("k") {
	case "marquee":
		p = g.Marquee
	case "video":
		p = g.Video
	case "state":
		// The slot name becomes part of a file path. Only the slots Jollycade
		// itself writes are valid; anything else could walk out of saves/.
		switch q.Get("slot") {
		case "", "auto", "0", "1", "2", "3", "4":
		default:
			http.NotFound(w, r)
			return
		}
		p = a.slotRead(g, q.Get("slot")) + ".png"
	}
	if p == "" && q.Get("k") == "" && a.artWanted(g) {
		p = a.fetchArt(g)
	}
	if p == "" {
		http.NotFound(w, r)
		return
	}
	if q.Get("k") != "state" {
		if thumb := a.artThumb(p); thumb != "" { // big box art is scaled down once and cached
			p = thumb
		}
	}
	if q.Get("k") != "state" {
		w.Header().Set("Cache-Control", "max-age=86400")
	}
	http.ServeFile(w, r, p)
}

func (a *App) hEvents(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	ch := make(chan string, 64)
	a.subsMu.Lock()
	a.subs[ch] = true
	a.subsMu.Unlock()
	defer func() { a.subsMu.Lock(); delete(a.subs, ch); a.subsMu.Unlock() }()
	fmt.Fprint(w, ": hi\n\n")
	fl.Flush()
	tick := time.NewTicker(20 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case m, ok := <-ch:
			if !ok { // emit dropped this listener
				return
			}
			fmt.Fprintf(w, "data: %s\n\n", m)
			fl.Flush()
		case <-tick.C:
			fmt.Fprint(w, ": ping\n\n")
			fl.Flush()
		}
	}
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	os.MkdirAll(filepath.Dir(dst), 0o755)
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if e := out.Close(); err == nil {
		err = e
	}
	return err
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

func defaultRoots() []string {
	if exists(`C:\ROMs`) {
		return []string{`C:\ROMs`}
	}
	return []string{}
}
