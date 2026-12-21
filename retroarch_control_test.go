package main

import (
	"net"
	"sync/atomic"
	"testing"
)

func TestRetroArchMenuConfirmsStateWithoutDoubleToggle(t *testing.T) {
	c, err := net.ListenPacket("udp", "127.0.0.1:55355")
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var paused, invalid atomic.Bool
	var toggles atomic.Int32
	go func() {
		b := make([]byte, 1024)
		for {
			n, peer, err := c.ReadFrom(b)
			if err != nil {
				return
			}
			switch string(b[:n]) {
			case "GET_STATUS":
				status := "PLAYING nes,Batman,crc32=12345678"
				if paused.Load() {
					status = "PAUSED nes,Batman,crc32=12345678"
				}
				if invalid.Load() {
					status = "CONTENTLESS"
				}
				c.WriteTo([]byte("GET_STATUS "+status), peer)
			case "PAUSE_TOGGLE":
				paused.Store(!paused.Load())
				toggles.Add(1)
			}
		}
	}()
	a := &App{subs: map[chan string]bool{}}
	s := &Session{g: &Game{ID: "batman", Title: "Batman", Sys: "nes"}, sys: systemByID["nes"]}
	for i := 0; i < 3; i++ {
		if err = a.openMenu(s); err != nil {
			t.Fatal(err)
		}
	}
	if !paused.Load() || toggles.Load() != 1 || !s.isMenuOpen() {
		t.Fatal("duplicate menu request reversed pause")
	}
	for i := 0; i < 3; i++ {
		if err = a.closeMenu(s); err != nil {
			t.Fatal(err)
		}
	}
	if paused.Load() || toggles.Load() != 2 || s.isMenuOpen() {
		t.Fatal("duplicate Return request reversed resume")
	}
	// An emulator without content must not produce a false paused menu.
	invalid.Store(true)
	if err = a.openMenu(s); err == nil || s.isMenuOpen() {
		t.Fatal("unconfirmed pause opened the menu")
	}
	if toggles.Load() != 2 {
		t.Fatal("sent a toggle without valid status")
	}
}
