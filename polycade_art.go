package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type polyArtRecord struct {
	Images map[string]string `json:"images"`
	Videos map[string]string `json:"videos"`
}
type polyArtLibrary struct {
	Games map[string]struct {
		ScanPath string `json:"scanPath"`
		FilePath string `json:"filePath"`
	} `json:"gameSUIDsData"`
	Metadata map[string]polyArtRecord `json:"gamesMetadata"`
}

func artPathKey(p string) string { return strings.ToLower(filepath.Clean(p)) }

// Only serve passive, existing media inside the actual assets tree. Metadata is
// read as data; URLs and paths pointing at other local files are not followed.
func polyArtFile(root, p string, video bool) string {
	if p == "" || !filepath.IsAbs(p) {
		return ""
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return ""
	}
	realPath, err := filepath.EvalSymlinks(p)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(realRoot, realPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return ""
	}
	f, err := os.Open(realPath)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return ""
	}
	var b [512]byte
	n, _ := f.Read(b[:])
	if (!video && rasterArtwork(b[:n])) || (video && strings.HasPrefix(http.DetectContentType(b[:n]), "video/")) {
		return realPath
	}
	return ""
}

func findPolyArt(root, dir, prefix string, video bool) string {
	es, _ := os.ReadDir(dir)
	// Community artwork in the game folder takes precedence over numbered versions.
	for _, e := range es {
		if !e.IsDir() && strings.HasPrefix(strings.ToLower(e.Name()), strings.ToLower(prefix)+"-") {
			if p := polyArtFile(root, filepath.Join(dir, e.Name()), video); p != "" {
				return p
			}
		}
	}
	for _, e := range es {
		if !e.IsDir() {
			continue
		}
		nested, _ := os.ReadDir(filepath.Join(dir, e.Name()))
		for _, f := range nested {
			if !f.IsDir() && strings.HasPrefix(strings.ToLower(f.Name()), strings.ToLower(prefix)+"-") {
				if p := polyArtFile(root, filepath.Join(dir, e.Name(), f.Name()), video); p != "" {
					return p
				}
			}
		}
	}
	return ""
}

func (a *App) applyPolycadeArt(games []*Game) {
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return
	}
	assets := filepath.Join(cfgDir, "polycade", "assets")
	if !exists(assets) {
		return
	}
	lib := polyArtLibrary{}
	for _, p := range []string{filepath.Join(cfgDir, "Polycade AGS", "games.json"), filepath.Join(cfgDir, "polycade", "games.json")} {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		err = json.NewDecoder(io.LimitReader(f, 32<<20)).Decode(&lib)
		f.Close()
		if err == nil {
			break
		}
		lib = polyArtLibrary{}
	}
	byPath := map[string]polyArtRecord{}
	keys := make([]string, 0, len(lib.Games))
	for k := range lib.Games {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		g := lib.Games[k]
		r := lib.Metadata[k]
		if g.ScanPath != "" {
			byPath[artPathKey(g.ScanPath)] = r
		}
		if g.FilePath != "" {
			byPath[artPathKey(g.FilePath)] = r
		}
	}
	added := 0
	for i, original := range games {
		clone := *original
		g := &clone
		games[i] = g // do not modify an older snapshot being served
		rec := byPath[artPathKey(g.Path)]
		if g.Sys == "steam" {
			id := g.Path[strings.LastIndex(g.Path, "/")+1:]
			rec = lib.Metadata[id]
		}
		sys := g.Sys
		if s := systemByID[g.Sys]; s != nil && s.Family == "arcade" {
			sys = "arcade"
		}
		name, _ := splitTitle(stem(g.Path))
		slugs := []string{normName(g.Title), normName(name)}
		if g.Sys == "steam" {
			slugs = []string{normName(g.Title)}
		}
		dirs := []string{}
		for _, slug := range slugs {
			if slug != "" {
				dirs = append(dirs, filepath.Join(assets, sys, slug))
			}
		}
		// Metadata gives an exact path even when a game's slug differs from its ROM.
		for _, p := range []string{rec.Images["header"], rec.Images["hero"], rec.Images["marquee"]} {
			if safe := polyArtFile(assets, p, false); safe != "" {
				d := filepath.Dir(safe)
				if _, err := strconv.Atoi(filepath.Base(d)); err == nil {
					dirs = append(dirs, filepath.Dir(d))
				}
				dirs = append(dirs, d)
			}
		}
		before := g.Image
		choose := func(current, prefix, metadata string, video bool) string {
			for _, dir := range dirs {
				if p := findPolyArt(assets, dir, prefix, video); p != "" {
					return p
				}
			}
			if p := polyArtFile(assets, metadata, video); p != "" {
				return p
			}
			if current != "" && exists(current) {
				return current
			}
			return ""
		}
		g.Image = choose(g.Image, "header", rec.Images["header"], false)
		if g.Image == "" {
			g.Image = choose("", "hero", rec.Images["hero"], false)
		}
		g.Marquee = choose(g.Marquee, "marquee", rec.Images["marquee"], false)
		g.Bezel = polyBezelFile(assets, rec.Images["bezel"])
		if g.Bezel == "" {
			for _, dir := range dirs {
				if p := polyBezelFile(assets, filepath.Join(dir, stem(g.Path)+".zip")); p != "" {
					g.Bezel = p
					break
				}
			}
		}
		g.Video = choose(g.Video, "trailerShort", rec.Videos["trailerShort"], true)
		if before == "" && g.Image != "" {
			added++
		}
	}
	logf("art: matched %d local Polycade images for %d games", added, len(games))
}
