package gopro

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestParseCredential(t *testing.T) {
	for name, tc := range map[string]struct {
		value string
		want  string
	}{
		"bare token":          {value: "abc.def", want: "abc.def"},
		"cookie fragment":     {value: "other=x; gp_access_token=abc.def; another=y", want: "abc.def"},
		"cookie header":       {value: "Cookie: gp_access_token=abc.def; foo=bar", want: "abc.def"},
		"cookie header lower": {value: "cookie: gp_access_token=abc.def; foo=bar", want: "abc.def"},
		"cookie header late":  {value: "COOKIE: other=1; gp_access_token=abc.def; foo=bar", want: "abc.def"},
		"multiline headers":   {value: "Host: api.gopro.com\nCookie: gp_access_token=\"abc.def\"; foo=bar\n", want: "abc.def"},
		"missing":             {value: "other=x", want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			if got := ParseCredential(tc.value, "gp_access_token"); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSaveAndLoadCredentials(t *testing.T) {
	t.Setenv("AUTH_TOKEN", "")
	t.Setenv("USER_ID", "")

	envPath := filepath.Join(t.TempDir(), "nested", ".env")

	// Reject newlines in token or userID.
	if err := SaveCredentials(envPath, "tok\nINJECTED=1", "user"); err == nil {
		t.Fatal("expected error for newline in token")
	}
	if err := SaveCredentials(envPath, "tok", "user\r\nBAD=1"); err == nil {
		t.Fatal("expected error for CRLF in userID")
	}
	if err := SaveCredentials(envPath, "   ", "user"); err == nil {
		t.Fatal("expected error for empty token")
	}

	// Support tokens larger than bufio.Scanner's default 64 KB limit.
	longToken := strings.Repeat("a", 90*1024)
	if err := SaveCredentials(envPath, longToken, "user-1"); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(envPath)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Fatalf("expected 0600 permissions, got %o", perm)
		}
	}

	gotToken, gotUser, err := LoadCredentials(envPath)
	if err != nil {
		t.Fatal(err)
	}
	if gotToken != longToken || gotUser != "user-1" {
		t.Fatalf("round-trip mismatch: len(token)=%d user=%q", len(gotToken), gotUser)
	}
}

func TestLoadCredentialsReturnsNonExistErrors(t *testing.T) {
	t.Setenv("AUTH_TOKEN", "")
	t.Setenv("USER_ID", "")

	// Non-existent file is ignored (returns "not connected").
	missing := filepath.Join(t.TempDir(), "missing.env")
	if _, _, err := LoadCredentials(missing); err == nil || !strings.Contains(err.Error(), "not connected") {
		t.Fatalf("expected not-connected error for missing file, got %v", err)
	}

	// Passing a directory path causes an I/O read error, which MUST NOT be silently ignored.
	dir := t.TempDir()
	if _, _, err := LoadCredentials(dir); err == nil || !strings.Contains(err.Error(), "read credentials file") {
		t.Fatalf("expected read error for directory path, got %v", err)
	}
}
