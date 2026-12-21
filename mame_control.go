package main

import (
	"archive/zip"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Only fixed commands are exchanged in this per-session directory. No input is
// evaluated as Lua and no console plugin or network listener is required.
type mameFileControl struct {
	path       string
	seq        uint64
	ackTimeout time.Duration
}

func (c *mameFileControl) Close() error { return nil }
func (c *mameFileControl) Write(b []byte) (int, error) {
	verb := ""
	switch strings.TrimSpace(string(b)) {
	case "emu.pause()":
		verb = "pause"
	case "emu.unpause()":
		verb = "resume"
	case "emu.unpause(); manager.machine:exit()":
		verb = "exit"
	default:
		return 0, fmt.Errorf("unsupported MAME command")
	}
	c.seq++
	tmp := c.path + ".tmp"
	if err := os.WriteFile(tmp, []byte(fmt.Sprintf("%d %s", c.seq, verb)), 0600); err != nil {
		return 0, err
	}
	if err := os.Rename(tmp, c.path); err != nil {
		return 0, err
	}
	if verb != "exit" {
		timeout := c.ackTimeout
		if timeout == 0 {
			timeout = 2 * time.Second
		}
		prefix := fmt.Sprintf("%d %s ", c.seq, verb)
		want := prefix + "false"
		if verb == "pause" {
			want = prefix + "true"
		}
		until := time.Now().Add(timeout)
		for time.Now().Before(until) {
			ack, _ := os.ReadFile(filepath.Join(filepath.Dir(c.path), "status.txt"))
			got := strings.TrimSpace(string(ack))
			if got == want {
				return len(b), nil
			}
			if strings.HasPrefix(got, prefix) {
				return 0, fmt.Errorf("MAME did not confirm %s", verb)
			}
			time.Sleep(10 * time.Millisecond)
		}
		return 0, fmt.Errorf("MAME did not acknowledge %s within %s", verb, timeout)
	}
	return len(b), nil
}
func luaPath(p string) string {
	return "\"" + strings.NewReplacer("\\", "\\\\", "\"", "\\\"", "\n", "\\n", "\r", "\\r").Replace(p) + "\""
}
func (a *App) prepareMAMEControl() (io.WriteCloser, string, error) {
	if err := os.MkdirAll(a.p("data"), 0755); err != nil {
		return nil, "", err
	}
	dir, err := os.MkdirTemp(a.p("data"), "mame-control-")
	if err != nil {
		return nil, "", err
	}
	command := filepath.Join(dir, "command.txt")
	status := filepath.Join(dir, "status.txt")
	script := filepath.Join(dir, "control.lua")
	code := fmt.Sprintf(`local command_path=%s
local status_path=%s
local last=''
local function report(text) local f=io.open(status_path,'w'); if f then f:write(text);f:close() end end
report('ready')
emu.register_periodic(function()
 local f=io.open(command_path,'r'); if not f then return end
 local text=f:read('*a');f:close();if text==last then return end;last=text
 local seq,verb=text:match('^(%%d+) (%%a+)$'); if not seq then return end
 if verb=='pause' then emu.pause()
 elseif verb=='resume' then emu.unpause()
 elseif verb=='exit' then emu.unpause();manager.machine:exit()
 else return end
 report(seq..' '..verb..' '..tostring(manager.machine.paused))
end)
`, luaPath(command), luaPath(status))
	if err = os.WriteFile(script, []byte(code), 0600); err != nil {
		return nil, "", err
	}
	return &mameFileControl{path: command}, script, nil
}

func (s *Session) mameCommand(command string) error {
	switch command {
	case "emu.pause()", "emu.unpause()", "emu.unpause(); manager.machine:exit()":
	default:
		return fmt.Errorf("unsupported MAME command")
	}
	s.mameMu.Lock()
	defer s.mameMu.Unlock()
	if s.mameWriter == nil {
		return fmt.Errorf("MAME control is unavailable")
	}
	_, err := io.WriteString(s.mameWriter, command+"\n")
	return err
}

func polyBezelFile(root, p string) string {
	if !filepath.IsAbs(p) || !strings.EqualFold(filepath.Ext(p), ".zip") {
		return ""
	}
	r, err := filepath.EvalSymlinks(root)
	if err != nil {
		return ""
	}
	p, err = filepath.EvalSymlinks(p)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(r, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return ""
	}
	z, err := zip.OpenReader(p)
	if err != nil {
		return ""
	}
	defer z.Close()
	for _, f := range z.File {
		if strings.EqualFold(filepath.Ext(f.Name), ".lay") && f.UncompressedSize64 < 1<<20 {
			return p
		}
	}
	return ""
}

func mameBezelView(p string) string {
	z, err := zip.OpenReader(p)
	if err != nil {
		return ""
	}
	defer z.Close()
	for _, f := range z.File {
		if !strings.EqualFold(filepath.Ext(f.Name), ".lay") || f.UncompressedSize64 > 1<<20 {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		var layout struct {
			Views []struct {
				Name string `xml:"name,attr"`
			} `xml:"view"`
		}
		err = xml.NewDecoder(io.LimitReader(rc, 1<<20)).Decode(&layout)
		rc.Close()
		if err != nil {
			continue
		}
		for _, v := range layout.Views {
			if strings.Contains(strings.ToLower(v.Name), "bezel") {
				return v.Name
			}
		}
		if len(layout.Views) > 0 {
			return layout.Views[0].Name
		}
	}
	return ""
}

func (a *App) mameArtworkArgs(g *Game) []string {
	if g.Bezel == "" || !strings.EqualFold(filepath.Base(g.Bezel), stem(g.Path)+".zip") {
		return nil
	}
	args := []string{"-artpath", filepath.Dir(g.Bezel) + ";" + filepath.Join(a.cfg.MameDir, "artwork"), "-noartwork_crop"}
	if view := mameBezelView(g.Bezel); view != "" {
		args = append(args, "-view", view)
	}
	logf("bezel: %s", g.Bezel)
	return args
}
