package sync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	gosync "sync"
	"time"

	"github.com/azohra/gopro-yank/internal/archive"
	"github.com/azohra/gopro-yank/internal/gopro"
)

// ErrArchiveIncomplete reports that an archive or verification run finished with blockers or issues.
var ErrArchiveIncomplete = errors.New("archive needs attention")

// InspectedItem summarizes one cloud media item compared against the local archive.
type InspectedItem struct {
	ID           string `json:"id"`
	Filename     string `json:"filename"`
	MediaType    string `json:"media_type"`
	CapturedDate string `json:"captured_date,omitempty"`
	FileSize     int64  `json:"file_size"`
	Status       string `json:"status"` // "archived", "ready", "repair", "manual"
	Reason       string `json:"reason,omitempty"`
}

// LibraryInspection is a read-only summary of the cloud library compared against a local archive.
type LibraryInspection struct {
	Total          int             `json:"total"`
	TotalBytes     int64           `json:"total_bytes"`
	Archived       int             `json:"archived"`
	ArchivedBytes  int64           `json:"archived_bytes"`
	Remaining      int             `json:"remaining"`
	RemainingBytes int64           `json:"remaining_bytes"`
	Manual         int             `json:"manual"`
	Earliest       string          `json:"earliest,omitempty"`
	Latest         string          `json:"latest,omitempty"`
	Types          map[string]int  `json:"types"`
	ArchiveRoot    string          `json:"archive_root"`
	Items          []InspectedItem `json:"items,omitempty"`
	items          []gopro.MediaItem
}

// ArchiveOptions configures ArchiveLibrary.
type ArchiveOptions struct {
	Root             string
	EnvPath          string
	Parallel         int
	PerPage          int
	IgnoreSpaceCheck bool
	ClientOptions    []gopro.Option
	DownloadAttempts int
	RetryBase        time.Duration
}

// DownloadResult describes the outcome of archiving one media item.
type DownloadResult struct {
	MediaID string
	Status  string // "ok", "skip", "canceled", "fail", "auth"
	Info    string
	Bytes   int64
	Err     error
}

// ArchiveEvent reports incremental progress from ArchiveLibrary or RefreshSnapshot.
type ArchiveEvent struct {
	Stage       string
	Current     int
	Total       int
	Transferred int64
	Result      *DownloadResult
	Inspection  *LibraryInspection
}

// ArchiveResult summarizes a completed ArchiveLibrary run.
type ArchiveResult struct {
	Inspection   LibraryInspection
	Transferred  int64
	Failures     int
	Elapsed      time.Duration
	Verification archive.VerificationResult
	ReportPath   string
	Summary      archive.Summary
}

// VerifyResult summarizes a completed VerifyArchive run.
type VerifyResult struct {
	Verification archive.VerificationResult
	Summary      archive.Summary
	ReportPath   string
}

func connectFromFile(ctx context.Context, envPath string, clientOpts ...gopro.Option) (*gopro.Client, string, error) {
	token, user, err := gopro.LoadCredentials(envPath)
	if err != nil {
		return nil, "", err
	}
	return gopro.Connect(ctx, token, user, clientOpts...)
}

// ConnectAccountInBrowser runs interactive browser sign-in, validates the token, and saves credentials locally.
func ConnectAccountInBrowser(ctx context.Context, envPath string, clientOpts ...gopro.Option) error {
	token, err := gopro.LoginInBrowser(ctx)
	if err != nil {
		return fmt.Errorf("automatic sign-in failed: %w; try 'gopro-yank login --no-browser'", err)
	}
	_, user, err := gopro.Connect(ctx, token, "", clientOpts...)
	if err != nil {
		return err
	}
	return gopro.SaveCredentials(envPath, token, user)
}

