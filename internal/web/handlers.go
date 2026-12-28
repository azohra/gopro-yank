package web

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"strings"
	"time"

	"github.com/azohra/gopro-yank/internal/archive"
	"github.com/azohra/gopro-yank/internal/gopro"
	archsync "github.com/azohra/gopro-yank/internal/sync"
)

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, allowEmpty bool) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		if allowEmpty && errors.Is(err, io.EOF) {
			return nil
		}
		return err
	}
	return nil
}

func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if r.URL.Query().Has("token") {
		provided := r.URL.Query().Get("token")
		if subtle.ConstantTimeCompare([]byte(provided), []byte(s.token)) != 1 {
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name:     sessionCookieName,
			Value:    s.token,
			Path:     "/",
			HttpOnly: true,
			SameSite: http.SameSiteStrictMode,
		})
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}

	payload, err := embeddedAssets.ReadFile("assets/index.html")
	if err != nil {
		http.Error(w, "missing app index", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(payload)
	}
}

func (s *Server) handleAssets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	name := strings.TrimPrefix(path.Clean(r.URL.Path), "/assets/")
	if name == "" || strings.Contains(name, "/") || strings.Contains(name, "..") {
		http.NotFound(w, r)
		return
	}
	payload, err := embeddedAssets.ReadFile("assets/" + name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	switch path.Ext(name) {
	case ".css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case ".js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	case ".svg":
		w.Header().Set("Content-Type", "image/svg+xml")
	default:
		w.Header().Set("Content-Type", "application/octet-stream")
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(payload)
	}
}

func (s *Server) handleReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.demoMode {
		s.mu.Lock()
		body := s.demo.reportHTML()
		s.mu.Unlock()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, body)
		}
		return
	}
	reportPath, err := s.safeReportPath()
	if err != nil {
		http.Error(w, "Invalid archive report path", http.StatusBadRequest)
		return
	}
	payload, err := os.ReadFile(reportPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			http.Error(w, "Archive report has not been generated yet", http.StatusNotFound)
			return
		}
		http.Error(w, "Could not read archive report", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = w.Write(payload)
	}
}

func (s *Server) handleState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, s.snapshot())
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := s.subscribe()
	defer s.unsubscribe(ch)

	if initial, err := json.Marshal(s.snapshot()); err == nil {
		_, _ = fmt.Fprintf(w, "event: state\ndata: %s\n\n", initial)
		flusher.Flush()
	}

	ticker := time.NewTicker(sseKeepaliveEvery)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case <-s.stopSSE:
			return
		case <-ticker.C:
			_, _ = io.WriteString(w, ": keepalive\n\n")
			flusher.Flush()
		case ev := <-ch:
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", ev.name, ev.data)
			flusher.Flush()
		}
	}
}

func (s *Server) handleFS(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	requested := r.URL.Query().Get("path")
	if s.demoMode {
		s.mu.Lock()
		listing, err := s.demo.listFS(requested)
		s.mu.Unlock()
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, listing)
		return
	}
	listing, err := listFS(requested)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, listing)
}

func (s *Server) handleFSMkdir(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Parent string `json:"parent"`
		Name   string `json:"name"`
	}
	if err := decodeJSON(w, r, &req, false); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON request")
		return
	}
	if s.demoMode {
		s.mu.Lock()
		created, err := s.demo.mkdirFS(req.Parent, req.Name)
		var listing FSListing
		if err == nil {
			listing, err = s.demo.listFS(created)
		}
		s.mu.Unlock()
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"path": created, "listing": listing})
		return
	}

	created, err := mkdirFS(req.Parent, req.Name)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	listing, err := listFS(created)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": created, "listing": listing})
}

