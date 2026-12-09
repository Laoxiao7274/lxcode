//go:build !windows

package atomicfile

import "os"

func replaceFile(tmpName, path, dir string) error {
	if err := os.Rename(tmpName, path); err == nil {
		return nil
	}
	return renameViaBackup(tmpName, path, dir)
}
