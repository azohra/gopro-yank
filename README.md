<div align="center">
  <img src="www/public/favicon.svg" width="112" alt="GoPro Yank" />
  <h1>GoPro Yank</h1>
  <p><strong>Bring your GoPro library home.</strong></p>
  <p>
    <a href="https://gopro-yank.azohra.com">Website</a> ·
    <a href="https://github.com/azohra/gopro-yank/releases/latest">Download</a> ·
    <a href="LICENSE">MIT licensed</a>
  </p>
</div>

GoPro Yank is an open-source app that inspects your GoPro cloud library,
downloads all available originals into a plain folder, and checks each saved
file with SHA-256 without deleting anything from GoPro.

## Install

macOS (Apple Silicon) and Linux:

```sh
curl -fsSL https://gopro-yank.azohra.com/install.sh | sh && "$HOME/.local/bin/gopro-yank"
```

Windows (PowerShell):

```powershell
irm https://gopro-yank.azohra.com/install.ps1 | iex
```

Each install script picks the build for your computer, checks its SHA-256
digest against `checksums.txt`, installs `gopro-yank`, and opens the app in
your browser.

With Homebrew:

```sh
brew install --cask azohra/tools/gopro-yank
gopro-yank
```

Running `gopro-yank` starts a local web server and opens the app in your
browser to walk you through connecting GoPro, reviewing your library, picking a
folder or external drive, and confirming the download. To try it offline with
sample data and no account, run `gopro-yank --demo`.

![GoPro Yank local web app showing the offline demo library](docs/app.png)

## How it works

1. Sign in on GoPro's website (or paste your `gp_access_token` or `Cookie:`
   header in the app if you use Safari or Firefox). GoPro Yank never sees your
   password.
2. Review capture dates, media types, total size, what is already archived, and
   what still needs a manual export.
3. Pick a folder or external drive in the built-in folder browser and confirm
   the download size against available free space.
4. GoPro Yank downloads the available originals with live progress and verifies
   each saved file.

You can stop whenever you like. Completed files stay saved, cancelled downloads
are not marked as failed, and the next run picks up what remains.

## Archive folder layout

```text
GoPro/
├── originals/          dated photos and videos
└── .gopro-yank/
    ├── report.html     readable offline report
    ├── manifest.json   archive index (schema v1)
    ├── checksums.sha256
    ├── snapshots/      dated library snapshots
    └── recovery/       prior files kept during repair
```

Keep it on your computer or an external drive — you can move, copy, or browse
the files without GoPro Yank. Your login stays on the computer where you
connected it.

To clear a local archive, choose **Delete local archive** in the app and type
`DELETE`. GoPro Yank removes only the files it recorded, leaving cloud media,
unrelated files, and the folder itself intact.

## What “complete” means

`DOWNLOADABLE MEDIA EXPORT COMPLETE` means every downloadable original in the
latest library snapshot is present and has passed its checks.

GoPro does not publish original camera checksums, so GoPro Yank hashes each
file as it enters the archive and verifies it against that checksum later.
GoPro `MultiClipEdit` timelines cannot be downloaded as originals and remain
listed for manual export.

## Command line

Over SSH or in scripts, every operation runs from the command line (bare
`gopro-yank` prints CLI usage when no desktop session is available):

```sh
gopro-yank library
gopro-yank archive --out /Volumes/Photos/GoPro
gopro-yank verify --out /Volumes/Photos/GoPro
gopro-yank status --out /Volumes/Photos/GoPro
gopro-yank list --out /Volumes/Photos/GoPro --pending
gopro-yank report --out /Volumes/Photos/GoPro --open
gopro-yank skip --out /Volumes/Photos/GoPro --reason "Exported manually" <media-id>
```

Run `gopro-yank <command> --help` for options. On a headless machine, sign in
with `gopro-yank login --no-browser` (which accepts a `gp_access_token` or a
pasted `Cookie:` header) or start from [`.env.example`](.env.example). To serve
the web app without opening a browser, pass `gopro-yank --no-browser`. The
older `pull` command stays as an alias for `archive`.

## Manual downloads

Download an archive for your system from
[Releases](https://github.com/azohra/gopro-yank/releases/latest) and verify it
against `checksums.txt`. Each package contains one standalone executable and
the license. macOS builds require Apple Silicon; Linux and Windows builds
support AMD64 and ARM64.

---

Made with ♥ by [Justin Watts](https://justin.azohra.com).

GoPro Yank uses undocumented GoPro cloud endpoints and is intended for your own
account. It is independent open-source software and is not affiliated with
GoPro, Inc.

[Contributing](CONTRIBUTING.md) · [Brand](docs/brand.md) ·
Inspired by [itsankoff/gopro-plus](https://github.com/itsankoff/gopro-plus)
