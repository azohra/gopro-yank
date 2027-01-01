package web

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/azohra/gopro-yank/internal/archive"
	"github.com/azohra/gopro-yank/internal/gopro"
)

func zipBytes(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		entry, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := entry.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func doReq(t *testing.T, srv *Server, method, target string, body any, authenticated bool) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, "http://"+srv.Host()+target, reader)
	req.Host = srv.Host()
	if authenticated {
		req.Header.Set("Authorization", "Bearer "+srv.Token())
	}
	if method == http.MethodPost {
		req.Header.Set("X-GoPro-Yank", "1")
		req.Header.Set("Origin", "http://"+srv.Host())
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	return rec
}

func waitForIdle(t *testing.T, srv *Server) StateSnapshot {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap := srv.snapshot()
		if snap.Task == nil {
			return snap
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("timed out waiting for background task to complete")
	return StateSnapshot{}
}

func TestMain(m *testing.M) {
	_ = os.Unsetenv("AUTH_TOKEN")
	_ = os.Unsetenv("USER_ID")
	os.Exit(m.Run())
}

func TestEmbeddedFaviconMatchesWebsiteByteForByte(t *testing.T) {
	t.Parallel()
	wwwFavicon, err := os.ReadFile(filepath.Join("..", "..", "www", "public", "favicon.svg"))
	if err != nil {
		t.Fatalf("read www favicon: %v", err)
	}
	embedded, err := embeddedAssets.ReadFile("assets/favicon.svg")
	if err != nil {
		t.Fatalf("read embedded favicon: %v", err)
	}
	if !bytes.Equal(wwwFavicon, embedded) {
		t.Fatal("internal/web/assets/favicon.svg does not match www/public/favicon.svg byte-for-byte")
	}
}

func TestOpenHelpersAndDesktopDetection(t *testing.T) {
	t.Parallel()
	got, err := FileURL(filepath.Join(t.TempDir(), "My GoPro #1", "report.html"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got, "file:///") || !strings.Contains(got, "My%20GoPro%20%231") {
		t.Fatalf("unexpected encoded file URL: %q", got)
	}

	if FormatVersion("3.0.0") != "v3.0.0" || FormatVersion("v3.0.0") != "v3.0.0" || FormatVersion("dev") != "dev" || FormatVersion("") != "dev" {
		t.Fatalf("unexpected FormatVersion results")
	}

	env := func(values map[string]string) func(string) string {
		return func(key string) string { return values[key] }
	}
	if !hasDesktopSession("darwin", env(nil)) {
		t.Fatal("darwin without SSH should have desktop session")
	}
	if !hasDesktopSession("windows", env(nil)) {
		t.Fatal("windows without SSH should have desktop session")
	}
	if hasDesktopSession("darwin", env(map[string]string{"SSH_CONNECTION": "1.2.3.4 1234 5.6.7.8 22"})) {
		t.Fatal("darwin over SSH_CONNECTION should not have desktop session")
	}
	if hasDesktopSession("windows", env(map[string]string{"SSH_TTY": "/dev/pts/0"})) {
		t.Fatal("windows over SSH_TTY should not have desktop session")
	}
	if hasDesktopSession("linux", env(nil)) {
		t.Fatal("linux without DISPLAY/WAYLAND_DISPLAY should not have desktop session")
	}
	if !hasDesktopSession("linux", env(map[string]string{"DISPLAY": ":0"})) {
		t.Fatal("linux with DISPLAY should have desktop session")
	}
	if !hasDesktopSession("linux", env(map[string]string{"WAYLAND_DISPLAY": "wayland-0"})) {
		t.Fatal("linux with WAYLAND_DISPLAY should have desktop session")
	}
}

func TestFSBrowserAndMkdirValidation(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	subArchive := filepath.Join(base, "ExistingArchive")
	subPlain := filepath.Join(base, "PlainDir")
	subHidden := filepath.Join(base, ".hidden")
	for _, dir := range []string{subArchive, subPlain, subHidden} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, "secret.txt"), []byte("do not expose"), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := archive.New(subArchive)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Save(); err != nil {
		t.Fatal(err)
	}

	reg := newFSRegistry()
	baseID := reg.registerChain(base)

	// Non-existent child walks up to nearest existing directory.
	listing, err := listRegisteredFS(reg, "", filepath.Join(base, "NotYetCreated"))
	if err != nil {
		t.Fatalf("listRegisteredFS failed: %v", err)
	}
	if listing.Path != base && listing.Path != func() string { p, _ := filepath.EvalSymlinks(base); return p }() {
		resolvedBase, _ := filepath.EvalSymlinks(base)
		resolvedList, _ := filepath.EvalSymlinks(listing.Path)
		if resolvedBase != resolvedList {
			t.Fatalf("listing.Path = %q, want %q", listing.Path, base)
		}
	}
	if listing.ID == "" {
		t.Fatal("expected non-empty listing.ID")
	}
	if len(listing.Dirs) != 2 {
		t.Fatalf("expected 2 non-hidden dirs (no files or dotfiles), got %+v", listing.Dirs)
	}
	if listing.Dirs[0].Name != "ExistingArchive" || !listing.Dirs[0].HasArchive || listing.Dirs[0].ID == "" {
		t.Fatalf("expected ExistingArchive with HasArchive=true, got %+v", listing.Dirs[0])
	}
	if listing.Dirs[1].Name != "PlainDir" || listing.Dirs[1].HasArchive || listing.Dirs[1].ID == "" {
		t.Fatalf("expected PlainDir with HasArchive=false, got %+v", listing.Dirs[1])
	}
	if !listing.FreeKnown {
		t.Fatal("expected FreeKnown=true")
	}

	// Unknown ID is rejected.
	if _, err := listRegisteredFS(reg, "dir-999999", base); err == nil {
		t.Fatal("expected unknown folder ID to be rejected")
	}

	// Valid mkdir.
	createdID, created, err := mkdirRegisteredFS(reg, baseID, "Trip 2026")
	if err != nil {
		t.Fatalf("mkdirRegisteredFS valid failed: %v", err)
	}
	if createdID == "" {
		t.Fatal("expected non-empty createdID")
	}
	if info, statErr := os.Stat(created); statErr != nil || !info.IsDir() {
		t.Fatalf("created directory missing: %v", statErr)
	}

	// Invalid mkdir names must all be rejected.
	for _, bad := range []string{"", ".", "..", "a..b", "a/b", `a\b`, " lead", "trail ", "bad\x00name", "bad\nname"} {
		if _, _, err := mkdirRegisteredFS(reg, baseID, bad); err == nil {
			t.Fatalf("mkdirRegisteredFS(%q) unexpectedly succeeded", bad)
		}
	}
	if _, _, err := mkdirRegisteredFS(reg, "dir-unknown", "child"); err == nil {
		t.Fatal("mkdirRegisteredFS should reject unknown parent ID")
	}
}

func TestSecurityHeadersAuthHostAndCSRF(t *testing.T) {
	t.Parallel()
	srv, err := NewServer(context.Background(), Options{Demo: true, NoBrowser: true})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	if !strings.HasPrefix(srv.Host(), "127.0.0.1:") {
		t.Fatalf("server must bind to 127.0.0.1, got %q", srv.Host())
	}

	// 1. LaunchURL carries fragment token (never sent over HTTP; no cookies set).
	if !strings.HasPrefix(srv.LaunchURL(), "http://127.0.0.1:") || !strings.Contains(srv.LaunchURL(), "/#token="+srv.Token()) {
		t.Fatalf("unexpected LaunchURL: %q", srv.LaunchURL())
	}
	rec := doReq(t, srv, http.MethodGet, "/", nil, false)
	if rec.Code != http.StatusOK || len(rec.Result().Cookies()) != 0 {
		t.Fatalf("root GET: code=%d cookies=%+v", rec.Code, rec.Result().Cookies())
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		rec.Header().Get("X-Frame-Options") != "DENY" ||
		rec.Header().Get("Referrer-Policy") != "no-referrer" ||
		!strings.Contains(rec.Header().Get("Content-Security-Policy"), "script-src 'self'") {
		t.Fatalf("missing security headers: %+v", rec.Header())
	}

	// 2. /api/* requires Authorization: Bearer <token>.
	for _, endpoint := range []string{"/api/state", "/api/events", "/api/fs", "/api/report"} {
		r := doReq(t, srv, http.MethodGet, endpoint, nil, false)
		if r.Code != http.StatusUnauthorized {
			t.Fatalf("unauthenticated GET %s = %d, want 401", endpoint, r.Code)
		}
	}

	// 3. Wrong bearer token rejected with 401.
	badTokReq := httptest.NewRequest(http.MethodGet, "http://"+srv.Host()+"/api/state", nil)
	badTokReq.Host = srv.Host()
	badTokReq.Header.Set("Authorization", "Bearer wrong")
	badTokRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(badTokRec, badTokReq)
	if badTokRec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong bearer token status = %d, want 401", badTokRec.Code)
	}

	// 4. DNS rebinding host rejected with 403.
	rebindReq := httptest.NewRequest(http.MethodGet, "http://evil.local/api/state", nil)
	rebindReq.Host = "evil.local"
	rebindReq.Header.Set("Authorization", "Bearer "+srv.Token())
	rebindRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rebindRec, rebindReq)
	if rebindRec.Code != http.StatusForbidden {
		t.Fatalf("DNS rebinding host status = %d, want 403", rebindRec.Code)
	}

	// 5. POST without X-GoPro-Yank rejected with 403.
	noHdrReq := httptest.NewRequest(http.MethodPost, "http://"+srv.Host()+"/api/inspect", nil)
	noHdrReq.Host = srv.Host()
	noHdrReq.Header.Set("Authorization", "Bearer "+srv.Token())
	noHdrRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(noHdrRec, noHdrReq)
	if noHdrRec.Code != http.StatusForbidden {
		t.Fatalf("POST without X-GoPro-Yank = %d, want 403", noHdrRec.Code)
	}

	// 6. POST with wrong Origin rejected with 403.
	badOrigReq := httptest.NewRequest(http.MethodPost, "http://"+srv.Host()+"/api/inspect", nil)
	badOrigReq.Host = srv.Host()
	badOrigReq.Header.Set("Authorization", "Bearer "+srv.Token())
	badOrigReq.Header.Set("X-GoPro-Yank", "1")
	badOrigReq.Header.Set("Origin", "http://evil.example")
	badOrigRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(badOrigRec, badOrigReq)
	if badOrigRec.Code != http.StatusForbidden {
		t.Fatalf("POST with evil Origin = %d, want 403", badOrigRec.Code)
	}

	// 7. Static assets served with correct content types and Cache-Control on /api/*.
	for path, wantType := range map[string]string{
		"/":                   "text/html",
		"/assets/styles.css":  "text/css",
		"/assets/app.js":      "text/javascript",
		"/assets/favicon.svg": "image/svg+xml",
	} {
		r := doReq(t, srv, http.MethodGet, path, nil, true)
		if r.Code != http.StatusOK || !strings.Contains(r.Header().Get("Content-Type"), wantType) {
			t.Fatalf("GET %s: code=%d type=%q", path, r.Code, r.Header().Get("Content-Type"))
		}
	}
	apiRec := doReq(t, srv, http.MethodGet, "/api/state", nil, true)
	if apiRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("/api/state Cache-Control = %q, want no-store", apiRec.Header().Get("Cache-Control"))
	}
}

