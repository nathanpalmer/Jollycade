package main

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestMutationProtection(t *testing.T) {
	for _, tc := range []struct {
		name, method, header, origin string
		want                         int
	}{
		{"get", "GET", "", "", 405}, {"form", "POST", "", "", 403},
		{"foreign", "POST", "1", "https://evil.example", 403}, {"local", "POST", "1", "http://127.0.0.1:1234", 204},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, "http://127.0.0.1:1234/api/power", nil)
			req.Header.Set("X-Jollycade-Request", tc.header)
			req.Header.Set("Origin", tc.origin)
			rr := httptest.NewRecorder()
			protectAPI("/api/power", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })(rr, req)
			if rr.Code != tc.want {
				t.Fatalf("got %d, want %d", rr.Code, tc.want)
			}
		})
	}
}

func TestVerifiedDownload(t *testing.T) {
	payload := []byte("trusted emulator archive test payload")
	hash := sha256.Sum256(payload)
	expected := hex.EncodeToString(hash[:])
	hits := 0
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++; w.Write(payload) }))
	defer srv.Close()
	dst := filepath.Join(t.TempDir(), "emulator.zip")
	os.WriteFile(dst, []byte("previous good file"), 0600)
	if err := downloadVerified(srv.Client(), srv.URL, dst, "", nil); err == nil {
		t.Fatal("missing hash accepted")
	}
	if hits != 0 {
		t.Fatal("untrusted download contacted server")
	}
	if err := downloadVerified(srv.Client(), srv.URL, dst, hex.EncodeToString(make([]byte, 32)), nil); err == nil {
		t.Fatal("wrong hash accepted")
	}
	b, _ := os.ReadFile(dst)
	if string(b) != "previous good file" {
		t.Fatal("bad download overwrote existing file")
	}
	if err := downloadVerified(srv.Client(), srv.URL, dst, expected, nil); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(dst)
	if string(b) != string(payload) {
		t.Fatal("verified payload missing")
	}
	if err := downloadVerified(srv.Client(), "http://example.com/file", dst, expected, nil); err == nil {
		t.Fatal("HTTP accepted")
	}
	// the nightly-cores path: no hash, but still HTTPS only
	nightly := filepath.Join(t.TempDir(), "core.zip")
	if err := download(srv.Client(), srv.URL, nightly, "", false, nil); err != nil {
		t.Fatalf("unpinned download: %v", err)
	}
	if err := download(srv.Client(), "http://example.com/core.zip", nightly, "", false, nil); err == nil {
		t.Fatal("unpinned download accepted HTTP")
	}
}

// A page on another site that rebinds its DNS name to 127.0.0.1 sends that name as Host.
func TestLoopbackOnly(t *testing.T) {
	h := loopbackOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	for host, want := range map[string]int{
		"127.0.0.1:8777": 204, "localhost:8777": 204, "[::1]:8777": 204, "127.0.0.1": 204,
		"evil.example:8777": 421, "evil.example": 421, "192.168.1.5:8777": 421,
	} {
		req := httptest.NewRequest("GET", "/dev/", nil)
		req.Host = host
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, req)
		if rr.Code != want {
			t.Errorf("host %q: got %d, want %d", host, rr.Code, want)
		}
	}
}
