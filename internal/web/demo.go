package web

import (
	"errors"
	"fmt"
	"html"
	"path"
	"sort"
	"strings"

	"github.com/azohra/gopro-yank/internal/archive"
	archsync "github.com/azohra/gopro-yank/internal/sync"
)

const (
	demoGiB          int64 = 1024 * 1024 * 1024
	demoDefaultRoot        = "~/Pictures/GoPro"
	demoExternalRoot       = "/Volumes/LaCie 4TB/GoPro"
)

type demoFolderState struct {
	exists        bool
	archived      int
	archivedBytes int64
	verifiedClean bool
}

type demoSandbox struct {
	root          string
	connected     bool
	items         []archsync.InspectedItem
	folders       map[string]*demoFolderState
	dirs          map[string][]string
	skippedReason map[string]string
	stepDelayMS   int
	idToPath      map[string]string
	pathToID      map[string]string
	nextID        int
}

func (d *demoSandbox) registerDemoPath(p string) string {
	if id, ok := d.pathToID[p]; ok {
		return id
	}
	d.nextID++
	id := fmt.Sprintf("demo-%d", d.nextID)
	d.idToPath[id] = p
	d.pathToID[p] = id
	return id
}

func (d *demoSandbox) resolveDemoID(id string) (string, bool) {
	p, ok := d.idToPath[id]
	return p, ok
}

func newDemoSandbox() *demoSandbox {
	d := &demoSandbox{
		root:      demoDefaultRoot,
		connected: true,
		items:     initialDemoItems(),
		folders: map[string]*demoFolderState{
			demoDefaultRoot: {
				exists:        true,
				archived:      312,
				archivedBytes: 142 * demoGiB,
				verifiedClean: false,
			},
		},
		dirs: map[string][]string{
			"~":                        {"Desktop", "Documents", "Movies", "Pictures"},
			"~/Desktop":                {},
			"~/Documents":              {"Travel"},
			"~/Movies":                 {"Exports"},
			"~/Pictures":               {"GoPro", "Lightroom", "Trips"},
			demoDefaultRoot:            {"2024", "2025", "2026"},
			"/Volumes/LaCie 4TB":       {"Backups", "GoPro"},
			"/Volumes/LaCie 4TB/GoPro": {},
		},
		skippedReason: map[string]string{},
		stepDelayMS:   120,
		idToPath:      map[string]string{},
		pathToID:      map[string]string{},
	}
	for _, p := range []string{"~", "~/Desktop", "~/Documents", "~/Movies", "~/Pictures", demoDefaultRoot, "/Volumes/LaCie 4TB", demoExternalRoot} {
		d.registerDemoPath(p)
	}
	return d
}

