package main

import (
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const maxArtworkBytes = 8 << 20

func artworkURLs(g *Game) []string {
	if g.Sys == "steam" {
		id := g.Path[strings.LastIndex(g.Path, "/")+1:]
		return []string{"https://cdn.cloudflare.steamstatic.com/steam/apps/" + url.PathEscape(id) + "/header.jpg"}
	}
	platform := thumbSys[g.Sys]
	if platform == "" {
		return nil
	}
	repo := strings.ReplaceAll(platform, " ", "_")
	names := []string{stem(g.Path)}
	if !strings.Contains(names[0], "(") {
		for _, region := range []string{"USA", "World", "Europe"} {
			names = append(names, g.Title+" ("+region+")")
		}
	}
	var urls []string
	for _, name := range names {
		urls = append(urls, "https://raw.githubusercontent.com/libretro-thumbnails/"+repo+"/master/Named_Boxarts/"+url.PathEscape(thumbBad.Replace(name))+".png")
	}
	return urls
}

func artworkCacheFile(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() > maxArtworkBytes {
		return false
	}
	var b [512]byte
	n, _ := f.Read(b[:])
	return rasterArtwork(b[:n])
}

func (a *App) fetchArt(g *Game) string {
	client := &http.Client{Timeout: 15 * time.Second, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return http.ErrUseLastResponse
		}
		return requireHTTPS(req.URL)
	}}
	return a.fetchArtUsingClient(g, client)
}

func (a *App) fetchArtUsingClient(g *Game, client *http.Client) string {
	ext := ".png"
	if g.Sys == "steam" {
		ext = ".jpg"
	}
	p := a.p("data", "art-v2", g.Sys, gameID(g.Path)+ext)
	if artworkCacheFile(p) {
		return p
	}
	// Old .none files are deliberately ignored. Only a complete set of 404s is
	// cached here; offline, rate-limit and server failures remain retryable.
	missing := p + ".missing"
	if st, err := os.Stat(missing); err == nil && time.Since(st.ModTime()) < 24*time.Hour {
		return ""
	}
	artSem <- struct{}{}
	defer func() { <-artSem }()
	if artworkCacheFile(p) {
		return p
	}
	urls := artworkURLs(g)
	if len(urls) == 0 {
		return ""
	}
	if os.MkdirAll(filepath.Dir(p), 0755) != nil {
		return ""
	}
	for _, u := range urls {
		req, err := http.NewRequest("GET", u, nil)
		if err != nil {
			return ""
		}
		req.Header.Set("User-Agent", "Jollycade/"+version)
		resp, err := client.Do(req)
		if err != nil {
			logf("art: %s: %v", g.Title, err)
			return ""
		}
		if resp.StatusCode == 404 {
			resp.Body.Close()
			continue
		}
		if resp.StatusCode != 200 {
			resp.Body.Close()
			logf("art: %s: HTTP %d (will retry)", g.Title, resp.StatusCode)
			return ""
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, maxArtworkBytes+1))
		resp.Body.Close()
		if err != nil || len(b) > maxArtworkBytes || !rasterArtwork(b) {
			logf("art: rejected invalid image for %s", g.Title)
			return ""
		}
		f, err := os.CreateTemp(filepath.Dir(p), ".art-*")
		if err != nil {
			return ""
		}
		temp := f.Name()
		_, writeErr := f.Write(b)
		closeErr := f.Close()
		if writeErr != nil || closeErr != nil {
			os.Remove(temp)
			return ""
		}
		if err = os.Rename(temp, p); err != nil {
			os.Remove(temp)
			return ""
		}
		logf("art: downloaded cover for %s", g.Title)
		return p
	}
	os.WriteFile(missing, nil, 0644)
	logf("art: no matching cover for %s (retry after 24 hours)", g.Title)
	return ""
}