func (s *Server) handleFolder(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(w, r, &req, false); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON request")
		return
	}

	s.mu.Lock()
	if s.task != nil {
		s.mu.Unlock()
		writeJSONError(w, http.StatusConflict, errBusy.Error())
		return
	}

	if s.demoMode {
		normalized, err := s.demo.normalizePath(req.Path)
		if err != nil {
			s.mu.Unlock()
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.demo.root = normalized
		s.archiveRoot = normalized
		s.archiveInfo = s.demo.archiveInfo()
		insp := s.demo.inspection()
		s.inspection = &insp
		s.banner = nil
		snap := s.snapshotLocked()
		s.mu.Unlock()
		s.broadcast("state", snap)
		writeJSON(w, http.StatusOK, snap)
		return
	}

	root, err := normalizeArchivePath(req.Path)
	if err != nil {
		s.mu.Unlock()
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	var replanned *archsync.LibraryInspection
	if s.inspection != nil {
		updated, planErr := archsync.ReplanLibrary(root, *s.inspection)
		if planErr != nil {
			s.mu.Unlock()
			writeJSONError(w, http.StatusBadRequest, planErr.Error())
			return
		}
		replanned = &updated
	}
	s.archiveRoot = root
	if replanned != nil {
		s.inspection = replanned
	}
	s.banner = nil
	s.reloadArchiveLocked()
	snap := s.snapshotLocked()
	s.mu.Unlock()

	s.broadcast("state", snap)
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleLoginBrowser(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	s.mu.Lock()
	if s.demoMode {
		if s.task != nil {
			s.mu.Unlock()
			writeJSONError(w, http.StatusConflict, errBusy.Error())
			return
		}
		s.demo.connected = true
		s.connected = true
		s.banner = &BannerState{
			Kind:    "notice",
			Tone:    "good",
			Title:   "Connected to GoPro (offline demo)",
			Message: "Sample library ready to explore. No real account was contacted.",
		}
		snap := s.snapshotLocked()
		s.mu.Unlock()
		s.broadcast("state", snap)
		writeJSON(w, http.StatusOK, snap)
		return
	}

	taskCtx, err := s.startTaskLocked("login", "Waiting for you to sign in on GoPro")
	if err != nil {
		s.mu.Unlock()
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	envPath := s.envPath
	clientOpts := append([]gopro.Option(nil), s.clientOptions...)
	snap := s.snapshotLocked()
	s.mu.Unlock()

	s.broadcast("state", snap)
	go func() {
		defer s.taskWG.Done()
		loginErr := archsync.ConnectAccountInBrowser(taskCtx, envPath, clientOpts...)

		s.mu.Lock()
		if s.taskCancel != nil {
			s.taskCancel()
			s.taskCancel = nil
		}
		s.task = nil
		switch {
		case errors.Is(loginErr, context.Canceled):
			s.banner = &BannerState{
				Kind:    "notice",
				Tone:    "muted",
				Title:   "Sign-in canceled",
				Message: "You can sign in again whenever you are ready.",
			}
		case loginErr != nil:
			s.banner = &BannerState{
				Kind:    "error",
				Tone:    "bad",
				Title:   "Browser sign-in did not complete",
				Message: loginErr.Error(),
				Note:    "If your browser could not be reached, use Paste cookie token instead.",
			}
		default:
			s.connected = true
			s.banner = &BannerState{
				Kind:    "notice",
				Tone:    "good",
				Title:   "Connected to GoPro",
				Message: "Login saved on this computer. Inspect your library when ready.",
			}
		}
		finalSnap := s.snapshotLocked()
		s.mu.Unlock()
		s.broadcast("state", finalSnap)
	}()

	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handleLoginToken(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Token string `json:"token"`
	}
	if err := decodeJSON(w, r, &req, false); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON request")
		return
	}

	token := gopro.ParseCredential(req.Token, "gp_access_token")
	if token == "" {
		writeJSONError(w, http.StatusBadRequest, "gp_access_token was not found in the pasted value")
		return
	}

	s.mu.Lock()
	if s.task != nil {
		s.mu.Unlock()
		writeJSONError(w, http.StatusConflict, errBusy.Error())
		return
	}
	if s.demoMode {
		s.demo.connected = true
		s.connected = true
		s.banner = &BannerState{
			Kind:    "notice",
			Tone:    "good",
			Title:   "Connected to GoPro (offline demo)",
			Message: "Offline demo ignored the pasted value and did not save any credentials.",
		}
		snap := s.snapshotLocked()
		s.mu.Unlock()
		s.broadcast("state", snap)
		writeJSON(w, http.StatusOK, snap)
		return
	}
	envPath := s.envPath
	clientOpts := append([]gopro.Option(nil), s.clientOptions...)
	s.mu.Unlock()

	_, userID, err := gopro.Connect(r.Context(), token, "", clientOpts...)
	if err != nil {
		writeJSONError(w, http.StatusUnauthorized, gopro.SafeError(err, token))
		return
	}
	if err := gopro.SaveCredentials(envPath, token, userID); err != nil {
		writeJSONError(w, http.StatusInternalServerError, gopro.SafeError(err, token))
		return
	}

	s.mu.Lock()
	s.connected = true
	s.banner = &BannerState{
		Kind:    "notice",
		Tone:    "good",
		Title:   "Connected to GoPro",
		Message: "Login saved on this computer (0600). Inspect your library when ready.",
	}
	snap := s.snapshotLocked()
	s.mu.Unlock()

	s.broadcast("state", snap)
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleInspect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	s.mu.Lock()
	if s.demoMode {
		if s.task != nil {
			s.mu.Unlock()
			writeJSONError(w, http.StatusConflict, errBusy.Error())
			return
		}
		insp := s.demo.inspection()
		s.inspection = &insp
		s.archiveInfo = s.demo.archiveInfo()
		s.banner = &BannerState{
			Kind:    "notice",
			Tone:    "good",
			Title:   "Library refreshed",
			Message: "Nothing was downloaded.",
		}
		snap := s.snapshotLocked()
		s.mu.Unlock()
		s.broadcast("state", snap)
		writeJSON(w, http.StatusOK, snap)
		return
	}

	taskCtx, err := s.startTaskLocked("inspect", "Reading your GoPro library — nothing will download")
	if err != nil {
		s.mu.Unlock()
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	root := s.archiveRoot
	envPath := s.envPath
	clientOpts := append([]gopro.Option(nil), s.clientOptions...)
	snap := s.snapshotLocked()
	s.mu.Unlock()

	s.broadcast("state", snap)
	go func() {
		defer s.taskWG.Done()
		inspection, inspectErr := archsync.InspectLibrary(taskCtx, root, envPath, 100, clientOpts...)

		s.mu.Lock()
		if s.taskCancel != nil {
			s.taskCancel()
			s.taskCancel = nil
		}
		s.task = nil
		switch {
		case errors.Is(inspectErr, context.Canceled):
			s.banner = &BannerState{
				Kind:    "notice",
				Tone:    "muted",
				Title:   "Library check stopped",
				Message: "Nothing was downloaded.",
			}
		case inspectErr != nil:
			if errors.Is(inspectErr, gopro.ErrAuth) {
				s.connected = false
			}
			s.banner = &BannerState{
				Kind:    "error",
				Tone:    "bad",
				Title:   "Could not read your GoPro library",
				Message: inspectErr.Error(),
				Note:    "Nothing was downloaded or changed.",
			}
		default:
			s.connected = true
			s.inspection = &inspection
			s.reloadArchiveLocked()
		}
		finalSnap := s.snapshotLocked()
		s.mu.Unlock()
		s.broadcast("state", finalSnap)
	}()

	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) handleArchive(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Confirmed bool `json:"confirmed"`
	}
	if err := decodeJSON(w, r, &req, false); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON request")
		return
	}
	if !req.Confirmed {
		writeJSONError(w, http.StatusBadRequest, "archiving requires explicit confirmation")
		return
	}

	s.mu.Lock()
	taskCtx, err := s.startTaskLocked("archive", "Preparing your archive")
	if err != nil {
		s.mu.Unlock()
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	root := s.archiveRoot
	envPath := s.envPath
	clientOpts := append([]gopro.Option(nil), s.clientOptions...)
	demoMode := s.demoMode
	snap := s.snapshotLocked()
	s.mu.Unlock()

	s.broadcast("state", snap)
	if demoMode {
		go s.runDemoArchive(taskCtx)
	} else {
		go s.runLiveArchive(taskCtx, root, envPath, clientOpts)
	}

	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) runDemoArchive(ctx context.Context) {
	defer s.taskWG.Done()

	s.mu.Lock()
	delay := time.Duration(s.demo.stepDelayMS) * time.Millisecond
	sampleNames := make([]string, 0, 12)
	for _, item := range s.demo.items {
		if item.Status == "ready" || item.Status == "repair" {
			sampleNames = append(sampleNames, item.Filename)
		}
	}
	s.mu.Unlock()

	if len(sampleNames) == 0 {
		sampleNames = []string{"GX010847.MP4"}
	}
	const steps = 12
	var transferred int64

	for step := 1; step <= steps; step++ {
		if delay > 0 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				s.finishDemoArchiveCanceled()
				return
			case <-timer.C:
			}
		} else if ctx.Err() != nil {
			s.finishDemoArchiveCanceled()
			return
		}

		name := sampleNames[(step-1)%len(sampleNames)]
		size := int64(140+step*17) * 1024 * 1024
		transferred += size
		s.updateTaskProgress("Archiving originals", step, steps, transferred, &RecentItem{
			MediaID: name,
			Status:  "ok",
			Bytes:   size,
		})
	}

	s.updateTaskProgress("Checking every archived file", steps, steps, transferred, nil)

	s.mu.Lock()
	if s.taskCancel != nil {
		s.taskCancel()
		s.taskCancel = nil
	}
	s.task = nil
	info, verification := s.demo.completeArchive()
	s.archiveInfo = info
	insp := s.demo.inspection()
	s.inspection = &insp
	s.banner = &BannerState{
		Kind:         "result",
		Tone:         info.VerdictTone,
		Title:        info.Verdict,
		Message:      fmt.Sprintf("Archived %d originals (%s) and verified every saved file with SHA-256.", info.Archived, archive.HumanBytes(info.Bytes)),
		HasReport:    true,
		Summary:      &info,
		CheckedFiles: verification.CheckedFiles,
		CheckedBytes: verification.CheckedBytes,
	}
	finalSnap := s.snapshotLocked()
	s.mu.Unlock()
	s.broadcast("state", finalSnap)
}