func inspectItems(items []gopro.MediaItem, a *archive.Archive) LibraryInspection {
	inspection := LibraryInspection{
		Total:       len(items),
		Types:       map[string]int{},
		ArchiveRoot: a.Root,
		Items:       make([]InspectedItem, 0, len(items)),
		items:       append([]gopro.MediaItem(nil), items...),
	}
	for _, item := range items {
		inspection.TotalBytes += item.FileSize
		kind := strings.TrimSpace(item.MediaType)
		if kind == "" {
			kind = "Other"
		}
		inspection.Types[kind]++

		date := item.CapturedAt
		if date == "" {
			date = item.CreatedAt
		}
		day := ""
		if archive.DatePath(date) != "_unsorted" {
			day = date[:10]
			if inspection.Earliest == "" || day < inspection.Earliest {
				inspection.Earliest = day
			}
			if inspection.Latest == "" || day > inspection.Latest {
				inspection.Latest = day
			}
		}

		entry := InspectedItem{
			ID:           item.ID,
			Filename:     item.Filename,
			MediaType:    kind,
			CapturedDate: day,
			FileSize:     item.FileSize,
		}

		if item.MediaType == "MultiClipEdit" {
			inspection.Manual++
			entry.Status = "manual"
			entry.Reason = "MultiClipEdit requires manual export"
			inspection.Items = append(inspection.Items, entry)
			continue
		}
		record, hasRecord := a.Item(item.ID)
		if hasRecord && record.Status == "manual" {
			inspection.Manual++
			entry.Status = "manual"
			entry.Reason = record.Reason
			if entry.Reason == "" {
				entry.Reason = "marked for manual export"
			}
			inspection.Items = append(inspection.Items, entry)
			continue
		}
		if a.IsArchived(item.ID) {
			inspection.Archived++
			inspection.ArchivedBytes += item.FileSize
			entry.Status = "archived"
			inspection.Items = append(inspection.Items, entry)
			continue
		}
		inspection.Remaining++
		inspection.RemainingBytes += item.FileSize
		if hasRecord && record.Integrity != nil && record.Integrity.Status == "failed" {
			entry.Status = "repair"
			if len(record.Integrity.Issues) > 0 {
				entry.Reason = record.Integrity.Issues[0].Message
			} else {
				entry.Reason = "integrity check failed"
			}
		} else if hasRecord && record.Status == "failed" && record.Error != "" {
			entry.Status = "ready"
			entry.Reason = record.Error
		} else {
			entry.Status = "ready"
		}
		inspection.Items = append(inspection.Items, entry)
	}
	return inspection
}

// InspectLibrary reads GoPro and the local archive without writing either one.
func InspectLibrary(ctx context.Context, root, envPath string, perPage int, clientOpts ...gopro.Option) (LibraryInspection, error) {
	if perPage < 1 || perPage > 100 {
		return LibraryInspection{}, errors.New("per-page must be 1–100")
	}
	client, _, err := connectFromFile(ctx, envPath, clientOpts...)
	if err != nil {
		return LibraryInspection{}, err
	}
	items, err := client.ListAll(ctx, perPage)
	if err != nil {
		return LibraryInspection{}, err
	}
	a, err := archive.New(root)
	if err != nil {
		return LibraryInspection{}, err
	}
	return inspectItems(items, a), nil
}

// ReplanLibrary recalculates an existing inspection against a different archive folder without hitting the network.
func ReplanLibrary(root string, inspection LibraryInspection) (LibraryInspection, error) {
	a, err := archive.New(root)
	if err != nil {
		return LibraryInspection{}, err
	}
	return inspectItems(inspection.items, a), nil
}

func saveSourceSnapshot(ctx context.Context, client *gopro.Client, a *archive.Archive, user string, perPage int, emit func(ArchiveEvent)) ([]gopro.MediaItem, error) {
	if emit != nil {
		emit(ArchiveEvent{Stage: "Reading your GoPro library"})
	}
	items, err := client.ListAll(ctx, perPage)
	if err != nil {
		return nil, err
	}

	needFull := make([]gopro.MediaItem, 0, len(items))
	for _, item := range items {
		if !a.HasFullSource(item.ID) {
			needFull = append(needFull, item)
		}
	}

	var full map[string]map[string]any
	if len(needFull) > 0 {
		if emit != nil {
			emit(ArchiveEvent{Stage: fmt.Sprintf("Saving details for %d originals", len(needFull)), Total: len(needFull)})
		}
		full, err = client.FullRecords(ctx, needFull, 4)
		if err != nil {
			return nil, err
		}
	}
	_, err = a.RecordSnapshot(items, user, full)
	return items, err
}

// RefreshSnapshot updates the manifest snapshot of an existing archive from GoPro.
func RefreshSnapshot(ctx context.Context, root, envPath string, perPage int, emit func(ArchiveEvent), clientOpts ...gopro.Option) error {
	if perPage < 1 || perPage > 100 {
		return errors.New("per-page must be 1–100")
	}
	a, err := archive.Open(root)
	if err != nil {
		return err
	}
	client, user, err := connectFromFile(ctx, envPath, clientOpts...)
	if err != nil {
		return err
	}
	_, err = saveSourceSnapshot(ctx, client, a, user, perPage, emit)
	return err
}

