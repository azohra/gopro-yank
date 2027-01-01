package archive

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeZIPFile(t *testing.T, dir string, files map[string][]byte) string {
	t.Helper()
	zipPath := filepath.Join(dir, "source.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	w := zip.NewWriter(f)
	for name, body := range files {
		entry, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return zipPath
}

func TestExtractZIPHandlesCollisionsAndRecovery(t *testing.T) {
	t.Parallel()
	a, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	item := testMedia("a/b")
	zipPath := writeZIPFile(t, t.TempDir(), map[string][]byte{
		"first/GX010001--part-2.MP4": []byte("one"),
		"second/GX010001.MP4":        []byte("two"),
		"third/gx010001.mp4":         []byte("three"),
	})

	files, recovered, err := ExtractZIP(context.Background(), zipPath, a, item)
	if err != nil {
		t.Fatal(err)
	}
	if recovered != "" || len(files) != 3 {
		t.Fatalf("unexpected extraction: files=%d recovered=%q", len(files), recovered)
	}
	seen := map[string]bool{}
	for _, f := range files {
		if seen[CollisionKey(f.Path)] {
			t.Fatalf("collision detected: %s", f.Path)
		}
		seen[CollisionKey(f.Path)] = true
	}
	if err := a.RecordDownload(item, files, recovered); err != nil {
		t.Fatal(err)
	}
	if !a.Verify("").OK() {
		t.Fatal("extracted files did not verify")
	}

	// Corrupt one extracted file and re-extract -> damaged copy moved to recovery/.
	targetPath, _ := SecureJoin(a.Root, files[0].Path)
	if err := os.WriteFile(targetPath, []byte("corrupted"), 0o644); err != nil {
		t.Fatal(err)
	}
	files2, recovered2, err := ExtractZIP(context.Background(), zipPath, a, item)
	if err != nil {
		t.Fatal(err)
	}
	if recovered2 == "" || len(files2) != 3 {
		t.Fatalf("expected recovery retention, got recovered=%q", recovered2)
	}
	recoveryDir, _ := SecureJoin(a.Root, recovered2)
	if _, err := os.Stat(recoveryDir); err != nil {
		t.Fatalf("recovery dir missing: %v", err)
	}
}

func TestExtractZIPCleansUpStagingOnErrorAndCancel(t *testing.T) {
	t.Parallel()
	a, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	item := testMedia("cleanup")
	staged := filepath.Join(a.StagingDir, "extract", MediaSegment(item.ID))

	// Empty ZIP fails and removes staged dir.
	emptyZip := writeZIPFile(t, t.TempDir(), map[string][]byte{})
	if _, _, err := ExtractZIP(context.Background(), emptyZip, a, item); err == nil {
		t.Fatal("expected error for empty ZIP")
	}
	if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staged directory leaked after empty ZIP error: %v", err)
	}

	// Canceled context fails and removes staged dir.
	validZip := writeZIPFile(t, t.TempDir(), map[string][]byte{"GX010001.MP4": []byte("payload")})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := ExtractZIP(ctx, validZip, a, item); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("staged directory leaked after cancel: %v", err)
	}
}
