package web

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/azohra/gopro-yank/internal/archive"
)

// VolumeInfo describes a quick-jump folder or mounted drive.
type VolumeInfo struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	FreeBytes int64  `json:"free_bytes"`
	FreeKnown bool   `json:"free_known"`
}

// DirEntry describes one child directory returned by the read-only folder browser.
type DirEntry struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	HasArchive bool   `json:"has_archive"`
}

// FSListing is the JSON response for GET /api/fs.
type FSListing struct {
	Path      string       `json:"path"`
	Parent    string       `json:"parent"`
	Volumes   []VolumeInfo `json:"volumes"`
	Dirs      []DirEntry   `json:"dirs"`
	FreeBytes int64        `json:"free_bytes"`
	FreeKnown bool         `json:"free_known"`
}

func normalizeArchivePath(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", errors.New("archive folder cannot be empty")
	}
	if value == "~" || strings.HasPrefix(value, "~/") || strings.HasPrefix(value, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if value == "~" {
			value = home
		} else {
			tail := strings.TrimPrefix(strings.TrimPrefix(value, "~/"), `~\`)
			value = filepath.Join(home, tail)
		}
	}
	return filepath.Abs(value)
}

func validateDirName(name string) error {
	if name == "" {
		return errors.New("folder name cannot be empty")
	}
	if strings.TrimSpace(name) != name {
		return errors.New("folder name cannot have leading or trailing spaces")
	}
	if name == "." || name == ".." {
		return errors.New("folder name cannot be '.' or '..'")
	}
	if strings.ContainsAny(name, `/\`) {
		return errors.New("folder name cannot contain path separators")
	}
	for _, r := range name {
		if r == 0 || unicode.IsControl(r) {
			return errors.New("folder name contains invalid control characters")
		}
	}
	return nil
}

func dirHasArchive(dir string) bool {
	manifest := filepath.Join(dir, archive.ControlName, "manifest.json")
	info, err := os.Stat(manifest)
	return err == nil && !info.IsDir()
}

func nearestExistingDirectory(target string) (string, error) {
	cur := filepath.Clean(target)
	for {
		info, err := os.Stat(cur)
		if err == nil {
			if info.IsDir() {
				return cur, nil
			}
			parent := filepath.Dir(cur)
			if parent == cur {
				return "", fmt.Errorf("not a directory: %s", target)
			}
			cur = parent
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		cur = parent
	}
}

func listFS(requested string) (FSListing, error) {
	var target string
	var err error
	if strings.TrimSpace(requested) == "" {
		target, err = os.UserHomeDir()
		if err != nil || target == "" {
			target = string(filepath.Separator)
		}
	} else {
		target, err = normalizeArchivePath(requested)
		if err != nil {
			return FSListing{}, err
		}
	}

	resolved, err := nearestExistingDirectory(target)
	if err != nil {
		return FSListing{}, err
	}

	entries, err := os.ReadDir(resolved)
	if err != nil {
		return FSListing{}, err
	}

	dirs := make([]DirEntry, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		childPath := filepath.Join(resolved, name)
		isDir := entry.IsDir()
		if !isDir && entry.Type()&os.ModeSymlink != 0 {
			if info, statErr := os.Stat(childPath); statErr == nil && info.IsDir() {
				isDir = true
			}
		}
		if !isDir {
			continue
		}
		dirs = append(dirs, DirEntry{
			Name:       name,
			Path:       childPath,
			HasArchive: dirHasArchive(childPath),
		})
	}

	sort.Slice(dirs, func(i, j int) bool {
		li := strings.ToLower(dirs[i].Name)
		lj := strings.ToLower(dirs[j].Name)
		if li != lj {
			return li < lj
		}
		return dirs[i].Name < dirs[j].Name
	})

	parent := filepath.Dir(resolved)
	if parent == resolved {
		parent = ""
	}
	freeBytes, freeKnown := archive.FreeDiskBytes(resolved)

	return FSListing{
		Path:      resolved,
		Parent:    parent,
		Volumes:   listVolumes(),
		Dirs:      dirs,
		FreeBytes: freeBytes,
		FreeKnown: freeKnown,
	}, nil
}

func mkdirFS(parent, name string) (string, error) {
	if err := validateDirName(name); err != nil {
		return "", err
	}
	parentAbs, err := normalizeArchivePath(parent)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(parentAbs)
	if err != nil {
		return "", fmt.Errorf("parent folder does not exist: %w", err)
	}
	if !info.IsDir() {
		return "", errors.New("parent path is not a folder")
	}

	target := filepath.Join(parentAbs, name)
	if filepath.Dir(target) != filepath.Clean(parentAbs) {
		return "", errors.New("invalid folder name")
	}
	if err := os.Mkdir(target, 0o755); err != nil {
		return "", err
	}
	return target, nil
}