func validateArchiveOptions(options ArchiveOptions) error {
	if strings.TrimSpace(options.Root) == "" {
		return errors.New("archive folder is required")
	}
	if options.Parallel < 1 || options.PerPage < 1 || options.PerPage > 100 {
		return errors.New("parallel must be positive and per-page must be 1–100")
	}
	return nil
}

func isCancelErr(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || ctx.Err() != nil
}

func downloadOne(ctx context.Context, client *gopro.Client, item gopro.MediaItem, a *archive.Archive, attempts int, retryBase time.Duration) DownloadResult {
	if err := ctx.Err(); err != nil {
		return DownloadResult{MediaID: item.ID, Status: "canceled", Info: err.Error(), Err: err}
	}
	if !a.NeedsDownload(item) {
		return DownloadResult{MediaID: item.ID, Status: "skip", Info: "archive record is present"}
	}
	if err := os.MkdirAll(a.StagingDir, 0o755); err != nil {
		return DownloadResult{MediaID: item.ID, Status: "fail", Info: err.Error(), Err: err}
	}
	if attempts < 1 {
		attempts = 1
	}
	if retryBase <= 0 {
		retryBase = time.Second
	}

	temporary := filepath.Join(a.StagingDir, archive.MediaSegment(item.ID)+".zip.part")
	var last string
	for attempt := range attempts {
		if err := ctx.Err(); err != nil {
			_ = os.Remove(temporary)
			return DownloadResult{MediaID: item.ID, Status: "canceled", Info: err.Error(), Err: err}
		}

		file, err := os.OpenFile(temporary, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
		var written int64
		if err == nil {
			written, err = client.StreamSourceZIP(ctx, item.ID, file)
			if syncErr := file.Sync(); err == nil {
				err = syncErr
			}
			if closeErr := file.Close(); err == nil {
				err = closeErr
			}
		}
		if err == nil {
			var files []archive.FileRecord
			var recovered string
			files, recovered, err = archive.ExtractZIP(ctx, temporary, a, item)
			if err == nil {
				_ = os.Remove(temporary)
				if err = a.RecordDownload(item, files, recovered); err == nil {
					return DownloadResult{MediaID: item.ID, Status: "ok", Bytes: written}
				}
			}
		}
		_ = os.Remove(temporary)

		if errors.Is(err, gopro.ErrAuth) {
			return DownloadResult{
				MediaID: item.ID,
				Status:  "auth",
				Info:    gopro.SafeError(err, client.Token),
				Err:     err,
			}
		}
		if isCancelErr(ctx, err) {
			cause := err
			if ctx.Err() != nil {
				cause = ctx.Err()
			}
			return DownloadResult{
				MediaID: item.ID,
				Status:  "canceled",
				Info:    cause.Error(),
				Err:     cause,
			}
		}

		last = gopro.SafeError(err, client.Token)
		var statusErr *gopro.StatusError
		if errors.As(err, &statusErr) && statusErr.StatusCode >= 400 && statusErr.StatusCode < 500 && statusErr.StatusCode != 408 && statusErr.StatusCode != 429 {
			break
		}
		if attempt+1 < attempts {
			delay := time.Duration(1<<attempt) * retryBase
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return DownloadResult{
					MediaID: item.ID,
					Status:  "canceled",
					Info:    ctx.Err().Error(),
					Err:     ctx.Err(),
				}
			case <-timer.C:
			}
		}
	}

	_ = a.RecordFailure(item.ID, last)
	return DownloadResult{MediaID: item.ID, Status: "fail", Info: last}
}

