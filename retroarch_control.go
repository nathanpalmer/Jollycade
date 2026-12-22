package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func raQuery(command string) (string, error) {
	c, err := net.DialTimeout("udp", "127.0.0.1:55355", 300*time.Millisecond)
	if err != nil {
		return "", err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(300 * time.Millisecond))
	if _, err = c.Write([]byte(command)); err != nil {
		return "", err
	}
	b := make([]byte, 4096)
	n, err := c.Read(b)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b[:n])), nil
}

// errRANoReply means RetroArch did not answer GET_STATUS at all (an older
// RetroArch without the command, or the command port not reachable), as opposed
// to answering that no game is loaded.
var errRANoReply = errors.New("RetroArch did not answer GET_STATUS")

func raPaused() (bool, error) {
	reply, err := raQuery("GET_STATUS")
	if err != nil {
		return false, fmt.Errorf("%w: %v", errRANoReply, err)
	}
	// "GET_STATUS PAUSED nes,Batman,crc32=…"; some versions send the state alone.
	f := strings.Fields(reply)
	if len(f) >= 2 && f[0] == "GET_STATUS" {
		switch f[1] {
		case "PAUSED":
			return true, nil
		case "PLAYING":
			return false, nil
		}
	}
	return false, fmt.Errorf("RetroArch has no running content: %q", reply)
}

// RetroArch exposes a toggle, not separate pause/resume commands. Read its
// actual state first, send at most one toggle, then wait for confirmation.
// Do not retry the toggle: a delayed UDP packet must not reverse the request.
// toggled reports whether the toggle was sent, even when it was not confirmed.
func raSetPaused(want bool) (toggled bool, err error) {
	paused, err := raPaused()
	if err != nil {
		return false, err
	}
	if paused == want {
		return false, nil
	}
	ra("PAUSE_TOGGLE")
	until := time.Now().Add(2 * time.Second)
	for time.Now().Before(until) {
		paused, err = raPaused()
		if err == nil && paused == want {
			return true, nil
		}
		time.Sleep(30 * time.Millisecond)
	}
	return true, fmt.Errorf("RetroArch did not confirm paused=%t (last answer: %v)", want, err)
}

// raLoggedVersion reads the RetroArch version from the first lines of its -v
// log ("[INFO] RetroArch 1.8.5 (Git 532fd88e2f)").
func raLoggedVersion(logPath string) (string, bool) {
	f, err := os.Open(logPath)
	if err != nil {
		return "", false
	}
	defer f.Close()
	buf := make([]byte, 4096)
	n, _ := io.ReadFull(f, buf)
	m := reRALogVersion.FindSubmatch(buf[:n])
	if m == nil {
		return "", false
	}
	return string(m[1]), true
}

var reRALogVersion = regexp.MustCompile(`RetroArch (\d+\.\d+(?:\.\d+)?)`)

// raNeedsWindowedMenu: RetroArch 1.8.5 on the cabinet stays on the display in
// fullscreen however it is covered; 1.22.2 does not. Versions between were
// never tried, so everything before 1.22 gets the windowed menu.
func raNeedsWindowedMenu(v string) bool { return raOlder(v, "1.22") }

// raOlder reports whether dotted version v is older than want ("1.8.5" < "1.22.2").
// A version that cannot be read is not older.
func raOlder(v, want string) bool {
	a, b := strings.Split(v, "."), strings.Split(want, ".")
	for i := 0; i < len(a) || i < len(b); i++ {
		x, y := 0, 0
		if i < len(a) {
			n, err := strconv.Atoi(a[i])
			if err != nil {
				return false
			}
			x = n
		}
		if i < len(b) {
			y, _ = strconv.Atoi(b[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}