func TestDemoModeSandboxEndToEnd(t *testing.T) {
	t.Parallel()
	// Even with a real archive in temp dir, demo mode must ignore it completely.
	realRoot := t.TempDir()
	realArch, _ := archive.New(realRoot)
	_ = realArch.Save()

	srv, err := NewServer(context.Background(), Options{
		Version:     "3.0.0",
		Demo:        true,
		ArchiveRoot: realRoot,
		NoBrowser:   true,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	srv.mu.Lock()
	srv.demo.stepDelayMS = 1
	srv.mu.Unlock()

	// Initial state.
	rec := doReq(t, srv, http.MethodGet, "/api/state", nil, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("state status = %d", rec.Code)
	}
	var snap StateSnapshot
	if err := json.Unmarshal(rec.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if !snap.Demo || !snap.Connected || snap.ArchiveRoot != demoDefaultRoot {
		t.Fatalf("unexpected initial demo state: %+v", snap)
	}
	if snap.Inspection == nil || snap.Inspection.Total != 847 || snap.Inspection.Archived != 312 || snap.Inspection.Remaining != 531 || snap.Inspection.Manual != 4 {
		t.Fatalf("unexpected demo inspection counts: %+v", snap.Inspection)
	}
	if len(snap.Inspection.Items) < 20 {
		t.Fatalf("expected rich demo sample items, got %d", len(snap.Inspection.Items))
	}

	// Demo report HTML works.
	repRec := doReq(t, srv, http.MethodGet, "/api/report", nil, true)
	if repRec.Code != http.StatusOK || !strings.Contains(repRec.Body.String(), "OFFLINE DEMO REPORT") {
		t.Fatalf("demo report failed: code=%d", repRec.Code)
	}

	// Demo FS browse & in-memory mkdir using server-issued directory IDs.
	initFSRec := doReq(t, srv, http.MethodGet, "/api/fs", nil, true)
	if initFSRec.Code != http.StatusOK {
		t.Fatalf("demo initial fs failed: %d", initFSRec.Code)
	}
	var initFS FSListing
	if err := json.Unmarshal(initFSRec.Body.Bytes(), &initFS); err != nil {
		t.Fatal(err)
	}
	var lacieID string
	for _, vol := range initFS.Volumes {
		if vol.Path == "/Volumes/LaCie 4TB" {
			lacieID = vol.ID
		}
	}
	if lacieID == "" {
		t.Fatalf("expected LaCie 4TB volume ID in %+v", initFS.Volumes)
	}
	fsRec := doReq(t, srv, http.MethodGet, "/api/fs?id="+lacieID, nil, true)
	if fsRec.Code != http.StatusOK || !strings.Contains(fsRec.Body.String(), "GoPro") {
		t.Fatalf("demo fs browse failed: %d %s", fsRec.Code, fsRec.Body.String())
	}
	var lacieListing FSListing
	_ = json.Unmarshal(fsRec.Body.Bytes(), &lacieListing)
	var externalGoProID string
	for _, d := range lacieListing.Dirs {
		if d.Path == demoExternalRoot {
			externalGoProID = d.ID
		}
	}
	if externalGoProID == "" {
		t.Fatalf("expected %s dir ID in %+v", demoExternalRoot, lacieListing.Dirs)
	}

	mkRec := doReq(t, srv, http.MethodPost, "/api/fs/mkdir", map[string]string{
		"parent_id": lacieID,
		"name":      "Summer2026",
	}, true)
	if mkRec.Code != http.StatusOK || !strings.Contains(mkRec.Body.String(), "/Volumes/LaCie 4TB/Summer2026") {
		t.Fatalf("demo mkdir failed: %d %s", mkRec.Code, mkRec.Body.String())
	}

	// Switch demo folder to fresh external drive -> replans to 0 archived.
	fldRec := doReq(t, srv, http.MethodPost, "/api/folder", map[string]string{"id": externalGoProID}, true)
	if fldRec.Code != http.StatusOK {
		t.Fatalf("demo folder switch failed: %d %s", fldRec.Code, fldRec.Body.String())
	}
	_ = json.Unmarshal(fldRec.Body.Bytes(), &snap)
	if snap.Archive.Exists || snap.Inspection.Archived != 0 || snap.Inspection.Remaining != 843 {
		t.Fatalf("expected empty archive on external drive, got archive=%+v insp=%+v", snap.Archive, snap.Inspection)
	}

	// Skip item updates manual count.
	skipRec := doReq(t, srv, http.MethodPost, "/api/skip", map[string]string{"id": "gp-847", "reason": "export in Quik"}, true)
	if skipRec.Code != http.StatusOK {
		t.Fatalf("demo skip failed: %d %s", skipRec.Code, skipRec.Body.String())
	}
	_ = json.Unmarshal(skipRec.Body.Bytes(), &snap)
	if snap.Inspection.Manual != 5 {
		t.Fatalf("expected manual=5 after skip, got %d", snap.Inspection.Manual)
	}

	// Archive requires confirmation.
	unconfRec := doReq(t, srv, http.MethodPost, "/api/archive", map[string]bool{"confirmed": false}, true)
	if unconfRec.Code != http.StatusBadRequest {
		t.Fatalf("unconfirmed archive = %d, want 400", unconfRec.Code)
	}

	// Confirmed demo archive completes cleanly.
	archRec := doReq(t, srv, http.MethodPost, "/api/archive", map[string]bool{"confirmed": true}, true)
	if archRec.Code != http.StatusAccepted {
		t.Fatalf("demo archive start = %d", archRec.Code)
	}
	snap = waitForIdle(t, srv)
	if snap.Inspection.Remaining != 0 || snap.Banner == nil || snap.Banner.Title != "DOWNLOADABLE MEDIA EXPORT COMPLETE" {
		t.Fatalf("unexpected post-archive demo state: insp=%+v banner=%+v", snap.Inspection, snap.Banner)
	}

	// Verify in demo mode passes cleanly after archive.
	verRec := doReq(t, srv, http.MethodPost, "/api/verify", map[string]bool{}, true)
	if verRec.Code != http.StatusAccepted {
		t.Fatalf("demo verify start = %d", verRec.Code)
	}
	snap = waitForIdle(t, srv)
	if snap.Banner == nil || snap.Banner.Tone != "good" {
		t.Fatalf("unexpected post-verify demo banner: %+v", snap.Banner)
	}

	// Delete rejects mismatched confirm or root, succeeds when exact.
	if r := doReq(t, srv, http.MethodPost, "/api/delete", map[string]string{"confirm": "delete", "root": demoExternalRoot}, true); r.Code != http.StatusBadRequest {
		t.Fatalf("lowercase delete confirm = %d, want 400", r.Code)
	}
	if r := doReq(t, srv, http.MethodPost, "/api/delete", map[string]string{"confirm": "DELETE", "root": "~/wrong"}, true); r.Code != http.StatusBadRequest {
		t.Fatalf("wrong root delete = %d, want 400", r.Code)
	}
	delRec := doReq(t, srv, http.MethodPost, "/api/delete", map[string]string{"confirm": "DELETE", "root": demoExternalRoot}, true)
	if delRec.Code != http.StatusOK {
		t.Fatalf("demo delete failed: %d %s", delRec.Code, delRec.Body.String())
	}
	_ = json.Unmarshal(delRec.Body.Bytes(), &snap)
	if snap.Archive.Exists {
		t.Fatal("expected demo archive to be deleted")
	}

	// Dismiss clears banner.
	disRec := doReq(t, srv, http.MethodPost, "/api/dismiss", nil, true)
	if disRec.Code != http.StatusOK {
		t.Fatalf("dismiss = %d", disRec.Code)
	}
	_ = json.Unmarshal(disRec.Body.Bytes(), &snap)
	if snap.Banner != nil {
		t.Fatal("expected banner cleared after dismiss")
	}
}

func TestLiveServerFlowSSEAuthResetAndGracefulQuit(t *testing.T) {
	t.Parallel()
	payload := zipBytes(t, map[string][]byte{"GX010001.MP4": []byte("video-bytes")})
	var failAuth atomic.Bool

	mockGoPro := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failAuth.Load() {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/media/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "user-42"})
		case "/media/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"_embedded": map[string]any{"media": []map[string]any{
					{"id": "ok-1", "filename": "GX010001.MP4", "file_size": 11, "created_at": "2026-07-12T12:00:00Z", "captured_at": "2026-07-12T11:59:00Z", "type": "Video"},
					{"id": "missing-2", "filename": "GX010002.MP4", "file_size": 11, "created_at": "2026-07-12T12:00:00Z", "captured_at": "2026-07-12T11:59:00Z", "type": "Video"},
				}},
				"_pages": map[string]any{"total_pages": 1},
			})
		case "/media/ok-1":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "ok-1", "filename": "GX010001.MP4", "file_size": 11, "type": "Video"})
		case "/media/missing-2":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "missing-2", "filename": "GX010002.MP4", "file_size": 11, "type": "Video"})
		case "/media/x/zip/source":
			if r.URL.Query().Get("ids") == "missing-2" {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer mockGoPro.Close()

	root := filepath.Join(t.TempDir(), "GoProArchive")
	envPath := filepath.Join(t.TempDir(), ".env")

	var stdout bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv, err := NewServer(ctx, Options{
		Version:       "3.0.0",
		ArchiveRoot:   root,
		EnvPath:       envPath,
		NoBrowser:     true,
		Stdout:        &stdout,
		ClientOptions: []gopro.Option{gopro.WithBaseURL(mockGoPro.URL)},
	})
	if err != nil {
		t.Fatal(err)
	}

	serveDone := make(chan error, 1)
	go func() {
		serveDone <- srv.Serve(ctx)
	}()

	client := &http.Client{Timeout: 5 * time.Second}

	// Serve index over real TCP (no cookie set).
	resp, err := client.Get(srv.BaseURL() + "/")
	if err != nil {
		t.Fatalf("root GET failed: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(resp.Cookies()) != 0 {
		t.Fatalf("unexpected root response: status=%d cookies=%v", resp.StatusCode, resp.Cookies())
	}

	// Open real SSE stream using Authorization: Bearer and verify initial state event arrives.
	sseCtx, sseCancel := context.WithCancel(context.Background())
	defer sseCancel()
	sseReq, _ := http.NewRequestWithContext(sseCtx, http.MethodGet, srv.BaseURL()+"/api/events", nil)
	sseReq.Header.Set("Authorization", "Bearer "+srv.Token())
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("SSE connect failed: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()
	reader := bufio.NewReader(sseResp.Body)
	line1, err := reader.ReadString('\n')
	if err != nil || !strings.Contains(line1, "event: state") {
		t.Fatalf("expected initial SSE state event, got %q (err=%v)", line1, err)
	}

	// 1. Connect via Cookie token.
	loginRec := doReq(t, srv, http.MethodPost, "/api/login/token", map[string]string{
		"token": "Cookie: gp_access_token=live-secret-tok; foo=bar",
	}, true)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login/token failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	if info, statErr := os.Stat(envPath); statErr != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 credentials file, err=%v mode=%v", statErr, info)
	}

	// 2. Inspect library.
	if r := doReq(t, srv, http.MethodPost, "/api/inspect", nil, true); r.Code != http.StatusAccepted {
		t.Fatalf("inspect = %d", r.Code)
	}
	snap := waitForIdle(t, srv)
	if snap.Inspection == nil || snap.Inspection.Total != 2 || snap.Inspection.Remaining != 2 {
		t.Fatalf("unexpected live inspection: %+v", snap.Inspection)
	}

	// 3. Archive downloads ok-1, fails missing-2 -> MEDIA EXPORT NEEDS ATTENTION + report served.
	if r := doReq(t, srv, http.MethodPost, "/api/archive", map[string]bool{"confirmed": true}, true); r.Code != http.StatusAccepted {
		t.Fatalf("archive = %d", r.Code)
	}
	snap = waitForIdle(t, srv)
	if snap.Banner == nil || snap.Banner.Title != "MEDIA EXPORT NEEDS ATTENTION" || !snap.Banner.HasReport {
		t.Fatalf("unexpected live archive banner: %+v", snap.Banner)
	}
	if rep := doReq(t, srv, http.MethodGet, "/api/report", nil, true); rep.Code != http.StatusOK || !strings.Contains(rep.Body.String(), "MEDIA EXPORT NEEDS ATTENTION") {
		t.Fatalf("live /api/report failed: code=%d", rep.Code)
	}

	// 4. Skip missing-2 -> archive verify now passes cleanly!
	if r := doReq(t, srv, http.MethodPost, "/api/skip", map[string]string{"id": "missing-2", "reason": "broken in cloud"}, true); r.Code != http.StatusOK {
		t.Fatalf("skip failed: %d %s", r.Code, r.Body.String())
	}
	if r := doReq(t, srv, http.MethodPost, "/api/verify", map[string]bool{"source": true}, true); r.Code != http.StatusAccepted {
		t.Fatalf("verify failed: %d", r.Code)
	}
	snap = waitForIdle(t, srv)
	if snap.Banner == nil || snap.Banner.Title != "DOWNLOADABLE MEDIA EXPORT COMPLETE" {
		t.Fatalf("expected complete verdict after skip+verify, got %+v", snap.Banner)
	}

	// 5. Auth expiry during inspect resets connected=false.
	failAuth.Store(true)
	if r := doReq(t, srv, http.MethodPost, "/api/inspect", nil, true); r.Code != http.StatusAccepted {
		t.Fatalf("inspect during auth failure = %d", r.Code)
	}
	snap = waitForIdle(t, srv)
	if snap.Connected {
		t.Fatal("expected connected=false after ErrAuth on inspect")
	}

	// 6. Delete local archive preserves unrelated user file.
	unrelated := filepath.Join(root, "keep-me.txt")
	if err := os.WriteFile(unrelated, []byte("stay"), 0o644); err != nil {
		t.Fatal(err)
	}
	delRec := doReq(t, srv, http.MethodPost, "/api/delete", map[string]string{
		"confirm": "DELETE",
		"root":    snap.ArchiveRoot,
	}, true)
	if delRec.Code != http.StatusOK {
		t.Fatalf("live delete failed: %d %s", delRec.Code, delRec.Body.String())
	}
	if _, err := os.Stat(unrelated); err != nil {
		t.Fatalf("unrelated file was deleted: %v", err)
	}

	// 7. Quit triggers graceful shutdown cleanly even while SSE connection is open.
	quitReq, _ := http.NewRequest(http.MethodPost, srv.BaseURL()+"/api/quit", nil)
	quitReq.Header.Set("Authorization", "Bearer "+srv.Token())
	quitReq.Header.Set("X-GoPro-Yank", "1")
	quitReq.Header.Set("Origin", srv.BaseURL())
	quitResp, err := client.Do(quitReq)
	if err != nil {
		t.Fatalf("quit request failed: %v", err)
	}
	_ = quitResp.Body.Close()
	if quitResp.StatusCode != http.StatusOK {
		t.Fatalf("quit status = %d, want 200", quitResp.StatusCode)
	}

	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("Serve returned error after quit: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Serve did not shut down cleanly after /api/quit")
	}

	if !strings.Contains(stdout.String(), "GoPro Yank running at http://127.0.0.1:") {
		t.Fatalf("unexpected startup output: %q", stdout.String())
	}
}

