package tui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"

	"github.com/azohra/gopro-yank/internal/archive"
)

type styles struct {
	title, tagline, section, primary, muted     lipgloss.Style
	selected, action, good, warning, bad, panel lipgloss.Style
	badge                                       lipgloss.Style
}

func newStyles(dark bool) styles {
	choose := lipgloss.LightDark(dark)
	bone := choose(lipgloss.Color("#182126"), lipgloss.Color("#F4F0E8"))
	cloud := choose(lipgloss.Color("#536872"), lipgloss.Color("#8FA7B2"))
	rule := choose(lipgloss.Color("#B7C4CA"), lipgloss.Color("#30424B"))
	yank := lipgloss.Color("#FF5C35")
	verified := choose(lipgloss.Color("#087F5B"), lipgloss.Color("#58E0B4"))
	amber := choose(lipgloss.Color("#9A6700"), lipgloss.Color("#F4BF50"))
	red := choose(lipgloss.Color("#B42318"), lipgloss.Color("#FF7B72"))
	badgeBg := choose(lipgloss.Color("#FFF3CD"), lipgloss.Color("#2A2212"))
	return styles{
		title:    lipgloss.NewStyle().Bold(true).Foreground(bone),
		tagline:  lipgloss.NewStyle().Foreground(cloud),
		section:  lipgloss.NewStyle().Bold(true).Foreground(cloud),
		primary:  lipgloss.NewStyle().Foreground(bone),
		muted:    lipgloss.NewStyle().Foreground(cloud),
		selected: lipgloss.NewStyle().Bold(true).Foreground(yank),
		action:   lipgloss.NewStyle().Foreground(yank),
		good:     lipgloss.NewStyle().Foreground(verified),
		warning:  lipgloss.NewStyle().Foreground(amber),
		bad:      lipgloss.NewStyle().Foreground(red),
		badge:    lipgloss.NewStyle().Bold(true).Foreground(amber).Background(badgeBg).Padding(0, 1),
		panel:    lipgloss.NewStyle().Border(lipgloss.RoundedBorder()).BorderForeground(rule).Padding(1, 2),
	}
}

func formatVersion(version string) string {
	v := strings.TrimSpace(version)
	if v == "" || v == "dev" {
		return "dev"
	}
	if strings.HasPrefix(v, "v") {
		return v
	}
	if v[0] >= '0' && v[0] <= '9' {
		return "v" + v
	}
	return v
}

func (m model) render() string {
	s := newStyles(m.dark)
	width := m.width
	if width == 0 {
		width = 80
	}
	contentWidth := max(42, min(86, width-6))

	headerLine := s.title.Render("↓  GOPRO YANK") + s.muted.Render("  "+formatVersion(m.version))
	if m.demo {
		headerLine += "  " + s.badge.Render("OFFLINE DEMO")
	}
	header := headerLine + "\n" + s.tagline.Render("Bring your GoPro library home.")

	body := ""
	switch m.screen {
	case screenHome:
		body = m.renderHome(s)
	case screenLibrary:
		body = m.renderLibrary(s)
	case screenConfirm:
		body = m.renderConfirm(s)
	case screenPath:
		body = m.renderPath(s)
	case screenProgress:
		body = m.renderProgress(s)
	case screenResult:
		body = m.renderResult(s)
	case screenDeleteConfirm:
		body = m.renderDeleteConfirm(s)
	case screenError:
		body = m.renderError(s)
	}
	if m.busy && m.screen != screenProgress {
		body += "\n\n" + s.action.Render(m.spinner.View()+" "+m.busyText)
	}
	if m.status != "" && m.screen == screenHome {
		body += "\n\n" + s.good.Render("✓ "+m.status)
	}
	content := header + "\n\n" + s.panel.Width(contentWidth).Render(body)

	var footer string
	switch {
	case m.screen == screenHome && !m.busy:
		footer = "↑/↓ move   enter choose   e folder   q quit"
	case m.screen == screenPath:
		footer = "enter save folder   esc cancel   ctrl+c quit"
	case m.screen == screenDeleteConfirm && !m.busy:
		footer = "enter delete local archive   esc cancel   ctrl+c quit"
	case m.busy:
		footer = "esc / ctrl+c stop safely"
	default:
		footer = "enter continue   esc back   q quit"
	}
	return lipgloss.NewStyle().Margin(1, 2).Render(content + "\n\n" + s.muted.Render(footer))
}

