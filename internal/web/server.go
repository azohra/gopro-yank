package web

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/azohra/gopro-yank/internal/archive"
	"github.com/azohra/gopro-yank/internal/gopro"
	archsync "github.com/azohra/gopro-yank/internal/sync"
)

//go:embed assets/*
var embeddedAssets embed.FS

const (
	sessionCookieName = "gopro_yank_session"
	appCSP            = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	reportCSP         = "default-src 'none'; style-src 'unsafe-inline'; img-src 'self' data:; object-src 'none'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	maxJSONBodyBytes  = 1 << 20
	sseKeepaliveEvery = 20 * time.Second
)

var errBusy = errors.New("another operation is already running")

// Options configures the embedded localhost Web UI server.
type Options struct {
	Version       string
	Demo          bool
	ArchiveRoot   string
	EnvPath       string
	Port          int
	NoBrowser     bool
	Stdout        io.Writer
	ClientOptions []gopro.Option
	OpenURL       func(string) error
}

// ArchiveInfo summarizes the current local archive state for the Web UI.
type ArchiveInfo struct {
	Exists            bool   `json:"exists"`
	HasReport         bool   `json:"has_report"`
	Archived          int    `json:"archived"`
	Manual            int    `json:"manual"`
	Files             int    `json:"files"`
	Blockers          int    `json:"blockers"`
	ReplacedArtifacts int    `json:"replaced_artifacts"`
	Bytes             int64  `json:"bytes"`
	Verdict           string `json:"verdict"`
	VerdictTone       string `json:"verdict_tone"`
}

// RecentItem describes one recently processed media item during archiving.
type RecentItem struct {
	MediaID string `json:"media_id"`
	Status  string `json:"status"`
	Info    string `json:"info,omitempty"`
	Bytes   int64  `json:"bytes"`
}

// TaskState describes an active long-running task.
type TaskState struct {
	Kind             string       `json:"kind"`
	Stage            string       `json:"stage"`
	Current          int          `json:"current"`
	Total            int          `json:"total"`
	TransferredBytes int64        `json:"transferred_bytes"`
	ElapsedMS        int64        `json:"elapsed_ms"`
	RateBytesPerSec  float64      `json:"rate_bytes_per_sec"`
	Recent           []RecentItem `json:"recent"`
	Stopping         bool         `json:"stopping"`
}

// BannerState represents the single canonical result, notice, or error banner.
type BannerState struct {
	Kind         string                   `json:"kind"` // "result", "notice", "error"
	Tone         string                   `json:"tone"` // "good", "warn", "bad", "muted"
	Title        string                   `json:"title"`
	Message      string                   `json:"message,omitempty"`
	Note         string                   `json:"note,omitempty"`
	HasReport    bool                     `json:"has_report,omitempty"`
	Summary      *ArchiveInfo             `json:"summary,omitempty"`
	CheckedFiles int                      `json:"checked_files,omitempty"`
	CheckedBytes int64                    `json:"checked_bytes,omitempty"`
	IssueCount   int                      `json:"issue_count,omitempty"`
	Issues       []archive.IntegrityIssue `json:"issues,omitempty"`
	Failures     int                      `json:"failures,omitempty"`
}

// StateSnapshot is the complete JSON payload returned by GET /api/state and SSE state events.
type StateSnapshot struct {
	Version     string                      `json:"version"`
	Demo        bool                        `json:"demo"`
	Connected   bool                        `json:"connected"`
	ArchiveRoot string                      `json:"archive_root"`
	FreeBytes   int64                       `json:"free_bytes"`
	FreeKnown   bool                        `json:"free_known"`
	Archive     ArchiveInfo                 `json:"archive"`
	Inspection  *archsync.LibraryInspection `json:"inspection"`
	Task        *TaskState                  `json:"task"`
	Banner      *BannerState                `json:"banner"`
}

type sseEvent struct {
	name string
	data []byte
}

