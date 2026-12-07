//go:build windows

package main

import (
	"errors"
	"time"

	"golang.org/x/sys/windows"
)

// Antivirus and indexers briefly open the destination without
// FILE_SHARE_DELETE, which makes the rename-over fail with ACCESS_DENIED or
// SHARING_VIOLATION. Retry a few times before giving up.
func replaceFile(source, destination string) error {
	sourcePtr, err := windows.UTF16PtrFromString(source)
	if err != nil {
		return err
	}
	destinationPtr, err := windows.UTF16PtrFromString(destination)
	if err != nil {
		return err
	}
	for attempt := 0; ; attempt++ {
		err = windows.MoveFileEx(
			sourcePtr,
			destinationPtr,
			windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH,
		)
		if err == nil || attempt == 5 ||
			!(errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)) {
			return err
		}
		time.Sleep(time.Duration(attempt+1) * 40 * time.Millisecond)
	}
}
