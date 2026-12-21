# Pinned downloads

Jollycade only installs an emulator file whose SHA-256 matches a pin for that
exact URL. The pins ship in [`downloads.json`](../downloads.json), which is
embedded in the exe. A `downloadSHA256` entry in a cabinet's `config.json` adds
to the shipped pins, or overrides one.

| Entry | What | Where the hash was checked |
|---|---|---|
| `retroarch` | RetroArch 1.22.2 (`RetroArch.7z`) | Scoop Extras' `retroarch.json`, matched by a fresh download |
| `cores` | RetroArch 1.22.2 stable cores (`RetroArch_cores.7z`) | **First seen only.** libretro publishes no checksum, and no other source pins this file |
| `mame` | MAME 0.289 (`mame0289b_x64.exe`) | MAME's own `SHA256SUMS` and GitHub's asset digest, matched by a fresh download |
| `7zr` | 7-Zip 26.06 standalone `7zr.exe` | GitHub's asset digest for the ip7z/7zip release, matched by a fresh download |

OpenBOR has no pin: its Windows builds are RAR archives with no published
checksum. Set `openborExe` in `config.json` to a copy you installed yourself.

## Nightly cores

Settings → Emulators → Core Builds switches to libretro's nightly builds, one zip
per core. They change every day, so they cannot be pinned: Jollycade downloads
them over HTTPS with no hash check, and logs every such download. Stable is the
default. A `coreDownloadUrl` in `config.json` overrides both options, and needs
`downloadSHA256` pins for each core zip.

## Changing a pin

1. Use a fixed-version URL. Never use `nightly`, `latest`, or a URL that serves
   different files over time.
2. Get the SHA-256 from a source other than the download itself: the
   publisher's checksum file, a package manager's manifest (Scoop, winget), or
   GitHub's asset `digest` (`gh api repos/<owner>/<repo>/releases`).
3. Download the file and check that it matches. Write down both sources in the
   entry's `source` field. If the download is the only source, say so in capital
   letters, as the `cores` entry does.
4. Bump RetroArch and its cores together. `TestShippedPins` checks the form of
   every entry.
