# Contributing

The repository is a Go module at the root and a Vite website in `www/`. The Go
executable embeds its local web UI via `go:embed` and does not require Node.js
or CGO at runtime or build time.

```sh
mise run check
mise run dev
mise run www:dev
```

The demo is offline and sandboxed. Tests use fixtures and local
`httptest.Server` instances; never hit a real GoPro account in tests.

## Code map

| Area | Location |
|---|---|
| Entry point and signal handling | [`cmd/gopro-yank/`](cmd/gopro-yank/) |
| GoPro API client, browser login, credentials | [`internal/gopro/`](internal/gopro/) |
| Archive manifest, verification, extraction, deletion, report | [`internal/archive/`](internal/archive/) |
| Shared inspect, archive, and verify workflows | [`internal/sync/`](internal/sync/) |
| Embedded localhost web UI and API | [`internal/web/`](internal/web/) |
| Command-line interface and guidance tests | [`internal/cli/`](internal/cli/) |
| Website and install scripts | [`www/`](www/) |
| Release packaging | [`.goreleaser.yaml`](.goreleaser.yaml) |

Keep core behaviour in `internal/sync` and `internal/archive` so the web UI and
CLI always agree.

## Safety contracts

- Library inspection never writes to disk or downloads media.
- Downloads require confirmation in the web UI; cloud media is never deleted.
- Stopping an archive run safely cancels in-flight work without marking
  canceled items as failed in `manifest.json`.
- Local deletion validates every manifest path through `archive.SecureJoin`
  before removing anything, preserving unrelated files and the archive root.
- Credentials stay local with mode `0600`; secret tokens stay out of logs,
  snapshots, fixtures, archive output, and commits.
- The local web UI binds strictly to `127.0.0.1`, passes a per-session random
  token in the URL fragment (`#token=`) for `Authorization: Bearer` requests
  (zero cookies), isolates folder navigation to server-issued directory IDs and
  `os.OpenRoot`, validates `Host`, `Origin`, and `X-GoPro-Yank` on mutations,
  and keeps `--demo` completely sandboxed from the host filesystem.
- Completion covers downloadable originals; unavailable items remain visible.

Route archive-relative paths through `archive.SecureJoin` and write manifests,
checksums, snapshots, and credentials through `archive.AtomicWrite`. Use
`t.TempDir()` for filesystem tests and `httptest.Server` for network tests.

## Validation

```sh
mise run format
mise run check
mise run dist
mise run changelog
```

`mise run check` validates `mise.toml` tasks, checks `gofmt`, runs `go vet`,
`golangci-lint`, race-enabled Go tests, and cross-OS builds (`linux/amd64`,
`windows/amd64`), then builds `www/`, checks `install.sh` syntax, runs the
installer and built-site tests, and runs `wrangler deploy --dry-run`.

`mise run dist` runs goreleaser as a snapshot so every release archive,
`checksums.txt`, and the Homebrew cask land in `dist/` without publishing. CI
runs both `mise run check` and `mise run dist` on every pull request.

Tasks declare their inputs and cache successful results by content hash: the Go
files and root docs are one partition, `www/` is the other, and `mise.toml`
invalidates both. Pull requests restore the cache written by `main`, so a
website change skips Go checks and a Go change skips website checks.

`mise run www:dev` starts Vite with live reload. `mise run www:build` outputs
`www/dist/`, copying files in `www/public/` unchanged. Review visual changes in
light and dark themes across phone, tablet, and desktop widths before merging.

Keep `README.md` user-focused and update `docs/brand.md` only for shared voice
or visual tokens. `mise.toml` owns executable CI and publishing steps; GitHub
workflows own triggers, permissions, credentials, and runners.

## Releases

`release-drafter` maintains one draft release on GitHub. The `skip-changelog`
label excludes a pull request from both release notes and version calculation,
including titles with a `!` marker. `build`, `chore`, `ci`, `docs`, `style`,
and `test` titles receive that label automatically.

For included changes, labels group features under Added and fixes under Fixed.
`feat` advances the minor version, `fix` advances the patch, and `!` advances
the major version.

Publishing the draft creates the tag and triggers the Release workflow
(`mise run release`): goreleaser builds the macOS, Linux, and Windows archives
with the tag version, writes `checksums.txt`, attaches them to the release, and
opens a pull request in `azohra/homebrew-tools` with the generated cask using a
token minted from the Bosun app.

The version lives only in the tag. Nothing in the tree changes for a release.

## Website

Every merge to `main` that touches `www/` triggers the Deploy website workflow,
running `mise run www:check` followed by `mise run www:deploy`, which deploys
`www/dist` to Cloudflare tagged with the short commit SHA. To roll back, run
`wrangler rollback` or redeploy an earlier commit.
