package archive

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/azohra/gopro-yank/internal/gopro"
)

func TestReportIsSelfContainedWithLightAndDarkThemes(t *testing.T) {
	t.Parallel()
	a, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	item := testMedia("edit")
	item.MediaType = "MultiClipEdit"
	if _, err := a.RecordSnapshot([]gopro.MediaItem{item}, "user", nil); err != nil {
		t.Fatal(err)
	}
	path, err := RenderReport(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body := string(payload)
	for _, want := range []string{
		"DOWNLOADABLE MEDIA EXPORT COMPLETE",
		"MultiClipEdit",
		"prefers-color-scheme: dark",
		"#F4F0E8",
		"#0B1115",
		"<thead>",
		"<tbody>",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("report missing %q", want)
		}
	}
	if strings.Contains(body, "http://") || strings.Contains(body, "https://") {
		t.Fatal("report contains remote assets")
	}
}

func TestReportIncludesRecordedManifestIssuesAndSortsDeterministically(t *testing.T) {
	t.Parallel()
	a, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	itemB := testMedia("item-b")
	itemA := testMedia("item-a")
	if _, err := a.RecordSnapshot([]gopro.MediaItem{itemB, itemA}, "user", nil); err != nil {
		t.Fatal(err)
	}
	addArchived(t, a, itemB, "originals/b.MP4", []byte("source"))
	addArchived(t, a, itemA, "originals/a.MP4", []byte("source"))
	if err := os.WriteFile(filepath.Join(a.Root, "originals", "b.MP4"), []byte("broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.Root, "originals", "a.MP4"), []byte("broken"), 0o644); err != nil {
		t.Fatal(err)
	}

	verification := a.Verify("")
	if err := a.RecordVerification(verification); err != nil {
		t.Fatal(err)
	}

	// Render with verification == nil; must surface recorded manifest issues and warn verdict.
	path, err := RenderReport(a, nil)
	if err != nil {
		t.Fatal(err)
	}
	firstBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	body := string(firstBytes)
	if !strings.Contains(body, "MEDIA EXPORT NEEDS ATTENTION") {
		t.Fatal("expected warn verdict when recorded manifest issues exist")
	}
	if !strings.Contains(body, "2 recorded problem(s)") {
		t.Fatalf("expected recorded problem count in report integrity line:\n%s", body)
	}
	idxA := strings.Index(body, "<code>item-a</code>")
	idxB := strings.Index(body, "<code>item-b</code>")
	if idxA < 0 || idxB < 0 || idxA > idxB {
		t.Fatalf("expected deterministic MediaID sorting (item-a before item-b): idxA=%d idxB=%d", idxA, idxB)
	}

	// Repeated renders must produce identical HTML output.
	for range 5 {
		if _, err := RenderReport(a, nil); err != nil {
			t.Fatal(err)
		}
		again, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(again) != body {
			t.Fatal("RenderReport output is non-deterministic")
		}
	}
}