func (m model) renderHome(s styles) string {
	account := s.warning.Render("Not connected")
	if m.connected {
		account = s.good.Render("✓ Connected on this computer")
	}
	archiveLine := s.muted.Render("No archive yet")
	if m.archive != nil && m.archive.Exists {
		summary := m.archive.Summary()
		archiveLine = s.primary.Render(fmt.Sprintf("%d originals · %s saved", summary.Archived, archive.HumanBytes(summary.Bytes)))
		if summary.Blockers > 0 {
			archiveLine += s.warning.Render(fmt.Sprintf(" · %d need attention", summary.Blockers))
		}
	}

	sections := s.section.Render("ACCOUNT") + "\n" + account + "\n\n" +
		s.section.Render("ARCHIVE") + "\n" + archiveLine + "\n" + s.muted.Render(m.archiveRoot) + "\n\n" +
		s.section.Render("WHAT WOULD YOU LIKE TO DO?")
	lines := []string{sections}

	actions := m.homeActions()
	cursor := m.cursor
	if cursor < 0 {
		cursor = 0
	}
	if len(actions) > 0 && cursor >= len(actions) {
		cursor = len(actions) - 1
	}

	labelStyle := s.primary.Width(26)
	selectedLabelStyle := s.selected.Width(26)
	for index, act := range actions {
		pointer := "  "
		label := labelStyle.Render(act.label)
		if index == cursor {
			pointer = s.selected.Render("› ")
			label = selectedLabelStyle.Render(act.label)
		}
		lines = append(lines, pointer+label+" "+s.muted.Render(act.help))
	}
	return strings.Join(lines, "\n")
}

func (m model) renderLibrary(s styles) string {
	if m.inspection == nil {
		return s.warning.Render("Library information is not available yet.")
	}
	i := *m.inspection
	dateRange := ""
	if i.Earliest != "" {
		dateRange = fmt.Sprintf(" · %s to %s", i.Earliest, i.Latest)
	}
	lines := []string{
		s.section.Render("GOPRO LIBRARY"),
		s.primary.Render(fmt.Sprintf("%d originals · %s%s", i.Total, archive.HumanBytes(i.TotalBytes), dateRange)),
		"",
	}
	for _, name := range sortedTypeNames(i.Types) {
		lines = append(lines, fmt.Sprintf("%-22s %6d", name, i.Types[name]))
	}
	lines = append(lines,
		"",
		s.section.Render("ARCHIVE PLAN"),
		fmt.Sprintf("Already archived       %6d", i.Archived),
		fmt.Sprintf("Ready to archive       %6d  %s", i.Remaining, archive.HumanBytes(i.RemainingBytes)),
		fmt.Sprintf("Need manual export     %6d", i.Manual),
		s.muted.Render(m.archiveRoot),
		"",
	)
	if i.Remaining == 0 {
		lines = append(lines,
			s.good.Render("Archive is up to date. Nothing was downloaded."),
			"",
			s.action.Render("enter")+" update snapshot & verify    "+s.action.Render("e")+" change folder    "+s.muted.Render("esc back"),
		)
	} else {
		lines = append(lines,
			s.good.Render("Nothing was downloaded."),
			"",
			s.action.Render("enter")+" archive this library    "+s.action.Render("e")+" change folder    "+s.muted.Render("esc back"),
		)
	}
	return strings.Join(lines, "\n")
}

func (m model) renderConfirm(s styles) string {
	if m.inspection == nil {
		return s.warning.Render("View the library before starting an archive.")
	}
	i := *m.inspection
	available := "unknown"
	if free, ok := archive.FreeDiskBytes(m.archiveRoot); ok {
		available = archive.HumanBytes(free)
	}
	prompt := "GoPro Yank will download and verify every available original."
	actionLabel := " start archiving"
	if i.Remaining == 0 {
		prompt = "Archive is up to date. GoPro Yank will refresh your library snapshot and verify saved files."
		actionLabel = " verify archive"
	}
	lines := []string{
		s.section.Render("START ARCHIVING?"),
		"",
		fmt.Sprintf("Originals to archive    %d", i.Remaining),
		fmt.Sprintf("Download size           %s", archive.HumanBytes(i.RemainingBytes)),
		fmt.Sprintf("Space available         %s", available),
		fmt.Sprintf("Folder                  %s", m.archiveRoot),
		"",
		s.primary.Render(prompt),
		s.good.Render("It never deletes cloud or archived media."),
		"",
		s.action.Render("enter") + actionLabel + "    " + s.action.Render("e") + " change folder    " + s.muted.Render("esc cancel"),
	}
	return strings.Join(lines, "\n")
}

func (m model) renderPath(s styles) string {
	message := s.section.Render("WHERE SHOULD THE ARCHIVE LIVE?") + "\n\n" + m.pathInput.View()
	if m.pathInput.Err != nil {
		message += "\n\n" + s.bad.Render(m.pathInput.Err.Error())
	}
	message += "\n\n" + s.muted.Render("Use a local folder or mounted external drive.")
	return message
}

