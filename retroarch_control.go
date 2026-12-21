package main

import (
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

func raPaused() (bool, error) {
	reply, err := raQuery("GET_STATUS")
	if err != nil {
		return false, fmt.Errorf("RetroArch status unavailable: %w", err)
	}
	switch {
	case strings.HasPrefix(reply, "GET_STATUS PAUSED "):
		return true, nil
	case strings.HasPrefix(reply, "GET_STATUS PLAYING "):
		return false, nil
	default:
		return false, fmt.Errorf("RetroArch has no running content: %s", reply)
	}
}

// RetroArch exposes a toggle, not separate pause/resume commands. Read its
// actual state first, send at most one toggle, then wait for confirmation.
// Do not retry the toggle: a delayed UDP packet must not reverse the request.
func raSetPaused(want bool) error {
	paused, err := raPaused()
	if err != nil {
		return err
	}
	if paused == want {
		return nil
	}
	ra("PAUSE_TOGGLE")
	until := time.Now().Add(2 * time.Second)
	for time.Now().Before(until) {
		paused, err = raPaused()
		if err == nil && paused == want {
			return nil
		}
		time.Sleep(30 * time.Millisecond)
	}
	return fmt.Errorf("RetroArch did not confirm paused=%t", want)
}
