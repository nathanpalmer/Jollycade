//go:build windows

package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestInstalledRetroArchPauseResumeExit(t *testing.T) {
	dir := os.Getenv("JOLLYCADE_TEST_RA_DIR")
	if dir == "" {
		t.Skip("opt-in real RetroArch test with isolated settings and saves")
	}
	root, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	a := &App{dir: t.TempDir(), subs: map[chan string]bool{}}
	a.cfg.RetroArchDir = dir
	a.st.Plays = map[string]*PlayStat{}
	g := &Game{ID: "test-batman", Sys: "nes", Title: "Batman - The Video Game", Path: filepath.Join(root, "polycade", "games", "nes", "Batman - The Video Game (USA).nes")}
	a.byID = map[string]*Game{g.ID: g}
	a.games = []*Game{g}
	a.st.Setup, a.st.Mute, a.st.Saver = true, true, -1
	withBrowser := os.Getenv("JOLLYCADE_TEST_RA_BROWSER") == "1"
	if withBrowser {
		mux := http.NewServeMux()
		a.routes(mux, "/test")
		server := httptest.NewServer(mux)
		t.Cleanup(server.Close)
		done := make(chan bool, 1)
		go func() { handled, _ := runBrowserUI(server.URL+"/test/", a.p("data", "webview"), true); done <- handled }()
		t.Cleanup(func() {
			quitBrowserUI()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
				t.Error("test browser did not close")
			}
		})
		until := time.Now().Add(20 * time.Second)
		for uiHWND == 0 && time.Now().Before(until) {
			time.Sleep(100 * time.Millisecond)
		}
		if uiHWND == 0 {
			t.Fatal("test browser window missing")
		}
		time.Sleep(time.Second)
	}
	os.MkdirAll(a.p("data"), 0700)
	if err = a.launch(g.ID, "fresh"); err != nil {
		t.Fatal(err)
	}
	s := a.sess
	t.Cleanup(func() {
		select {
		case <-s.done:
		default:
			s.cmd.Process.Kill()
			<-s.done
		}
		t.Log(tailFile(s.logPath, 1800))
	})
	until := time.Now().Add(20 * time.Second)
	for {
		_, err = raPaused()
		if err == nil {
			break
		}
		if time.Now().After(until) {
			t.Fatal(err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	focusProcess(s.cmd.Process.Pid)
	time.Sleep(400 * time.Millisecond)
	width, height := gameWindowSize(s.cmd.Process.Pid)
	t.Logf("Actual fullscreen RetroArch client: %dx%d", width, height)
	for _, d := range connectedDisplays() {
		if d.Primary && (width != d.Width || height != d.Height) {
			t.Fatal("RetroArch not fullscreen")
		}
	}
	for cycle := 0; cycle < 8; cycle++ {
		if withBrowser {
			fg, _, _ := pGetForegroundWindow.Call()
			if fg != windowOfPID(s.cmd.Process.Pid) {
				t.Fatalf("cycle %d game was not foreground before Guide: foreground=%x game=%x", cycle, fg, windowOfPID(s.cmd.Process.Pid))
			}
		}
		a.onPad("menu")
		paused, err := raPaused()
		if err != nil || !paused || !s.isMenuOpen() {
			t.Fatalf("cycle %d pause: %t %v", cycle, paused, err)
		}
		if withBrowser {
			if iconic, _, _ := pIsIconic.Call(windowOfPID(s.cmd.Process.Pid)); iconic == 0 {
				t.Fatal("paused RetroArch still covers the menu")
			}
			until := time.Now().Add(time.Second)
			for !uiIsForeground() && time.Now().Before(until) {
				time.Sleep(20 * time.Millisecond)
			}
			if !uiIsForeground() {
				fg, _, _ := pGetForegroundWindow.Call()
				t.Fatalf("cycle %d paused but launcher not foreground: foreground=%x ui=%x game=%x", cycle, fg, uiHWND, windowOfPID(s.cmd.Process.Pid))
			}
			t.Logf("cycle %d Guide brought launcher foreground without a UI click", cycle)
		}
		a.onPad("menu")
		paused, err = raPaused()
		if err != nil || !paused {
			t.Fatalf("duplicate Guide reversed pause: %t %v", paused, err)
		}
		time.Sleep(150 * time.Millisecond)
		paused, err = raPaused()
		if err != nil || !paused {
			t.Fatal("pause did not hold")
		}
		if err = a.sessionCmd("resume", 0); err != nil {
			t.Fatal(err)
		}
		time.Sleep(400 * time.Millisecond)
		paused, err = raPaused()
		if err != nil || paused || s.isMenuOpen() {
			t.Fatalf("cycle %d resume: %t %v", cycle, paused, err)
		}
		if w, h := gameWindowSize(s.cmd.Process.Pid); w != width || h != height {
			t.Fatalf("lost fullscreen: %dx%d", w, h)
		}
		if withBrowser {
			if iconic, _, _ := pIsIconic.Call(windowOfPID(s.cmd.Process.Pid)); iconic != 0 {
				t.Fatal("Return did not restore the game window")
			}
		}
	}
	// Quit from a paused menu must still shut down cooperatively and write auto state.
	if err = a.sessionCmd("menu", 0); err != nil {
		t.Fatal(err)
	}
	if err = a.sessionCmd("exit", 0); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.done:
	case <-time.After(7 * time.Second):
		t.Fatal("RetroArch exit timed out")
	}
	if !exists(a.statePath(g, "auto")) {
		t.Fatal("auto save not written on exit")
	}
	t.Log("Batman NES: eight confirmed pause/resume cycles, duplicate Guide, fullscreen retained, paused-menu exit and isolated auto save")
}
