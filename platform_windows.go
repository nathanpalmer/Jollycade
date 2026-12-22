//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
	webview2 "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func init() { runtime.LockOSThread() }

const isWindows = true

func startDetached(exe string) {
	cmd := exec.Command(exe)
	cmd.Dir = filepath.Dir(exe)
	cmd.Start()
}

func removeShortcut() {
	os.Remove(filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs`, "Jollycade Local Trial.lnk"))
}

var (
	user32                    = windows.NewLazySystemDLL("user32.dll")
	ntdll                     = windows.NewLazySystemDLL("ntdll.dll")
	pSetForegroundWindow      = user32.NewProc("SetForegroundWindow")
	pGetForegroundWindow      = user32.NewProc("GetForegroundWindow")
	pShowWindowAsync          = user32.NewProc("ShowWindowAsync")
	pIsIconic                 = user32.NewProc("IsIconic")
	pIsWindowVisible          = user32.NewProc("IsWindowVisible")
	pEnumWindows              = user32.NewProc("EnumWindows")
	pGetWindowThreadProcessId = user32.NewProc("GetWindowThreadProcessId")
	pKeybdEvent               = user32.NewProc("keybd_event")
	pPostMessage              = user32.NewProc("PostMessageW")
	pSetWindowLongPtr         = user32.NewProc("SetWindowLongPtrW")
	pSetWindowPos             = user32.NewProc("SetWindowPos")
	pMonitorFromWindow        = user32.NewProc("MonitorFromWindow")
	pGetMonitorInfo           = user32.NewProc("GetMonitorInfoW")
	pGetWindow                = user32.NewProc("GetWindow")
	pSetFocus                 = user32.NewProc("SetFocus")
	pAttachThreadInput        = user32.NewProc("AttachThreadInput")
	pGetWindowLongPtr         = user32.NewProc("GetWindowLongPtrW")
	pGetWindowRect            = user32.NewProc("GetWindowRect")
	pBringWindowToTop         = user32.NewProc("BringWindowToTop")
	pNtResumeProcess          = ntdll.NewProc("NtResumeProcess")
	uiHWND                    uintptr
	uiView                    webview2.WebView
)

const (
	gwlStyle    = ^uintptr(15) // -16
	wsPopup     = 0x80000000
	wsVisible   = 0x10000000
	swRestore   = 9
	swShow      = 5
	wmClose     = 0x0010
	swpFrame    = 0x0020
	swpShow     = 0x0040
	swpNoZOrder = 0x0004
)

type rect struct{ L, T, R, B int32 }
type monitorInfo struct {
	Size    uint32
	Monitor rect
	Work    rect
	Flags   uint32
}

func defaultImportFrom() string {
	return filepath.Join(os.Getenv("APPDATA"), "polycade", "emulators")
}

func procAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW: no console flash
}

// runUI shows the UI until its window closes. It returns true only when the
// window went away because something failed, so the caller may restart it;
// closing the window (Alt+F4) or Quit ends Jollycade.
func runUI(url, dataPath string, fullscreen bool) (crashed bool) {
	if handled, crashed := runBrowserUI(url, dataPath, fullscreen); handled {
		return crashed
	}
	os.Setenv("WEBVIEW2_ADDITIONAL_BROWSER_ARGUMENTS", "--autoplay-policy=no-user-gesture-required") // lets the menu tones play when only the control panel is used
	w := webview2.NewWithOptions(webview2.WebViewOptions{
		Debug:         false,
		AutoFocus:     true,
		DataPath:      dataPath,
		WindowOptions: webview2.WindowOptions{Title: "Jollycade", Width: 1280, Height: 720, Center: true},
	})
	if w == nil {
		logf("could not create the WebView2 window (is the WebView2 runtime installed?)")
		return false
	}
	defer w.Destroy()
	uiView = w
	uiHWND = uintptr(w.Window())
	if fullscreen {
		mon, _, _ := pMonitorFromWindow.Call(uiHWND, 1)
		mi := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
		pGetMonitorInfo.Call(mon, uintptr(unsafe.Pointer(&mi)))
		pSetWindowLongPtr.Call(uiHWND, gwlStyle, wsPopup|wsVisible)
		pSetWindowPos.Call(uiHWND, 0, uintptr(mi.Monitor.L), uintptr(mi.Monitor.T),
			uintptr(mi.Monitor.R-mi.Monitor.L), uintptr(mi.Monitor.B-mi.Monitor.T), swpFrame|swpShow|swpNoZOrder)
	}
	w.Navigate(url)
	forceForeground(uiHWND)
	w.Run() // returns when the window is closed; a WebView2 crash leaves the window open
	return false
}

func quitUI() {
	if quitBrowserUI() {
		return
	}
	if uiView != nil {
		uiView.Dispatch(func() { uiView.Terminate() }) // PostQuitMessage must run on the UI thread
	}
}

func forceForeground(h uintptr) {
	if h == 0 {
		return
	}
	if r, _, _ := pIsIconic.Call(h); r != 0 {
		pShowWindowAsync.Call(h, swRestore)
		// Restoration is asynchronous. Do not try to activate a still-minimized
		// emulator and then leave it behind the launcher.
		until := time.Now().Add(250 * time.Millisecond)
		for time.Now().Before(until) {
			if r, _, _ := pIsIconic.Call(h); r == 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	fg, _, _ := pGetForegroundWindow.Call()
	if fg == h {
		return
	}
	// Never attach input queues to an emulator: a paused or unresponsive game
	// must not block the launcher. Request activation without synchronous ShowWindow.
	pKeybdEvent.Call(0x12, 0, 0, 0)
	pKeybdEvent.Call(0x12, 0, 2, 0)
	pShowWindowAsync.Call(h, swShow)
	pSetForegroundWindow.Call(h)
}

func focusUI() {
	forceForeground(uiHWND)
	restoreBrowserFullscreen()
	if uiView != nil {
		uiView.Dispatch(func() {
			// hand keyboard focus to the browser child so the gamepad/keys reach the page
			if child, _, _ := pGetWindow.Call(uiHWND, 5); child != 0 {
				pSetFocus.Call(child)
			}
		})
	}
}

// One shared EnumWindows callback: Go can only ever create a limited number of these per process.
var (
	enumMu sync.Mutex
	enumFn func(h uintptr) bool
	enumCB = windows.NewCallback(func(h, _ uintptr) uintptr {
		if enumFn != nil && enumFn(h) {
			return 1
		}
		return 0
	})
)

func eachWindow(f func(h uintptr) bool) {
	enumMu.Lock()
	enumFn = f
	pEnumWindows.Call(enumCB, 0)
	enumFn = nil
	enumMu.Unlock()
}

func pidOfWindow(h uintptr) int {
	var p uint32
	pGetWindowThreadProcessId.Call(h, uintptr(unsafe.Pointer(&p)))
	return int(p)
}

func windowOfPID(pid int) uintptr {
	var found uintptr
	eachWindow(func(h uintptr) bool {
		if pidOfWindow(h) == pid {
			if v, _, _ := pIsWindowVisible.Call(h); v != 0 {
				found = h
				return false
			}
		}
		return true
	})
	return found
}

func processHasWindow(pid int) bool { return windowOfPID(pid) != 0 }

// describeWindow says, for the log, where a window is and how it is shown.
func describeWindow(h uintptr) string {
	if h == 0 {
		return "no window"
	}
	vis, _, _ := pIsWindowVisible.Call(h)
	icon, _, _ := pIsIconic.Call(h)
	ex, _, _ := pGetWindowLongPtr.Call(h, ^uintptr(19)) // GWL_EXSTYLE (-20)
	var r struct{ L, T, R, B int32 }
	pGetWindowRect.Call(h, uintptr(unsafe.Pointer(&r)))
	fg, _, _ := pGetForegroundWindow.Call()
	return fmt.Sprintf("visible=%v minimized=%v topmost=%v front=%v at %d,%d %dx%d",
		vis != 0, icon != 0, ex&0x8 != 0, fg == h, r.L, r.T, r.R-r.L, r.B-r.T)
}

// describeMenuWindows logs the state of Jollycade's window and the game's.
func describeMenuWindows(pid int) string {
	out := "ui: " + describeWindow(uiHWND)
	hs := windowsOfPID(pid)
	if len(hs) == 0 {
		return out + "; game: no visible window"
	}
	for i, h := range hs {
		out += fmt.Sprintf("; game window %d/%d %q: %s", i+1, len(hs), windowTitle(h), describeWindow(h))
	}
	return out
}

// foregroundPID is the process owning the foreground window, or 0.
func foregroundPID() int {
	fg, _, _ := pGetForegroundWindow.Call()
	if fg == 0 {
		return 0
	}
	return pidOfWindow(fg)
}

// foregroundExe is the lower-case file name of the program that owns the
// foreground window, or "" when it cannot be told.
func foregroundExe() string {
	fg, _, _ := pGetForegroundWindow.Call()
	if fg == 0 {
		return ""
	}
	proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pidOfWindow(fg)))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(proc)
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(proc, 0, &buf[0], &n) != nil {
		return ""
	}
	return strings.ToLower(filepath.Base(windows.UTF16ToString(buf[:n])))
}

// windowTitle is a window's caption, cut at 128 characters.
func windowTitle(h uintptr) string {
	text := make([]uint16, 128)
	pGetWindowText.Call(h, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)))
	return windows.UTF16ToString(text)
}

// foregroundTitle is the caption of the window in front, for the log.
func foregroundTitle() string {
	fg, _, _ := pGetForegroundWindow.Call()
	if fg == 0 {
		return ""
	}
	return windowTitle(fg)
}

// firewallAlert finds Windows Defender Firewall's "Windows Security Alert", which
// Windows shows the first time a program at a new path listens on the network
// (RetroArch does, for the commands Jollycade sends it on this PC). It returns 0
// when none is open. Only the English caption is recognised.
func firewallAlert() uintptr {
	var found uintptr
	eachWindow(func(h uintptr) bool {
		if v, _, _ := pIsWindowVisible.Call(h); v == 0 || h == uiHWND {
			return true
		}
		if windowTitle(h) == "Windows Security Alert" {
			found = h
			return false
		}
		return true
	})
	return found
}

// raiseWindow puts another program's window above everything, the topmost
// pause menu and a fullscreen game included, and gives it the keyboard.
func raiseWindow(h uintptr) {
	if h == 0 {
		return
	}
	pSetWindowPos.Call(h, ^uintptr(0), 0, 0, 0, 0, 0x0001|0x0002) // HWND_TOPMOST, NOSIZE|NOMOVE
	forceForeground(h)
}

// minimizeForeground minimizes whatever window is in front (never Jollycade's own).
func minimizeForeground() {
	fg, _, _ := pGetForegroundWindow.Call()
	if fg == 0 || fg == uiHWND {
		return
	}
	pShowWindowAsync.Call(fg, 6) // SW_MINIMIZE
}

// setUITopmost keeps Jollycade's window above every ordinary window while the
// pause menu is open, so a program that takes the foreground (Steam) cannot
// cover the menu. It does not activate the window.
func setUITopmost(on bool) {
	if uiHWND == 0 {
		return
	}
	after := ^uintptr(1) // HWND_NOTOPMOST (-2)
	if on {
		after = ^uintptr(0) // HWND_TOPMOST (-1)
	}
	pSetWindowPos.Call(uiHWND, after, 0, 0, 0, 0, 0x0001|0x0002|0x0010) // NOSIZE|NOMOVE|NOACTIVATE
}

// takeFrontFrom activates Jollycade's window when a non-game program (Steam)
// holds the foreground and refuses to give it up, by briefly sharing that
// program's input state. Never used against an emulator: a paused game's
// thread must not be able to stall Jollycade.
func takeFrontFrom() {
	fg, _, _ := pGetForegroundWindow.Call()
	if uiHWND == 0 || fg == 0 || fg == uiHWND {
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	fgThread, _, _ := pGetWindowThreadProcessId.Call(fg, 0)
	me := uintptr(windows.GetCurrentThreadId())
	if fgThread == 0 || fgThread == me {
		return
	}
	if r, _, _ := pAttachThreadInput.Call(me, fgThread, 1); r == 0 {
		return
	}
	pBringWindowToTop.Call(uiHWND)
	pSetForegroundWindow.Call(uiHWND)
	pAttachThreadInput.Call(me, fgThread, 0)
}

func focusProcess(pid int) bool {
	hs := windowsOfPID(pid)
	if len(hs) == 0 {
		return false
	}
	// The pause menu minimizes every window of the game; bring back the others too.
	for _, h := range hs[1:] {
		if r, _, _ := pIsIconic.Call(h); r != 0 {
			pShowWindowAsync.Call(h, swRestore)
		}
	}
	forceForeground(hs[0])
	return true
}

// Relinquish RetroArch's fullscreen window while its content is paused. Merely
// asking Windows to activate the browser can leave the game covering the menu.
// This is asynchronous and never attaches input queues or suspends the process.
func minimizeProcessForMenu(pid int) {
	if uiHWND == 0 {
		return
	}
	// Every visible window: an older RetroArch (1.8.5, Polycade's) can draw the
	// game in a window other than the first one found, which kept the game on
	// screen over the menu.
	hs := windowsOfPID(pid)
	for _, h := range hs {
		pShowWindowAsync.Call(h, 6) // SW_MINIMIZE
	}
	until := time.Now().Add(250 * time.Millisecond)
	for _, h := range hs {
		for time.Now().Before(until) {
			if r, _, _ := pIsIconic.Call(h); r != 0 {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
}

// windowsOfPID lists a process's visible top-level windows, front first.
func windowsOfPID(pid int) []uintptr {
	var out []uintptr
	eachWindow(func(h uintptr) bool {
		if pidOfWindow(h) == pid {
			if v, _, _ := pIsWindowVisible.Call(h); v != 0 {
				out = append(out, h)
			}
		}
		return true
	})
	return out
}

func closeProcessWindow(pid int) {
	eachWindow(func(h uintptr) bool {
		if pidOfWindow(h) == pid {
			pPostMessage.Call(h, wmClose, 0, 0)
		}
		return true
	})
}

func ntProc(pid int, p *windows.LazyProc) {
	h, err := windows.OpenProcess(0x0800, false, uint32(pid)) // PROCESS_SUSPEND_RESUME
	if err != nil {
		return
	}
	p.Call(uintptr(h))
	windows.CloseHandle(h)
}
func resumeProcess(pid int) { ntProc(pid, pNtResumeProcess) }

// padWatcher reports "menu" when the guide button is pressed, or Back+Start are held together.
func padWatcher(cb func(string)) {
	var getState uintptr
	for _, name := range []string{"xinput1_4.dll", "xinput1_3.dll"} {
		h, err := windows.LoadLibrary(name)
		if err != nil {
			continue
		}
		if p, err := windows.GetProcAddressByOrdinal(h, 100); err == nil { // XInputGetStateEx: includes the guide button
			getState = p
			break
		}
		if p, err := windows.GetProcAddress(h, "XInputGetState"); err == nil {
			getState = p
			break
		}
	}
	if getState == 0 {
		logf("pad: XInput not available")
		return
	}
	type xstate struct {
		Packet  uint32
		Buttons uint16
		LT, RT  uint8
		LX, LY  int16
		RX, RY  int16
		_       [8]byte
	}
	names := map[uint16]string{0x0001: "Up", 0x0002: "Down", 0x0004: "Left", 0x0008: "Right", 0x0010: "Start", 0x0020: "Back", 0x0040: "L3", 0x0080: "R3", 0x0100: "LB", 0x0200: "RB", 0x0400: "Home", 0x1000: "A", 0x2000: "B", 0x4000: "X", 0x8000: "Y"}
	var present [4]bool
	var seen [4]uint16
	held := map[string]*holdState{}
	var guideWas [4]bool
	var comboSince [4]time.Time
	var comboFired [4]bool
	for {
		time.Sleep(16 * time.Millisecond)
		down := map[string]bool{}
		for i := 0; i < 4; i++ {
			var st xstate
			r, _, _ := syscall.SyscallN(getState, uintptr(i), uintptr(unsafe.Pointer(&st)))
			if r != 0 {
				if present[i] {
					present[i] = false
					atomic.AddInt32(&padCount, -1)
					logf("pad %d: disconnected", i)
				}
				guideWas[i], comboFired[i], comboSince[i] = false, false, time.Time{}
				setPad(i, padState{})
				continue
			}
			if !present[i] {
				present[i] = true
				atomic.AddInt32(&padCount, 1)
				logf("pad %d: XInput controller connected", i)
			}
			setPad(i, padState{true, st.Buttons, st.LT, st.RT, st.LX, st.LY})
			if fresh := st.Buttons &^ seen[i]; fresh != 0 { // log each button the first time it is pressed
				seen[i] |= fresh
				for bit, n := range names {
					if fresh&bit != 0 {
						logf("pad %d: first press of %s", i, n)
					}
				}
			}
			for bit, act := range navBits {
				if st.Buttons&bit != 0 {
					down[act] = true
				}
			}
			if st.LX < -18000 {
				down["left"] = true
			} else if st.LX > 18000 {
				down["right"] = true
			}
			if st.LY > 18000 {
				down["up"] = true
			} else if st.LY < -18000 {
				down["down"] = true
			}
			if st.LT > 80 {
				down["pgup"] = true
			}
			if st.RT > 80 {
				down["pgdn"] = true
			}
			guide := st.Buttons&0x0400 != 0
			if guide && !guideWas[i] {
				logf("pad %d: Guide pressed, buttons=%04x", i, st.Buttons)
				cb("menu")
			}
			guideWas[i] = guide
			if st.Buttons&0x0030 == 0x0030 { // Start + Back
				if comboSince[i].IsZero() {
					comboSince[i] = time.Now()
				} else if !comboFired[i] && time.Since(comboSince[i]) > 800*time.Millisecond {
					comboFired[i] = true
					cb("menu")
				}
			} else {
				comboSince[i], comboFired[i] = time.Time{}, false
			}
		}
		now := time.Now()
		for act := range down {
			h := held[act]
			if h == nil {
				held[act] = &holdState{t: now}
				cb("nav:" + act)
			} else if navRepeat[act] {
				wait := 380 * time.Millisecond
				if h.n > 8 {
					wait = 55 * time.Millisecond
				} else if h.n > 0 {
					wait = 110 * time.Millisecond
				}
				if now.Sub(h.t) > wait {
					h.t = now
					h.n++
					cb("nav:" + act)
				}
			}
		}
		for act := range held {
			if !down[act] {
				delete(held, act)
			}
		}
	}
}

type holdState struct {
	t time.Time
	n int
}

// control panel -> UI actions (A green, B red, X blue, Y yellow, LB orange, RB purple, LT/RT white)
var navBits = map[uint16]string{0x0001: "up", 0x0002: "down", 0x0004: "left", 0x0008: "right", 0x1000: "ok", 0x2000: "back", 0x4000: "search", 0x8000: "fav", 0x0100: "prev", 0x0200: "next", 0x0010: "start"}
var navRepeat = map[string]bool{"up": true, "down": true, "left": true, "right": true, "prev": true, "next": true, "pgup": true, "pgdn": true}

func uiIsForeground() bool {
	fg, _, _ := pGetForegroundWindow.Call()
	return fg != 0 && fg == uiHWND
}

var padCount int32

func padsConnected() int { return int(atomic.LoadInt32(&padCount)) }

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`
const startupValueName = "JollycadeLocalTrial"

func autostartOn() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(startupValueName)
	return err == nil
}

// fixedDrives lists the roots (C:\) of local hard disks, in drive-letter order.
func fixedDrives() []string {
	var out []string
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		root := string(rune('A'+i)) + `:\`
		p, err := windows.UTF16PtrFromString(root)
		if err == nil && windows.GetDriveType(p) == windows.DRIVE_FIXED {
			out = append(out, root)
		}
	}
	return out
}

func setAutostart(on bool) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !on {
		err := k.DeleteValue(startupValueName)
		if err == registry.ErrNotExist {
			return nil
		}
		return err
	}
	exe, _ := os.Executable()
	return k.SetStringValue(startupValueName, `"`+exe+`"`)
}

// ensureShortcut puts an "Jollycade" entry in the user's Start menu so the app can be found and pinned.
func ensureShortcut() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	lnk := filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs`, "Jollycade Local Trial.lnk")
	if exists(lnk) {
		return
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		if err := ole.CoInitialize(0); err != nil {
			return
		}
		defer ole.CoUninitialize()
		obj, err := oleutil.CreateObject("WScript.Shell")
		if err != nil {
			logf("shortcut: %v", err)
			return
		}
		defer obj.Release()
		sh, err := obj.QueryInterface(ole.IID_IDispatch)
		if err != nil {
			return
		}
		defer sh.Release()
		v, err := oleutil.CallMethod(sh, "CreateShortcut", lnk)
		if err != nil {
			logf("shortcut: %v", err)
			return
		}
		sc := v.ToIDispatch()
		defer sc.Release()
		oleutil.PutProperty(sc, "TargetPath", exe)
		oleutil.PutProperty(sc, "WorkingDirectory", filepath.Dir(exe))
		oleutil.PutProperty(sc, "Description", "Jollycade")
		if _, err := oleutil.CallMethod(sc, "Save"); err != nil {
			logf("shortcut: %v", err)
		} else {
			logf("shortcut: created %s", lnk)
		}
	}()
	<-done
}

