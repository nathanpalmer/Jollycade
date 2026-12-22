//go:build !windows

package main

import (
	"os"
	"os/exec"
)

func defaultImportFrom() string                        { return "" }
func procAttr(cmd *exec.Cmd)                           {}
func runUI(url, dataPath string, fullscreen bool) bool { return false }
func quitUI()                                          {}
func focusUI()                                         {}
func minimizeProcessForMenu(pid int)                   {}
func focusProcess(pid int) bool                        { return false }
func processHasWindow(pid int) bool                    { return false }
func foregroundExe() string                            { return "" }
func foregroundTitle() string                          { return "" }
func firewallAlert() uintptr                           { return 0 }
func raiseWindow(h uintptr)                            {}
func minimizeForeground()                              {}
func setUITopmost(on bool)                             {}
func takeFrontFrom()                                   {}
func foregroundPID() int                               { return 0 }
func describeMenuWindows(pid int) string               { return "" }
func fullscreenGame(pid int) bool                      { return false }
func closeProcessWindow(pid int)                       {}
func resumeProcess(pid int)                            {}
func padWatcher(cb func(string)) {
	if os.Getenv("JOLLYCADE_FAKE_PAD") != "" { // tests: one pad with A and Right held, left trigger half down
		setPad(0, padState{true, 0x1008, 128, 0, 0, 0})
	}
}
func autostartOn() bool          { return false }
func setAutostart(on bool) error { return nil }
func ensureShortcut()            {}
func padsConnected() int         { return 0 }
func uiIsForeground() bool       { return true }

const isWindows = false

func startDetached(exe string) {}
func removeShortcut()          {}

// Store libraries: on a development machine they come from a fake tree named in the environment.
func steamRoot() string        { return os.Getenv("JOLLYCADE_FAKE_STEAM") }
func storePackages() []pcPkg   { return nil }
func gogInstalled() []gogEntry { return nil }
func fixedDrives() []string    { return nil }
func shellOpen(t string) error { return nil }
func pidsUnder(d []string) []int {
	if f := os.Getenv("JOLLYCADE_FAKE_RUNNING"); f != "" && exists(f) {
		return []int{1}
	}
	return nil
}
func killPID(pid int) {}
