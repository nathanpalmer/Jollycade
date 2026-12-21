package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An unreadable state file must be kept for recovery, not silently replaced.
func TestStateFileIsKeptWhenUnreadable(t *testing.T) {
	a := &App{dir: t.TempDir()}
	os.MkdirAll(a.p("data"), 0o755)
	bad := `{"fav": {"x": true}` // truncated
	os.WriteFile(a.p("data", "state.json"), []byte(bad), 0o644)
	a.loadState()
	if len(a.st.Fav) != 0 {
		t.Fatal("partial state was used")
	}
	kept, _ := filepath.Glob(a.p("data", "state.json.bad-*"))
	if len(kept) != 1 {
		t.Fatalf("the unreadable state was not kept: %v", kept)
	}
	if b, _ := os.ReadFile(kept[0]); string(b) != bad {
		t.Fatalf("kept file changed: %q", b)
	}
}

func TestWriteFileSyncReplacesAtomically(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	os.WriteFile(p, []byte("old"), 0o644)
	if err := writeFileSync(p, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "new" {
		t.Fatalf("content: %q", b)
	}
	if _, err := os.Stat(p + ".tmp"); !os.IsNotExist(err) {
		t.Fatal("temporary file left behind")
	}
}

// A cabinet that never restarts must still not grow its log forever.
func TestLogRotatesWhileRunning(t *testing.T) {
	dir := t.TempDir()
	oldPath, oldFile, oldBytes := logPath, logFile, logBytes
	logMu.Lock()
	logPath = filepath.Join(dir, "arcade.log")
	openLog(logPath)
	logMu.Unlock()
	big := strings.Repeat("x", 64<<10)
	for i := 0; i < 20; i++ {
		logf("%s", big)
	}
	logMu.Lock()
	size := logBytes
	logFile.Close()
	logPath, logFile, logBytes = oldPath, oldFile, oldBytes
	logMu.Unlock()
	if size > maxLogBytes {
		t.Fatalf("log was not rotated at %d bytes", size)
	}
	if st, err := os.Stat(filepath.Join(dir, "arcade.log.old")); err != nil || st.Size() == 0 {
		t.Fatalf("rotated log missing: %v", err)
	}
}
