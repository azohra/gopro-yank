package sync

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/azohra/gopro-yank/internal/archive"
	"github.com/azohra/gopro-yank/internal/gopro"
)

func zipBytes(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	writer := zip.NewWriter(&buffer)
	for name, body := range files {
		entry, err := writer.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func TestMain(m *testing.M) {
	_ = os.Unsetenv("AUTH_TOKEN")
	_ = os.Unsetenv("USER_ID")
	os.Exit(m.Run())
}

func writeEnv(t *testing.T, token string) string {
	t.Helper()
	envPath := filepath.Join(t.TempDir(), ".env")
	if err := gopro.SaveCredentials(envPath, token, "user-1"); err != nil {
		t.Fatal(err)
	}
	return envPath
}

func TestInspectLibraryReadOnlyAndCountsCorruptedItemsAsRemaining(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/media/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "user-1"})
		case "/media/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"_embedded": map[string]any{"media": []map[string]any{
					{"id": "video", "filename": "GX010001.MP4", "file_size": 70, "captured_at": "2025-01-02T12:00:00Z", "type": "Video"},
					{"id": "edit", "filename": "My edit", "file_size": 30, "captured_at": "2026-02-03T12:00:00Z", "type": "MultiClipEdit"},
				}},
				"_pages": map[string]any{"total_pages": 1},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	envPath := writeEnv(t, "tok")
	root := filepath.Join(t.TempDir(), "new-archive")

	inspection, err := InspectLibrary(context.Background(), root, envPath, 100, gopro.WithBaseURL(server.URL))
	if err != nil {
		t.Fatal(err)
	}
	if inspection.Total != 2 || inspection.Remaining != 1 || inspection.RemainingBytes != 70 || inspection.Manual != 1 {
		t.Fatalf("unexpected inspection: %+v", inspection)
	}
	if inspection.Earliest != "2025-01-02" || inspection.Latest != "2026-02-03" {
		t.Fatalf("unexpected date range: %s to %s", inspection.Earliest, inspection.Latest)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatalf("InspectLibrary should not create archive folder: %v", err)
	}

	// Now create an archive with video archived, corrupt it, run Verify+RecordVerification,
	// and prove InspectLibrary & ReplanLibrary both count it as Remaining (with its bytes)!
	a, err := archive.New(root)
	if err != nil {
		t.Fatal(err)
	}
	videoItem := gopro.MediaItem{ID: "video", Filename: "GX010001.MP4", FileSize: 70, CapturedAt: "2025-01-02T12:00:00Z", MediaType: "Video"}
	filePath := filepath.Join(a.Root, "originals", "GX010001.MP4")
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filePath, []byte("original"), 0o644); err != nil {
		t.Fatal(err)
	}
	digest, size, err := archive.SHA256File(filePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RecordDownload(videoItem, []archive.FileRecord{{Path: "originals/GX010001.MP4", Size: size, SHA256: digest}}, ""); err != nil {
		t.Fatal(err)
	}
	// Corrupt file with same byte length so os.Stat size still matches, only Integrity.Status=="failed" flags it!
	if err := os.WriteFile(filePath, []byte("corrupt!"), 0o644); err != nil {
		t.Fatal(err)
	}
	vRes := a.Verify("")
	if err := a.RecordVerification(vRes); err != nil {
		t.Fatal(err)
	}

	replanned, err := ReplanLibrary(root, inspection)
	if err != nil {
		t.Fatal(err)
	}
	if replanned.Archived != 0 || replanned.Remaining != 1 || replanned.RemainingBytes != 70 {
		t.Fatalf("corrupted item must count as remaining: %+v", replanned)
	}
}

func TestArchiveLibraryConnectsBeforeCreatingRoot(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()

	envPath := writeEnv(t, "expired-token")
	root := filepath.Join(t.TempDir(), "should-not-exist")

	_, err := ArchiveLibrary(context.Background(), ArchiveOptions{
		Root:          root,
		EnvPath:       envPath,
		Parallel:      2,
		PerPage:       100,
		ClientOptions: []gopro.Option{gopro.WithBaseURL(server.URL)},
	}, nil)
	if !errors.Is(err, gopro.ErrAuth) {
		t.Fatalf("expected ErrAuth, got %v", err)
	}
	if _, statErr := os.Stat(root); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("ArchiveLibrary created root directory before authenticating: %v", statErr)
	}
}

