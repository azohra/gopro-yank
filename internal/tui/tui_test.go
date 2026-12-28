package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/azohra/gopro-yank/internal/archive"
	"github.com/azohra/gopro-yank/internal/gopro"
	archsync "github.com/azohra/gopro-yank/internal/sync"
)

func testMedia(id string) gopro.MediaItem {
	return gopro.MediaItem{
		ID:         id,
		Filename:   "GX010001.MP4",
		FileSize:   6,
		CreatedAt:  "2026-07-12T12:00:00Z",
		CapturedAt: "2026-07-12T11:59:00Z",
		MediaType:  "Video",
		Raw:        map[string]any{"id": id},
	}
}

func addArchived(t *testing.T, a *archive.Archive, item gopro.MediaItem, relative string, content []byte) {
	t.Helper()
	path := filepath.Join(a.Root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	digest, size, err := archive.SHA256File(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RecordDownload(item, []archive.FileRecord{{Path: relative, Size: size, SHA256: digest}}, ""); err != nil {
		t.Fatal(err)
	}
}

func TestDefaultsToDarkAndFormatsVersionAndDemoBadge(t *testing.T) {
	m := newModel(context.Background(), Options{Version: "dev", Demo: true})
	if !m.dark {
		t.Fatal("model should default to dark=true")
	}
	view := m.View().Content
	if strings.Contains(view, "vdev") {
		t.Fatalf("version header should render dev, not vdev:\n%s", view)
	}
	for _, want := range []string{"OFFLINE DEMO", "GOPRO LIBRARY", "847", "Nothing was downloaded", "archive this library"} {
		if !strings.Contains(view, want) {
			t.Fatalf("demo view missing %q:\n%s", want, view)
		}
	}

	if got := formatVersion("1.2.3"); got != "v1.2.3" {
		t.Fatalf("formatVersion(1.2.3) = %q", got)
	}
	if got := formatVersion("v1.2.3"); got != "v1.2.3" {
		t.Fatalf("formatVersion(v1.2.3) = %q", got)
	}
	if got := formatVersion("dev"); got != "dev" {
		t.Fatalf("formatVersion(dev) = %q", got)
	}
}

func TestCtrlCAlwaysWorksInTextInputScreens(t *testing.T) {
	ctrlC := tea.KeyPressMsg(tea.Key{Code: 'c', Mod: tea.ModCtrl})

	for _, sc := range []screen{screenPath, screenDeleteConfirm} {
		m := newModel(context.Background(), Options{Version: "dev"})
		m.screen = sc
		_, cmd := m.Update(ctrlC)
		if cmd == nil {
			t.Fatalf("ctrl+c returned nil cmd on screen %v", sc)
		}
		if _, isQuit := cmd().(tea.QuitMsg); !isQuit {
			t.Fatalf("ctrl+c did not return tea.Quit on screen %v", sc)
		}
	}
}

func TestStaleResultScreenFixUsesLatestRun(t *testing.T) {
	var opened string
	m := newModel(context.Background(), Options{
		Version: "dev",
		OpenFileURL: func(path string) error {
			opened = path
			return nil
		},
	})

	// Populate an older archiveRun first.
	m.archiveRun = archsync.ArchiveResult{
		ReportPath:   "/old/archive/report.html",
		Summary:      archive.Summary{Archived: 99, Files: 99, Bytes: 999},
		Verification: archive.VerificationResult{CheckedItems: 99, CheckedFiles: 99, CheckedBytes: 999},
	}
	m.lastResultKind = resultArchive

	// Now a Verify run completes with issues and a different report path.
	verifyResult := archsync.VerifyResult{
		ReportPath: "/new/verify/report.html",
		Summary:    archive.Summary{Archived: 2, Files: 2, Bytes: 12, Blockers: 1},
		Verification: archive.VerificationResult{
			CheckedItems: 2,
			CheckedFiles: 2,
			CheckedBytes: 12,
			Issues:       []archive.IntegrityIssue{{MediaID: "bad", Kind: "checksum", Message: "SHA-256 does not match"}},
		},
	}
	updated, _ := m.Update(verificationFinishedMsg{result: verifyResult, err: archsync.ErrArchiveIncomplete})
	m = updated.(model)
	if m.screen != screenResult || m.lastResultKind != resultVerify {
		t.Fatalf("expected resultVerify screen, got screen=%v kind=%v", m.screen, m.lastResultKind)
	}
	view := m.View().Content
	if !strings.Contains(view, "MEDIA EXPORT NEEDS ATTENTION") || !strings.Contains(view, "1 issue(s)") {
		t.Fatalf("result screen showed stale archiveRun instead of verifyRun:\n%s", view)
	}
	if strings.Contains(view, "99") {
		t.Fatalf("stale archiveRun count leaked into result view:\n%s", view)
	}

	// Pressing 'o' must open verifyResult.ReportPath, NOT old archiveRun.ReportPath!
	updated, cmd := m.Update(tea.KeyPressMsg(tea.Key{Code: 'o', Text: "o"}))
	_ = updated.(model)
	if cmd == nil {
		t.Fatal("expected open command on 'o'")
	}
	_ = cmd()
	if opened != "/new/verify/report.html" {
		t.Fatalf("opened stale report %q, want /new/verify/report.html", opened)
	}
}

func TestDemoResultHidesOpenReportWhenNoReportExists(t *testing.T) {
	m := newModel(context.Background(), Options{Version: "dev", Demo: true})
	m.screen = screenProgress
	m.busy = true
	res := archsync.ArchiveResult{
		Summary:      archive.Summary{Archived: 12, Files: 12, Bytes: 2048},
		Verification: archive.VerificationResult{CheckedItems: 12, CheckedFiles: 12, CheckedBytes: 2048},
	}
	updated, _ := m.Update(archiveMessage{result: &res})
	m = updated.(model)
	view := m.View().Content
	if strings.Contains(view, "open report") {
		t.Fatalf("demo result without ReportPath should hide open report action:\n%s", view)
	}
	_, cmd := m.Update(tea.KeyPressMsg(tea.Key{Code: 'o', Text: "o"}))
	if cmd != nil {
		t.Fatal("pressing 'o' with empty ReportPath should not run openCmd")
	}
}

func TestHomeFolderChangeShortcutAndAction(t *testing.T) {
	root1 := t.TempDir()
	root2 := t.TempDir()
	a2, err := archive.New(root2)
	if err != nil {
		t.Fatal(err)
	}
	addArchived(t, a2, testMedia("m1"), "originals/m1.MP4", []byte("source"))

	m := newModel(context.Background(), Options{Version: "dev", ArchiveRoot: root1})
	// Press 'e' on Home screen to open path editor and switch to root2.
	updated, _ := m.Update(tea.KeyPressMsg(tea.Key{Code: 'e', Text: "e"}))
	m = updated.(model)
	if m.screen != screenPath || m.pathReturnScreen != screenHome {
		t.Fatalf("expected screenPath returning to screenHome, got %v / %v", m.screen, m.pathReturnScreen)
	}

	m.pathInput.SetValue(root2)
	updated, _ = m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyEnter}))
	m = updated.(model)
	if m.screen != screenHome {
		t.Fatalf("expected return to screenHome, got %v", m.screen)
	}
	if m.archive == nil || !m.archive.Exists {
		t.Fatal("home archive did not reload after folder change")
	}
	// Verify 'Change archive folder' also exists as an explicit Home action.
	foundFolder := false
	for _, act := range m.homeActions() {
		if act.id == "folder" {
			foundFolder = true
		}
	}
	if !foundFolder {
		t.Fatal("homeActions missing folder action")
	}
}

