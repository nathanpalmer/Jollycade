package main

import (
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"strings"
)

// downloads.json is the shipped list of emulator downloads Jollycade may fetch,
// each a fixed version with a SHA-256 checked against a source other than the
// download itself (docs/DOWNLOADS.md). A pin in config.json's downloadSHA256
// takes precedence, so a cabinet owner can still add or replace one.
//
//go:embed downloads.json
var downloadsJSON []byte

type pinnedDownload struct {
	Version string `json:"version"`
	URL     string `json:"url"`
	SHA256  string `json:"sha256"`
	Inner   string `json:"inner,omitempty"` // folder inside the archive that holds what is wanted
	Source  string `json:"source"`
}

var pinned = loadPins(downloadsJSON)

func loadPins(b []byte) map[string]pinnedDownload {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		panic("downloads.json: " + err.Error())
	}
	m := map[string]pinnedDownload{}
	for k, v := range raw {
		if strings.HasPrefix(k, "_") {
			continue
		}
		var d pinnedDownload
		if err := json.Unmarshal(v, &d); err != nil {
			panic("downloads.json " + k + ": " + err.Error())
		}
		m[k] = d
	}
	return m
}

// pinFor is the trusted SHA-256 for an exact URL: config.json's, else the shipped one.
func (a *App) pinFor(url string) string {
	if h := a.cfg.DownloadSHA256[url]; h != "" {
		return h
	}
	for _, d := range pinned {
		if d.URL == url {
			return d.SHA256
		}
	}
	return ""
}

// hasSHA256 reports whether the file at p is already exactly the pinned download,
// so a verified archive left from an earlier run can be reused without fetching it again.
func hasSHA256(p, want string) bool {
	if want == "" {
		return false
	}
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false
	}
	return strings.EqualFold(hex.EncodeToString(h.Sum(nil)), want)
}

// fetchPinned puts a verified copy of url at dst, reusing one already there.
func (a *App) fetchPinned(url, dst string, progress func(int64, int64)) error {
	if hasSHA256(dst, a.pinFor(url)) {
		return nil
	}
	return a.downloadFile(url, dst, progress)
}
