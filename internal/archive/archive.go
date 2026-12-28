package archive

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/azohra/gopro-yank/internal/gopro"
)

const (
	// SchemaVersion is the portable manifest schema version.
	SchemaVersion = 1
	// ControlName is the metadata subdirectory stored inside an archive root.
	ControlName = ".gopro-yank"

	hashBufferSize = 256 * 1024
)

var hashBufferPool = sync.Pool{
	New: func() any {
		buf := make([]byte, hashBufferSize)
		return &buf
	},
}

// FileRecord describes one archived original file verified by SHA-256.
type FileRecord struct {
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	ZIPCRC32  string `json:"zip_crc32,omitempty"`
	ZIPMember string `json:"zip_member,omitempty"`
	Adopted   bool   `json:"adopted,omitempty"`
}

// IntegrityIssue records a file verification failure for a media item.
type IntegrityIssue struct {
	MediaID string `json:"media_id"`
	Kind    string `json:"kind"`
	Message string `json:"message"`
	Path    string `json:"path,omitempty"`
}

// IntegrityState records the latest verification outcome for an item.
type IntegrityState struct {
	Status     string           `json:"status"`
	VerifiedAt string           `json:"verified_at,omitempty"`
	CheckedAt  string           `json:"checked_at,omitempty"`
	Issues     []IntegrityIssue `json:"issues,omitempty"`
}

// ReplacedArtifact records a previous file retained in recovery/ during a repair.
type ReplacedArtifact struct {
	Path       string `json:"path"`
	RetainedAt string `json:"retained_at"`
	Reason     string `json:"reason"`
}

// ItemRecord stores the archive state for one GoPro media item.
type ItemRecord struct {
	MediaID           string             `json:"media_id"`
	Status            string             `json:"status"`
	SourcePresent     *bool              `json:"source_present"`
	SourceSnapshot    string             `json:"source_snapshot,omitempty"`
	Source            map[string]any     `json:"source,omitempty"`
	Filename          string             `json:"filename,omitempty"`
	FileSize          int64              `json:"file_size,omitempty"`
	CapturedAt        string             `json:"captured_at,omitempty"`
	CreatedAt         string             `json:"created_at,omitempty"`
	MediaType         string             `json:"media_type,omitempty"`
	Reason            string             `json:"reason,omitempty"`
	Error             string             `json:"error,omitempty"`
	Files             []FileRecord       `json:"files"`
	ArchivedAt        string             `json:"archived_at,omitempty"`
	VerifiedAt        string             `json:"verified_at,omitempty"`
	AdoptedAt         string             `json:"adopted_at,omitempty"`
	Integrity         *IntegrityState    `json:"integrity,omitempty"`
	ReplacedArtifacts []ReplacedArtifact `json:"replaced_artifacts,omitempty"`
}

// SnapshotRecord indexes a compressed cloud library snapshot under snapshots/.
type SnapshotRecord struct {
	ID         string `json:"id"`
	CapturedAt string `json:"captured_at"`
	ItemCount  int    `json:"item_count"`
	Path       string `json:"path"`
}

// Manifest is the portable JSON document persisted at .gopro-yank/manifest.json.
type Manifest struct {
	SchemaVersion  int                    `json:"schema_version"`
	CreatedAt      string                 `json:"created_at"`
	UpdatedAt      string                 `json:"updated_at"`
	Source         map[string]any         `json:"source"`
	LatestSnapshot string                 `json:"latest_snapshot,omitempty"`
	Snapshots      []SnapshotRecord       `json:"snapshots"`
	Items          map[string]*ItemRecord `json:"items"`
	LegacyAdoption map[string]any         `json:"legacy_adoption,omitempty"`
}

// Archive manages a portable GoPro Yank archive on disk.
type Archive struct {
	Root          string
	ControlDir    string
	ManifestPath  string
	SnapshotsDir  string
	StagingDir    string
	ReportPath    string
	ChecksumsPath string
	Exists        bool
	Data          Manifest
	mu            sync.RWMutex
}

