package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var mutationPaths = map[string]bool{
	"/api/marquee/select": true,
	"/api/roms":           true, "/api/assign": true, "/api/setupdone": true, "/api/install": true,
	"/api/uninstall": true, "/api/fav": true, "/api/pref": true, "/api/launch": true,
	"/api/session": true, "/api/rescan": true, "/api/update": true, "/api/cores/install": true,
	"/api/autostart": true, "/api/quit": true, "/api/log": true, "/api/saverpick": true,
	"/api/open": true, "/api/reset": true, "/api/power": true, "/api/corechannel": true,
}

// loopbackOnly refuses requests whose Host is not a loopback name. The server
// only listens on 127.0.0.1, but a web page can still reach it through a DNS
// name that resolves there (DNS rebinding); such requests carry that name.
func loopbackOnly(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		host = strings.Trim(host, "[]")
		if ip := net.ParseIP(host); !strings.EqualFold(host, "localhost") && (ip == nil || !ip.IsLoopback()) {
			http.Error(w, "foreign host rejected", http.StatusMisdirectedRequest)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func protectAPI(path string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if mutationPaths[path] {
			if r.Method != http.MethodPost {
				w.Header().Set("Allow", "POST")
				http.Error(w, "POST required", http.StatusMethodNotAllowed)
				return
			}
			if r.Header.Get("X-Jollycade-Request") != "1" {
				http.Error(w, "application request required", http.StatusForbidden)
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host {
				http.Error(w, "foreign origin rejected", http.StatusForbidden)
				return
			}
			if site := r.Header.Get("Sec-Fetch-Site"); site == "cross-site" {
				http.Error(w, "foreign site rejected", http.StatusForbidden)
				return
			}
		}
		next(w, r)
	}
}

// Download hashes must come from a separately trusted source, never the downloaded file itself.
// Existing emulators are still imported and launched without requiring network downloads.
func (a *App) downloadFile(rawURL, dst string, progress func(int64, int64)) error {
	return downloadVerified(downloadClient(), rawURL, dst, a.pinFor(rawURL), progress)
}

// downloadUnpinned fetches without a hash check. Only the owner's explicit
// choice of nightly cores uses it: nightly builds change daily, so they cannot
// be pinned. HTTPS and the other download limits still apply.
func (a *App) downloadUnpinned(rawURL, dst string, progress func(int64, int64)) error {
	logf("download WITHOUT a pinned SHA-256 (nightly cores chosen in Settings): %s", rawURL)
	return download(downloadClient(), rawURL, dst, "", false, progress)
}

func downloadClient() *http.Client {
	return &http.Client{Timeout: 30 * time.Minute, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		return requireHTTPS(req.URL)
	}}
}

func requireHTTPS(u *url.URL) error {
	if u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return errors.New("executable downloads require HTTPS without embedded credentials")
	}
	return nil
}

func downloadVerified(client *http.Client, rawURL, dst, expected string, progress func(int64, int64)) error {
	return download(client, rawURL, dst, expected, true, progress)
}

func download(client *http.Client, rawURL, dst, expected string, verify bool, progress func(int64, int64)) error {
	digest, err := hex.DecodeString(expected)
	if verify && (err != nil || len(digest) != sha256.Size) {
		return errors.New("download blocked: Jollycade has no trusted SHA-256 for this exact URL (see docs/DOWNLOADS.md); existing Polycade emulators still work")
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return err
	}
	if err = requireHTTPS(u); err != nil {
		return err
	}
	req, err := http.NewRequest("GET", rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Jollycade/"+version)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("download: HTTP %d", resp.StatusCode)
	}
	if err = os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	out, err := os.CreateTemp(filepath.Dir(dst), ".download-*")
	if err != nil {
		return err
	}
	tmp := out.Name()
	defer os.Remove(tmp)
	defer out.Close()
	hash := sha256.New()
	buf := make([]byte, 1<<20)
	var done int64
	const maxDownload = int64(2 << 30)
	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			done += int64(n)
			if done > maxDownload {
				return errors.New("download exceeds 2 GiB limit")
			}
			if _, err = out.Write(buf[:n]); err != nil {
				return err
			}
			hash.Write(buf[:n])
			if progress != nil {
				progress(done, resp.ContentLength)
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if verify && !strings.EqualFold(hex.EncodeToString(hash.Sum(nil)), expected) {
		return errors.New("SHA-256 mismatch: downloaded file was rejected")
	}
	if err = out.Sync(); err != nil {
		return err
	}
	if err = out.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}
