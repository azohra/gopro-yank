package archive

import (
	"fmt"
	"html/template"
	"sort"
	"strings"
)

type reportRow struct {
	ID       string
	Filename string
	Status   string
	Reason   string
}

type reportGroup struct {
	Name  string
	Items int
	Bytes int64
}

type reportData struct {
	Verdict      string
	VerdictClass string
	Snapshot     string
	Integrity    string
	Summary      Summary
	Years        []reportGroup
	Types        []reportGroup
	Attention    []reportRow
	Issues       []IntegrityIssue
}

const reportTemplate = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width,initial-scale=1">
<title>GoPro Yank archive report</title>
<style>
:root{
  color-scheme:light dark;
  --bg:#F4F0E8;
  --panel:#FAF8F4;
  --line:#D5D0C6;
  --text:#111A1F;
  --muted:#495A63;
  --yank:#D9431F;
  --verified:#0B6E4F;
  --amber:#9A6700;
}
@media (prefers-color-scheme: dark){
  :root{
    --bg:#0B1115;
    --panel:#131E24;
    --line:#30424B;
    --text:#F4F0E8;
    --muted:#8FA7B2;
    --yank:#FF5C35;
    --verified:#58E0B4;
    --amber:#F2BD5B;
  }
}
*{box-sizing:border-box}
body{margin:0;font:15px/1.6 system-ui,-apple-system,BlinkMacSystemFont,"Segoe UI",sans-serif;background:var(--bg);color:var(--text)}
main{width:min(1080px,calc(100% - 32px));margin:48px auto 80px}
.kicker,code,.mono,.metric strong{font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace}
.kicker{font-size:.82rem;letter-spacing:.08em;color:var(--muted)}
h1{font-size:clamp(2rem,5.5vw,3.4rem);letter-spacing:-.03em;line-height:1.1;margin:.35rem 0 .6rem}
h2{font-size:1.05rem;margin:0 0 12px;letter-spacing:-.01em}
.muted{color:var(--muted)}
.verdict{margin:24px 0;padding:20px 22px;border:1px solid var(--line);border-left:5px solid var(--amber);background:var(--panel);border-radius:10px}
.verdict strong{display:block;font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;font-size:1.05rem;margin-bottom:4px}
.verdict.good{border-left-color:var(--verified)}
.verdict.muted{border-left-color:var(--muted)}
.grid{display:grid;grid-template-columns:repeat(auto-fit,minmax(165px,1fr));gap:12px;margin:20px 0}
.metric,.card{border:1px solid var(--line);background:var(--panel);border-radius:10px;padding:18px}
.metric strong{display:block;font-size:1.6rem;color:var(--verified);line-height:1.25}
.two{display:grid;grid-template-columns:repeat(auto-fit,minmax(300px,1fr));gap:16px;margin:16px 0}
table{width:100%;border-collapse:collapse}
th,td{padding:9px 8px;text-align:left;border-bottom:1px solid var(--line);vertical-align:top}
th{font-size:.82rem;text-transform:uppercase;letter-spacing:.04em;color:var(--muted)}
tbody tr:last-child td{border-bottom:0}
code{color:var(--yank);font-size:.9em;word-break:break-all}
.status{color:var(--amber);font-weight:600}
footer{margin-top:28px;font-size:.9rem;color:var(--muted)}
</style>
</head>
<body>
<main>
  <div class="kicker">GOPRO YANK / ARCHIVE REPORT</div>
  <h1>Your GoPro archive, checked.</h1>
  <p class="muted">Generated from <code>.gopro-yank/manifest.json</code>.</p>

  <section class="verdict {{.VerdictClass}}">
    <strong>{{.Verdict}}</strong>
    <span class="muted">GoPro library list: <span class="mono">{{.Snapshot}}</span> · File check: {{.Integrity}}</span>
  </section>

  <section class="grid">
    <div class="metric"><strong>{{.Summary.Archived}}</strong>archived items</div>
    <div class="metric"><strong>{{.Summary.Files}}</strong>original files</div>
    <div class="metric"><strong>{{human .Summary.Bytes}}</strong>saved</div>
    <div class="metric"><strong>{{.Summary.Manual}}</strong>manual exports</div>
    <div class="metric"><strong>{{.Summary.Blockers}}</strong>need attention</div>
    <div class="metric"><strong>{{.Summary.ReplacedArtifacts}}</strong>prior files kept</div>
  </section>

  <section class="two">
    <div class="card">
      <h2>By year</h2>
      <table>
        <thead><tr><th>Year</th><th>Items</th><th>Size</th></tr></thead>
        <tbody>{{range .Years}}<tr><td class="mono">{{.Name}}</td><td class="mono">{{.Items}}</td><td class="mono">{{human .Bytes}}</td></tr>{{else}}<tr><td colspan="3" class="muted">No items recorded.</td></tr>{{end}}</tbody>
      </table>
    </div>
    <div class="card">
      <h2>By media type</h2>
      <table>
        <thead><tr><th>Type</th><th>Items</th></tr></thead>
        <tbody>{{range .Types}}<tr><td>{{.Name}}</td><td class="mono">{{.Items}}</td></tr>{{else}}<tr><td colspan="2" class="muted">No items recorded.</td></tr>{{end}}</tbody>
      </table>
    </div>
  </section>

  <section class="card">
    <h2>Needs attention</h2>
    <table>
      <thead><tr><th>ID</th><th>Name</th><th>Status</th><th>Reason</th></tr></thead>
      <tbody>{{range .Attention}}<tr><td><code>{{.ID}}</code></td><td>{{.Filename}}</td><td class="status">{{.Status}}</td><td>{{.Reason}}</td></tr>{{else}}<tr><td colspan="4" class="muted">No archive blockers.</td></tr>{{end}}</tbody>
    </table>
  </section>

  <section class="card" style="margin-top:16px">
    <h2>File checks</h2>
    <table>
      <thead><tr><th>ID</th><th>Issue</th><th>Path</th><th>Detail</th></tr></thead>
      <tbody>{{range .Issues}}<tr><td><code>{{.MediaID}}</code></td><td class="mono">{{.Kind}}</td><td class="mono">{{.Path}}</td><td>{{.Message}}</td></tr>{{else}}<tr><td colspan="4" class="muted">No file problems recorded.</td></tr>{{end}}</tbody>
    </table>
  </section>

  <footer>Schema 1. This report verifies the recorded media export; it does not evaluate other GoPro subscription benefits.</footer>
