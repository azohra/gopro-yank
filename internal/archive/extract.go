package archive

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/azohra/gopro-yank/internal/gopro"
)

func copyWithContext(ctx context.Context, dst io.Writer, src io.Reader, buf []byte) (int64, error) {
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, readErr := src.Read(buf)
		if n > 0 {
			written, writeErr := dst.Write(buf[:n])
			total += int64(written)
			if writeErr != nil {
				return total, writeErr
			}
			if written != n {
				return total, io.ErrShortWrite
			}
		}
		if errors.Is(readErr, io.EOF) {
			return total, nil
		}
		if readErr != nil {
			return total, readErr
		}
	}
}

// ExtractZIP extracts a source ZIP into staging, computes SHA-256 checksums,
// and atomically installs it into originals/YYYY/MM/DD/id-<hex>/, retaining any
// differing prior copy under .gopro-yank/recovery/.
func ExtractZIP(ctx context.Context, zipPath string, a *Archive, item gopro.MediaItem) ([]FileRecord, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	segment := MediaSegment(item.ID)
	captured := item.CapturedAt
	if captured == "" {
		captured = item.CreatedAt
	}
	relativeDir := filepath.ToSlash(filepath.Join("originals", filepath.FromSlash(DatePath(captured)), segment))
	destination, err := SecureJoin(a.Root, relativeDir)
	if err != nil {
		return nil, "", err
	}

	staged := filepath.Join(a.StagingDir, "extract", segment)
	if err := os.RemoveAll(staged); err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(staged, 0o755); err != nil {
		return nil, "", err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(staged)
		}
	}()

	reader, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = reader.Close() }()

	bufPtr := hashBufferPool.Get().(*[]byte)
	buf := *bufPtr
	defer hashBufferPool.Put(bufPtr)

	records := []FileRecord{}
	used := map[string]bool{}
	for index, member := range reader.File {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		if member.FileInfo().IsDir() {
			continue
		}
		original := SafeFilename(member.Name)
		candidate := original
		suffix := index + 1
		if suffix < 2 {
			suffix = 2
		}
		for used[CollisionKey(candidate)] {
			extension := filepath.Ext(original)
			stem := strings.TrimSuffix(original, extension)
			candidate = fmt.Sprintf("%s--part-%d%s", stem, suffix, extension)
			suffix++
		}
		used[CollisionKey(candidate)] = true

		source, err := member.Open()
		if err != nil {
			return nil, "", err
		}
		target, err := os.OpenFile(filepath.Join(staged, candidate), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
		if err != nil {
			_ = source.Close()
			return nil, "", err
		}
		hash := sha256.New()
		size, copyErr := copyWithContext(ctx, io.MultiWriter(target, hash), source, buf)
		if syncErr := target.Sync(); copyErr == nil {
			copyErr = syncErr
		}
		if closeErr := target.Close(); copyErr == nil {
			copyErr = closeErr
		}
		if closeErr := source.Close(); copyErr == nil {
			copyErr = closeErr
		}
		if copyErr != nil {
			return nil, "", copyErr
		}
		if uint64(size) != member.UncompressedSize64 {
			return nil, "", fmt.Errorf("ZIP member size mismatch for %s", member.Name)
		}
		records = append(records, FileRecord{
			Path:      filepath.ToSlash(filepath.Join(filepath.FromSlash(relativeDir), candidate)),
			Size:      size,
			SHA256:    hex.EncodeToString(hash.Sum(nil)),
			ZIPCRC32:  fmt.Sprintf("%08x", member.CRC32),
			ZIPMember: member.Name,
		})
	}
	if len(records) == 0 {
		return nil, "", errors.New("source ZIP contains no files")
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return nil, "", err
	}

	recovered := ""
	if _, err := os.Stat(destination); err == nil {
		matches := true
		entries, readErr := os.ReadDir(destination)
		if readErr != nil || len(entries) != len(records) {
			matches = false
		}
		if matches {
			for _, record := range records {
				filePath, joinErr := SecureJoin(a.Root, record.Path)
				if joinErr != nil {
					matches = false
					break
				}
				digest, size, hashErr := SHA256FileContext(ctx, filePath)
				if errors.Is(hashErr, context.Canceled) || errors.Is(hashErr, context.DeadlineExceeded) {
					return nil, "", hashErr
				}
				if hashErr != nil || size != record.Size || digest != record.SHA256 {
					matches = false
					break
				}
			}
		}
		if matches {
			if err := os.RemoveAll(staged); err != nil {
				return nil, "", err
			}
			committed = true
		} else {
			recovered = filepath.ToSlash(filepath.Join(ControlName, "recovery", fmt.Sprintf("%s-%d", segment, time.Now().UnixNano())))
			recoveryPath, joinErr := SecureJoin(a.Root, recovered)
			if joinErr != nil {
				return nil, "", joinErr
			}
			if err := os.MkdirAll(filepath.Dir(recoveryPath), 0o755); err != nil {
				return nil, "", err
			}
			if err := os.Rename(destination, recoveryPath); err != nil {
				return nil, "", err
			}
			if err := os.Rename(staged, destination); err != nil {
				_ = os.Rename(recoveryPath, destination)
				return nil, "", err
			}
			committed = true
		}
	} else if errors.Is(err, os.ErrNotExist) {
		if err := os.Rename(staged, destination); err != nil {
			return nil, "", err
		}
		committed = true
	} else {
		return nil, "", err
	}
	return records, recovered, nil
}
