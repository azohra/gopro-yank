//go:build windows

package web

import (
	"fmt"
	"os"
	"path/filepath"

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
		add("Pictures", filepath.Join(home, "Pictures"))
	}

	for letter := 'A'; letter <= 'Z'; letter++ {
		drive := fmt.Sprintf("%c:\\", letter)
		add(drive, drive)
	}
	return volumes
}