</main>
</body>
</html>
`

var reportTmpl = template.Must(
	template.New("report").Funcs(template.FuncMap{"human": HumanBytes}).Parse(reportTemplate),
)

// RenderReport generates the self-contained offline HTML report at .gopro-yank/report.html.
func RenderReport(a *Archive, verification *VerificationResult) (string, error) {
	a.mu.RLock()
	defer a.mu.RUnlock()

	summary := a.summaryLocked()
	years := map[string]*reportGroup{}
	types := map[string]*reportGroup{}
	attention := []reportRow{}
	recordedIssues := []IntegrityIssue{}
	anyVerified := false
	anyFailed := false

	for _, item := range a.Data.Items {
		if item == nil {
			continue
		}
		date := item.CapturedAt
		if date == "" {
			date = item.CreatedAt
		}
		year := "Unknown"
		if DatePath(date) != "_unsorted" {
			year = date[:4]
		}
		if years[year] == nil {
			years[year] = &reportGroup{Name: year}
		}
		years[year].Items++
		var itemBytes int64
		for _, file := range item.Files {
			itemBytes += file.Size
		}
		years[year].Bytes += itemBytes

		kind := item.MediaType
		if kind == "" {
			kind = "Unknown"
		}
		if types[kind] == nil {
			types[kind] = &reportGroup{Name: kind}
		}
		types[kind].Items++

		if item.Integrity != nil {
			switch item.Integrity.Status {
			case "verified":
				anyVerified = true
			case "failed":
				anyFailed = true
			}
			for _, issue := range item.Integrity.Issues {
				if issue.MediaID == "" {
					issue.MediaID = item.MediaID
				}
				recordedIssues = append(recordedIssues, issue)
			}
		}

		if item.Status != "archived" || (item.Integrity != nil && item.Integrity.Status == "failed") {
			reason := item.Reason
			if reason == "" {
				reason = item.Error
			}
			if reason == "" && item.Integrity != nil && len(item.Integrity.Issues) > 0 {
				reason = item.Integrity.Issues[0].Message
			}
			attention = append(attention, reportRow{
				ID:       item.MediaID,
				Filename: item.Filename,
				Status:   item.Status,
				Reason:   reason,
			})
		}
	}

	sort.Slice(attention, func(i, j int) bool {
		if attention[i].ID != attention[j].ID {
			return attention[i].ID < attention[j].ID
		}
		return attention[i].Filename < attention[j].Filename
	})

	toSlice := func(values map[string]*reportGroup) []reportGroup {
		keys := make([]string, 0, len(values))
		for key := range values {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		result := make([]reportGroup, 0, len(keys))
		for _, key := range keys {
			result = append(result, *values[key])
		}
		return result
	}

	verdict := summary.Verdict(verification)
	var issues []IntegrityIssue
	var integrity string
	if verification != nil {
		issues = append([]IntegrityIssue(nil), verification.Issues...)
		if verification.OK() {
			integrity = "Passed"
		} else {
			integrity = fmt.Sprintf("%d problem(s)", len(issues))
		}
	} else {
		issues = recordedIssues
		switch {
		case len(issues) > 0:
			integrity = fmt.Sprintf("%d recorded problem(s)", len(issues))
		case anyFailed:
			integrity = "Failed (last recorded check)"
		case anyVerified:
			integrity = "Passed (last recorded check)"
		default:
			integrity = "Not yet checked"
		}
	}

	sort.Slice(issues, func(i, j int) bool {
		if issues[i].MediaID != issues[j].MediaID {
			return issues[i].MediaID < issues[j].MediaID
		}
		if issues[i].Path != issues[j].Path {
			return issues[i].Path < issues[j].Path
		}
		if issues[i].Kind != issues[j].Kind {
			return issues[i].Kind < issues[j].Kind
		}
		return issues[i].Message < issues[j].Message
	})

	snapshot := a.Data.LatestSnapshot
	if snapshot == "" {
		snapshot = "None recorded"
	}

	data := reportData{
		Verdict:      verdict.Text,
		VerdictClass: verdict.Tone,
		Snapshot:     snapshot,
		Integrity:    integrity,
		Summary:      summary,
		Years:        toSlice(years),
		Types:        toSlice(types),
		Attention:    attention,
		Issues:       issues,
	}

	var output strings.Builder
	if err := reportTmpl.Execute(&output, data); err != nil {
		return "", err
	}
	return a.ReportPath, AtomicWrite(a.ReportPath, []byte(output.String()), 0o644)
}
