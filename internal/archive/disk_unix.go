//go:build !windows

package archive

import (
	"math"
	"syscall"
)

// FreeDiskBytes reports available bytes on the filesystem containing path
// (or its nearest existing ancestor directory).
func FreeDiskBytes(path string) (int64, bool) {
	target, ok := nearestExistingDir(path)
	if !ok {
		return 0, false
	}
	var stat syscall.Statfs_t
	if err := syscall.Statfs(target, &stat); err != nil {
		return 0, false
	}
	if stat.Bsize <= 0 {
		return 0, false
	}
	bavail := uint64(stat.Bavail)
	bsize := uint64(stat.Bsize)
	if bavail > uint64(math.MaxInt64)/bsize {
		return math.MaxInt64, true
	}
	return int64(bavail * bsize), true
}