// VerificationResult reports the files checked and any integrity issues found.
type VerificationResult struct {
	CheckedItems int
	CheckedFiles int
	CheckedBytes int64
	Issues       []IntegrityIssue
}

// OK reports whether verification completed without any integrity issues.
func (v VerificationResult) OK() bool { return len(v.Issues) == 0 }

// Summary aggregates archive counts and byte totals.
type Summary struct {
	Archived          int
	Manual            int
	ReplacedArtifacts int
	Files             int
	Blockers          int
	Bytes             int64
}

// Verdict represents the canonical status conclusion shown by CLI, TUI, and HTML reports.
type Verdict struct {
	Text string
	Tone string
}

// Verdict computes the single source of truth conclusion for an archive summary and optional verification result.
func (s Summary) Verdict(v *VerificationResult) Verdict {
	if s.Blockers > 0 || (v != nil && !v.OK()) {
		return Verdict{Text: "MEDIA EXPORT NEEDS ATTENTION", Tone: "warn"}
	}
	if s.Archived == 0 && s.Manual == 0 {
		return Verdict{Text: "NO MEDIA ARCHIVED", Tone: "muted"}
	}
	return Verdict{Text: "DOWNLOADABLE MEDIA EXPORT COMPLETE", Tone: "good"}
}

func nowUTC() string { return time.Now().UTC().Truncate(time.Second).Format(time.RFC3339) }

// New loads an existing archive at root or initializes an empty in-memory Archive (Exists == false).
func New(root string) (*Archive, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	a := &Archive{
		Root:          abs,
		ControlDir:    filepath.Join(abs, ControlName),
		ManifestPath:  filepath.Join(abs, ControlName, "manifest.json"),
		SnapshotsDir:  filepath.Join(abs, ControlName, "snapshots"),
		StagingDir:    filepath.Join(abs, ControlName, "staging"),
		ReportPath:    filepath.Join(abs, ControlName, "report.html"),
		ChecksumsPath: filepath.Join(abs, ControlName, "checksums.sha256"),
	}
	if _, err := os.Stat(a.ManifestPath); err == nil {
		a.Exists = true
		payload, err := os.ReadFile(a.ManifestPath)
		if err != nil {
			return nil, fmt.Errorf("read archive manifest: %w", err)
		}
		if err := json.Unmarshal(payload, &a.Data); err != nil {
			return nil, fmt.Errorf("parse archive manifest: %w", err)
		}
		if a.Data.SchemaVersion != SchemaVersion {
			return nil, fmt.Errorf("unsupported archive schema %d; expected %d", a.Data.SchemaVersion, SchemaVersion)
		}
		if a.Data.Items == nil {
			return nil, errors.New("archive manifest has no items collection")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	} else {
		now := nowUTC()
		a.Data = Manifest{
			SchemaVersion: SchemaVersion,
			CreatedAt:     now,
			UpdatedAt:     now,
			Source:        map[string]any{"provider": "gopro-cloud"},
			Snapshots:     []SnapshotRecord{},
			Items:         map[string]*ItemRecord{},
		}
	}
	return a, nil
}

// Open opens an existing portable archive at root, returning an error if none exists.
func Open(root string) (*Archive, error) {
	a, err := New(root)
	if err != nil {
		return nil, err
	}
	if !a.Exists {
		return nil, fmt.Errorf("no portable archive at %s; run gopro-yank archive --out %s", a.Root, a.Root)
	}
	return a, nil
}

func (a *Archive) saveLocked() error {
	if err := os.MkdirAll(a.ControlDir, 0o755); err != nil {
		return err
	}
	a.Data.UpdatedAt = nowUTC()
	payload, err := json.MarshalIndent(a.Data, "", "  ")
	if err != nil {
		return err
	}
	payload = append(payload, '\n')
	if err := AtomicWrite(a.ManifestPath, payload, 0o644); err != nil {
		return err
	}
	a.Exists = true
	return a.writeChecksumsLocked()
}

// Save writes the manifest and checksums atomically to disk.
func (a *Archive) Save() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.saveLocked()
}

