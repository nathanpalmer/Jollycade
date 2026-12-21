//go:build windows

package main

import (
	"fmt"
	"golang.org/x/sys/windows"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unsafe"
)

var browserMu sync.Mutex
var browserRequestQuit func()
var browserFullscreen bool
var browserPrimary DisplayArea

// browserBroken is set once the browser window failed to appear or died soon
// after appearing; from then on runBrowserUI declines, so the UI watchdog's
// restart lands in WebView2 instead of the same broken browser.
var browserBroken bool

const (
	browserShowTimeout = 30 * time.Second // a window that has not appeared by now never will
	browserMinLifetime = 30 * time.Second // a window gone sooner than this counts as a crash
)

var pGetWindowText = user32.NewProc("GetWindowTextW")

// Browser launchers may hand off to another process and exit immediately.
func browserWindow(exe string) uintptr {
	return browserWindowNamed(exe, "Jollycade Local Trial")
}
func browserWindowNamed(exe, title string) uintptr {
	var found uintptr
	eachWindow(func(h uintptr) bool {
		if v, _, _ := pIsWindowVisible.Call(h); v == 0 {
			return true
		}
		text := make([]uint16, 256)
		pGetWindowText.Call(h, uintptr(unsafe.Pointer(&text[0])), uintptr(len(text)))
		caption := windows.UTF16ToString(text)
		if caption != title && !strings.HasPrefix(caption, title+" - ") {
			return true
		}
		proc, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pidOfWindow(h)))
		if err != nil {
			return true
		}
		buf := make([]uint16, 1024)
		n := uint32(len(buf))
		err = windows.QueryFullProcessImageName(proc, 0, &buf[0], &n)
		windows.CloseHandle(proc)
		if err == nil && strings.EqualFold(filepath.Clean(windows.UTF16ToString(buf[:n])), filepath.Clean(exe)) {
			found = h
			return false
		}
		return true
	})
	return found
}

// Use a separate browser profile without weakening sandboxing or opening debugging ports.
func runBrowserUI(url, dataPath string, fullscreen bool) bool {
	browserMu.Lock()
	broken := browserBroken
	browserMu.Unlock()
	if broken {
		return false
	}
	candidates := []string{
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Google", "Chrome", "Application", "chrome.exe"),
	}
	for _, exe := range candidates {
		if !filepath.IsAbs(exe) || !exists(exe) {
			continue
		}
		args := []string{"--app=" + url, "--user-data-dir=" + dataPath + "-browser", "--no-first-run", "--no-default-browser-check", "--disable-background-mode", "--autoplay-policy=no-user-gesture-required"}
		if fullscreen {
			args = []string{"--kiosk", url, "--user-data-dir=" + dataPath + "-fullscreen", "--no-first-run", "--no-default-browser-check", "--disable-background-mode", "--autoplay-policy=no-user-gesture-required"}
		}
		browserMu.Lock()
		browserFullscreen = fullscreen
		for _, d := range connectedDisplays() {
			if d.Primary {
				browserPrimary = d
				break
			}
		}
		browserMu.Unlock()
		cmd := exec.Command(exe, args...)
		procAttr(cmd)
		if err := cmd.Start(); err != nil {
			logf("browser UI start: %v", err)
			continue
		}
		go cmd.Wait()
		quit := make(chan struct{})
		var once sync.Once
		browserMu.Lock()
		browserRequestQuit = func() { once.Do(func() { close(quit) }) }
		browserMu.Unlock()
		defer func() { browserMu.Lock(); browserRequestQuit = nil; browserMu.Unlock() }()
		logf("UI: installed browser app window")
		marqueeArea, hasMarquee := marqueeDisplay(connectedDisplays())
		if hasMarquee {
			margs := []string{"--kiosk", url + "marquee", "--user-data-dir=" + dataPath + "-marquee", "--no-first-run", "--no-default-browser-check", "--disable-background-mode", fmt.Sprintf("--window-position=%d,%d", marqueeArea.Left, marqueeArea.Top), fmt.Sprintf("--window-size=%d,%d", marqueeArea.Width, marqueeArea.Height)}
			mc := exec.Command(exe, margs...)
			procAttr(mc)
			if err := mc.Start(); err == nil {
				go mc.Wait()
				logf("marquee: secondary display %dx%d at %d,%d", marqueeArea.Width, marqueeArea.Height, marqueeArea.Left, marqueeArea.Top)
			} else {
				hasMarquee = false
				logf("marquee: %v", err)
			}
		}
		var marqueeHWND uintptr
		seen := false
		var gone, shown time.Time
		started := time.Now()
		closeMarquee := func() {
			if mh := browserWindowNamed(exe, "Jollycade Marquee"); mh != 0 {
				pPostMessage.Call(mh, wmClose, 0, 0)
			}
		}
		fail := func(why string) bool {
			logf("browser UI: %s; using WebView2 from now on", why)
			browserMu.Lock()
			browserBroken = true
			browserMu.Unlock()
			closeMarquee()
			if cmd.Process != nil {
				cmd.Process.Kill()
			}
			return false
		}
		tick := time.NewTicker(200 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-quit:
				closeMarquee()
				if h := browserWindow(exe); h != 0 {
					closeProcessWindow(pidOfWindow(h))
				}
				return true
			case <-tick.C:
				if hasMarquee && marqueeHWND == 0 {
					if mh := browserWindowNamed(exe, "Jollycade Marquee"); mh != 0 {
						marqueeHWND = mh
						positionMarquee(mh, marqueeArea)
					}
				}
				h := browserWindow(exe)
				if h != 0 {
					uiHWND = h
					gone = time.Time{}
					if !seen {
						seen, shown = true, time.Now()
						forceForeground(h)
						restoreBrowserFullscreen()
					}
				} else if seen {
					if gone.IsZero() {
						gone = time.Now()
					} else if time.Since(gone) > 2*time.Second {
						if gone.Sub(shown) < browserMinLifetime {
							return fail(fmt.Sprintf("window closed %s after it appeared", gone.Sub(shown).Round(time.Second)))
						}
						closeMarquee()
						return true
					}
				} else if time.Since(started) > browserShowTimeout {
					return fail("window never appeared")
				}
			}
		}
	}
	return false
}

func restoreBrowserFullscreen() {
	browserMu.Lock()
	full, area := browserFullscreen, browserPrimary
	browserMu.Unlock()
	if full && area.Width > 0 && uiHWND != 0 {
		positionMarquee(uiHWND, area)
	}
}

func quitBrowserUI() bool {
	browserMu.Lock()
	quit := browserRequestQuit
	browserMu.Unlock()
	if quit == nil {
		return false
	}
	quit()
	return true
}