func TestAuthFailureResetsConnectedOnInspectionAndArchive(t *testing.T) {
	m := newModel(context.Background(), Options{Version: "dev"})
	m.connected = true
	updated, _ := m.Update(inspectionFinishedMsg{err: gopro.ErrAuth})
	m = updated.(model)
	if m.connected || m.screen != screenError {
		t.Fatalf("inspection ErrAuth did not reset connected: connected=%v screen=%v", m.connected, m.screen)
	}

	m.connected = true
	m.screen = screenProgress
	updated, _ = m.Update(archiveMessage{err: gopro.ErrAuth})
	m = updated.(model)
	if m.connected || m.screen != screenError {
		t.Fatalf("archive ErrAuth did not reset connected: connected=%v screen=%v", m.connected, m.screen)
	}
}

func TestProgressAndUpToDateLibraryViews(t *testing.T) {
	m := newModel(context.Background(), Options{Version: "dev", Demo: true})
	m.inspection.Remaining = 0
	m.inspection.RemainingBytes = 0
	libView := m.View().Content
	if !strings.Contains(libView, "Archive is up to date") {
		t.Fatalf("up-to-date library view missing status:\n%s", libView)
	}

	m.screen = screenProgress
	m.busy = true
	m.busyText = "Archiving originals"
	m.progressCurrent = 3
	m.progressTotal = 10
	m.progressBytes = 5 * 1024 * 1024
	m.progressStart = time.Now().Add(-4 * time.Second)
	m.recent = []archsync.DownloadResult{{MediaID: "item-1", Status: "ok", Bytes: 1024}}
	progView := m.View().Content
	for _, want := range []string{"3 / 10 (30%)", "5.0 MB", "item-1"} {
		if !strings.Contains(progView, want) {
			t.Fatalf("progress view missing %q:\n%s", want, progView)
		}
	}
}