func TestArchiveLibraryCachesFullRecordsAndCleansStaging(t *testing.T) {
	t.Parallel()
	payload := zipBytes(t, map[string][]byte{"GX010001.MP4": []byte("payload")})
	var fullCalls atomic.Int32

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/media/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "user-1"})
		case "/media/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"_embedded": map[string]any{"media": []map[string]any{
					{"id": "item-1", "filename": "GX010001.MP4", "file_size": 7, "created_at": "2026-07-12T12:00:00Z", "captured_at": "2026-07-12T11:59:00Z", "type": "Video"},
				}},
				"_pages": map[string]any{"total_pages": 1},
			})
		case "/media/item-1":
			fullCalls.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "item-1", "filename": "GX010001.MP4", "file_size": 7, "type": "Video", "rich_detail": true})
		case "/media/x/zip/source":
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	envPath := writeEnv(t, "tok")
	root := filepath.Join(t.TempDir(), "GoPro")

	opts := ArchiveOptions{
		Root:          root,
		EnvPath:       envPath,
		Parallel:      2,
		PerPage:       100,
		ClientOptions: []gopro.Option{gopro.WithBaseURL(server.URL)},
	}
	res1, err := ArchiveLibrary(context.Background(), opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res1.Summary.Archived != 1 || fullCalls.Load() != 1 {
		t.Fatalf("first run: summary=%+v fullCalls=%d", res1.Summary, fullCalls.Load())
	}

	// Staging extract dir should be cleaned up when empty.
	if _, err := os.Stat(filepath.Join(root, archive.ControlName, "staging", "extract")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty staging/extract directory was not removed: %v", err)
	}

	// Second run MUST NOT refetch /media/item-1 because HasFullSource is true, and must preserve rich_detail!
	res2, err := ArchiveLibrary(context.Background(), opts, nil)
	if err != nil {
		t.Fatal(err)
	}
	if fullCalls.Load() != 1 {
		t.Fatalf("second run refetched cached full record: calls=%d", fullCalls.Load())
	}
	if res2.Summary.Archived != 1 {
		t.Fatalf("unexpected second run summary: %+v", res2.Summary)
	}
	a, err := archive.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	rec, ok := a.Item("item-1")
	if !ok || rec.Source["rich_detail"] != true {
		t.Fatalf("rich_detail lost on second run: %+v", rec.Source)
	}
}

func TestArchiveLibraryCancellationDoesNotCorruptManifest(t *testing.T) {
	t.Parallel()
	downloadStarted := make(chan struct{}, 1)
	release := make(chan struct{})

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/media/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "user-1"})
		case "/media/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"_embedded": map[string]any{"media": []map[string]any{
					{"id": "slow-1", "filename": "GX010001.MP4", "file_size": 7, "captured_at": "2026-07-12T11:59:00Z", "type": "Video"},
				}},
				"_pages": map[string]any{"total_pages": 1},
			})
		case "/media/slow-1":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "slow-1"})
		case "/media/x/zip/source":
			select {
			case downloadStarted <- struct{}{}:
			default:
			}
			<-release
		default:
			http.NotFound(w, r)
		}
	}))
	defer func() {
		close(release)
		server.Close()
	}()

	envPath := writeEnv(t, "tok")
	root := filepath.Join(t.TempDir(), "GoPro")

	ctx, cancel := context.WithCancel(context.Background())
	var events []ArchiveEvent
	done := make(chan error, 1)
	go func() {
		_, err := ArchiveLibrary(ctx, ArchiveOptions{
			Root:             root,
			EnvPath:          envPath,
			Parallel:         1,
			PerPage:          100,
			DownloadAttempts: 2,
			RetryBase:        time.Millisecond,
			ClientOptions:    []gopro.Option{gopro.WithBaseURL(server.URL)},
		}, func(e ArchiveEvent) {
			events = append(events, e)
		})
		done <- err
	}()

	<-downloadStarted
	cancel()
	err := <-done
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	a, err := archive.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	rec, ok := a.Item("slow-1")
	if !ok {
		t.Fatal("item missing from manifest")
	}
	if rec.Status == "failed" || rec.Error != "" {
		t.Fatalf("cancellation polluted manifest with failure: status=%q error=%q", rec.Status, rec.Error)
	}

	sawCanceled := false
	for _, ev := range events {
		if ev.Result != nil && ev.Result.Status == "canceled" {
			sawCanceled = true
		}
	}
	if !sawCanceled {
		t.Fatal("expected canceled download event")
	}
}

func TestArchiveLibraryAuthExpiryReturnsErrAuthWithoutRecordingFailure(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/media/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "user-1"})
		case "/media/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"_embedded": map[string]any{"media": []map[string]any{
					{"id": "auth-1", "filename": "GX010001.MP4", "file_size": 7, "captured_at": "2026-07-12T11:59:00Z", "type": "Video"},
				}},
				"_pages": map[string]any{"total_pages": 1},
			})
		case "/media/auth-1":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "auth-1"})
		case "/media/x/zip/source":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	envPath := writeEnv(t, "tok")
	root := filepath.Join(t.TempDir(), "GoPro")

	_, err := ArchiveLibrary(context.Background(), ArchiveOptions{
		Root:             root,
		EnvPath:          envPath,
		Parallel:         1,
		PerPage:          100,
		DownloadAttempts: 1,
		ClientOptions:    []gopro.Option{gopro.WithBaseURL(server.URL)},
	}, nil)
	if !errors.Is(err, gopro.ErrAuth) {
		t.Fatalf("expected wrapped gopro.ErrAuth, got %v", err)
	}

	a, err := archive.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	rec, _ := a.Item("auth-1")
	if rec.Status == "failed" {
		t.Fatalf("auth expiry must not record permanent failure in manifest: %+v", rec)
	}
}

