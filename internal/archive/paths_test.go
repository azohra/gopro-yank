package archive

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestSecureJoinRejectsEscapesAndInvalidForms(t *testing.T) {
	t.Parallel()
	root := t.TempDir()

	badPaths := []string{
		"",
		".",
		"./",
		"a/..",
		"../outside.mp4",
		"originals/../../outside.mp4",
		"/etc/passwd",
		"originals\\file.mp4",
		"C:file.mp4",
		"C:dir/file.mp4",
		"originals/bad\x00name.mp4",
	}
	for _, rel := range badPaths {
		if got, err := SecureJoin(root, rel); err == nil {
			t.Errorf("SecureJoin(%q) unexpectedly succeeded: %q", rel, got)
		}
	}

	// Valid path under a root that does not exist yet (resolves macOS /var -> /private/var consistently).
	futureRoot := filepath.Join(t.TempDir(), "does-not-exist", "GoPro")
	got, err := SecureJoin(futureRoot, "originals/2026/07/12/id-01/GX010001.MP4")
	if err != nil {
		t.Fatalf("expected valid path under missing root, got %v", err)
	}
	if !strings.HasSuffix(filepath.ToSlash(got), "/originals/2026/07/12/id-01/GX010001.MP4") {
		t.Fatalf("unexpected joined path: %q", got)
	}

	if runtime.GOOS != "windows" {
		outside := t.TempDir()
		if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
			t.Fatal(err)
		}
		if _, err := SecureJoin(root, "escape/file.mp4"); err == nil {
			t.Fatal("symlink escape accepted")
		}
		if err := os.Symlink(root, filepath.Join(root, "self")); err != nil {
			t.Fatal(err)
		}
		if _, err := SecureJoin(root, "self"); err == nil {
			t.Fatal("symlink resolving to root itself accepted")
		}
		if err := os.Symlink(filepath.Join(outside, "dangling"), filepath.Join(root, "dangling")); err != nil {
			t.Fatal(err)
		}
		if _, err := SecureJoin(root, "dangling/file.mp4"); err == nil {
			t.Fatal("dangling symlink accepted")
		}
	}
}

func TestDatePathValidation(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"2026-07-12T11:59:00Z": "2026/07/12",
		"2025-01-31":           "2025/01/31",
		"2026-13-01T00:00:00Z": "_unsorted",
		"2026-00-10":           "_unsorted",
		"2026-07-00":           "_unsorted",
		"2026-07-32":           "_unsorted",
		"2026/07/12":           "_unsorted",
		"../a/bc/de":           "_unsorted",
		"abcd-01-01":           "_unsorted",
		"2026-07":              "_unsorted",
		"":                     "_unsorted",
	}
	for input, want := range cases {
		if got := DatePath(input); got != want {
			t.Errorf("DatePath(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestSafeFilename(t *testing.T) {
	t.Parallel()
	if got := SafeFilename(`folder\subdir\CON.mp4`); got != "_CON.mp4" {
		t.Fatalf("reserved Windows name: got %q, want _CON.mp4", got)
	}
	if got := SafeFilename("..hidden.. "); got != "hidden" {
		t.Fatalf("dots and spaces: got %q, want hidden", got)
	}
	if got := SafeFilename("..."); got != "unknown" {
		t.Fatalf("only dots: got %q, want unknown", got)
	}
	longName := strings.Repeat("x", 260) + ".MP4"
	got := SafeFilename(longName)
	if len(got) > maxSafeFilenameBytes || !strings.HasSuffix(got, ".MP4") {
		t.Fatalf("overlong filename not capped cleanly: len=%d got=%q", len(got), got)
	}
}

func TestHumanBytes(t *testing.T) {
	t.Parallel()
	cases := map[int64]string{
		-10:                    "0 B",
		0:                      "0 B",
		512:                    "512 B",
		1023:                   "1023 B",
		1024:                   "1.0 KB",
		1536:                   "1.5 KB",
		1024 * 1024:            "1.0 MB",
		5 * 1024 * 1024 * 1024: "5.0 GB",
	}
	for input, want := range cases {
		if got := HumanBytes(input); got != want {
			t.Errorf("HumanBytes(%d) = %q, want %q", input, got, want)
		}
	}
}

func TestFreeDiskBytesWalksUpMissingDirectory(t *testing.T) {
	t.Parallel()
	missing := filepath.Join(t.TempDir(), "not", "yet", "created", "GoPro")
	free, ok := FreeDiskBytes(missing)
	if !ok || free <= 0 {
		t.Fatalf("expected positive free disk bytes for missing subdir, got (%d, %v)", free, ok)
	}
}