func (s *Server) finishDemoArchiveCanceled() {
	s.mu.Lock()
	if s.taskCancel != nil {
		s.taskCancel()
		s.taskCancel = nil
	}
	s.task = nil
	s.banner = &BannerState{
		Kind:    "notice",
		Tone:    "muted",
		Title:   "Stopped safely",
		Message: "Finished files stay saved. Start archiving again whenever you want to continue.",
	}
	finalSnap := s.snapshotLocked()
	s.mu.Unlock()
	s.broadcast("state", finalSnap)
}

func (s *Server) runLiveArchive(ctx context.Context, root, envPath string, clientOpts []gopro.Option) {
	defer s.taskWG.Done()

	result, archiveErr := archsync.ArchiveLibrary(ctx, archsync.ArchiveOptions{
		Root:          root,
		EnvPath:       envPath,
		Parallel:      8,
		PerPage:       100,
		ClientOptions: clientOpts,
	}, func(event archsync.ArchiveEvent) {
		var recent *RecentItem
		if event.Result != nil {
			recent = &RecentItem{
				MediaID: event.Result.MediaID,
				Status:  event.Result.Status,
				Info:    event.Result.Info,
				Bytes:   event.Result.Bytes,
			}
		}
		s.updateTaskProgress(event.Stage, event.Current, event.Total, event.Transferred, recent)
	})

	s.mu.Lock()
	if s.taskCancel != nil {
		s.taskCancel()
		s.taskCancel = nil
	}
	s.task = nil
	s.reloadArchiveLocked()
	if result.Inspection.Total > 0 {
		if replanned, planErr := archsync.ReplanLibrary(root, result.Inspection); planErr == nil {
			s.inspection = &replanned
		} else {
			cp := result.Inspection
			s.inspection = &cp
		}
	} else if s.inspection != nil {
		if replanned, planErr := archsync.ReplanLibrary(root, *s.inspection); planErr == nil {
			s.inspection = &replanned
		}
	}

	switch {
	case errors.Is(archiveErr, context.Canceled):
		s.banner = &BannerState{
			Kind:    "notice",
			Tone:    "muted",
			Title:   "Stopped safely",
			Message: "Finished files are saved. Start archiving again whenever you want to continue.",
		}
	case archiveErr != nil && !errors.Is(archiveErr, archsync.ErrArchiveIncomplete):
		if errors.Is(archiveErr, gopro.ErrAuth) {
			s.connected = false
		}
		s.banner = &BannerState{
			Kind:    "error",
			Tone:    "bad",
			Title:   "Archive run stopped with an error",
			Message: archiveErr.Error(),
			Note:    "Nothing was deleted from GoPro or your local archive.",
		}
	default:
		verdict := result.Summary.Verdict(&result.Verification)
		sumInfo := s.archiveInfo
		s.banner = &BannerState{
			Kind:         "result",
			Tone:         verdict.Tone,
			Title:        verdict.Text,
			Message:      fmt.Sprintf("Checked %d file(s) · %s saved.", result.Verification.CheckedFiles, archive.HumanBytes(result.Summary.Bytes)),
			HasReport:    result.ReportPath != "",
			Summary:      &sumInfo,
			CheckedFiles: result.Verification.CheckedFiles,
			CheckedBytes: result.Verification.CheckedBytes,
			IssueCount:   len(result.Verification.Issues),
			Issues:       append([]archive.IntegrityIssue(nil), result.Verification.Issues...),
			Failures:     result.Failures,
		}
	}
	finalSnap := s.snapshotLocked()
	s.mu.Unlock()
	s.broadcast("state", finalSnap)
}

