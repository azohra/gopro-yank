package web

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/azohra/gopro-yank/internal/archive"
)

// VolumeInfo describes a quick-jump folder or mounted drive.
type VolumeInfo struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Path      string `json:"path"`
	FreeBytes int64  `json:"free_bytes"`
	FreeKnown bool   `json:"free_known"`
}

// DirEntry describes one child directory returned by the read-only folder browser.
type DirEntry struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Path       string `json:"path"`
	HasArchive bool   `json:"has_archive"`
}

// FSListing is the JSON response for GET /api/fs.
type FSListing struct {
	ID        string       `json:"id"`
	Path      string       `json:"path"`
	ParentID  string       `json:"parent_id"`
	Parent    string       `json:"parent"`
	Volumes   []VolumeInfo `json:"volumes"`
	Dirs      []DirEntry   `json:"dirs"`
	FreeBytes int64        `json:"free_bytes"`
	FreeKnown bool         `json:"free_known"`
}

// fsRegistry maps opaque server-issued directory IDs to server-discovered paths
// so raw HTTP input never reaches filesystem operations.
type fsRegistry struct {
	mu       sync.Mutex
	nextID   int
	idToPath map[string]string
	pathToID map[string]string
}

func newFSRegistry() *fsRegistry {
	return &fsRegistry{
		idToPath: map[string]string{},
		pathToID: map[string]string{},
	}
}

func (r *fsRegistry) register(p string) string {
	clean := filepath.Clean(p)
	r.mu.Lock()
	defer r.mu.Unlock()
	if id, ok := r.pathToID[clean]; ok {
		return id
	}
	r.nextID++
	id := "dir-" + strconv.Itoa(r.nextID)
	r.idToPath[id] = clean
	r.pathToID[clean] = id
	return id
}

func (r *fsRegistry) registerChain(p string) string {
	clean := filepath.Clean(p)
	top := r.register(clean)
	cur := clean
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		r.register(parent)
		cur = parent
	}
	return top
}

func (r *fsRegistry) resolve(id string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.idToPath[id]
	return p, ok
}

func (r *fsRegistry) seed(archiveRoot string) {
	if resolved, err := nearestExistingDirectory(archiveRoot); err == nil {
		r.registerChain(resolved)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		r.registerChain(home)
	}
	for _, vol := range listVolumes() {
		r.registerChain(vol.Path)
	}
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
	if name == "." || name == ".." || strings.Contains(name, "..") {
		return errors.New("folder name cannot contain '..'")
	}
	if strings.ContainsAny(name, `/\`) || filepath.Base(name) != name {
		return errors.New("folder name cannot contain path separators")
	}
	for _, r := range name {
		if r == 0 || unicode.IsControl(r) {
			return errors.New("folder name contains invalid control characters")
		}
	}
	return nil
}

func dirHasArchiveInRoot(root *os.Root, childName string) bool {
	info, err := root.Stat(childName + "/" + archive.ControlName + "/manifest.json")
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

func listRegisteredFS(reg *fsRegistry, id, defaultRoot string) (FSListing, error) {
	var resolved string
	if strings.TrimSpace(id) == "" {
		start := defaultRoot
		if strings.TrimSpace(start) == "" {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				start = home
			} else {
				start = string(filepath.Separator)
			}
		}
		var err error
		resolved, err = nearestExistingDirectory(start)
		if err != nil {
			return FSListing{}, err
		}
		reg.registerChain(resolved)
	} else {
		var ok bool
		resolved, ok = reg.resolve(id)
		if !ok {
			return FSListing{}, errors.New("unknown folder")
		}
		var err error
		resolved, err = nearestExistingDirectory(resolved)
		if err != nil {
			return FSListing{}, err
		}
		reg.registerChain(resolved)
	}

	entries, err := os.ReadDir(resolved)
	if err != nil {
		return FSListing{}, err
	}

	root, rootErr := os.OpenRoot(resolved)
	if rootErr == nil {
		defer func() { _ = root.Close() }()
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
		hasArchive := false
		if root != nil {
			hasArchive = dirHasArchiveInRoot(root, name)
		}
		dirs = append(dirs, DirEntry{
			ID:         reg.register(childPath),
			Name:       name,
			Path:       childPath,
			HasArchive: hasArchive,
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
	parentID := ""
	if parent == resolved {
		parent = ""
	} else {
		parentID = reg.registerChain(parent)
	}

	volumes := listVolumes()
	for i := range volumes {
		volumes[i].ID = reg.registerChain(volumes[i].Path)
	}

	freeBytes, freeKnown := archive.FreeDiskBytes(resolved)

	return FSListing{
		ID:        reg.register(resolved),
		Path:      resolved,
		ParentID:  parentID,
		Parent:    parent,
		Volumes:   volumes,
		Dirs:      dirs,
		FreeBytes: freeBytes,
		FreeKnown: freeKnown,
	}, nil
}

func mkdirRegisteredFS(reg *fsRegistry, parentID, name string) (string, string, error) {
	if err := validateDirName(name); err != nil {
		return "", "", err
	}
	parentAbs, ok := reg.resolve(parentID)
	if !ok {
		return "", "", errors.New("parent folder does not exist")
	}

	root, err := os.OpenRoot(parentAbs)
	if err != nil {
		return "", "", fmt.Errorf("open parent folder: %w", err)
	}
	defer func() { _ = root.Close() }()

	if err := root.Mkdir(name, 0o755); err != nil {
		return "", "", err
	}

	entries, err := os.ReadDir(parentAbs)
	if err != nil {
		return "", "", err
	}
	for _, entry := range entries {
		if entry.Name() == name && entry.IsDir() {
			created := filepath.Join(parentAbs, entry.Name())
			return reg.register(created), created, nil
		}
	}
	return "", "", errors.New("created folder not found")
}
