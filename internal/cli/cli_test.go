package cli

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/azohra/gopro-yank/internal/archive"
	"github.com/azohra/gopro-yank/internal/gopro"
	"github.com/azohra/gopro-yank/internal/web"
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

func newTestApp(opts ...gopro.Option) (*App, *bytes.Buffer, *bytes.Buffer) {
	var stdout, stderr bytes.Buffer
	app := &App{
		Stdin:         strings.NewReader(""),
		Stdout:        &stdout,
		Stderr:        &stderr,
		Version:       "1.0.0-test",
		ClientOptions: opts,
		HasDesktop:    func() bool { return false },
		OpenURL:       func(string) error { return nil },
		RunUI:         func(context.Context, web.Options) error { return nil },
	}
	return app, &stdout, &stderr
}

func TestHelpVersionDemoAndUnknownCommands(t *testing.T) {
	app, stdout, stderr := newTestApp()
	if code := app.Run(context.Background(), []string{"--help"}); code != 0 {
		t.Fatalf("help exit code = %d", code)
	}
	for _, cmd := range []string{"library", "archive", "verify", "status", "list", "report", "skip", "login", "--demo", "--no-browser", "--port", "--version"} {
		if !strings.Contains(stdout.String(), cmd) {
			t.Fatalf("--help missing %q:\n%s", cmd, stdout.String())
		}
	}
	if strings.Contains(stdout.String(), "manifest") {
		t.Fatal("--help should not advertise dropped manifest command")
	}

	stdout.Reset()
	stderr.Reset()
	if code := app.Run(context.Background(), []string{"--version"}); code != 0 || strings.TrimSpace(stdout.String()) != "gopro-yank 1.0.0-test" {
		t.Fatalf("version: code=%d out=%q", code, stdout.String())
	}

	// Headless bare invocation prints usage and exits 0 without launching UI.
	var launched bool
	app.RunUI = func(_ context.Context, _ web.Options) error {
		launched = true
		return nil
	}
	stdout.Reset()
	if code := app.Run(context.Background(), nil); code != 0 || launched || !strings.Contains(stdout.String(), "Open the web app in your browser") {
		t.Fatalf("headless bare invocation: code=%d launched=%v out=%q", code, launched, stdout.String())
	}

	// Dropped manifest command returns exit code 2.
	stdout.Reset()
	stderr.Reset()
	if code := app.Run(context.Background(), []string{"manifest"}); code != 2 {
		t.Fatalf("manifest should fail with exit code 2, got %d", code)
	}

	// Explicit --demo --no-browser works even without a desktop session (SSH / CI safe).
	var gotOpts web.Options
	app.RunUI = func(_ context.Context, opts web.Options) error {
		gotOpts = opts
		return nil
	}
	stdout.Reset()
	stderr.Reset()
	if code := app.Run(context.Background(), []string{"--demo", "--no-browser", "--port", "4567", "--out", "/tmp/demo-out"}); code != 0 {
		t.Fatalf("headless --demo --no-browser failed: code=%d err=%q", code, stderr.String())
	}
	if !gotOpts.Demo || !gotOpts.NoBrowser || gotOpts.Port != 4567 || gotOpts.ArchiveRoot != "/tmp/demo-out" {
		t.Fatalf("unexpected web options: %+v", gotOpts)
	}

	// Desktop bare invocation launches RunUI with NoBrowser=false.
	app.HasDesktop = func() bool { return true }
	gotOpts = web.Options{}
	if code := app.Run(context.Background(), nil); code != 0 || gotOpts.Demo || gotOpts.NoBrowser {
		t.Fatalf("desktop bare invocation: code=%d opts=%+v", code, gotOpts)
	}

	// Invalid port or unknown flag returns exit code 2.
	stderr.Reset()
	if code := app.Run(context.Background(), []string{"--port", "70000"}); code != 2 {
		t.Fatalf("invalid port exit code = %d, want 2", code)
	}
	stderr.Reset()
	if code := app.Run(context.Background(), []string{"--bogus-flag"}); code != 2 {
		t.Fatalf("unknown UI flag exit code = %d, want 2", code)
	}
}