func TestCursorClampingPreventsPanic(t *testing.T) {
	m := newModel(context.Background(), Options{Version: "dev"})
	m.cursor = 99
	_ = m.View()
	updated, _ := m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyDown}))
	m = updated.(model)
	if m.cursor < 0 || m.cursor >= len(m.homeActions()) {
		t.Fatalf("cursor out of bounds after clamping: %d", m.cursor)
	}
}

func TestDeleteLocalArchiveRequiresExactConfirmation(t *testing.T) {
	root := t.TempDir()
	a, err := archive.New(root)
	if err != nil {
		t.Fatal(err)
	}
	item := testMedia("delete-confirm")
	if _, err := a.RecordSnapshot([]gopro.MediaItem{item}, "user", nil); err != nil {
		t.Fatal(err)
	}
	addArchived(t, a, item, "originals/delete-confirm.MP4", []byte("source"))

	m := newModel(context.Background(), Options{Version: "dev", ArchiveRoot: root})
	actions := m.homeActions()
	for index, act := range actions {
		if act.id == "delete" {
			m.cursor = index
			break
		}
	}
	updated, _ := m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyEnter}))
	m = updated.(model)
	if m.screen != screenDeleteConfirm {
		t.Fatalf("delete action did not open confirmation: %v", m.screen)
	}

	m.deleteInput.SetValue("delete")
	updated, cmd := m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyEnter}))
	m = updated.(model)
	if cmd != nil || m.busy || m.deleteInput.Err == nil {
		t.Fatal("lowercase confirmation started deletion")
	}

	m.deleteInput.SetValue("DELETE")
	updated, cmd = m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyEnter}))
	m = updated.(model)
	if cmd == nil || !m.busy {
		t.Fatal("exact confirmation did not start deletion")
	}
}

func TestFileURLEncodesSpecialCharacters(t *testing.T) {
	got, err := FileURL(filepath.Join(t.TempDir(), "My GoPro #1", "report.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "file:///") || !strings.Contains(got, "My%20GoPro%20%231") {
		t.Fatalf("unexpected encoded file URL: %q", got)
	}
}

func TestNormalizeArchivePathExpandsHome(t *testing.T) {
	root, err := normalizeArchivePath("~/GoPro Test")
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	if root != filepath.Join(home, "GoPro Test") {
		t.Fatalf("unexpected path: %s", root)
	}
}

func TestDemoNeverLoadsARealArchive(t *testing.T) {
	root := t.TempDir()
	a, _ := archive.New(root)
	if err := a.Save(); err != nil {
		t.Fatal(err)
	}
	m := newModel(context.Background(), Options{Version: "dev", Demo: true, ArchiveRoot: root})
	m.reloadArchive()
	if m.archive.Exists {
		t.Fatal("demo loaded a real archive")
	}
}

func TestArchiveFlowConfirmationProgressAndCancellation(t *testing.T) {
	m := newModel(context.Background(), Options{Version: "dev", Demo: true})
	// Library -> Confirm
	updated, _ := m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyEnter}))
	m = updated.(model)
	if m.screen != screenConfirm {
		t.Fatalf("expected screenConfirm, got %v", m.screen)
	}
	confirmView := m.View().Content
	for _, want := range []string{"START ARCHIVING?", "never deletes cloud or archived media", "start archiving"} {
		if !strings.Contains(confirmView, want) {
			t.Fatalf("confirm view missing %q:\n%s", want, confirmView)
		}
	}

	// Confirm -> Progress (begins demo archive)
	updated, cmd := m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyEnter}))
	m = updated.(model)
	if m.screen != screenProgress || !m.busy || cmd == nil {
		t.Fatalf("expected busy screenProgress, got screen=%v busy=%v", m.screen, m.busy)
	}

	// Simulate streaming 6 events -> recent caps at 5.
	for i := 1; i <= 6; i++ {
		dl := archsync.DownloadResult{MediaID: "m-" + string(rune('0'+i)), Status: "ok", Bytes: 1024}
		ev := archsync.ArchiveEvent{Stage: "Archiving originals", Current: i, Total: 6, Transferred: int64(i * 1024), Result: &dl}
		updated, _ = m.Update(archiveMessage{event: &ev})
		m = updated.(model)
	}
	if len(m.recent) != 5 || m.recent[0].MediaID != "m-2" {
		t.Fatalf("expected recent capped at last 5 items, got %+v", m.recent)
	}

	// Esc while busy calls stopTask cleanly without exiting.
	updated, _ = m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyEscape}))
	m = updated.(model)
	if !strings.Contains(m.status, "Stopping safely") {
		t.Fatalf("expected stopping status, got %q", m.status)
	}

	// Canceled completion returns home without claiming export complete.
	updated, _ = m.Update(archiveMessage{err: context.Canceled})
	m = updated.(model)
	if m.screen != screenHome || m.busy || strings.Contains(m.View().Content, "EXPORT COMPLETE") {
		t.Fatalf("unexpected stopped state: screen=%v busy=%v", m.screen, m.busy)
	}
}

