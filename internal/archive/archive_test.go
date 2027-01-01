package archive

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/azohra/gopro-yank/internal/gopro"
)

func testMedia(id string) gopro.MediaItem {
	raw := map[string]any{
		"id":           id,
		"filename":     "GX010001.MP4",
		"file_size":    int64(6),
		"created_at":   "2026-07-12T12:00:00Z",
		"captured_at":  "2026-07-12T11:59:00Z",
		"type":         "Video",
		"camera_model": "HERO13 Black",
	}
	return gopro.MediaItem{
		ID:         id,
		Filename:   "GX010001.MP4",
		FileSize:   6,
		CreatedAt:  "2026-07-12T12:00:00Z",
		CapturedAt: "2026-07-12T11:59:00Z",
		MediaType:  "Video",
		Raw:        raw,
	}
}

func addArchived(t *testing.T, a *Archive, item gopro.MediaItem, relative string, content []byte) {
	t.Helper()
	path := filepath.Join(a.Root, filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	digest, size, err := SHA256File(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RecordDownload(item, []FileRecord{{Path: relative, Size: size, SHA256: digest}}, ""); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotSanitizesPreservesRichSourceAndReconciles(t *testing.T) {
	t.Parallel()
	a, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	video := testMedia("video")
	edit := testMedia("edit")
	edit.MediaType = "MultiClipEdit"
	edit.Raw["type"] = "MultiClipEdit"

	first, err := a.RecordSnapshot([]gopro.MediaItem{video, edit}, "user", map[string]map[string]any{
		"video": {
			"id":           "video",
			"rich_field":   "kept",
			"access_token": "secret",
			"nested":       map[string]any{"session_token": "also-secret"},
			"url":          "https://example.test/source?signature=secret&quality=source",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !a.HasFullSource("video") {
		t.Fatal("HasFullSource should be true for cached rich record")
	}

	// Second snapshot with full=nil must preserve rich_field on video!
	if _, err := a.RecordSnapshot([]gopro.MediaItem{video}, "user", nil); err != nil {
		t.Fatal(err)
	}
	videoRec, ok := a.Item("video")
	if !ok || videoRec.Source["rich_field"] != "kept" {
		t.Fatalf("existing rich Source was overwritten: %+v", videoRec.Source)
	}

	// Mutating the value returned by Item() must not mutate internal state.
	videoRec.Source["rich_field"] = "mutated"
	videoRec.Filename = "mutated"
	again, _ := a.Item("video")
	if again.Source["rich_field"] != "kept" || again.Filename != "GX010001.MP4" {
		t.Fatal("Item() did not return a deep copy")
	}

	editRec, ok := a.Item("edit")
	if !ok || editRec.Status != "manual" || editRec.SourcePresent == nil || *editRec.SourcePresent {
		t.Fatal("manual item was not retained as source-removed")
	}

	file, err := os.Open(filepath.Join(a.SnapshotsDir, first+".json.gz"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	zipper, err := gzip.NewReader(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = zipper.Close() }()
	var snapshot map[string]any
	if err := json.NewDecoder(zipper).Decode(&snapshot); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(snapshot)
	if strings.Contains(string(body), "secret") {
		t.Fatalf("snapshot leaked a secret: %s", body)
	}
	if !strings.Contains(string(body), "quality=source") {
		t.Fatal("non-secret URL metadata was lost")
	}
}

func TestHasFullSourceFalseOnFullRecordError(t *testing.T) {
	t.Parallel()
	a, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	item := testMedia("errored")
	if _, err := a.RecordSnapshot([]gopro.MediaItem{item}, "user", map[string]map[string]any{
		"errored": {"id": "errored", "_full_record_error": "HTTP 500"},
	}); err != nil {
		t.Fatal(err)
	}
	if a.HasFullSource("errored") {
		t.Fatal("HasFullSource should be false when _full_record_error is present")
	}
}

func TestVerifyPersistsCorruptionAndIsArchivedAgreesWithNeedsDownload(t *testing.T) {
	t.Parallel()
	a, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	item := testMedia("changed")
	if _, err := a.RecordSnapshot([]gopro.MediaItem{item}, "user", nil); err != nil {
		t.Fatal(err)
	}
	addArchived(t, a, item, "originals/changed.MP4", []byte("source"))
	path := filepath.Join(a.Root, "originals", "changed.MP4")
	if err := os.WriteFile(path, []byte("broken"), 0o644); err != nil {
		t.Fatal(err)
	}
	result := a.Verify("")
	if result.OK() || result.Issues[0].Kind != "checksum" {
		t.Fatalf("expected checksum issue: %+v", result)
	}
	if err := a.RecordVerification(result); err != nil {
		t.Fatal(err)
	}
	if a.IsArchived(item.ID) {
		t.Fatal("IsArchived must return false when Integrity.Status is failed")
	}
	if !a.NeedsDownload(item) || a.Summary().Blockers != 1 {
		t.Fatal("corruption was not made repairable")
	}
}

func TestVerifyContextReportsNonRegularFileCleanly(t *testing.T) {
	t.Parallel()
	a, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	item := testMedia("dir-file")
	if _, err := a.RecordSnapshot([]gopro.MediaItem{item}, "user", nil); err != nil {
		t.Fatal(err)
	}
	dirPath := filepath.Join(a.Root, "originals", "not-a-file")
	if err := os.MkdirAll(dirPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := a.RecordDownload(item, []FileRecord{{Path: "originals/not-a-file", Size: 10, SHA256: strings.Repeat("a", 64)}}, ""); err != nil {
		t.Fatal(err)
	}

	result, err := a.VerifyContext(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	if result.OK() || len(result.Issues) != 1 {
		t.Fatalf("expected 1 issue, got %+v", result)
	}
	if result.Issues[0].Message != "path is not a regular file" {
		t.Fatalf("unexpected non-regular file message: %q", result.Issues[0].Message)
	}
}

func TestVerifyCanBeStopped(t *testing.T) {
	t.Parallel()
	a, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	item := testMedia("cancel")
	if _, err := a.RecordSnapshot([]gopro.MediaItem{item}, "user", nil); err != nil {
		t.Fatal(err)
	}
	addArchived(t, a, item, "originals/cancel.MP4", []byte("source"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.VerifyContext(ctx, ""); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func TestSummaryVerdict(t *testing.T) {
	t.Parallel()
	if v := (Summary{}).Verdict(nil); v.Text != "NO MEDIA ARCHIVED" || v.Tone != "muted" {
		t.Fatalf("empty summary verdict: %+v", v)
	}
	if v := (Summary{Manual: 2}).Verdict(nil); v.Text != "DOWNLOADABLE MEDIA EXPORT COMPLETE" || v.Tone != "good" {
		t.Fatalf("manual-only summary verdict: %+v", v)
	}
	if v := (Summary{Archived: 3, Blockers: 1}).Verdict(nil); v.Text != "MEDIA EXPORT NEEDS ATTENTION" || v.Tone != "warn" {
		t.Fatalf("blocker summary verdict: %+v", v)
	}
	badVerify := VerificationResult{Issues: []IntegrityIssue{{MediaID: "x", Kind: "missing"}}}
	if v := (Summary{Archived: 3}).Verdict(&badVerify); v.Text != "MEDIA EXPORT NEEDS ATTENTION" || v.Tone != "warn" {
		t.Fatalf("failed verification verdict: %+v", v)
	}
	okVerify := VerificationResult{CheckedItems: 3}
	if v := (Summary{Archived: 3}).Verdict(&okVerify); v.Text != "DOWNLOADABLE MEDIA EXPORT COMPLETE" || v.Tone != "good" {
		t.Fatalf("complete summary verdict: %+v", v)
	}
}

func TestLoadsPortableManifestWithLegacyAdoption(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	path := filepath.Join(root, "originals", "portable.mp4")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("data"), 0o644); err != nil {
		t.Fatal(err)
	}
	digest, _, _ := SHA256File(path)
	manifest := map[string]any{
		"schema_version":  1,
		"created_at":      "2026-01-01T00:00:00Z",
		"updated_at":      "2026-01-01T00:00:00Z",
		"source":          map[string]any{"provider": "gopro-cloud"},
		"snapshots":       []any{},
		"legacy_adoption": map[string]any{"adopted_at": "2026-01-02T00:00:00Z", "items": 1},
		"items": map[string]any{"portable": map[string]any{
			"media_id": "portable", "status": "archived", "source_present": true,
			"files": []map[string]any{{"path": "originals/portable.mp4", "size": 4, "sha256": digest, "zip_crc32": nil}},
		}},
	}
	payload, _ := json.Marshal(manifest)
	if err := os.MkdirAll(filepath.Join(root, ControlName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ControlName, "manifest.json"), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	if a.Data.LegacyAdoption["adopted_at"] != "2026-01-02T00:00:00Z" {
		t.Fatalf("legacy_adoption field was not tolerated: %+v", a.Data.LegacyAdoption)
	}
	if !a.Verify("").OK() {
		t.Fatal("portable schema did not survive implementation change")
	}
}