func (s *Server) updateTaskProgress(stage string, current, total int, transferred int64, recent *RecentItem) {
	s.mu.Lock()
	if s.task == nil {
		s.mu.Unlock()
		return
	}
	if stage != "" {
		s.task.Stage = stage
	}
	if total > 0 || current > 0 {
		s.task.Current = current
		s.task.Total = total
	}
	if transferred > 0 {
		s.task.TransferredBytes = transferred
	}
	if recent != nil {
		s.task.Recent = append(s.task.Recent, *recent)
		if len(s.task.Recent) > 5 {
			s.task.Recent = s.task.Recent[len(s.task.Recent)-5:]
		}
	}
	cp := *s.task
	if !s.taskStarted.IsZero() {
		elapsed := time.Since(s.taskStarted)
		cp.ElapsedMS = elapsed.Milliseconds()
		if secs := elapsed.Seconds(); secs > 0 && cp.TransferredBytes > 0 {
			cp.RateBytesPerSec = float64(cp.TransferredBytes) / secs
		}
	}
	cp.Recent = append([]RecentItem(nil), s.task.Recent...)
	s.mu.Unlock()

	s.broadcast("progress", cp)
}

func (s *Server) handleVerify(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Source bool `json:"source"`
	}
	if err := decodeJSON(w, r, &req, true); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON request")
		return
	}

	s.mu.Lock()
	taskCtx, err := s.startTaskLocked("verify", "Checking every archived file")
	if err != nil {
		s.mu.Unlock()
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	root := s.archiveRoot
	envPath := s.envPath
	clientOpts := append([]gopro.Option(nil), s.clientOptions...)
	demoMode := s.demoMode
	snap := s.snapshotLocked()
	s.mu.Unlock()

	s.broadcast("state", snap)
	go func() {
		defer s.taskWG.Done()
		if demoMode {
			s.runDemoVerify(taskCtx)
			return
		}
		s.runLiveVerify(taskCtx, root, envPath, req.Source, clientOpts)
	}()

	writeJSON(w, http.StatusAccepted, snap)
}

