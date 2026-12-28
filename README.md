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

GoPro Yank is an open-source app for inspecting your GoPro cloud library,
choosing where it should live, and downloading all available originals into a
plain folder. Every saved file is checked with SHA-256. Nothing is deleted from
GoPro.

## Install

macOS (Apple Silicon) and Linux:

```sh
curl -fsSL https://gopro-yank.azohra.com/install.sh | sh && "$HOME/.local/bin/gopro-yank"
```

Windows (PowerShell):

```powershell
irm https://gopro-yank.azohra.com/install.ps1 | iex
```

Each install script selects the build for your computer, checks its SHA-256
digest against the published `checksums.txt`, installs `gopro-yank`, and opens
the app in your browser.

With Homebrew:

```sh
brew install --cask azohra/tools/gopro-yank
gopro-yank
```

Running `gopro-yank` starts a local loopback web server and opens the app in
your browser. It walks you through connecting GoPro, reviewing your library,
choosing a folder or external drive, and confirming the download.

Want an offline tour first? Run `gopro-yank --demo` to explore with sample data
and no account.

![GoPro Yank local web app showing the offline demo library](docs/app.png)

## Look first. Download second.

1. Sign in on GoPro's website (or paste your `gp_access_token` / `Cookie:`
   header in the app if you use Safari or Firefox). GoPro Yank never sees your
   password.
2. Review capture dates, media types, total size, what is already archived, and
   what still needs a manual export.
3. Pick a folder or external drive with the built-in folder browser and confirm
   the download size and free space.
4. GoPro Yank downloads the available originals with live progress and checks
   every saved file.

Stop whenever you like. Completed files stay recorded, canceled downloads do
not pollute the manifest, and the next run picks up what remains.

## Just a folder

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

Put it on your computer or an external drive. Move it, copy it, or inspect it
without GoPro Yank. Your login stays on the computer where you connected it.

To clear a local archive, choose **Delete local archive** in the app and type
`DELETE`. GoPro Yank validates every manifest path before removing anything,
deletes only the files it recorded, and leaves cloud media, unrelated files,
and the archive folder untouched.

## What “complete” means

`DOWNLOADABLE MEDIA EXPORT COMPLETE` means every downloadable original in the
latest library snapshot is present and has passed its checks.

GoPro does not publish original camera checksums, so GoPro Yank hashes each
file as it enters the archive and checks against that SHA-256 digest afterward.
GoPro `MultiClipEdit` timelines cannot be downloaded as originals and remain
listed for manual export.

## Command line

Over SSH or in scripts, every operation is available directly from the command
line (bare `gopro-yank` prints CLI usage when no desktop session is present):

```sh
gopro-yank library
gopro-yank archive --out /Volumes/Photos/GoPro
gopro-yank verify --out /Volumes/Photos/GoPro
gopro-yank status --out /Volumes/Photos/GoPro
gopro-yank list --out /Volumes/Photos/GoPro --pending
gopro-yank report --out /Volumes/Photos/GoPro --open
gopro-yank skip --out /Volumes/Photos/GoPro --reason "Exported manually" <media-id>
```

Run `gopro-yank <command> --help` for options. On a machine without a browser,
use `gopro-yank login --no-browser` (it accepts a raw `gp_access_token` or a
pasted `Cookie:` header), or start the web app without launching a browser via
`gopro-yank --no-browser`. Environment-based setups can start from
[`.env.example`](.env.example). The older `pull` command stays as an alias for
`archive`.

## Manual downloads

Download an archive directly from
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
