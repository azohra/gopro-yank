# GoPro Yank identity

## Idea

**Bring your GoPro library home.** GoPro Yank downloads every available
original into a plain local archive, then verifies every saved file with
SHA-256.

The mark (`www/public/favicon.svg`) is a downward arrow landing in an archive
tray with a green verification dot. It avoids a camera illustration and focuses
on the result.

## Voice

- Direct, calm, and conclusive.
- Say what downloaded, what verified, and what still needs attention.
- Prefer `originals`, `archive`, `checksum`, and `verified`.
- Lead with ordinary language; introduce technical terms only when they help
  someone act or trust the result.
- Say `available` or `downloadable` when describing source media. Never imply
  that GoPro makes every cloud item downloadable.
- Avoid backup anxiety, cloud-bashing, and technical theatre.

Primary line: **Bring your GoPro library home.**

Supporting line: **Download every available original. Verify every saved file.**

## Palette

The website, interactive terminal app, and offline HTML report share one light
and dark colour system meeting WCAG AA contrast (`>= 4.5:1`).

| Token | Dark | Light | Role |
|---|---|---|---|
| Ground | `#0B1115` (Night) | `#F4F0E8` (Bone) | Page or terminal background |
| Surface | `#131E24` (Night Raised) | `#FAF8F4` (Paper) | Elevated panels and cards |
| Primary type | `#F4F0E8` (Bone) | `#111A1F` (Ink) | Headings and primary copy |
| Secondary type | `#8FA7B2` (Cloud) | `#495A63` (Slate) | Supporting copy and metadata |
| Rule | `#2B3B44` | `#CFC9BE` | Borders and dividers |
| Yank | `#FF5C35` | `#B83619` | Motion, focus, and primary action |
| Verified | `#58E0B4` | `#0B6E4F` | Successful file checks |
| Amber | `#F2BD5B` | `#8A5300` | Warnings and manual exports |
| Danger | `#FF7B72` | `#B42318` | Errors and destructive actions |

Use Yank sparingly. Reserve Verified for successful checks so warnings (Amber)
and errors (Danger) never become ambiguous.

## Type and layout

Use a modern monospace for commands, paths, hashes, and terminal output. Use
the platform sans-serif for headings and prose. Keep all rendered text legible
(`>= 12px`) and favour generous space, tidy alignment, and visible results over
decoration.

The square mark keeps clear space equal to the status dot. Do not add a camera
body or extra colours.