// SHA256File hashes the file at path and returns its lowercase hex digest and byte length.
func SHA256File(path string) (string, int64, error) {
	return SHA256FileContext(context.Background(), path)
}

// SHA256FileContext hashes the file at path while honoring ctx cancellation.
func SHA256FileContext(ctx context.Context, path string) (string, int64, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = file.Close() }()

	bufPtr := hashBufferPool.Get().(*[]byte)
	buffer := *bufPtr
	defer hashBufferPool.Put(bufPtr)

	hash := sha256.New()
	var size int64
	for {
		if err := ctx.Err(); err != nil {
			return "", size, err
		}
		read, readErr := file.Read(buffer)
		if read > 0 {
			if _, err := hash.Write(buffer[:read]); err != nil {
				return "", size, err
			}
			size += int64(read)
		}
		if errors.Is(readErr, io.EOF) {
			return hex.EncodeToString(hash.Sum(nil)), size, nil
		}
		if readErr != nil {
			return "", size, readErr
		}
	}
}

func boolPointer(value bool) *bool { return &value }

func sensitiveKey(key string) bool {
	normalized := strings.ToLower(strings.ReplaceAll(key, "_", "-"))
	for _, fragment := range []string{"authorization", "cookie", "credential", "password", "secret", "signature", "token"} {
		if strings.Contains(normalized, fragment) {
			return true
		}
	}
	return false
}

func sanitizeSource(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		clean := make(map[string]any, len(typed))
		for key, child := range typed {
			if sensitiveKey(key) {
				clean[key] = "[redacted]"
			} else {
				clean[key] = sanitizeSource(child)
			}
		}
		return clean
	case []any:
		clean := make([]any, len(typed))
		for i, child := range typed {
			clean[i] = sanitizeSource(child)
		}
		return clean
	case string:
		parsed, err := url.Parse(typed)
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return typed
		}
		query := parsed.Query()
		for key := range query {
			if sensitiveKey(key) {
				query.Set(key, "[redacted]")
			}
		}
		parsed.RawQuery = query.Encode()
		return parsed.String()
	default:
		return value
	}
}

func cloneAny(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		return cloneMap(typed)
	case []any:
		out := make([]any, len(typed))
		for i, v := range typed {
			out[i] = cloneAny(v)
		}
		return out
	default:
		return value
	}
}

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneAny(v)
	}
	return out
}

func cloneItemRecord(in *ItemRecord) ItemRecord {
	cp := *in
	if in.SourcePresent != nil {
		v := *in.SourcePresent
		cp.SourcePresent = &v
	}
	cp.Source = cloneMap(in.Source)
	if in.Files != nil {
		cp.Files = append([]FileRecord(nil), in.Files...)
	}
	if in.Integrity != nil {
		integ := *in.Integrity
		if in.Integrity.Issues != nil {
			integ.Issues = append([]IntegrityIssue(nil), in.Integrity.Issues...)
		}
		cp.Integrity = &integ
	}
	if in.ReplacedArtifacts != nil {
		cp.ReplacedArtifacts = append([]ReplacedArtifact(nil), in.ReplacedArtifacts...)
	}
	return cp
}

// HasFullSource reports whether id already has a cached source record without _full_record_error.
func (a *Archive) HasFullSource(id string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	record := a.Data.Items[id]
	if record == nil || len(record.Source) == 0 {
		return false
	}
	if _, hasErr := record.Source["_full_record_error"]; hasErr {
		return false
	}
	return true
}