func (s *Server) runDemoVerify(ctx context.Context) {
	s.mu.Lock()
	delay := time.Duration(s.demo.stepDelayMS) * time.Millisecond
	s.mu.Unlock()

	if delay > 0 {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			s.finishVerifyCanceled()
			return
		case <-timer.C:
		}
	}

	s.mu.Lock()
	if s.taskCancel != nil {
		s.taskCancel()
		s.taskCancel = nil
	}
	s.task = nil
	info, verification, err := s.demo.verify()
	if err != nil {
		s.banner = &BannerState{
			Kind:    "error",
			Tone:    "bad",
			Title:   "Could not check archive",
			Message: err.Error(),
		}
	} else {
		s.archiveInfo = info
		summary := archive.Summary{
			Archived: info.Archived,
			Manual:   info.Manual,
			Files:    info.Files,
			Blockers: info.Blockers,
			Bytes:    info.Bytes,
		}
		verdict := summary.Verdict(&verification)
		msg := fmt.Sprintf("Checked %d file(s) · %s verified with SHA-256.", verification.CheckedFiles, archive.HumanBytes(verification.CheckedBytes))
		if !verification.OK() {
			msg = fmt.Sprintf("Checked %d file(s) · found %d issue(s).", verification.CheckedFiles, len(verification.Issues))
		}
		s.banner = &BannerState{
			Kind:         "result",
			Tone:         verdict.Tone,
			Title:        verdict.Text,
			Message:      msg,
			HasReport:    true,
			Summary:      &info,
			CheckedFiles: verification.CheckedFiles,
			CheckedBytes: verification.CheckedBytes,
			IssueCount:   len(verification.Issues),
			Issues:       verification.Issues,
		}
	}
	finalSnap := s.snapshotLocked()
	s.mu.Unlock()
	s.broadcast("state", finalSnap)
}