// Server hosts the embedded GoPro Yank web interface on 127.0.0.1.
type Server struct {
	version       string
	demoMode      bool
	envPath       string
	clientOptions []gopro.Option
	stdout        io.Writer
	openURL       func(string) error
	noBrowser     bool

	token    string
	listener net.Listener
	host     string
	httpSrv  *http.Server

	baseCtx    context.Context
	baseCancel context.CancelFunc

	quitCh    chan struct{}
	quitOnce  sync.Once
	stopSSE   chan struct{}
	closeOnce sync.Once
	taskWG    sync.WaitGroup

	mu          sync.Mutex
	connected   bool
	archiveRoot string
	archiveInfo ArchiveInfo
	inspection  *archsync.LibraryInspection
	task        *TaskState
	taskCancel  context.CancelFunc
	taskStarted time.Time
	banner      *BannerState
	demo        *demoSandbox

	subMu       sync.Mutex
	subscribers map[chan sseEvent]struct{}
}

func generateToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw), nil
}

// NewServer creates and binds a localhost-only Web UI server without starting the serve loop.
func NewServer(ctx context.Context, opts Options) (*Server, error) {
	token, err := generateToken()
	if err != nil {
		return nil, fmt.Errorf("generate session token: %w", err)
	}

	listener, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", opts.Port))
	if err != nil {
		return nil, fmt.Errorf("listen on localhost: %w", err)
	}

	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	openFn := opts.OpenURL
	if openFn == nil {
		openFn = OpenURL
	}

	baseCtx, baseCancel := context.WithCancel(ctx)
	s := &Server{
		version:       FormatVersion(opts.Version),
		demoMode:      opts.Demo,
		envPath:       opts.EnvPath,
		clientOptions: opts.ClientOptions,
		stdout:        stdout,
		openURL:       openFn,
		noBrowser:     opts.NoBrowser,
		token:         token,
		listener:      listener,
		host:          listener.Addr().String(),
		baseCtx:       baseCtx,
		baseCancel:    baseCancel,
		quitCh:        make(chan struct{}),
		stopSSE:       make(chan struct{}),
		subscribers:   map[chan sseEvent]struct{}{},
	}

	if s.demoMode {
		s.demo = newDemoSandbox()
		s.connected = s.demo.connected
		s.archiveRoot = s.demo.root
		s.archiveInfo = s.demo.archiveInfo()
		insp := s.demo.inspection()
		s.inspection = &insp
	} else {
		if s.envPath == "" {
			s.envPath = gopro.DefaultEnvFile()
		}
		root := opts.ArchiveRoot
		if strings.TrimSpace(root) == "" {
			root = archive.DefaultRoot()
		}
		if abs, normErr := normalizeArchivePath(root); normErr == nil {
			root = abs
		}
		s.archiveRoot = root
		if _, _, credErr := gopro.LoadCredentials(s.envPath); credErr == nil {
			s.connected = true
		}
		s.reloadArchiveLocked()
	}

	s.httpSrv = &http.Server{
		Handler:           s.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	return s, nil
}

// Host returns the bound loopback host:port (e.g. "127.0.0.1:54321").
func (s *Server) Host() string { return s.host }

// BaseURL returns the server base URL without the token query string.
func (s *Server) BaseURL() string { return "http://" + s.host }

// LaunchURL returns the tokenized startup URL that sets the session cookie.
func (s *Server) LaunchURL() string { return fmt.Sprintf("http://%s/?token=%s", s.host, s.token) }

// Token returns the server's random session token.
func (s *Server) Token() string { return s.token }

// Handler returns the configured HTTP handler (with security middleware).
func (s *Server) Handler() http.Handler { return s.httpSrv.Handler }

// Run starts the localhost Web UI server, prints startup lines, opens the browser, and blocks until stopped.
func Run(ctx context.Context, opts Options) error {
	srv, err := NewServer(ctx, opts)
	if err != nil {
		return err
	}
	return srv.Serve(ctx)
}

// Serve runs the HTTP server until ctx is canceled or Quit is requested via /api/quit.
func (s *Server) Serve(ctx context.Context) error {
	launchURL := s.LaunchURL()
	_, _ = fmt.Fprintf(s.stdout, "GoPro Yank running at %s\n", launchURL)
	_, _ = fmt.Fprintln(s.stdout, "Press Ctrl+C or click Quit in the browser to stop.")

	if !s.noBrowser {
		if err := s.openURL(launchURL); err != nil {
			_, _ = fmt.Fprintf(s.stdout, "Could not open browser automatically (%v). Open the URL above.\n", err)
		}
	}

	serveErr := make(chan error, 1)
	go func() {
		err := s.httpSrv.Serve(s.listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serveErr <- err
	}()

	select {
	case <-ctx.Done():
	case <-s.quitCh:
	case err := <-serveErr:
		s.shutdown()
		return err
	}

	s.shutdown()
	return <-serveErr
}

// Close shuts down the server cleanly and waits for in-flight tasks.
func (s *Server) Close() {
	s.triggerQuit()
	s.shutdown()
}

func (s *Server) triggerQuit() {
	s.quitOnce.Do(func() {
		close(s.quitCh)
	})
}

func (s *Server) shutdown() {
	s.closeOnce.Do(func() {
		s.baseCancel()
		close(s.stopSSE)
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = s.httpSrv.Shutdown(shutdownCtx)
		_ = s.listener.Close()
		s.taskWG.Wait()
	})
}

func (s *Server) reloadArchiveLocked() {
	if s.demoMode {
		s.archiveInfo = s.demo.archiveInfo()
		return
	}
	a, err := archive.New(s.archiveRoot)
	if err != nil || !a.Exists {
		s.archiveInfo = ArchiveInfo{
			Verdict:     "NO MEDIA ARCHIVED",
			VerdictTone: "muted",
		}
		return
	}
	summary := a.Summary()
	verdict := summary.Verdict(nil)
	hasReport := false
	if info, statErr := os.Stat(a.ReportPath); statErr == nil && !info.IsDir() {
		hasReport = true
	}
	s.archiveInfo = ArchiveInfo{
		Exists:            true,
		HasReport:         hasReport,
		Archived:          summary.Archived,
		Manual:            summary.Manual,
		Files:             summary.Files,
		Blockers:          summary.Blockers,
		ReplacedArtifacts: summary.ReplacedArtifacts,
		Bytes:             summary.Bytes,
		Verdict:           verdict.Text,
		VerdictTone:       verdict.Tone,
	}
}

func (s *Server) snapshotLocked() StateSnapshot {
	var freeBytes int64
	var freeKnown bool
	if s.demoMode {
		freeBytes = s.demo.freeBytesFor(s.archiveRoot)
		freeKnown = true
	} else {
		freeBytes, freeKnown = archive.FreeDiskBytes(s.archiveRoot)
	}

	var inspCopy *archsync.LibraryInspection
	if s.inspection != nil {
		cp := *s.inspection
		if s.inspection.Types != nil {
			cp.Types = make(map[string]int, len(s.inspection.Types))
			for k, v := range s.inspection.Types {
				cp.Types[k] = v
			}
		}
		if s.inspection.Items != nil {
			cp.Items = append([]archsync.InspectedItem(nil), s.inspection.Items...)
		}
		inspCopy = &cp
	}

	var taskCopy *TaskState
	if s.task != nil {
		cp := *s.task
		if !s.taskStarted.IsZero() {
			elapsed := time.Since(s.taskStarted)
			cp.ElapsedMS = elapsed.Milliseconds()
			if secs := elapsed.Seconds(); secs > 0 && cp.TransferredBytes > 0 {
				cp.RateBytesPerSec = float64(cp.TransferredBytes) / secs
			}
		}
		if s.task.Recent != nil {
			cp.Recent = append([]RecentItem(nil), s.task.Recent...)
		}
		taskCopy = &cp
	}

	var bannerCopy *BannerState
	if s.banner != nil {
		cp := *s.banner
		if s.banner.Summary != nil {
			sum := *s.banner.Summary
			cp.Summary = &sum
		}
		if s.banner.Issues != nil {
			cp.Issues = append([]archive.IntegrityIssue(nil), s.banner.Issues...)
		}
		bannerCopy = &cp
	}

	return StateSnapshot{
		Version:     s.version,
		Demo:        s.demoMode,
		Connected:   s.connected,
		ArchiveRoot: s.archiveRoot,
		FreeBytes:   freeBytes,
		FreeKnown:   freeKnown,
		Archive:     s.archiveInfo,
		Inspection:  inspCopy,
		Task:        taskCopy,
		Banner:      bannerCopy,
	}
}

func (s *Server) snapshot() StateSnapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked()
}

func (s *Server) startTaskLocked(kind, stage string) (context.Context, error) {
	if s.task != nil {
		return nil, errBusy
	}
	taskCtx, cancel := context.WithCancel(s.baseCtx)
	s.task = &TaskState{
		Kind:   kind,
		Stage:  stage,
		Recent: []RecentItem{},
	}
	s.taskCancel = cancel
	s.taskStarted = time.Now()
	s.banner = nil
	s.taskWG.Add(1)
	return taskCtx, nil
}

func (s *Server) subscribe() chan sseEvent {
	ch := make(chan sseEvent, 32)
	s.subMu.Lock()
	s.subscribers[ch] = struct{}{}
	s.subMu.Unlock()
	return ch
}

func (s *Server) unsubscribe(ch chan sseEvent) {
	s.subMu.Lock()
	delete(s.subscribers, ch)
	s.subMu.Unlock()
}

func (s *Server) broadcast(eventName string, payload any) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return
	}
	ev := sseEvent{name: eventName, data: encoded}
	s.subMu.Lock()
	defer s.subMu.Unlock()
	for ch := range s.subscribers {
		select {
		case ch <- ev:
		default:
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- ev:
			default:
			}
		}
	}
}

