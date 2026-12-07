package folder

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// atomicWriteFile keeps the previous destination intact until the replacement
// has been fully written and synced. The temp file lives beside the target so
// replacement stays on one filesystem.
func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return err
	}
	tmpName, err := writeTempFile(path, data, perm)
	if err != nil {
		return err
	}
	defer os.Remove(tmpName)
	if err := replaceFile(tmpName, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}

func writeTempFile(path string, data []byte, perm os.FileMode) (string, error) {
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return "", err
	}
	tmpName := tmp.Name()
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return "", err
	}
	n, err := tmp.Write(data)
	if err == nil && n != len(data) {
		err = io.ErrShortWrite
	}
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		os.Remove(tmpName)
		return "", err
	}
	if closeErr != nil {
		os.Remove(tmpName)
		return "", closeErr
	}
	return tmpName, nil
}

func syncMaterializedFiles(folderPath string) error {
	entries, err := os.ReadDir(folderPath)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := syncMaterializedEntry(folderPath, entry); err != nil {
			return err
		}
	}
	return nil
}

func syncMaterializedEntry(folderPath string, entry os.DirEntry) error {
	if entry.IsDir() {
		if entry.Name() != metaDir {
			return nil
		}
		metaEntries, err := os.ReadDir(filepath.Join(folderPath, entry.Name()))
		if err != nil {
			return err
		}
		for _, metaEntry := range metaEntries {
			if !metaEntry.IsDir() {
				if err := syncFile(filepath.Join(folderPath, entry.Name(), metaEntry.Name())); err != nil {
					return err
				}
			}
		}
		return nil
	}
	name := entry.Name()
	if name == classesName || strings.EqualFold(filepath.Ext(name), txtExt) {
		return syncFile(filepath.Join(folderPath, name))
	}
	return nil
}