// RecordSnapshot reconciles items into the manifest and writes a compressed snapshot atomically.
func (a *Archive) RecordSnapshot(items []gopro.MediaItem, userID string, full map[string]map[string]any) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	now := time.Now().UTC()
	id := now.Format("20060102T150405.000000000Z")
	for _, record := range a.Data.Items {
		record.SourcePresent = boolPointer(false)
	}

	snapshotItems := make([]map[string]any, 0, len(items))
	seen := map[string]bool{}
	for _, item := range items {
		if seen[item.ID] {
			continue
		}
		seen[item.ID] = true

		record := a.Data.Items[item.ID]
		var clean map[string]any
		if candidate, ok := full[item.ID]; ok {
			clean, _ = sanitizeSource(candidate).(map[string]any)
		} else if record != nil && len(record.Source) > 0 {
			if _, hasErr := record.Source["_full_record_error"]; !hasErr {
				clean = cloneMap(record.Source)
			}
		}
		if clean == nil {
			clean, _ = sanitizeSource(item.Raw).(map[string]any)
		}

		if record == nil {
			record = &ItemRecord{MediaID: item.ID, Files: []FileRecord{}}
		}
		status := record.Status
		if status != "archived" && status != "manual" {
			if item.MediaType == "MultiClipEdit" {
				status = "manual"
			} else {
				status = "pending"
			}
		}
		record.Status = status
		record.SourcePresent = boolPointer(true)
		record.SourceSnapshot = id
		record.Source = clean
		record.Filename = item.Filename
		record.FileSize = item.FileSize
		record.CapturedAt = item.CapturedAt
		record.CreatedAt = item.CreatedAt
		record.MediaType = item.MediaType
		if status == "manual" && record.Reason == "" {
			record.Reason = item.MediaType
			if record.Reason == "" {
				record.Reason = "manual export"
			}
		}
		a.Data.Items[item.ID] = record
		snapshotItems = append(snapshotItems, clean)
	}

	a.Data.Source = map[string]any{"provider": "gopro-cloud", "user_id": userID}
	a.Data.LatestSnapshot = id
	a.Data.Snapshots = append(a.Data.Snapshots, SnapshotRecord{
		ID:         id,
		CapturedAt: nowUTC(),
		ItemCount:  len(snapshotItems),
		Path:       "snapshots/" + id + ".json.gz",
	})

	if err := os.MkdirAll(a.SnapshotsDir, 0o755); err != nil {
		return "", err
	}
	target := filepath.Join(a.SnapshotsDir, id+".json.gz")
	file, err := os.CreateTemp(a.SnapshotsDir, "."+id+".*.tmp")
	if err != nil {
		return "", err
	}
	temporary := file.Name()
	if err := file.Chmod(0o644); err != nil {
		_ = file.Close()
		_ = os.Remove(temporary)
		return "", err
	}
	zipper := gzip.NewWriter(file)
	err = json.NewEncoder(zipper).Encode(map[string]any{
		"schema_version": SchemaVersion,
		"captured_at":    nowUTC(),
		"user_id":        userID,
		"items":          snapshotItems,
	})
	if closeErr := zipper.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = replaceFile(temporary, target)
	}
	if err != nil {
		_ = os.Remove(temporary)
		return "", err
	}
	return id, a.saveLocked()
}

// Item returns a deep copy of the manifest record for id.
func (a *Archive) Item(id string) (ItemRecord, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	record, ok := a.Data.Items[id]
	if !ok || record == nil {
		return ItemRecord{}, false
	}
	return cloneItemRecord(record), true
}

// Items returns deep copies of all manifest items sorted by MediaID.
func (a *Archive) Items() []ItemRecord {
	a.mu.RLock()
	defer a.mu.RUnlock()
	ids := make([]string, 0, len(a.Data.Items))
	for id := range a.Data.Items {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]ItemRecord, 0, len(ids))
	for _, id := range ids {
		if record := a.Data.Items[id]; record != nil {
			out = append(out, cloneItemRecord(record))
		}
	}
	return out
}

func (a *Archive) isArchivedLocked(id string) bool {
	record := a.Data.Items[id]
	if record == nil || record.Status != "archived" || len(record.Files) == 0 {
		return false
	}
	if record.Integrity != nil && record.Integrity.Status == "failed" {
		return false
	}
	for _, saved := range record.Files {
		path, err := SecureJoin(a.Root, saved.Path)
		if err != nil {
			return false
		}
		info, err := os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() != saved.Size {
			return false
		}
	}
	return true
}