func initialDemoItems() []archsync.InspectedItem {
	const mb = int64(1024 * 1024)
	return []archsync.InspectedItem{
		{ID: "gp-847", Filename: "GX010847.MP4", MediaType: "Video", CapturedDate: "2026-07-28", FileSize: 1840 * mb, Status: "ready"},
		{ID: "gp-846", Filename: "GX010846.MP4", MediaType: "Video", CapturedDate: "2026-07-28", FileSize: 1420 * mb, Status: "ready"},
		{ID: "gp-844", Filename: "GOPR0844.JPG", MediaType: "Photo", CapturedDate: "2026-07-27", FileSize: 7 * mb, Status: "ready"},
		{ID: "gp-843", Filename: "GOPR0843.JPG", MediaType: "Photo", CapturedDate: "2026-07-27", FileSize: 6 * mb, Status: "ready"},
		{ID: "gp-840", Filename: "Coastline Highlight", MediaType: "MultiClipEdit", CapturedDate: "2026-07-24", FileSize: 318 * mb, Status: "manual", Reason: "MultiClipEdit requires manual export"},
		{ID: "gp-839", Filename: "GX020839.MP4", MediaType: "Video", CapturedDate: "2026-07-21", FileSize: 2150 * mb, Status: "ready"},
		{ID: "gp-835", Filename: "GX010835.MP4", MediaType: "Video", CapturedDate: "2026-07-18", FileSize: 980 * mb, Status: "ready"},
		{ID: "gp-831", Filename: "GOPR0831.JPG", MediaType: "Photo", CapturedDate: "2026-07-15", FileSize: 8 * mb, Status: "ready"},
		{ID: "gp-828", Filename: "GX010828.MP4", MediaType: "Video", CapturedDate: "2026-06-30", FileSize: 1640 * mb, Status: "ready"},
		{ID: "gp-822", Filename: "GOPR0822.JPG", MediaType: "Photo", CapturedDate: "2026-06-22", FileSize: 5 * mb, Status: "ready"},
		{ID: "gp-819", Filename: "GX010819.MP4", MediaType: "Video", CapturedDate: "2026-06-14", FileSize: 1290 * mb, Status: "ready"},
		{ID: "gp-815", Filename: "GOPR0815.JPG", MediaType: "Photo", CapturedDate: "2026-05-29", FileSize: 7 * mb, Status: "ready"},
		{ID: "gp-760", Filename: "Alpine Ridge Edit", MediaType: "MultiClipEdit", CapturedDate: "2025-11-12", FileSize: 412 * mb, Status: "manual", Reason: "MultiClipEdit requires manual export"},
		{ID: "gp-701", Filename: "GX010701.MP4", MediaType: "Video", CapturedDate: "2025-09-08", FileSize: 1120 * mb, Status: "repair", Reason: "SHA-256 does not match"},
		{ID: "gp-612", Filename: "GX010612.MP4", MediaType: "Video", CapturedDate: "2025-08-19", FileSize: 1560 * mb, Status: "archived"},
		{ID: "gp-609", Filename: "GOPR0609.JPG", MediaType: "Photo", CapturedDate: "2025-08-19", FileSize: 6 * mb, Status: "archived"},
		{ID: "gp-588", Filename: "GX010588.MP4", MediaType: "Video", CapturedDate: "2024-09-03", FileSize: 1930 * mb, Status: "archived"},
		{ID: "gp-550", Filename: "Summer Surf Recap", MediaType: "MultiClipEdit", CapturedDate: "2024-07-14", FileSize: 286 * mb, Status: "manual", Reason: "MultiClipEdit requires manual export"},
		{ID: "gp-541", Filename: "GOPR0541.JPG", MediaType: "Photo", CapturedDate: "2024-07-10", FileSize: 5 * mb, Status: "archived"},
		{ID: "gp-490", Filename: "GX010490.MP4", MediaType: "Video", CapturedDate: "2023-05-22", FileSize: 1410 * mb, Status: "archived"},
		{ID: "gp-412", Filename: "GOPR0412.JPG", MediaType: "Photo", CapturedDate: "2022-08-11", FileSize: 5 * mb, Status: "archived"},
		{ID: "gp-340", Filename: "Winter Powder Reel", MediaType: "MultiClipEdit", CapturedDate: "2021-02-19", FileSize: 364 * mb, Status: "manual", Reason: "MultiClipEdit requires manual export"},
		{ID: "gp-305", Filename: "GX010305.MP4", MediaType: "Video", CapturedDate: "2020-07-04", FileSize: 890 * mb, Status: "archived"},
		{ID: "gp-104", Filename: "GOPR0104.JPG", MediaType: "Photo", CapturedDate: "2018-06-14", FileSize: 4 * mb, Status: "archived"},
	}
}

func (d *demoSandbox) currentFolder() *demoFolderState {
	st, ok := d.folders[d.root]
	if !ok {
		return &demoFolderState{}
	}
	return st
}

func (d *demoSandbox) freeBytesFor(p string) int64 {
	if strings.HasPrefix(p, "/Volumes/LaCie 4TB") {
		return 2810 * demoGiB
	}
	return 412 * demoGiB
}

func (d *demoSandbox) manualCount() int {
	return 4 + len(d.skippedReason)
}

func (d *demoSandbox) skippedBytes() int64 {
	var total int64
	for _, item := range d.items {
		if _, ok := d.skippedReason[item.ID]; ok {
			total += item.FileSize
		}
	}
	return total
}