// ArchiveLibrary downloads and verifies all available unarchived or corrupted originals.
func ArchiveLibrary(ctx context.Context, options ArchiveOptions, emit func(ArchiveEvent)) (ArchiveResult, error) {
	result := ArchiveResult{}
	if err := validateArchiveOptions(options); err != nil {
		return result, err
	}
	if emit == nil {
		emit = func(ArchiveEvent) {}
	}

	// Validate connectivity and credentials before creating the destination folder on disk.
	client, user, err := connectFromFile(ctx, options.EnvPath, options.ClientOptions...)
	if err != nil {
		return result, err
	}
	if err := os.MkdirAll(options.Root, 0o755); err != nil {
		return result, err
	}
	a, err := archive.New(options.Root)
	if err != nil {
		return result, err
	}

	items, err := saveSourceSnapshot(ctx, client, a, user, options.PerPage, emit)
	if err != nil {
		return result, err
	}
	result.Inspection = inspectItems(items, a)
	plan := result.Inspection
	emit(ArchiveEvent{Stage: "Ready to archive", Total: result.Inspection.Remaining, Inspection: &plan})

	todo := make([]gopro.MediaItem, 0, result.Inspection.Remaining)
	var todoBytes int64
	for _, item := range items {
		if a.NeedsDownload(item) {
			todo = append(todo, item)
			todoBytes += item.FileSize
		}
	}

	if free, ok := archive.FreeDiskBytes(a.Root); ok && !options.IgnoreSpaceCheck {
		var overhead int64
		sizes := make([]int64, len(todo))
		for index, item := range todo {
			sizes[index] = item.FileSize
		}
		sort.Slice(sizes, func(i, j int) bool { return sizes[i] > sizes[j] })
		for index := 0; index < len(sizes) && index < options.Parallel; index++ {
			overhead += sizes[index]
		}
		required := todoBytes + overhead
		if required > free {
			return result, fmt.Errorf("not enough free space: %s available; downloads may need up to %s", archive.HumanBytes(free), archive.HumanBytes(required))
		}
	}

	attempts := options.DownloadAttempts
	if attempts <= 0 {
		attempts = 5
	}
	retryBase := options.RetryBase
	if retryBase <= 0 {
		retryBase = time.Second
	}

	downloadContext, cancelDownloads := context.WithCancel(ctx)
	defer cancelDownloads()

	jobs := make(chan gopro.MediaItem)
	results := make(chan DownloadResult)
	var workers gosync.WaitGroup
	started := time.Now()

	for range options.Parallel {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for item := range jobs {
				download := downloadOne(downloadContext, client, item, a, attempts, retryBase)
				if download.Status == "auth" {
					cancelDownloads()
				}
				results <- download
			}
		}()
	}

	go func() {
	sendLoop:
		for _, item := range todo {
			select {
			case jobs <- item:
			case <-downloadContext.Done():
				break sendLoop
			}
		}
		close(jobs)
		workers.Wait()
		close(results)
	}()

	completed := 0
	var authErr error
	for download := range results {
		completed++
		result.Transferred += download.Bytes
		switch download.Status {
		case "auth":
			result.Failures++
			if authErr == nil {
				if download.Err != nil {
					authErr = download.Err
				} else {
					authErr = gopro.ErrAuth
				}
			}
		case "fail":
			result.Failures++
		}
		eventCopy := download
		emit(ArchiveEvent{
			Stage:       "Archiving originals",
			Current:     completed,
			Total:       len(todo),
			Transferred: result.Transferred,
			Result:      &eventCopy,
		})
	}
	result.Elapsed = time.Since(started)

	// Clean up empty staging directories left behind by extraction.
	_ = os.Remove(filepath.Join(a.StagingDir, "extract"))
	_ = os.Remove(a.StagingDir)

	if authErr != nil {
		return result, fmt.Errorf("GoPro session expired: %w", authErr)
	}
	if err := ctx.Err(); err != nil {
		return result, fmt.Errorf("stopped safely; finished files are saved: %w", err)
	}

	emit(ArchiveEvent{Stage: "Checking every archived file", Current: len(todo), Total: len(todo), Transferred: result.Transferred})
	result.Verification, err = a.VerifyContext(ctx, "")
	if err != nil {
		return result, err
	}
	if err := a.RecordVerification(result.Verification); err != nil {
		return result, err
	}
	result.ReportPath, err = archive.RenderReport(a, &result.Verification)
	if err != nil {
		return result, err
	}
	result.Summary = a.Summary()
	if result.Failures > 0 || !result.Verification.OK() || result.Summary.Blockers > 0 {
		return result, ErrArchiveIncomplete
	}
	return result, nil
}

// VerifyArchive checks every archived file in root (or a replica copy) and updates the manifest and HTML report.
func VerifyArchive(ctx context.Context, root, replica string) (VerifyResult, error) {
	result := VerifyResult{}
	a, err := archive.Open(root)
	if err != nil {
		return result, err
	}
	result.Verification, err = a.VerifyContext(ctx, replica)
	if err != nil {
		return result, err
	}
	if replica == "" {
		if err := a.RecordVerification(result.Verification); err != nil {
			return result, err
		}
		result.ReportPath, err = archive.RenderReport(a, &result.Verification)
		if err != nil {
			return result, err
		}
	}
	result.Summary = a.Summary()
	if !result.Verification.OK() || result.Summary.Blockers > 0 {
		return result, ErrArchiveIncomplete
	}
	return result, nil
}