// IsArchived reports whether id is archived, intact on disk, and not marked with failed integrity.
func (a *Archive) IsArchived(id string) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.isArchivedLocked(id)
}

// NeedsDownload reports whether item still needs to be downloaded or repaired.
func (a *Archive) NeedsDownload(item gopro.MediaItem) bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if record := a.Data.Items[item.ID]; record != nil && record.Status == "manual" {
		return false
	}
	return !a.isArchivedLocked(item.ID)
}

// RecordDownload persists a verified download for item and updates checksums.
func (a *Archive) RecordDownload(item gopro.MediaItem, files []FileRecord, recovered string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	record := a.Data.Items[item.ID]
	if record == nil {
		record = &ItemRecord{MediaID: item.ID}
	}
	now := nowUTC()
	record.Status = "archived"
	record.SourcePresent = boolPointer(true)
	record.Filename = item.Filename
	record.FileSize = item.FileSize
	record.CapturedAt = item.CapturedAt
	record.CreatedAt = item.CreatedAt
	record.MediaType = item.MediaType
	record.Files = append([]FileRecord(nil), files...)
	if record.Source == nil {
		record.Source, _ = sanitizeSource(item.Raw).(map[string]any)
	}
	record.ArchivedAt = now
	record.VerifiedAt = now
	record.Error = ""
	record.Integrity = &IntegrityState{Status: "verified", VerifiedAt: now}
	if recovered != "" {
		record.ReplacedArtifacts = append(record.ReplacedArtifacts, ReplacedArtifact{
			Path:       recovered,
			RetainedAt: now,
			Reason:     "replaced during verified repair",
		})
	}
	a.Data.Items[item.ID] = record
	return a.saveLocked()
}

// RecordFailure records a non-cancellation download failure for id.
func (a *Archive) RecordFailure(id, message string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	record := a.Data.Items[id]
	if record == nil {
		record = &ItemRecord{MediaID: id, Files: []FileRecord{}}
		a.Data.Items[id] = record
	}
	record.Status = "failed"
	record.Error = message
	return a.saveLocked()
}

// MarkManual marks an unarchived item as requiring manual export.
func (a *Archive) MarkManual(id, reason string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	record := a.Data.Items[id]
	if record == nil {
		return fmt.Errorf("unknown media ID: %s", id)
	}
	if record.Status == "archived" {
		return fmt.Errorf("cannot skip an archived item: %s", id)
	}
	record.Status = "manual"
	record.Reason = reason
	return a.saveLocked()
}

type verifyTarget struct {
	id    string
	files []FileRecord
}