func TestArchiveLibraryBadZIPRecordsFailureAndReturnsIncomplete(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/media/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "user-1"})
		case "/media/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"_embedded": map[string]any{"media": []map[string]any{
					{"id": "bad-zip", "filename": "GX010001.MP4", "file_size": 7, "captured_at": "2026-07-12T11:59:00Z", "type": "Video"},
				}},
				"_pages": map[string]any{"total_pages": 1},
			})
		case "/media/bad-zip":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "bad-zip"})
		case "/media/x/zip/source":
			_, _ = w.Write([]byte("not a zip"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	envPath := writeEnv(t, "tok")
	root := filepath.Join(t.TempDir(), "GoPro")

	res, err := ArchiveLibrary(context.Background(), ArchiveOptions{
		Root:             root,
		EnvPath:          envPath,
		Parallel:         1,
		PerPage:          100,
		DownloadAttempts: 1,
		RetryBase:        time.Millisecond,
		ClientOptions:    []gopro.Option{gopro.WithBaseURL(server.URL)},
	}, nil)
	if !errors.Is(err, ErrArchiveIncomplete) {
		t.Fatalf("expected ErrArchiveIncomplete, got %v", err)
	}
	if res.Failures != 1 {
		t.Fatalf("expected 1 failure, got %d", res.Failures)
	}
	a, _ := archive.Open(root)
	rec, _ := a.Item("bad-zip")
	if rec.Status != "failed" {
		t.Fatalf("expected failed status in manifest, got %q", rec.Status)
	}
}

func TestVerifyArchiveAndRefreshSnapshot(t *testing.T) {
	t.Parallel()
	payload := zipBytes(t, map[string][]byte{"GX010001.MP4": []byte("payload")})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/media/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "user-1"})
		case "/media/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"_embedded": map[string]any{"media": []map[string]any{
					{"id": "v1", "filename": "GX010001.MP4", "file_size": 7, "captured_at": "2026-07-12T11:59:00Z", "type": "Video"},
				}},
				"_pages": map[string]any{"total_pages": 1},
			})
		case "/media/v1":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "v1"})
		case "/media/x/zip/source":
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	envPath := writeEnv(t, "tok")
	root := filepath.Join(t.TempDir(), "GoPro")

	if _, err := ArchiveLibrary(context.Background(), ArchiveOptions{
		Root:          root,
		EnvPath:       envPath,
		Parallel:      1,
		PerPage:       100,
		ClientOptions: []gopro.Option{gopro.WithBaseURL(server.URL)},
	}, nil); err != nil {
		t.Fatal(err)
	}

	if err := RefreshSnapshot(context.Background(), root, envPath, 100, nil, gopro.WithBaseURL(server.URL)); err != nil {
		t.Fatal(err)
	}

	vRes, err := VerifyArchive(context.Background(), root, "")
	if err != nil {
		t.Fatal(err)
	}
	if !vRes.Verification.OK() || vRes.Summary.Archived != 1 {
		t.Fatalf("unexpected verify result: %+v", vRes)
	}
}

func TestArchiveLibraryDiskSpaceCheckIncludesCorruptedItem(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/media/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "user-1"})
		case "/media/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"_embedded": map[string]any{"media": []map[string]any{
					{"id": "huge-corrupt", "filename": "HUGE.MP4", "file_size": int64(1) << 60, "captured_at": "2026-07-12T11:59:00Z", "type": "Video"},
				}},
				"_pages": map[string]any{"total_pages": 1},
			})
		case "/media/huge-corrupt":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "huge-corrupt"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	envPath := writeEnv(t, "tok")
	root := filepath.Join(t.TempDir(), "GoPro")

	// Pre-populate archive with huge-corrupt marked failed integrity so it MUST be counted in todo disk space.
	a, err := archive.New(root)
	if err != nil {
		t.Fatal(err)
	}
	filePath := filepath.Join(a.Root, "originals", "HUGE.MP4")
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filePath, []byte("small"), 0o644); err != nil {
		t.Fatal(err)
	}
	digest, size, _ := archive.SHA256File(filePath)
	item := gopro.MediaItem{ID: "huge-corrupt", Filename: "HUGE.MP4", FileSize: int64(1) << 60, CapturedAt: "2026-07-12T11:59:00Z", MediaType: "Video"}
	if err := a.RecordDownload(item, []archive.FileRecord{{Path: "originals/HUGE.MP4", Size: size, SHA256: digest}}, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filePath, []byte("bad!!"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := a.RecordVerification(a.Verify("")); err != nil {
		t.Fatal(err)
	}

	_, err = ArchiveLibrary(context.Background(), ArchiveOptions{
		Root:          root,
		EnvPath:       envPath,
		Parallel:      1,
		PerPage:       100,
		ClientOptions: []gopro.Option{gopro.WithBaseURL(server.URL)},
	}, nil)
	if err == nil || err.Error() == "" || !bytes.Contains([]byte(err.Error()), []byte("not enough free space")) {
		t.Fatalf("expected disk space error for corrupted huge item, got %v", err)
	}
}