// ---------- game stores ----------

func regString(k registry.Key, name string) string {
	v, _, err := k.GetStringValue(name)
	if err != nil {
		return ""
	}
	return v
}

// steamRoot is the folder Steam is installed in, or "".
func steamRoot() string {
	for _, c := range []struct {
		root      registry.Key
		path, val string
	}{{registry.CURRENT_USER, `Software\Valve\Steam`, "SteamPath"}, {registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Valve\Steam`, "InstallPath"}, {registry.LOCAL_MACHINE, `SOFTWARE\Valve\Steam`, "InstallPath"}} {
		k, err := registry.OpenKey(c.root, c.path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		v := filepath.Clean(filepath.FromSlash(regString(k, c.val)))
		k.Close()
		if v != "." && exists(filepath.Join(v, "steamapps")) {
			return v
		}
	}
	if d := `C:\Program Files (x86)\Steam`; exists(filepath.Join(d, "steamapps")) {
		return d
	}
	return ""
}

// gogInstalled lists what the GOG installers recorded in the registry.
func gogInstalled() []gogEntry {
	var out []gogEntry
	for _, path := range []string{`SOFTWARE\WOW6432Node\GOG.com\Games`, `SOFTWARE\GOG.com\Games`} {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, path, registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		names, _ := k.ReadSubKeyNames(-1)
		k.Close()
		for _, n := range names {
			g, err := registry.OpenKey(registry.LOCAL_MACHINE, path+`\`+n, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			out = append(out, gogEntry{ID: n, Name: regString(g, "gameName"), Exe: regString(g, "exe"), Dir: regString(g, "path"),
				WorkDir: regString(g, "workingDir"), Args: regString(g, "launchParam"), DependsOn: regString(g, "dependsOn")})
			g.Close()
		}
	}
	return out
}

// storePackages lists the Microsoft Store / Xbox packages registered for this Windows user.
func storePackages() []pcPkg {
	const path = `Software\Classes\Local Settings\Software\Microsoft\Windows\CurrentVersion\AppModel\Repository\Packages`
	k, err := registry.OpenKey(registry.CURRENT_USER, path, registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	names, _ := k.ReadSubKeyNames(-1)
	k.Close()
	var out []pcPkg
	for _, n := range names {
		p, err := registry.OpenKey(registry.CURRENT_USER, path+`\`+n, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		out = append(out, pcPkg{FullName: n, Root: regString(p, "PackageRootFolder"), DisplayName: regString(p, "DisplayName")})
		p.Close()
	}
	return out
}

// shellOpen starts a store game the way a shortcut would.
func shellOpen(target string) error {
	if strings.HasPrefix(target, "shell:") {
		cmd := exec.Command("explorer.exe", target)
		if err := cmd.Start(); err != nil {
			return err
		}
		go cmd.Wait()
		return nil
	}
	verb, _ := syscall.UTF16PtrFromString("open")
	file, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	return windows.ShellExecute(0, verb, file, nil, nil, windows.SW_SHOWNORMAL)
}

// pidsUnder returns the running programs whose file lives inside any of the folders.
func pidsUnder(dirs []string) []int {
	var pre []string
	for _, d := range dirs {
		if d != "" {
			pre = append(pre, strings.ToLower(strings.TrimRight(filepath.Clean(d), `\`))+`\`)
		}
	}
	if len(pre) == 0 {
		return nil
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	var out []int
	self := uint32(os.Getpid())
	buf := make([]uint16, 1024)
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		if pe.ProcessID == 0 || pe.ProcessID == self {
			continue
		}
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pe.ProcessID)
		if err != nil {
			continue
		}
		n := uint32(len(buf))
		if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) == nil {
			img := strings.ToLower(windows.UTF16ToString(buf[:n]))
			for _, p := range pre {
				if strings.HasPrefix(img, p) {
					out = append(out, int(pe.ProcessID))
					break
				}
			}
		}
		windows.CloseHandle(h)
	}
	return out
}

func killPID(pid int) {
	if h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid)); err == nil {
		windows.TerminateProcess(h, 1)
		windows.CloseHandle(h)
	}
}
