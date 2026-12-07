package folder

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"labellabs-backend/internal/label"
	"labellabs-backend/internal/logging"
)

// JournalEntry is one line of the crash journal. fsync on every append is ~0.1-1ms on
// SSD, cheap enough to do on every edit, which is what makes this a real
// durability guarantee rather than a gesture.
type JournalEntry struct {
	Ts     int64          `json:"ts"`
	Img    string         `json:"img"`
	W      float64        `json:"w"`
	H      float64        `json:"h"`
	Labels []*label.Label `json:"labels"`
}

// Journal is an append-only, fsynced log of label writes used for crash recovery.
type Journal struct {
	path     string
	f        *os.File
	mu       sync.Mutex
	closed   bool
	closeErr error
}

func cleanMarkerPath(journalPath string) string { return journalPath + ".clean" }

// OpenJournal opens (creating if needed) the journal for append, having
// already answered whether recovery is needed — see NeedsRecovery.
func OpenJournal(journalPath string) (*Journal, error) {
	// journalPath is always derived from filepath.Abs(folderPath).
	if err := os.MkdirAll(filepath.Dir(journalPath), dirPerm); err != nil {
		return nil, err
	}
	if err := os.Remove(cleanMarkerPath(journalPath)); err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	f, err := os.OpenFile(journalPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, filePerm)
	if err != nil {
		return nil, err
	}
	return &Journal{path: journalPath, f: f}, nil
}

// NeedsRecovery reports whether journalPath is non-empty and has no clean
// marker beside it — i.e. the previous run crashed mid-session.
func NeedsRecovery(journalPath string) bool {
	info, err := os.Stat(journalPath)
	if err != nil || info.Size() == 0 {
		return false
	}
	_, cerr := os.Stat(cleanMarkerPath(journalPath))
	return cerr != nil
}

// ReplayJournal reads every line, tolerating a torn trailing line from a
// crash mid-append, and returns the last entry written per image (last
// write wins).
func ReplayJournal(journalPath string) ([]JournalEntry, error) {
	f, err := os.Open(journalPath)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	byImage := map[string]JournalEntry{}
	order := []string{}
	var consumed int64
	reader := bufio.NewReader(f)
	for {
		line, readErr := reader.ReadBytes('\n')
		lineLen := int64(len(line))
		if len(line) == 0 && errors.Is(readErr, io.EOF) {
			break
		}
		terminated := len(line) > 0 && line[len(line)-1] == '\n'
		line = []byte(strings.TrimRight(string(line), "\r\n"))
		if len(line) == 0 {
			if readErr != nil && !errors.Is(readErr, io.EOF) {
				return entriesFor(byImage, order), readErr
			}
			if errors.Is(readErr, io.EOF) {
				break
			}
			consumed += lineLen
			continue
		}
		var e JournalEntry
		if err := json.Unmarshal(line, &e); err != nil {
			if errors.Is(readErr, io.EOF) && !terminated {
				if err := os.Truncate(journalPath, consumed); err != nil {
					return entriesFor(byImage, order), err
				}
				if err := syncFile(journalPath); err != nil {
					return entriesFor(byImage, order), err
				}
				break // only an unterminated final record may be torn
			}
			return entriesFor(byImage, order), fmt.Errorf("malformed journal record: %w", err)
		}
		consumed += lineLen
		if _, ok := byImage[e.Img]; !ok {
			order = append(order, e.Img)
		}
		byImage[e.Img] = e
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return entriesFor(byImage, order), readErr
		}
	}
	return entriesFor(byImage, order), nil
}

func entriesFor(byImage map[string]JournalEntry, order []string) []JournalEntry {
	out := make([]JournalEntry, 0, len(order))
	for _, img := range order {
		out = append(out, byImage[img])
	}
	return out
}

// Append writes e as one fsynced line.
func (j *Journal) Append(e JournalEntry) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return os.ErrClosed
	}
	e.Ts = time.Now().UnixMilli()
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	n, err := j.f.Write(b)
	if err != nil {
		logging.Error("STORE", "journal append failed: "+err.Error())
		return err
	}
	if n != len(b) {
		err := io.ErrShortWrite
		logging.Error("STORE", "journal append failed: "+err.Error())
		return err
	}
	if err := j.f.Sync(); err != nil {
		logging.Error("STORE", "journal sync failed: "+err.Error())
		return err
	}
	return nil
}

// MarkClean truncates the journal and writes the clean marker — the pair a
// graceful shutdown leaves behind so the next open skips recovery.
//
// Truncates via the path, not j.f.Truncate(): on Windows, a handle opened
// with O_APPEND carries FILE_APPEND_DATA but not the FILE_WRITE_DATA bit
// SetEndOfFile needs, so Truncate() on that handle fails with "Access is
// denied". A fresh os.Truncate() opens its own handle with full rights;
// subsequent appends on j.f still land at the new EOF since Windows'
// O_APPEND is emulated by seeking to end before every write.
func (j *Journal) MarkClean() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return os.ErrClosed
	}
	if err := j.f.Sync(); err != nil {
		return err
	}
	if err := os.Truncate(j.path, 0); err != nil {
		return err
	}
	if err := syncFile(j.path); err != nil {
		return err
	}
	return atomicWriteFile(cleanMarkerPath(j.path), []byte("clean"), filePerm)
}

// Close closes the journal file; repeat calls return the first result.
func (j *Journal) Close() error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed {
		return j.closeErr
	}
	j.closeErr = j.f.Close()
	j.closed = true
	return j.closeErr
}
