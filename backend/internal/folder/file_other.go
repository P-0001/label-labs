//go:build !windows

package folder

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func replaceFile(src, dst string) error {
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	// POSIX rename is atomic but not durable: the new directory entry can
	// still be lost on power loss until the parent directory itself is
	// fsynced. Windows gets this from MOVEFILE_WRITE_THROUGH; on Linux it has
	// to be a second explicit sync. The crash journal depends on it.
	return syncDir(filepath.Dir(dst))
}

// syncDir fsyncs a directory so a rename into it survives power loss. Some
// filesystems reject fsync on a directory handle; that is a property of the
// filesystem rather than a failure of the write, so it is not reported as one.
func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	syncErr := d.Sync()
	closeErr := d.Close()
	if syncErr != nil && !errors.Is(syncErr, syscall.EINVAL) && !errors.Is(syncErr, syscall.ENOTSUP) {
		return syncErr
	}
	return closeErr
}

func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	syncErr := f.Sync()
	closeErr := f.Close()
	if syncErr != nil {
		return syncErr
	}
	return closeErr
}
