//go:build windows

package archive

import (
	"math"
	"syscall"
	"unsafe"
)

var getDiskFreeSpaceEx = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDiskFreeSpaceExW")

// FreeDiskBytes reports available bytes on the filesystem containing path
// (or its nearest existing ancestor directory).
func FreeDiskBytes(path string) (int64, bool) {
	target, ok := nearestExistingDir(path)
	if !ok {
		return 0, false
	}
	pointer, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return 0, false
	}
	var available uint64
	result, _, _ := getDiskFreeSpaceEx.Call(
		uintptr(unsafe.Pointer(pointer)),
		uintptr(unsafe.Pointer(&available)),
		0,
		0,
	)
	if result == 0 {
		return 0, false
	}
	if available > uint64(math.MaxInt64) {
		return math.MaxInt64, true
	}
	return int64(available), true
}