func (d *demoSandbox) inspection() archsync.LibraryInspection {
	const total = 847
	const totalBytes = 386 * demoGiB
	folder := d.currentFolder()
	manual := d.manualCount()

	archived := 0
	archivedBytes := int64(0)
	if folder.exists {
		archived = folder.archived
		archivedBytes = folder.archivedBytes
	}
	remaining := total - archived - manual
	if remaining < 0 {
		remaining = 0
	}
	remainingBytes := totalBytes - archivedBytes - d.skippedBytes()
	if remaining == 0 || remainingBytes < 0 {
		remainingBytes = 0
	}

	items := make([]archsync.InspectedItem, 0, len(d.items))
	for _, base := range d.items {
		item := base
		if reason, skipped := d.skippedReason[item.ID]; skipped {
			item.Status = "manual"
			item.Reason = reason
		} else if item.MediaType == "MultiClipEdit" {
			item.Status = "manual"
		} else if !folder.exists {
			item.Status = "ready"
			item.Reason = ""
		} else if remaining == 0 {
			item.Status = "archived"
			item.Reason = ""
		} else if item.Status == "repair" && folder.verifiedClean {
			item.Status = "archived"
			item.Reason = ""
		}
		items = append(items, item)
	}

	return archsync.LibraryInspection{
		Total:          total,
		TotalBytes:     totalBytes,
		Archived:       archived,
		ArchivedBytes:  archivedBytes,
		Remaining:      remaining,
		RemainingBytes: remainingBytes,
		Manual:         manual,
		Earliest:       "2018-06-14",
		Latest:         "2026-07-28",
		Types:          map[string]int{"Photo": 493, "Video": 350, "MultiClipEdit": 4},
		ArchiveRoot:    d.root,
		Items:          items,
	}
}

func (d *demoSandbox) archiveInfo() ArchiveInfo {
	folder := d.currentFolder()
	if !folder.exists {
		return ArchiveInfo{
			Verdict:     "NO MEDIA ARCHIVED",
			VerdictTone: "muted",
		}
	}
	manual := d.manualCount()
	blockers := 0
	if !folder.verifiedClean {
		blockers = 1
	}
	summary := archive.Summary{
		Archived: folder.archived,
		Manual:   manual,
		Files:    folder.archived,
		Blockers: blockers,
		Bytes:    folder.archivedBytes,
	}
	verdict := summary.Verdict(nil)
	return ArchiveInfo{
		Exists:      true,
		HasReport:   true,
		Archived:    summary.Archived,
		Manual:      summary.Manual,
		Files:       summary.Files,
		Blockers:    summary.Blockers,
		Bytes:       summary.Bytes,
		Verdict:     verdict.Text,
		VerdictTone: verdict.Tone,
	}
}

func (d *demoSandbox) listFS(id string) (FSListing, error) {
	target := d.root
	if strings.TrimSpace(id) != "" {
		resolved, ok := d.resolveDemoID(id)
		if !ok {
			return FSListing{}, errors.New("unknown folder")
		}
		target = resolved
	}
	// Walk up to nearest existing simulated directory.
	for {
		if _, ok := d.dirs[target]; ok {
			break
		}
		parent := demoParentPath(target)
		if parent == "" {
			target = "~"
			break
		}
		target = parent
	}

	childNames := append([]string(nil), d.dirs[target]...)
	sort.Slice(childNames, func(i, j int) bool {
		return strings.ToLower(childNames[i]) < strings.ToLower(childNames[j])
	})

	entries := make([]DirEntry, 0, len(childNames))
	for _, name := range childNames {
		childPath := demoJoinPath(target, name)
		st := d.folders[childPath]
		entries = append(entries, DirEntry{
			ID:         d.registerDemoPath(childPath),
			Name:       name,
			Path:       childPath,
			HasArchive: st != nil && st.exists,
		})
	}

	parent := demoParentPath(target)
	parentID := ""
	if parent != "" {
		parentID = d.registerDemoPath(parent)
	}

	return FSListing{
		ID:       d.registerDemoPath(target),
		Path:     target,
		ParentID: parentID,
		Parent:   parent,
		Volumes: []VolumeInfo{
			{ID: d.registerDemoPath("~"), Name: "Home", Path: "~", FreeBytes: 412 * demoGiB, FreeKnown: true},
			{ID: d.registerDemoPath("~/Pictures"), Name: "Pictures", Path: "~/Pictures", FreeBytes: 412 * demoGiB, FreeKnown: true},
			{ID: d.registerDemoPath("/Volumes/LaCie 4TB"), Name: "LaCie 4TB", Path: "/Volumes/LaCie 4TB", FreeBytes: 2810 * demoGiB, FreeKnown: true},
		},
		Dirs:      entries,
		FreeBytes: d.freeBytesFor(target),
		FreeKnown: true,
	}, nil
}

