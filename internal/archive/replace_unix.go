//go:build !windows

package archive

import "os"

func replaceFile(oldPath, newPath string) error { return os.Rename(oldPath, newPath) }
