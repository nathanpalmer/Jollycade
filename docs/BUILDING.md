# Building

## Requirements

- Go 1.24 or newer. No C compiler (CGO is off). Cross-compiles from Linux or macOS.
- To run it: Windows 10 or 11 with Microsoft Edge or Chrome installed. The local trial uses separate fullscreen browser profiles; WebView2 remains a fallback.

## Build the exe

```
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-H windowsgui -s -w" -o Jollycade.exe .
```

- `-H windowsgui` stops a console window opening.
- `build-local.ps1` regenerates `rsrc_windows_amd64.syso` from `icon.ico` with pinned `github.com/akavel/rsrc@v0.10.2`. It verifies dependencies, hashes the source inputs, embeds the manifest hash, and checks two builds for identical output.
- `go.mod` uses `golang.org/x/sys v0.28.0` directly. Executable/core downloads at runtime are pinned by URL and SHA-256 in `downloads.json`; see [DOWNLOADS.md](DOWNLOADS.md).
- The UI in `ui/` is embedded with `go:embed`. There is no JavaScript build step and no npm.

## Run without Windows (development)

```
go run . --dev --dir ./devdata
```

Serves the UI at `http://127.0.0.1:8777/dev/` for any browser. On non-Windows builds the window, controller, registry and process code are stubs (`platform_other.go`). Test hooks:

- `JOLLYCADE_FAKE_STEAM=<dir>` pretends Steam is installed there
- `JOLLYCADE_FAKE_RUNNING=<file>` pretends a store game is running while the file exists
- `JOLLYCADE_FAKE_PAD=1` pretends one controller is connected
- `"polycadeApi"` in `config.json` points the screensaver gallery at another server

## Tests

```
go test .
```

About 25 seconds. They use a fake RetroArch (a UDP listener that answers network commands), fake Steam/Xbox/GOG folders and a fake Polycade playlist server. Real emulator tests are skipped by default. Opt in with `JOLLYCADE_TEST_MAME_DIR` or `JOLLYCADE_TEST_RA_DIR`; they require locally installed compatible emulators and the cabinet ROMs. `JOLLYCADE_TEST_RA_BROWSER=1` additionally checks the real fullscreen browser handoff. Test saves are isolated.

## Layout

| File | What is in it |
|---|---|
| `main.go` | startup, config, saved state, HTTP routes, events |
| `systems.go` | the table of systems, cores and file types |
| `scan.go` | ROM scan, gamelist.xml, duplicate grouping |
| `emu.go` | launching, the pause menu, save slots |
| `pc.go` | Steam, Xbox app and GOG libraries |
| `cabinet.go` | screensaver gallery, control test, resets, Windows shortcuts |
| `extras.go` | menu tones and screensaver sources |
| `sysart.go` | system pictures |
| `setup.go` | first-run setup, folder picker, box art |
| `update.go` | emulator and core downloads |
| `platform_windows.go` | window, XInput, registry, processes |
| `ui/` | the whole interface: one HTML, one CSS, one JS file |

## How it works

One Go process runs a web server on `127.0.0.1` at a random port behind a random path token and shows it in a WebView2 window. The control panel is read with XInput in Go and sent to the page as events. Games run as separate processes. RetroArch is controlled over its UDP network command port (55355).

Save slots: RetroArch 1.22.2 ignored `state_slot` from an appended config, so Jollycade owns the slot files itself (`<game>.<pathhash>.slotN.state`, where the path hash keeps two ROMs with the same file name apart). A save tells RetroArch to save, finds the file that changed, and copies it to the slot. A load copies the slot back and tells RetroArch to load. Slots from older versions (`<game>.slotN.state`, and `<game>.stateN` from 1.3.0) are still read until the game saves over them.

Run `node exit_input_test.js` for the actual browser key-handler regression. It covers Escape before/after the Guide event, held-key repeats, and ordinary Back navigation.

The latest physical cabinet fix addresses the observed Guide-plus-Escape Resume conflict. Confirmation that the corrected build keeps the menu visible after the physical Exit button is still pending; automated API/keyboard tests do not substitute for that check.