func (s *Server) broadcastState() {
	s.broadcast("state", s.snapshot())
}

func (s *Server) hasValidCookie(r *http.Request) bool {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(cookie.Value), []byte(s.token)) == 1
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/", s.handleRoot)
	mux.HandleFunc("/assets/", s.handleAssets)
	mux.HandleFunc("/report", s.handleReport)
	mux.HandleFunc("/api/state", s.handleState)
	mux.HandleFunc("/api/events", s.handleEvents)
	mux.HandleFunc("/api/fs", s.handleFS)
	mux.HandleFunc("/api/fs/mkdir", s.handleFSMkdir)
	mux.HandleFunc("/api/folder", s.handleFolder)
	mux.HandleFunc("/api/login/browser", s.handleLoginBrowser)
	mux.HandleFunc("/api/login/token", s.handleLoginToken)
	mux.HandleFunc("/api/inspect", s.handleInspect)
	mux.HandleFunc("/api/archive", s.handleArchive)
	mux.HandleFunc("/api/verify", s.handleVerify)
	mux.HandleFunc("/api/skip", s.handleSkip)
	mux.HandleFunc("/api/delete", s.handleDelete)
	mux.HandleFunc("/api/stop", s.handleStop)
	mux.HandleFunc("/api/dismiss", s.handleDismiss)
	mux.HandleFunc("/api/quit", s.handleQuit)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if r.URL.Path == "/report" {
			w.Header().Set("Content-Security-Policy", reportCSP)
			w.Header().Set("Cache-Control", "no-store")
		} else {
			w.Header().Set("Content-Security-Policy", appCSP)
		}
		if strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/" {
			w.Header().Set("Cache-Control", "no-store")
		}

		if r.Host != s.host {
			writeJSONError(w, http.StatusForbidden, "invalid host header")
			return
		}

		isAPI := strings.HasPrefix(r.URL.Path, "/api/")
		if isAPI || r.URL.Path == "/report" {
			if !s.hasValidCookie(r) {
				if isAPI {
					writeJSONError(w, http.StatusUnauthorized, "session authentication required")
				} else {
					http.Error(w, "Unauthorized", http.StatusUnauthorized)
				}
				return
			}
		}

		if r.Method == http.MethodPost {
			if r.Header.Get("X-GoPro-Yank") != "1" {
				writeJSONError(w, http.StatusForbidden, "missing required X-GoPro-Yank header")
				return
			}
			if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+s.host {
				writeJSONError(w, http.StatusForbidden, "invalid origin")
				return
			}
		}

		mux.ServeHTTP(w, r)
	})
}

func (s *Server) safeReportPath() (string, error) {
	s.mu.Lock()
	root := s.archiveRoot
	s.mu.Unlock()
	return archive.SecureJoin(root, filepath.ToSlash(filepath.Join(archive.ControlName, "report.html")))
}
