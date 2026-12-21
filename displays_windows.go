//go:build windows

package main

import (
	"golang.org/x/sys/windows"
	"sync"
	"unsafe"
)

var displayMu sync.Mutex
var displayList []DisplayArea
var pEnumDisplayMonitors = user32.NewProc("EnumDisplayMonitors")
var displayCB = windows.NewCallback(func(mon, dc, r, data uintptr) uintptr {
	mi := monitorInfo{Size: uint32(unsafe.Sizeof(monitorInfo{}))}
	if ok, _, _ := pGetMonitorInfo.Call(mon, uintptr(unsafe.Pointer(&mi))); ok != 0 {
		displayList = append(displayList, DisplayArea{int(mi.Monitor.L), int(mi.Monitor.T), int(mi.Monitor.R - mi.Monitor.L), int(mi.Monitor.B - mi.Monitor.T), mi.Flags&1 != 0})
	}
	return 1
})

func connectedDisplays() []DisplayArea {
	displayMu.Lock()
	defer displayMu.Unlock()
	displayList = nil
	pEnumDisplayMonitors.Call(0, 0, displayCB, 0)
	return append([]DisplayArea(nil), displayList...)
}

func positionMarquee(h uintptr, d DisplayArea) {
	pSetWindowLongPtr.Call(h, gwlStyle, wsPopup|wsVisible)
	pSetWindowPos.Call(h, 0, uintptr(d.Left), uintptr(d.Top), uintptr(d.Width), uintptr(d.Height), swpFrame|swpShow|swpNoZOrder|0x10|0x4000)
}

// MAME renders into a borderless monitor-sized window, avoiding the fragile
// Direct3D 9 exclusive-mode device reset when focus changes to the game menu.
func fullscreenGame(pid int) bool {
	h := windowOfPID(pid)
	if h == 0 {
		return false
	}
	for _, d := range connectedDisplays() {
		if d.Primary {
			if w, h := gameWindowSize(pid); w == d.Width && h == d.Height {
				return true
			}
			positionMarquee(h, d)
			return true
		}
	}
	return false
}

func gameWindowSize(pid int) (int, int) {
	h := windowOfPID(pid)
	if h == 0 {
		return 0, 0
	}
	var r rect
	p := user32.NewProc("GetClientRect")
	p.Call(h, uintptr(unsafe.Pointer(&r)))
	return int(r.R - r.L), int(r.B - r.T)
}
