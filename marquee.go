package main

import (
	"bytes"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

type DisplayArea struct {
	Left, Top, Width, Height int
	Primary                  bool
}

func marqueeDisplay(displays []DisplayArea) (DisplayArea, bool) {
	var best DisplayArea
	found := false
	for _, d := range displays {
		if d.Primary || d.Width <= 0 || d.Height <= 0 {
			continue
		}
		if !found || d.Width*d.Height < best.Width*best.Height {
			best = d
			found = true
		}
	}
	return best, found
}

func (a *App) setMarquee(id string) {
	a.marqueeMu.Lock()
	changed := a.marqueeID != id
	a.marqueeID = id
	a.marqueeMu.Unlock()
	if changed {
		a.emit("marquee", map[string]string{"id": id})
	}
}

func (a *App) marqueeRoutes(h func(string, http.HandlerFunc)) {
	h("/marquee", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Write([]byte(marqueePage))
	})
	h("/marquee-default", func(w http.ResponseWriter, r *http.Request) {
		root, err := os.UserConfigDir()
		if err != nil {
			http.NotFound(w, r)
			return
		}
		p := filepath.Join(root, "Polycade AGS", "Second Screen Background", "Polycade Marquee Background.png")
		info, err := os.Stat(p)
		if err != nil || !info.Mode().IsRegular() || info.Size() > 8<<20 {
			http.NotFound(w, r)
			return
		}
		b, err := os.ReadFile(p)
		if err != nil || !rasterArtwork(b) {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, "marquee.png", time.Time{}, bytes.NewReader(b))
	})
	h("/api/marquee", func(w http.ResponseWriter, r *http.Request) {
		a.marqueeMu.RLock()
		id := a.marqueeID
		a.marqueeMu.RUnlock()
		a.mu.RLock()
		g := a.byID[id]
		a.mu.RUnlock()
		result := map[string]string{"title": "", "image": "marquee-default"}
		if g != nil {
			result["title"] = g.Title
			if g.Marquee != "" {
				result["image"] = "img?id=" + url.QueryEscape(id) + "&k=marquee"
			} else if g.Image != "" || a.artWanted(g) {
				result["image"] = "img?id=" + url.QueryEscape(id)
			}
		}
		writeJSON(w, result)
	})
	h("/api/marquee/select", func(w http.ResponseWriter, r *http.Request) {
		id := r.URL.Query().Get("id")
		a.mu.RLock()
		g := a.byID[id]
		a.mu.RUnlock()
		a.seMu.Lock()
		playing := a.sess != nil
		a.seMu.Unlock()
		if (g != nil || id == "") && !playing {
			a.setMarquee(id)
		}
		writeJSON(w, map[string]bool{"ok": g != nil || id == ""})
	})
}

const marqueePage = `<!doctype html><html><head><meta charset="utf-8"><meta name="referrer" content="no-referrer"><title>Jollycade Marquee</title><style>html,body{margin:0;width:100%;height:100%;overflow:hidden;background:#000;color:#fff}body{display:flex;align-items:center;justify-content:center;font:6vh sans-serif}img{position:absolute;inset:0;width:100%;height:100%;object-fit:contain;background:#000}img[hidden]{display:none}</style></head><body><span id="title"></span><img id="art" hidden alt=""><script>
const art=document.getElementById('art'), title=document.getElementById('title');let last='';
async function update(){try{const r=await fetch('api/marquee',{cache:'no-store'}).then(r=>r.json());title.textContent=r.title;if(r.image!==last){last=r.image;art.hidden=!last;if(last)art.src=last;else art.removeAttribute('src')}}catch{}}
art.onerror=()=>{art.hidden=true};const events=new EventSource('api/events');events.onmessage=m=>{try{if(JSON.parse(m.data).type==='marquee')update()}catch{}};events.onopen=update;update();
</script></body></html>`
