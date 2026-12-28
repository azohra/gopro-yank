package archive

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxSafeFilenameBytes = 200

var reservedWindowsNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

// DefaultRoot returns the platform default local archive folder.
func DefaultRoot() string {
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return filepath.Join(home, "Pictures", "GoPro")
	}
	cwd, _ := os.Getwd()
	return filepath.Join(cwd, "GoPro-Archive")
}

// AtomicWrite writes payload to path via a temp file in the same directory and durable replacement.
func AtomicWrite(path string, payload []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	temporary := file.Name()
	if err := file.Chmod(mode); err != nil {
		_ = file.Close()
		_ = os.Remove(temporary)
		return err
	}
	if _, err = file.Write(payload); err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(temporary)
		return err
	}
	if err = replaceFile(temporary, path); err != nil {
		_ = os.Remove(temporary)
		return err
	}
	return nil
}

// resolveExistingSymlinks resolves symlinks on the nearest existing ancestor of absPath
// and rejoins any non-existent trailing path components.
func resolveExistingSymlinks(absPath string) (string, error) {
	cur := absPath
	var tail []string
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return resolved, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return absPath, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func nearestExistingDir(target string) (string, bool) {
	abs, err := filepath.Abs(target)
	if err != nil {
		return "", false
	}
	cur := abs
	for {
		if _, err := os.Stat(cur); err == nil {
			return cur, true
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", false
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false
		}
		cur = parent
	}
}

// SecureJoin joins relative beneath root, rejecting absolute paths, drive-relative paths,
// backslashes, NUL bytes, "." or ".." escapes, and symlinks pointing outside root.
func SecureJoin(root, relative string) (string, error) {
	if relative == "" || relative == "." ||
		strings.ContainsRune(relative, 0) ||
		strings.ContainsRune(relative, '\\') ||
		strings.HasPrefix(relative, "/") ||
		filepath.IsAbs(relative) {
		return "", fmt.Errorf("archive path escapes its root: %s", relative)
	}
	firstComponent := strings.SplitN(relative, "/", 2)[0]
	if strings.ContainsRune(firstComponent, ':') || filepath.VolumeName(relative) != "" {
		return "", fmt.Errorf("archive path escapes its root: %s", relative)
	}

	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	resolvedRoot, err := resolveExistingSymlinks(absRoot)
	if err != nil {
		return "", err
	}

	candidate := filepath.Join(resolvedRoot, filepath.FromSlash(relative))
	rel, err := filepath.Rel(resolvedRoot, candidate)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("archive path escapes its root: %s", relative)
	}

	probe := candidate
	for probe != resolvedRoot {
		if _, statErr := os.Lstat(probe); statErr == nil {
			resolvedProbe, resolveErr := filepath.EvalSymlinks(probe)
			if resolveErr != nil {
				return "", fmt.Errorf("archive path escapes its root through a symlink: %s", relative)
			}
			resolvedRel, relErr := filepath.Rel(resolvedRoot, resolvedProbe)
			if relErr != nil || resolvedRel == "." || resolvedRel == ".." || strings.HasPrefix(resolvedRel, ".."+string(filepath.Separator)) {
				return "", fmt.Errorf("archive path escapes its root through a symlink: %s", relative)
			}
			break
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return "", statErr
		}
		parent := filepath.Dir(probe)
		if parent == probe || len(parent) < len(resolvedRoot) {
			break
		}
		probe = parent
	}

	return filepath.Join(absRoot, filepath.FromSlash(relative)), nil
}

func isASCIIDigit(b byte) bool { return b >= '0' && b <= '9' }

// DatePath validates a leading YYYY-MM-DD prefix and returns YYYY/MM/DD, or "_unsorted".
func DatePath(value string) string {
	if len(value) < 10 || value[4] != '-' || value[7] != '-' {
		return "_unsorted"
	}
	for _, idx := range []int{0, 1, 2, 3, 5, 6, 8, 9} {
		if !isASCIIDigit(value[idx]) {
			return "_unsorted"
		}
	}
	month := int(value[5]-'0')*10 + int(value[6]-'0')
	day := int(value[8]-'0')*10 + int(value[9]-'0')
	if month < 1 || month > 12 || day < 1 || day > 31 {
		return "_unsorted"
	}
	return value[:4] + "/" + value[5:7] + "/" + value[8:10]
}

// MediaSegment returns the deterministic directory segment for a media ID.
func MediaSegment(id string) string {
	return "id-" + hex.EncodeToString([]byte(id))
}

// SafeFilename converts an arbitrary ZIP member path into a portable, length-bounded filename.
func SafeFilename(value string) string {
	normalized := strings.ReplaceAll(value, "\\", "/")
	base := path.Base(normalized)
	if base == "." || base == "/" {
		base = ""
	}
	base = strings.TrimRight(base, ". ")
	var builder strings.Builder
	for _, char := range base {
		if unicode.IsLetter(char) || unicode.IsDigit(char) || strings.ContainsRune("-_.", char) {
			builder.WriteRune(char)
		} else {
			builder.WriteByte('_')
		}
	}
	result := strings.TrimRight(strings.TrimLeft(builder.String(), "."), ". ")
	if result == "" {
		return "unknown"
	}

	if len(result) > maxSafeFilenameBytes {
		ext := filepath.Ext(result)
		if len(ext) >= maxSafeFilenameBytes-1 {
			ext = ""
		}
		stem := strings.TrimSuffix(result, ext)
		limit := maxSafeFilenameBytes - len(ext)
		stem = truncateUTF8Bytes(stem, limit)
		stem = strings.TrimRight(stem, ". ")
		if stem == "" {
			stem = "file"
		}
		result = stem + ext
	}

	stem := strings.ToUpper(strings.SplitN(result, ".", 2)[0])
	if reservedWindowsNames[stem] {
		result = "_" + result
	}
	return result
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	cut := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		cut = i
	}
	if cut == 0 && maxBytes > 0 {
		_, size := utf8.DecodeRuneInString(s)
		if size <= maxBytes {
			return s[:size]
		}
		return ""
	}
	return s[:cut]
}

// CollisionKey normalizes a filename for case- and trailing-dot-insensitive collision detection.
func CollisionKey(value string) string {
	return strings.ToLower(strings.TrimRight(value, " ."))
}

// HumanBytes formats a byte count into a human-readable string.
func HumanBytes(value int64) string {
	if value <= 0 {
		return "0 B"
	}
	if value < 1024 {
		return fmt.Sprintf("%d B", value)
	}
	size := float64(value) / 1024
	units := []string{"KB", "MB", "GB", "TB", "PB"}
	for _, unit := range units {
		if size < 1024 || unit == "PB" {
			return fmt.Sprintf("%.1f %s", size, unit)
		}
		size /= 1024
	}
	return fmt.Sprintf("%.1f PB", size)
}