func TestScreenRendersAndMessages(t *testing.T) {
	m := newModel(context.Background(), Options{Version: "dev"})
	updated, _ := m.Update(tea.WindowSizeMsg{Width: 100, Height: 40})
	m = updated.(model)
	updated, _ = m.Update(tea.BackgroundColorMsg{})
	m = updated.(model)

	// Path editor render + empty path validation + Esc back.
	m.openPathEditor(screenHome)
	m.pathInput.SetValue("   ")
	updated, _ = m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyEnter}))
	m = updated.(model)
	if m.pathInput.Err == nil || !strings.Contains(m.View().Content, "cannot be empty") {
		t.Fatal("expected empty path validation error in view")
	}
	updated, _ = m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyEscape}))
	m = updated.(model)
	if m.screen != screenHome {
		t.Fatalf("esc from path did not return home: %v", m.screen)
	}

	// Delete confirmation view + error + success messages.
	m.deletePlan = archive.DeletePlan{Root: "/tmp/gopro", Originals: 2, Files: 3, Bytes: 4096}
	m.screen = screenDeleteConfirm
	delView := m.View().Content
	if !strings.Contains(delView, "DELETE LOCAL ARCHIVE?") || !strings.Contains(delView, "Nothing will be deleted from GoPro") {
		t.Fatalf("unexpected delete confirm view:\n%s", delView)
	}
	updated, _ = m.Update(deletionFinishedMsg{result: archive.DeleteResult{RemovedFiles: 3, RemovedBytes: 4096}})
	m = updated.(model)
	if m.screen != screenHome || !strings.Contains(m.status, "Deleted 3 local file(s)") {
		t.Fatalf("unexpected post-deletion state: screen=%v status=%q", m.screen, m.status)
	}

	// Error screen render + enter back home.
	updated, _ = m.Update(loginFinishedMsg{err: os.ErrPermission})
	m = updated.(model)
	if m.screen != screenError || !strings.Contains(m.View().Content, "NEEDS ATTENTION") {
		t.Fatalf("expected error view, got screen=%v", m.screen)
	}
	updated, _ = m.Update(tea.KeyPressMsg(tea.Key{Code: tea.KeyEnter}))
	m = updated.(model)
	if m.screen != screenHome || m.err != nil {
		t.Fatalf("enter on error screen did not reset to home")
	}

	// Login success sets connected and openFinishedMsg updates status.
	updated, _ = m.Update(loginFinishedMsg{})
	m = updated.(model)
	if !m.connected {
		t.Fatal("loginFinishedMsg did not mark connected")
	}
	updated, _ = m.Update(openFinishedMsg{})
	m = updated.(model)
	if !strings.Contains(m.status, "Opened the archive report") {
		t.Fatalf("unexpected openFinishedMsg status: %q", m.status)
	}
}