func (s *Server) finishVerifyCanceled() {
	s.mu.Lock()
	if s.taskCancel != nil {
		s.taskCancel()
		s.taskCancel = nil
	}
	s.task = nil
	s.banner = &BannerState{
		Kind:    "notice",
		Tone:    "muted",
		Title:   "File check stopped",
		Message: "No files were changed.",
	}
	finalSnap := s.snapshotLocked()
	s.mu.Unlock()
	s.broadcast("state", finalSnap)
}

func (s *Server) runLiveVerify(ctx context.Context, root, envPath string, source bool, clientOpts []gopro.Option) {
	if source {
		s.updateTaskProgress("Refreshing GoPro library snapshot", 0, 0, 0, nil)
		if err := archsync.RefreshSnapshot(ctx, root, envPath, 100, func(event archsync.ArchiveEvent) {
			if event.Stage != "" {
				s.updateTaskProgress(event.Stage, event.Current, event.Total, event.Transferred, nil)
			}
		}, clientOpts...); err != nil {
			s.mu.Lock()
			if s.taskCancel != nil {
				s.taskCancel()
				s.taskCancel = nil
			}
			s.task = nil
			if errors.Is(err, context.Canceled) {
				s.banner = &BannerState{Kind: "notice", Tone: "muted", Title: "File check stopped", Message: "No files were changed."}
			} else {
				if errors.Is(err, gopro.ErrAuth) {
					s.connected = false
				}
				s.banner = &BannerState{Kind: "error", Tone: "bad", Title: "Could not refresh GoPro snapshot", Message: err.Error()}
			}
			finalSnap := s.snapshotLocked()
			s.mu.Unlock()
			s.broadcast("state", finalSnap)
			return
		}
	}

	s.updateTaskProgress("Checking every archived file", 0, 0, 0, nil)
	result, verifyErr := archsync.VerifyArchive(ctx, root, "")

	s.mu.Lock()
	if s.taskCancel != nil {
		s.taskCancel()
		s.taskCancel = nil
	}
	s.task = nil
	s.reloadArchiveLocked()
	if s.inspection != nil {
		if replanned, planErr := archsync.ReplanLibrary(root, *s.inspection); planErr == nil {
			s.inspection = &replanned
		}
	}

	switch {
	case errors.Is(verifyErr, context.Canceled):
		s.banner = &BannerState{
			Kind:    "notice",
			Tone:    "muted",
			Title:   "File check stopped",
			Message: "No files were changed.",
		}
	case verifyErr != nil && !errors.Is(verifyErr, archsync.ErrArchiveIncomplete):
		s.banner = &BannerState{
			Kind:    "error",
			Tone:    "bad",
			Title:   "Could not check archive",
			Message: verifyErr.Error(),
		}
	default:
		verdict := result.Summary.Verdict(&result.Verification)
		sumInfo := s.archiveInfo
		msg := fmt.Sprintf("Checked %d file(s) · %s verified.", result.Verification.CheckedFiles, archive.HumanBytes(result.Verification.CheckedBytes))
		if !result.Verification.OK() {
			msg = fmt.Sprintf("Checked %d file(s) · found %d issue(s).", result.Verification.CheckedFiles, len(result.Verification.Issues))
		}
		s.banner = &BannerState{
			Kind:         "result",
			Tone:         verdict.Tone,
			Title:        verdict.Text,
			Message:      msg,
			HasReport:    result.ReportPath != "",
			Summary:      &sumInfo,
			CheckedFiles: result.Verification.CheckedFiles,
			CheckedBytes: result.Verification.CheckedBytes,
			IssueCount:   len(result.Verification.Issues),
			Issues:       append([]archive.IntegrityIssue(nil), result.Verification.Issues...),
		}
	}
	finalSnap := s.snapshotLocked()
	s.mu.Unlock()
	s.broadcast("state", finalSnap)
}

