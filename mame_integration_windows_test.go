//go:build windows

package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInstalledMAMEPauseResumeExit(t *testing.T) {
	dir := os.Getenv("JOLLYCADE_TEST_MAME_DIR")
	if dir == "" {
		t.Skip("opt-in real MAME integration test with isolated settings")
	}
	cfg, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	a := &App{dir: t.TempDir(), subs: map[chan string]bool{}}
	a.cfg.MameDir = dir
	g := &Game{ID: "test-avsp", Sys: "mame", Title: "avsp", Path: filepath.Join(cfg, "polycade", "games", "arcade", "avsp.zip"), Bezel: filepath.Join(cfg, "polycade", "assets", "arcade", "alienvspredator", "avsp.zip")}
	control, script, err := a.prepareMAMEControl()
	if err != nil {
		t.Fatal(err)
	}
	status := filepath.Join(filepath.Dir(script), "status.txt")
	args := []string{"avsp", "-rompath", filepath.Dir(g.Path), "-window", "-nomaximize", "-screen", "auto", "-screen0", "auto", "-sound", "none", "-skip_gameinfo", "-noautosave", "-state", "", "-homepath", a.dir, "-cfg_directory", a.p("cfg"), "-nvram_directory", a.p("nvram"), "-state_directory", a.p("sta"), "-autoboot_script", script, "-autoboot_delay", "0"}
	args = append(args, a.mameArtworkArgs(g)...)
	cmd := exec.Command(filepath.Join(dir, "mame.exe"), args...)
	cmd.Dir = dir
	procAttr(cmd)
	var output bytes.Buffer
	cmd.Stdout = &output
	cmd.Stderr = &output
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	s := &Session{g: g, sys: systemByID["mame"], cmd: cmd, done: make(chan struct{}), mameWriter: control}
	a.sess = s
	go func() { cmd.Wait(); close(s.done) }()
	t.Cleanup(func() {
		select {
		case <-s.done:
		default:
			cmd.Process.Kill()
			<-s.done
		}
		t.Log(output.String())
	})
	await := func(want string) {
		t.Helper()
		until := time.Now().Add(15 * time.Second)
		for time.Now().Before(until) {
			b, _ := os.ReadFile(status)
			if strings.TrimSpace(string(b)) == want {
				return
			}
			select {
			case <-s.done:
				t.Fatalf("MAME exited before %q", want)
			default:
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("MAME did not acknowledge %q", want)
	}
	await("ready")
	if !fullscreenGame(cmd.Process.Pid) {
		t.Fatal("game window not found")
	}
	time.Sleep(200 * time.Millisecond)
	width, height := gameWindowSize(cmd.Process.Pid)
	t.Logf("Actual fullscreen game client: %dx%d", width, height)
	for _, d := range connectedDisplays() {
		if d.Primary && (width != d.Width || height != d.Height) {
			t.Fatalf("game not fullscreen: %dx%d", width, height)
		}
	}
	for cycle := 0; cycle < 8; cycle++ {
		a.onPad("menu")
		await(fmt.Sprintf("%d pause true", cycle*2+1))
		a.onPad("menu")
		await(fmt.Sprintf("%d pause true", cycle*2+1))
		if s.suspended {
			t.Fatal("OS process suspended")
		}
		if err = a.sessionCmd("resume", 0); err != nil {
			t.Fatal(err)
		}
		await(fmt.Sprintf("%d resume false", cycle*2+2))
		time.Sleep(120 * time.Millisecond)
		w, h := gameWindowSize(cmd.Process.Pid)
		if w != width || h != height {
			t.Fatalf("fullscreen lost on cycle %d: %dx%d", cycle, w, h)
		}
	}
	if err = a.sessionCmd("exit", 0); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.done:
	case <-time.After(8 * time.Second):
		t.Fatal("cooperative exit timed out")
	}
	if strings.Contains(strings.ToLower(output.String()), "unable to load component") {
		t.Fatal("bezel image failed to load")
	}
	t.Log("Real MAME confirmed pause, resume, exit and local bezel layout")
}
