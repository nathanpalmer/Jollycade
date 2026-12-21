# Roadmap

Where the "big things" for Jollycade stand. Nothing here is a promise; each
entry says what exists today and what a first real step would be.

## Done on `hermes/cabinet-followup`

- **CI and tests.** `.github/workflows/ci.yml` runs gofmt, `go vet`,
  `go test -race` and the Windows cross-build on every push. The suite was
  extended with path-containment, scan-cache, artwork-thumbnail, robustness
  and state-slot tests.
- **Cabinet robustness.** `state.json` is written with fsync + rename,
  unreadable state/config files are kept as `.bad-<time>`, the log rotates
  while running, and the UI window is restarted (up to twice) if it dies.
- **Artwork pipeline (part).** `/img` serves a 640px JPEG thumbnail, scaled
  once and cached, instead of multi-megabyte source images.
- **Incremental scanning (part of the storage work).** Unchanged system
  folders are not re-walked; their games come from `library.gob`.

## 1. A native UI without leaving Go

The backend is already UI-agnostic (JSON + SSE over loopback), so this is a
second front end, not a rewrite.

- **Seam:** pull the library/session/settings operations into a Go package
  (say `cab`) with a small interface, then let both the HTTP layer and a
  native renderer call it directly.
- **Renderer:** Ebiten or Gio, both pure Go on Windows (no cgo needed for the
  Windows build). Ebiten brings a game loop, text and input; Gio brings a
  retained widget model.
- **The hard part is not drawing lists**, it is video (marquee and
  screensaver clips), CJK/font coverage and text wrapping. That is why the web
  UI is still the default front end.
- **First step:** a `-ui native` flag that renders the game grid read-only
  from the same data structs, then add navigation.

## 2. Console emulation in Go (libretro frontend)

Today Jollycade launches RetroArch/MAME as processes and talks to them over
their command interfaces. A Go libretro frontend would own cores directly.

- **Loading:** `purego` (or `syscall.NewLazyDLL`) loads `*_libretro.dll`; no
  cgo, so the single static exe survives.
- **API surface:** `retro_api_version`, `retro_init`, `retro_set_environment`
  (pixel format, `can_dupe`, variables), `retro_set_*_callback`,
  `retro_load_game` with the ROM path, then `retro_run` in a loop.
- **Callbacks:** video into an XRGB8888 image, audio into a ring buffer
  (WASAPI via `x/sys/windows` or miniaudio through purego), input from the
  existing XInput watcher (`retro_input_state`).
- **Why it is worth it:** `retro_serialize`/`retro_unserialize` replace the
  fragile "RetroArch writes a scratch file, we copy it" save-slot logic, and
  pause/resume becomes a flag instead of a UDP round trip.
- **Why it is big:** audio/video sync, per-core quirks, shader support, and
  core licensing. A first milestone is one core (NES) running a ROM headless
  to a PNG per frame in a test.

## 3. Multi-cabinet and multi-user sync

State today is one `state.json` per install.

- **Sync only what is small:** favourites, play counts, settings and
  per-game metadata. Never ROMs or BIOS files.
- **Topology:** one cabinet (or a tiny `jollycade-sync` server) is the hub;
  others POST their state and get the merged result.
- **Merge rules:** favourites are a union; play counts take the larger
  `last` timestamp; settings are last-writer-wins with a device id.
- **Auth:** a shared secret in `config.json`, HMAC-signed requests, HTTPS
  only. No account, no telemetry.
- **Profiles:** once state is a document rather than a struct, per-player
  profiles (favourites/recents per person) fall out for free.
- **First step:** a `sync` table in the state file plus an `-sync URL` flag
  and a `POST /sync` handler with tests against `httptest`.

## 4. SQLite instead of gob + JSON (rest of the storage work)

- **Driver:** `modernc.org/sqlite` is pure Go, so the build stays cgo-free
  (cost: a few seconds more compile time and a bigger exe).
- **Schema:** `games`, `media`, `plays`, `favs`, `settings`, `scan_stamps`,
  and an FTS5 table for search.
- **Migration:** read `library.gob` and `state.json` once, insert, rename them
  to `.migrated`.
- **Payoff:** search becomes an indexed query, play history is a table, and
  the scan cache is a query instead of a whole-file rewrite.

## 6. Controller support beyond XInput

- **SDL2 is the wrong first move:** it needs cgo and would end cross-building
  from Linux/macOS, which the project relies on.
- **Pure-Go alternative:** raw HID via `x/sys/windows` (SetupAPI + `hid.dll`)
  for arcade encoders and keyboard-style panels, keeping XInput for pads.
  Hot-plug can come from `WM_DEVICECHANGE` if a message window exists, or a
  cheap re-enumeration every few seconds.
- **Testability:** the HID report parsing can be unit-tested with recorded
  reports; device enumeration can only be checked on real hardware.
- **First step:** an interface (`padSource` with `poll() []padEvent`) that
  XInput implements today, so HID is a second implementation and the UI does
  not care which one is active.

## Smaller follow-ups

- Save-state file names collide for two ROMs with the same base name in one
  system folder (`statePath` uses the stem only); add a short path hash with a
  legacy fallback.
- Single-flight guard for `/api/update` and `/api/cores/install`.
- Try the next release asset when one MAME/OpenBOR download fails to unpack.
- `hGame` encodes a `*PlayStat` outside the lock; copy it under `stMu`.
