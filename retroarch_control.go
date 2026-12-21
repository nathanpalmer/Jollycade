package main

import (
	"errors"
	"fmt"
	"net"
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