func (d *demoSandbox) mkdirFS(parentID, name string) (string, string, error) {
	if err := validateDirName(name); err != nil {
		return "", "", err
	}
	parent, ok := d.resolveDemoID(parentID)
	if !ok {
		return "", "", errors.New("parent folder does not exist")
	}
	children, ok := d.dirs[parent]
	if !ok {
		return "", "", errors.New("parent folder does not exist")
	}
	for _, existing := range children {
		if strings.EqualFold(existing, name) {
			return "", "", errors.New("folder already exists")
		}
	}
	child := demoJoinPath(parent, name)
	d.dirs[parent] = append(children, name)
	d.dirs[child] = []string{}
	return d.registerDemoPath(child), child, nil
}

func (d *demoSandbox) skipItem(id, reason string) error {
	id = strings.TrimSpace(id)
	reason = strings.TrimSpace(reason)
	if id == "" || reason == "" {
		return errors.New("item ID and reason are required")
	}
	folder := d.currentFolder()
	for _, item := range d.items {
		if item.ID != id {
			continue
		}
		if folder.exists && item.Status == "archived" {
			return fmt.Errorf("cannot skip an archived item: %s", id)
		}
		d.skippedReason[id] = reason
		return nil
	}
	return fmt.Errorf("unknown media ID: %s", id)
}

func (d *demoSandbox) completeArchive() (ArchiveInfo, archive.VerificationResult) {
	manual := d.manualCount()
	archived := 847 - manual
	savedBytes := max(int64(0), 386*demoGiB-d.skippedBytes())
	d.folders[d.root] = &demoFolderState{
		exists:        true,
		archived:      archived,
		archivedBytes: savedBytes,
		verifiedClean: true,
	}
	info := d.archiveInfo()
	verification := archive.VerificationResult{
		CheckedItems: archived,
		CheckedFiles: archived,
		CheckedBytes: savedBytes,
	}
	return info, verification
}

func (d *demoSandbox) verify() (ArchiveInfo, archive.VerificationResult, error) {
	folder := d.currentFolder()
	if !folder.exists {
		return ArchiveInfo{}, archive.VerificationResult{}, fmt.Errorf("no portable archive at %s", d.root)
	}
	verification := archive.VerificationResult{
		CheckedItems: folder.archived,
		CheckedFiles: folder.archived,
		CheckedBytes: folder.archivedBytes,
	}
	if !folder.verifiedClean {
		verification.Issues = []archive.IntegrityIssue{
			{
				MediaID: "gp-701",
				Kind:    "checksum",
				Path:    "2025/09/08/GX010701.MP4",
				Message: "SHA-256 does not match",
			},
		}
	}
	return d.archiveInfo(), verification, nil
}

func (d *demoSandbox) deleteArchive() (archive.DeleteResult, error) {
	folder := d.currentFolder()
	if !folder.exists {
		return archive.DeleteResult{}, errors.New("no GoPro Yank archive was found in that folder")
	}
	res := archive.DeleteResult{
		RemovedFiles: folder.archived,
		RemovedBytes: folder.archivedBytes,
	}
	delete(d.folders, d.root)
	return res, nil
}

