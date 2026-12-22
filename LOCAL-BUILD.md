# Jollycade local trial 1.6.0-local.9

Based on SamMcRoberts/Jollycade at e17f9d9e0bc840b3ca1e38ed915f806ce1a8a4645341037f2d544a752f35f8b0.
This is a locally patched trial, not an upstream release or a signed publisher build.

## Try it

Run Jollycade.exe as your normal Windows user. Choose Run From This Folder in setup.
The trial uses an app-style window in installed Microsoft Edge (or Chrome) with a
separate browser profile; the embedded WebView2 window was blank on this cabinet.
Select your ROM folder, then Use Existing Emulators. The app automatically copies
RetroArch and MAME from %APPDATA%\polycade\emulators into its own folder. Initial
copying and scanning may take a few minutes. The copied RetroArch is then updated to the
pinned 1.22.2 in the background, keeping its cores and settings; games play on the copy
until the update is ready. No ROMs or emulator binaries ship here.
Choose No for box-art downloads and Windows startup if you just want to explore.
Settings > Exit to Windows closes it. A keyboard also works: arrows, Enter, Escape.
For emulation, your own BIOS files and working existing cores may still be necessary.

## Changes

- Version local.9 handles the cabinet Exit button's two signals (XInput Guide
  and keyboard Escape) as the same idempotent request to open the game menu.
  Escape during a session no longer acts as Back/Resume. Return to Game or the
  controller Back action resumes explicitly. RetroArch's own Escape-to-quit
  binding is disabled in the session override so it cannot intercept Exit.
  The physical cabinet test exposed the duplicate Escape/Resume requests in logs.

- Version local.8 minimizes the paused RetroArch window before showing Jollycade's
  menu, then waits for the game window to restore before activating it on Return.
  This makes the fullscreen handoff explicit when Windows leaves the emulator
  covering the launcher. No input queues are attached and no process is suspended.
  The integration test now starts the real fullscreen browser and checks that
  Guide brings it to the foreground while RetroArch is minimized, then confirms
  Return restores the foreground game at 1920x1080, across eight cycles.

- Version local.7 explicitly pauses and resumes RetroArch through its command
  interface and confirms the reported state before changing the game menu.
  Repeated Exit/Guide or Return requests do not reverse the requested state.
  Focus changes no longer control pause, and borderless fullscreen is explicit.
  Batman NES was tested with the cabinet's installed RetroArch 1.8.5.

- Version local.5 runs MAME in borderless fullscreen so menu switches avoid
  exclusive-display resets. Both the game
  and menu fill the primary display. Opening the menu briefly ignores carried
  over keyboard/controller input so a game button cannot immediately resume it.
- Return to Game hands focus over after the browser finishes its UI update,
  including when its menu was already closed. The late Now Playing redraw that
  could cover the emulator has been removed.
- The marquee shows the existing Polycade banner on the main index. Game art appears on the details
  screen or during gameplay, and returns to the Polycade banner on the index.

- Version local.4 makes Exit/Guide idempotent: it opens the menu and never toggles
  back to the game. Return to Game resumes explicitly. Menu transitions are
  serialized, and MAME must acknowledge pause/resume before the UI changes state.
  A missing acknowledgement is reported as an error instead of a false pause.
- Fullscreen now uses a dedicated kiosk profile and reapplies the primary-display
  bounds whenever the menu is restored, including after repeated game/menu switches.

- Version local.3 removes whole-process suspension from the game menu and removes
  input-thread attachment during focus changes. MAME pause/resume/exit uses its
  own Lua runtime through a private per-session command file containing only
  pause/resume/exit messages. It does not require the missing console plugin.
- Existing MAME bezel ZIPs are passed through its artwork search path and layout
  selection. Artwork is read in place; original files are not changed.
- A separate marquee window is placed on the smallest non-primary display. It
  follows menu selection and game launches, showing the local marquee image or
  falling back to the existing header image. It closes with the main app.

- Version local.2 reads existing Polycade headers, marquees and preview videos
  directly from its assets folder, using the local games.json metadata to match
  ROM paths and Steam IDs. Community images in a game's folder take precedence.
  Polycade artwork is used even with online artwork downloads disabled.
- Missing covers use libretro's GitHub thumbnail collection, since the previous
  thumbnail endpoint returned 404. Downloads happen as you browse. Transient
  failures no longer permanently suppress retries, and HTML responses are rejected.

- Built from the included source; the upstream EXE and upstream precompiled resource
  object were not used. The icon resource was regenerated with akavel/rsrc v0.10.2.
- Polycade startup entries are never moved, removed, repaired, or restored.
  Optional startup affects only JollycadeLocalTrial in the current user's Run key.
  The Start menu shortcut is Jollycade Local Trial, separate from any upstream install.
- Mutating local API routes require POST, an application header, and a same-origin
  browser request. Random token generation errors stop startup. Referrers are suppressed.
- Executable and core downloads require HTTPS and an exact URL-to-SHA-256 pin. Pins
  for fixed versions of RetroArch, its stable cores, MAME and 7zr ship in
  downloads.json (docs/DOWNLOADS.md says where each hash was checked); config.json
  pins add to or override them. Missing pins and mismatches fail before installing
  anything. The one exception is "Core Builds: nightly" in Settings, an explicit
  owner choice that downloads nightly cores without a hash check. Existing emulator
  imports and installed Program Files 7-Zip remain trusted local inputs.
- Downloaded extractor caches are reverified before use. New downloads have a size
  limit and timeout, reject HTTPS-to-HTTP redirects, and use temporary files.
- Box-art sharing is described in setup and defaults to No. Optional box-art requests
  disclose game titles or Steam app IDs to image servers. Gallery browsing contacts
  Polycade/media servers. This build does not claim to be fully offline.

## Verified executable downloads

The shipped pins are in downloads.json. To add or replace one on a single cabinet,
and only if you separately trust that archive, add it to the generated config:

```json
"downloadSHA256": {
  "https://publisher.example/exact-version.zip": "64 hexadecimal characters from a trusted source"
}
```

The example is explanatory, not a working pin. Never copy a hash calculated from an
untrusted download just to bypass a warning. Nightly cores cannot be pinned;
choosing them in Settings skips verification for cores. Existing locally installed emulators and cores are not independently audited.

## Provenance and limits

SOURCE-SHA256.txt lists build inputs; its SHA-256 is embedded in the EXE and logged on
startup. BUILD-INFO.json records compiler and binary hashes. SHA256SUMS.txt identifies
the deliverables. A second build is compared for deterministic output.
The build is unsigned, so SmartScreen may still warn. No certificate was available.
Functional tests cover local APIs, checksum rejection, library fixtures, resets, and
save slots. The fake PC-store session test is skipped on Windows because its backend
exists only on non-Windows platforms. Real games and hardware are not comprehensively
play-tested. See the included test log for exact results.

To build: run build-local.ps1 in this source directory with Go 1.24 or newer (go.mod's
minimum; the trial build itself used Go 1.27.5), or set GoExe to another trusted Go compiler. Source and resource-tool dependencies are pinned and
checked through Go's checksum database. Keep the MIT license and original attribution.