// VerifyContext hashes every archived file under root (or a.Root if empty) without holding locks during disk I/O.
func (a *Archive) VerifyContext(ctx context.Context, root string) (VerificationResult, error) {
	a.mu.RLock()
	if root == "" {
		root = a.Root
	}
	ids := make([]string, 0, len(a.Data.Items))
	for id, record := range a.Data.Items {
		if record != nil && record.Status == "archived" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	targets := make([]verifyTarget, 0, len(ids))
	for _, id := range ids {
		record := a.Data.Items[id]
		targets = append(targets, verifyTarget{
			id:    id,
			files: append([]FileRecord(nil), record.Files...),
		})
	}
	a.mu.RUnlock()

	result := VerificationResult{}
	for _, target := range targets {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		result.CheckedItems++
		if len(target.files) == 0 {
			result.Issues = append(result.Issues, IntegrityIssue{
				MediaID: target.id,
				Kind:    "empty",
				Message: "archived item has no files",
			})
			continue
		}
		for _, saved := range target.files {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			result.CheckedFiles++
			filePath, err := SecureJoin(root, saved.Path)
			if err != nil {
				result.Issues = append(result.Issues, IntegrityIssue{
					MediaID: target.id,
					Kind:    "path",
					Message: err.Error(),
					Path:    saved.Path,
				})
				continue
			}
			info, err := os.Stat(filePath)
			if errors.Is(err, os.ErrNotExist) {
				result.Issues = append(result.Issues, IntegrityIssue{
					MediaID: target.id,
					Kind:    "missing",
					Message: "file is missing",
					Path:    saved.Path,
				})
				continue
			}
			if err != nil {
				result.Issues = append(result.Issues, IntegrityIssue{
					MediaID: target.id,
					Kind:    "read",
					Message: err.Error(),
					Path:    saved.Path,
				})
				continue
			}
			if !info.Mode().IsRegular() {
				result.Issues = append(result.Issues, IntegrityIssue{
					MediaID: target.id,
					Kind:    "read",
					Message: "path is not a regular file",
					Path:    saved.Path,
				})
				continue
			}
			result.CheckedBytes += info.Size()
			if info.Size() != saved.Size {
				result.Issues = append(result.Issues, IntegrityIssue{
					MediaID: target.id,
					Kind:    "size",
					Message: fmt.Sprintf("expected %d bytes, found %d", saved.Size, info.Size()),
					Path:    saved.Path,
				})
				continue
			}
			digest, _, err := SHA256FileContext(ctx, filePath)
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return result, err
			}
			if err != nil {
				result.Issues = append(result.Issues, IntegrityIssue{
					MediaID: target.id,
					Kind:    "read",
					Message: err.Error(),
					Path:    saved.Path,
				})
			} else if digest != saved.SHA256 {
				result.Issues = append(result.Issues, IntegrityIssue{
					MediaID: target.id,
					Kind:    "checksum",
					Message: "SHA-256 does not match",
					Path:    saved.Path,
				})
			}
		}
	}
	return result, nil
}

// Verify checks every archived file under root (or a.Root if empty).
func (a *Archive) Verify(root string) VerificationResult {
	result, _ := a.VerifyContext(context.Background(), root)
	return result
}

// RecordVerification persists verification results onto archived items in the manifest.
func (a *Archive) RecordVerification(result VerificationResult) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := nowUTC()
	byID := map[string][]IntegrityIssue{}
	for _, issue := range result.Issues {
		byID[issue.MediaID] = append(byID[issue.MediaID], issue)
	}
	changed := false
	for id, record := range a.Data.Items {
		if record == nil || record.Status != "archived" {
			continue
		}
		changed = true
		if issues := byID[id]; len(issues) > 0 {
			record.Integrity = &IntegrityState{Status: "failed", CheckedAt: now, Issues: issues}
		} else {
			record.VerifiedAt = now
			record.Integrity = &IntegrityState{Status: "verified", VerifiedAt: now}
		}
	}
	if !changed {
		return nil
	}
	return a.saveLocked()
}

func (a *Archive) writeChecksumsLocked() error {
	lines := []string{}
	for _, item := range a.Data.Items {
		if item != nil && item.Status == "archived" {
			for _, file := range item.Files {
				if file.SHA256 != "" && file.Path != "" {
					lines = append(lines, file.SHA256+"  "+file.Path)
				}
			}
		}
	}
	sort.Strings(lines)
	body := strings.Join(lines, "\n")
	if body != "" {
		body += "\n"
	}
	return AtomicWrite(a.ChecksumsPath, []byte(body), 0o644)
}

// Summary returns aggregate counts and byte totals for the archive.
func (a *Archive) Summary() Summary {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.summaryLocked()
}

func (a *Archive) summaryLocked() Summary {
	summary := Summary{}
	for _, item := range a.Data.Items {
		if item == nil {
			continue
		}
		switch item.Status {
		case "archived":
			summary.Archived++
		case "manual":
			summary.Manual++
		}
		integrityFailed := item.Integrity != nil && item.Integrity.Status == "failed"
		if item.Status == "pending" || item.Status == "failed" || item.Status == "attention" || integrityFailed {
			summary.Blockers++
		}
		summary.ReplacedArtifacts += len(item.ReplacedArtifacts)
		for _, file := range item.Files {
			summary.Files++
			summary.Bytes += file.Size
		}
	}
	return summary
}