func (d *demoSandbox) reportHTML() string {
	info := d.archiveInfo()
	issueRows := `<tr><td colspan="4" class="muted">No file problems recorded.</td></tr>`
	integrity := "Passed"
	if info.Blockers > 0 {
		integrity = "1 recorded problem(s)"
		issueRows = `<tr><td><code>gp-701</code></td><td class="mono">checksum</td><td class="mono">2025/09/08/GX010701.MP4</td><td>SHA-256 does not match</td></tr>`
	}
	return fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>GoPro Yank archive report (offline demo)</title>
<style>
:root{color-scheme:light dark;--bg:#F4F0E8;--panel:#FAF8F4;--line:#CFC9BE;--text:#111A1F;--muted:#495A63;--yank:#B83619;--verified:#0B6E4F;--amber:#8A5300}
@media (prefers-color-scheme:dark){:root{--bg:#0B1115;--panel:#131E24;--line:#2B3B44;--text:#F4F0E8;--muted:#8FA7B2;--yank:#FF5C35;--verified:#58E0B4;--amber:#F2BD5B}}
*{box-sizing:border-box}
body{margin:0;font:15px/1.6 system-ui,-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;background:var(--bg);color:var(--text)}
main{width:min(980px,calc(100%% - 32px));margin:40px auto 72px}
.kicker,code,.mono,.metric strong{font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace}
.kicker{font-size:13px;letter-spacing:.08em;color:var(--muted)}
h1{font-size:clamp(1.8rem,4.5vw,2.6rem);letter-spacing:-.03em;line-height:1.15;margin:.35rem 0 .6rem}
h2{font-size:16px;margin:0 0 12px}
.muted{color:var(--muted)}
.verdict{margin:20px 0;padding:18px 20px;border:1px solid var(--line);border-left:5px solid var(--amber);background:var(--panel);border-radius:10px}
.verdict.good{border-left-color:var(--verified)}
.verdict.muted{border-left-color:var(--muted)}
.verdict strong{display:block;font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;font-size:16px;margin-bottom:4px}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(160px,1fr));gap:12px;margin:20px 0}
.metric,.card{border:1px solid var(--line);background:var(--panel);border-radius:10px;padding:16px}
.metric strong{display:block;font-size:24px;color:var(--verified);line-height:1.25}
table{width:100%%;border-collapse:collapse}
th,td{padding:10px 8px;text-align:left;border-bottom:1px solid var(--line);vertical-align:top}
th{font-size:13px;text-transform:uppercase;letter-spacing:.04em;color:var(--muted)}
tbody tr:last-child td{border-bottom:0}
code{color:var(--yank);font-size:14px}
footer{margin-top:24px;font-size:13px;color:var(--muted)}
</style>
</head>
<body>
<main>
  <div class="kicker">GOPRO YANK / OFFLINE DEMO REPORT</div>
  <h1>Your GoPro archive, checked.</h1>
  <p class="muted">Sample report for <code>%s</code>. No local files or cloud accounts were touched.</p>
  <section class="verdict %s">
    <strong>%s</strong>
    <span class="muted">File check: %s</span>
  </section>
  <section class="grid">
    <div class="metric"><strong>%d</strong>archived originals</div>
    <div class="metric"><strong>%d</strong>saved files</div>
    <div class="metric"><strong>%s</strong>saved</div>
    <div class="metric"><strong>%d</strong>manual exports</div>
    <div class="metric"><strong>%d</strong>need attention</div>
  </section>
  <section class="card">
    <h2>File checks</h2>
    <table>
      <thead><tr><th>ID</th><th>Issue</th><th>Path</th><th>Detail</th></tr></thead>
      <tbody>%s</tbody>
    </table>
  </section>
  <footer>Offline demo mode. Real runs write a portable report to <code>.gopro-yank/report.html</code>.</footer>
</main>
</body>
</html>`,
		html.EscapeString(d.root),
		html.EscapeString(info.VerdictTone),
		html.EscapeString(info.Verdict),
		html.EscapeString(integrity),
		info.Archived,
		info.Files,
		html.EscapeString(archive.HumanBytes(info.Bytes)),
		info.Manual,
		info.Blockers,
		issueRows,
	)
}

func demoParentPath(p string) string {
	switch p {
	case "~", "/":
		return ""
	case "/Volumes/LaCie 4TB":
		return ""
	}
	if strings.HasPrefix(p, "~/") {
		parent := path.Dir(strings.TrimPrefix(p, "~/"))
		if parent == "." || parent == "/" {
			return "~"
		}
		return "~/" + parent
	}
	parent := path.Dir(p)
	if parent == p || parent == "." {
		return ""
	}
	return parent
}

func demoJoinPath(parent, name string) string {
	if parent == "~" {
		return "~/" + name
	}
	if parent == "/" {
		return "/" + name
	}
	return parent + "/" + name
}