func (m model) renderProgress(s styles) string {
	lines := []string{
		s.section.Render("ARCHIVING"),
		s.action.Render(m.spinner.View() + " " + m.busyText),
		"",
		m.progress.View(),
	}

	var stats []string
	if m.progressTotal > 0 {
		pct := (m.progressCurrent * 100) / m.progressTotal
		stats = append(stats, fmt.Sprintf("%d / %d (%d%%)", m.progressCurrent, m.progressTotal, pct))
	}
	if m.progressBytes > 0 {
		stats = append(stats, archive.HumanBytes(m.progressBytes))
	}
	if !m.progressStart.IsZero() {
		stats = append(stats, time.Since(m.progressStart).Round(time.Second).String())
	}
	if len(stats) > 0 {
		lines = append(lines, s.muted.Render(strings.Join(stats, " · ")))
	}

	if len(m.recent) > 0 {
		lines = append(lines, "", s.section.Render("RECENT"))
		for _, result := range m.recent {
			switch result.Status {
			case "ok":
				lines = append(lines, s.good.Render("✓")+" "+result.MediaID+"  "+archive.HumanBytes(result.Bytes))
			case "skip":
				lines = append(lines, s.muted.Render("·")+" "+result.MediaID+"  already archived")
			case "canceled":
				lines = append(lines, s.muted.Render("–")+" "+result.MediaID+"  stopped")
			default:
				lines = append(lines, s.bad.Render("✗")+" "+result.MediaID+"  "+result.Info)
			}
		}
	}
	if m.status != "" {
		lines = append(lines, "", s.warning.Render(m.status))
	} else {
		lines = append(lines, "", s.muted.Render("You can stop safely and continue later."))
	}
	return strings.Join(lines, "\n")
}

func (m model) renderResult(s styles) string {
	summary, verification, reportPath, failures := m.activeResult()
	verdict := summary.Verdict(&verification)
	var verdictRendered string
	switch verdict.Tone {
	case "good":
		verdictRendered = s.good.Render(verdict.Text)
	case "muted":
		verdictRendered = s.muted.Render(verdict.Text)
	default:
		verdictRendered = s.warning.Render(verdict.Text)
	}

	lines := []string{
		s.section.Render("RESULT"),
		verdictRendered,
		"",
		fmt.Sprintf("Archived originals      %d", summary.Archived),
		fmt.Sprintf("Saved files             %d", summary.Files),
		fmt.Sprintf("Saved                   %s", archive.HumanBytes(summary.Bytes)),
		fmt.Sprintf("Need manual export      %d", summary.Manual),
		fmt.Sprintf("Need attention          %d", summary.Blockers),
	}
	if failures > 0 {
		lines = append(lines, s.bad.Render(fmt.Sprintf("Failed downloads        %d", failures)))
	}
	lines = append(lines,
		"",
		verificationLine(s, verification),
		"",
	)
	if reportPath != "" {
		lines = append(lines, s.action.Render("o")+" open report    "+s.muted.Render("enter home"))
	} else {
		lines = append(lines, s.muted.Render("enter home"))
	}
	return strings.Join(lines, "\n")
}

func verificationLine(s styles, verification archive.VerificationResult) string {
	line := fmt.Sprintf("Checked %d files · %s", verification.CheckedFiles, archive.HumanBytes(verification.CheckedBytes))
	if verification.OK() {
		return s.good.Render(line)
	}
	return s.warning.Render(fmt.Sprintf("%s · %d issue(s)", line, len(verification.Issues)))
}

func (m model) renderDeleteConfirm(s styles) string {
	plan := m.deletePlan
	message := strings.Join([]string{
		s.section.Render("DELETE LOCAL ARCHIVE?"),
		"",
		fmt.Sprintf("Archived originals      %d", plan.Originals),
		fmt.Sprintf("Recorded files          %d", plan.Files),
		fmt.Sprintf("Recorded size           %s", archive.HumanBytes(plan.Bytes)),
		fmt.Sprintf("Folder                  %s", plan.Root),
		"",
		s.bad.Render("This permanently deletes the recorded files from this computer."),
		s.good.Render("Nothing will be deleted from GoPro."),
		s.muted.Render("Unrelated files and the folder itself will stay."),
		"",
		m.deleteInput.View(),
	}, "\n")
	if m.deleteInput.Err != nil {
		message += "\n\n" + s.bad.Render(m.deleteInput.Err.Error())
	}
	return message
}

func (m model) renderError(s styles) string {
	message := "Something went wrong."
	if m.err != nil {
		message = m.err.Error()
	}
	note := m.errorNote
	if note == "" {
		note = "Nothing was deleted."
	}
	return s.section.Render("NEEDS ATTENTION") + "\n\n" + s.bad.Render(message) + "\n\n" +
		s.muted.Render(note+" Press enter to return home.")
}