func TestStopCancellationBusyConflictAndLiveFSHandlers(t *testing.T) {
	t.Parallel()
	// 1. Demo archive cancellation via /api/stop + 409 Conflict while busy.
	demoSrv, err := NewServer(context.Background(), Options{Demo: true, NoBrowser: true})
	if err != nil {
		t.Fatal(err)
	}
	defer demoSrv.Close()
	demoSrv.mu.Lock()
	demoSrv.demo.stepDelayMS = 40
	demoSrv.mu.Unlock()

	if r := doReq(t, demoSrv, http.MethodPost, "/api/archive", map[string]bool{"confirmed": true}, true); r.Code != http.StatusAccepted {
		t.Fatalf("start demo archive = %d", r.Code)
	}
	// While busy, starting another mutation returns 409 Conflict.
	if r := doReq(t, demoSrv, http.MethodPost, "/api/verify", map[string]bool{}, true); r.Code != http.StatusConflict {
		t.Fatalf("busy verify = %d, want 409", r.Code)
	}
	if r := doReq(t, demoSrv, http.MethodPost, "/api/folder", map[string]string{"id": "demo-1"}, true); r.Code != http.StatusConflict {
		t.Fatalf("busy folder = %d, want 409", r.Code)
	}
	// Stop safely cancels archive cleanly.
	if r := doReq(t, demoSrv, http.MethodPost, "/api/stop", nil, true); r.Code != http.StatusOK {
		t.Fatalf("stop = %d", r.Code)
	}
	snap := waitForIdle(t, demoSrv)
	if snap.Banner == nil || !strings.Contains(snap.Banner.Title, "Stopped") {
		t.Fatalf("expected stopped banner after /api/stop, got %+v", snap.Banner)
	}

	// 2. Live FS endpoints, folder switching, and ErrAuth reset during /api/archive.
	authFailServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer authFailServer.Close()

	base := t.TempDir()
	envPath := filepath.Join(t.TempDir(), ".env")
	if err := gopro.SaveCredentials(envPath, "expired-tok", "u1"); err != nil {
		t.Fatal(err)
	}
	liveSrv, err := NewServer(context.Background(), Options{
		ArchiveRoot:   base,
		EnvPath:       envPath,
		NoBrowser:     true,
		ClientOptions: []gopro.Option{gopro.WithBaseURL(authFailServer.URL)},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer liveSrv.Close()

	if !liveSrv.snapshot().Connected {
		t.Fatal("expected initial Connected=true from saved credentials")
	}

	// Live /api/fs and /api/fs/mkdir using server-issued IDs.
	fsRec := doReq(t, liveSrv, http.MethodGet, "/api/fs", nil, true)
	if fsRec.Code != http.StatusOK {
		t.Fatalf("live /api/fs = %d %s", fsRec.Code, fsRec.Body.String())
	}
	var baseListing FSListing
	if err := json.Unmarshal(fsRec.Body.Bytes(), &baseListing); err != nil {
		t.Fatal(err)
	}
	mkRec := doReq(t, liveSrv, http.MethodPost, "/api/fs/mkdir", map[string]string{"parent_id": baseListing.ID, "name": "Camera"}, true)
	if mkRec.Code != http.StatusOK {
		t.Fatalf("live /api/fs/mkdir = %d %s", mkRec.Code, mkRec.Body.String())
	}
	var mkResp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(mkRec.Body.Bytes(), &mkResp); err != nil {
		t.Fatal(err)
	}
	// Live /api/folder switches archive root cleanly via server-issued ID.
	if r := doReq(t, liveSrv, http.MethodPost, "/api/folder", map[string]string{"id": mkResp.ID}, true); r.Code != http.StatusOK {
		t.Fatalf("live /api/folder = %d %s", r.Code, r.Body.String())
	}
	// Live /api/archive encountering 401 resets connected=false.
	if r := doReq(t, liveSrv, http.MethodPost, "/api/archive", map[string]bool{"confirmed": true}, true); r.Code != http.StatusAccepted {
		t.Fatalf("live /api/archive = %d", r.Code)
	}
	liveSnap := waitForIdle(t, liveSrv)
	if liveSnap.Connected {
		t.Fatal("expected connected=false after ErrAuth on /api/archive")
	}
	if liveSnap.Banner == nil || liveSnap.Banner.Tone != "bad" {
		t.Fatalf("expected error banner after ErrAuth on archive, got %+v", liveSnap.Banner)
	}
}