func TestFlagErrorsPrintOnceAndSubcommandHelpExitsZero(t *testing.T) {
	app, stdout, stderr := newTestApp()
	if code := app.Run(context.Background(), []string{"status", "--no-such-flag"}); code != 2 {
		t.Fatalf("bad flag exit code = %d, want 2", code)
	}
	if count := strings.Count(stderr.String(), "no-such-flag"); count != 1 {
		t.Fatalf("expected flag error to print once, got %d times:\n%s", count, stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := app.Run(context.Background(), []string{"archive", "--help"}); code != 0 {
		t.Fatalf("archive --help exit code = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "-out") || stderr.Len() != 0 {
		t.Fatalf("unexpected subcommand help output: out=%q err=%q", stdout.String(), stderr.String())
	}
}

func TestEndToEndPullAliasLibraryStatusListVerifyReportSkipAndLogin(t *testing.T) {
	payload := zipBytes(t, map[string][]byte{"GX010001.MP4": []byte("payload")})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/media/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "user-1"})
		case "/media/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"_embedded": map[string]any{"media": []map[string]any{
					{"id": "cloud-item", "filename": "GX010001.MP4", "file_size": 7, "created_at": "2026-07-12T12:00:00Z", "captured_at": "2026-07-12T11:59:00Z", "type": "Video"},
					{"id": "pending-item", "filename": "GX010002.MP4", "file_size": 7, "created_at": "2026-07-12T12:00:00Z", "captured_at": "2026-07-12T11:59:00Z", "type": "Video"},
				}},
				"_pages": map[string]any{"total_pages": 1},
			})
		case "/media/cloud-item":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "cloud-item", "filename": "GX010001.MP4", "file_size": 7, "type": "Video", "full": true})
		case "/media/pending-item":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "pending-item", "filename": "GX010002.MP4", "file_size": 7, "type": "Video"})
		case "/media/x/zip/source":
			if r.URL.Query().Get("ids") == "pending-item" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	t.Setenv("AUTH_TOKEN", "")
	t.Setenv("USER_ID", "")
	root := filepath.Join(t.TempDir(), "GoPro")
	envPath := filepath.Join(t.TempDir(), ".env")

	// 1. login --no-browser --paste with Cookie header prefix
	app, stdout, stderr := newTestApp(gopro.WithBaseURL(server.URL))
	app.Stdin = strings.NewReader("Cookie: gp_access_token=my-tok; other=1\n")
	if code := app.Run(context.Background(), []string{"login", "--no-browser", "--paste", "--env-file", envPath}); code != 0 {
		t.Fatalf("login failed: code=%d err=%s", code, stderr.String())
	}

	// 2. library (read-only)
	stdout.Reset()
	if code := app.Run(context.Background(), []string{"library", "--out", root, "--env-file", envPath}); code != 0 {
		t.Fatalf("library failed: code=%d err=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Nothing was downloaded.") {
		t.Fatalf("library output missing confirmation:\n%s", stdout.String())
	}

	// 3. pull silent alias archives cloud-item and fails pending-item (exit 1)
	stdout.Reset()
	stderr.Reset()
	if code := app.Run(context.Background(), []string{"pull", "--out", root, "--env-file", envPath, "--parallel", "1"}); code != 1 {
		t.Fatalf("expected pull exit 1 due to pending-item 404, got %d (out=%s err=%s)", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stdout.String(), "✓ ") || !strings.Contains(stdout.String(), "✗ pending-item") {
		t.Fatalf("pull output missing ok/fail markers:\n%s", stdout.String())
	}

	// 4. skip with flags AFTER positional media ID!
	stdout.Reset()
	stderr.Reset()
	if code := app.Run(context.Background(), []string{"skip", "pending-item", "--reason", "broken in cloud", "--out", root}); code != 0 {
		t.Fatalf("skip (flags after ID) failed: code=%d err=%s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "manual pending-item") {
		t.Fatalf("unexpected skip output: %s", stdout.String())
	}

	// 5. status and verify now both succeed cleanly (exit 0)
	stdout.Reset()
	if code := app.Run(context.Background(), []string{"status", "--out", root}); code != 0 || !strings.Contains(stdout.String(), "DOWNLOADABLE MEDIA EXPORT COMPLETE") {
		t.Fatalf("status failed: code=%d out=%s err=%s", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	if code := app.Run(context.Background(), []string{"verify", "--out", root}); code != 0 || !strings.Contains(stdout.String(), "File check: passed") {
		t.Fatalf("verify failed: code=%d out=%s err=%s", code, stdout.String(), stderr.String())
	}

	// 6. list --done --json and mutually exclusive error
	stdout.Reset()
	if code := app.Run(context.Background(), []string{"list", "--out", root, "--done", "--json"}); code != 0 || !strings.Contains(stdout.String(), `"media_id":"cloud-item"`) {
		t.Fatalf("list --done --json failed: code=%d out=%s", code, stdout.String())
	}
	if code := app.Run(context.Background(), []string{"list", "--out", root, "--pending", "--done"}); code != 2 {
		t.Fatalf("expected exit 2 for --pending --done, got %d", code)
	}

	// 7. report --open invokes OpenURL with encoded file:// URL
	var openedURL string
	app.OpenURL = func(u string) error {
		openedURL = u
		return nil
	}
	stdout.Reset()
	if code := app.Run(context.Background(), []string{"report", "--out", root, "--open"}); code != 0 {
		t.Fatalf("report --open failed: code=%d err=%s", code, stderr.String())
	}
	if !strings.HasPrefix(openedURL, "file:///") || !strings.HasSuffix(openedURL, "/report.html") {
		t.Fatalf("unexpected report URL: %q", openedURL)
	}

	// 8. Corrupt archived file -> verify returns exit 1
	arch, err := archive.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	rec, _ := arch.Item("cloud-item")
	filePath, _ := archive.SecureJoin(arch.Root, rec.Files[0].Path)
	if err := os.WriteFile(filePath, []byte("corrupt"), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	if code := app.Run(context.Background(), []string{"verify", "--out", root}); code != 1 || !strings.Contains(stdout.String(), "MEDIA EXPORT NEEDS ATTENTION") {
		t.Fatalf("corrupted verify: code=%d out=%s", code, stdout.String())
	}
}