func (s *Server) handleSkip(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		ID     string `json:"id"`
		Reason string `json:"reason"`
	}
	if err := decodeJSON(w, r, &req, false); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON request")
		return
	}
	id := strings.TrimSpace(req.ID)
	reason := strings.TrimSpace(req.Reason)
	if id == "" || reason == "" {
		writeJSONError(w, http.StatusBadRequest, "id and reason are required")
		return
	}

	s.mu.Lock()
	if s.task != nil {
		s.mu.Unlock()
		writeJSONError(w, http.StatusConflict, errBusy.Error())
		return
	}
	if s.demoMode {
		if err := s.demo.skipItem(id, reason); err != nil {
			s.mu.Unlock()
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.archiveInfo = s.demo.archiveInfo()
		insp := s.demo.inspection()
		s.inspection = &insp
		s.banner = &BannerState{
			Kind:    "notice",
			Tone:    "good",
			Title:   "Marked for manual export",
			Message: fmt.Sprintf("%s: %s", id, reason),
		}
		snap := s.snapshotLocked()
		s.mu.Unlock()
		s.broadcast("state", snap)
		writeJSON(w, http.StatusOK, snap)
		return
	}

	root := s.archiveRoot
	s.mu.Unlock()

	arch, err := archive.Open(root)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := arch.MarkManual(id, reason); err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	if _, err := archive.RenderReport(arch, nil); err != nil {
		writeJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}

	s.mu.Lock()
	s.reloadArchiveLocked()
	if s.inspection != nil {
		if replanned, planErr := archsync.ReplanLibrary(root, *s.inspection); planErr == nil {
			s.inspection = &replanned
		}
	}
	s.banner = &BannerState{
		Kind:    "notice",
		Tone:    "good",
		Title:   "Marked for manual export",
		Message: fmt.Sprintf("%s: %s", id, reason),
	}
	snap := s.snapshotLocked()
	s.mu.Unlock()
	s.broadcast("state", snap)
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req struct {
		Confirm string `json:"confirm"`
		Root    string `json:"root"`
	}
	if err := decodeJSON(w, r, &req, false); err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid JSON request")
		return
	}

	s.mu.Lock()
	if s.task != nil {
		s.mu.Unlock()
		writeJSONError(w, http.StatusConflict, errBusy.Error())
		return
	}
	activeRoot := s.archiveRoot
	if req.Confirm != "DELETE" {
		s.mu.Unlock()
		writeJSONError(w, http.StatusBadRequest, "type DELETE exactly to confirm local archive deletion")
		return
	}
	if req.Root != activeRoot {
		s.mu.Unlock()
		writeJSONError(w, http.StatusBadRequest, "confirmation folder does not match the active archive folder")
		return
	}

	if s.demoMode {
		res, err := s.demo.deleteArchive()
		if err != nil {
			s.mu.Unlock()
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		s.archiveInfo = s.demo.archiveInfo()
		insp := s.demo.inspection()
		s.inspection = &insp
		s.banner = &BannerState{
			Kind:    "notice",
			Tone:    "good",
			Title:   "Local archive deleted (offline demo)",
			Message: fmt.Sprintf("Removed %d recorded file(s) · %s. GoPro cloud media was not touched.", res.RemovedFiles, archive.HumanBytes(res.RemovedBytes)),
		}
		snap := s.snapshotLocked()
		s.mu.Unlock()
		s.broadcast("state", snap)
		writeJSON(w, http.StatusOK, snap)
		return
	}

	taskCtx, err := s.startTaskLocked("delete", "Deleting local archive — GoPro cloud untouched")
	if err != nil {
		s.mu.Unlock()
		writeJSONError(w, http.StatusConflict, err.Error())
		return
	}
	s.mu.Unlock()
	s.broadcastState()

	defer s.taskWG.Done()
	res, delErr := archive.DeleteLocalArchive(taskCtx, activeRoot)

	s.mu.Lock()
	if s.taskCancel != nil {
		s.taskCancel()
		s.taskCancel = nil
	}
	s.task = nil
	s.reloadArchiveLocked()
	if s.inspection != nil {
		if replanned, planErr := archsync.ReplanLibrary(activeRoot, *s.inspection); planErr == nil {
			s.inspection = &replanned
		}
	}
	if delErr != nil {
		s.banner = &BannerState{
			Kind:    "error",
			Tone:    "bad",
			Title:   "Deletion did not finish",
			Message: delErr.Error(),
			Note:    "Some local files may already be gone. GoPro cloud media was not touched.",
		}
		snap := s.snapshotLocked()
		s.mu.Unlock()
		s.broadcast("state", snap)
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": delErr.Error(), "state": snap})
		return
	}

	s.banner = &BannerState{
		Kind:    "notice",
		Tone:    "good",
		Title:   "Local archive deleted",
		Message: fmt.Sprintf("Deleted %d local file(s) · %s. GoPro cloud media was not touched.", res.RemovedFiles, archive.HumanBytes(res.RemovedBytes)),
	}
	snap := s.snapshotLocked()
	s.mu.Unlock()
	s.broadcast("state", snap)
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	s.mu.Lock()
	if s.task != nil && s.taskCancel != nil {
		s.task.Stopping = true
		s.taskCancel()
	}
	snap := s.snapshotLocked()
	s.mu.Unlock()
	s.broadcast("state", snap)
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleDismiss(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	s.mu.Lock()
	s.banner = nil
	snap := s.snapshotLocked()
	s.mu.Unlock()
	s.broadcast("state", snap)
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleQuit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	s.mu.Lock()
	if s.taskCancel != nil {
		s.taskCancel()
	}
	s.mu.Unlock()

	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	go func() {
		time.Sleep(40 * time.Millisecond)
		s.triggerQuit()
	}()
}
