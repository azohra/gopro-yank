//go:build !windows

package web

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/azohra/gopro-yank/internal/archive"
)

func listVolumes() []VolumeInfo {
	volumes := make([]VolumeInfo, 0, 8)
	seen := map[string]bool{}
	add := func(name, path string) {
		clean := filepath.Clean(path)
		if clean == "" || seen[clean] {
			return
		}
		info, err := os.Stat(clean)
		if err != nil || !info.IsDir() {
			return
		}
		seen[clean] = true
		free, ok := archive.FreeDiskBytes(clean)
		volumes = append(volumes, VolumeInfo{
			Name:      name,
			Path:      clean,
			FreeBytes: free,
			FreeKnown: ok,
		})
	}

	home, _ := os.UserHomeDir()
	if home != "" {
		add("Home", home)
	}

	if runtime.GOOS == "darwin" {
		if home != "" {
			add("Pictures", filepath.Join(home, "Pictures"))
		}
		appendMountEntries("/Volumes", add)
		return volumes
	}

	user := strings.TrimSpace(os.Getenv("USER"))
	if user == "" && home != "" {
		user = filepath.Base(home)
	}
	appendMountEntries("/mnt", add)
	if user != "" {
		appendMountEntries(filepath.Join("/media", user), add)
		appendMountEntries(filepath.Join("/run/media", user), add)
	}
	add("Root", "/")
	return volumes
}

func appendMountEntries(base string, add func(name, path string)) {
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		names = append(names, name)
	}
	sort.Slice(names, func(i, j int) bool {
		return strings.ToLower(names[i]) < strings.ToLower(names[j])
	})
	for _, name := range names {
		add(name, filepath.Join(base, name))
	}
}
