//go:build windows

package main

import (
	"os"
	"testing"
)

func TestCabinetDisplaysReadOnly(t *testing.T) {
	if os.Getenv("JOLLYCADE_TEST_REAL_ART") != "1" {
		t.Skip("opt-in native display inventory")
	}
	for _, d := range connectedDisplays() {
		t.Logf("display: %+v", d)
	}
}
