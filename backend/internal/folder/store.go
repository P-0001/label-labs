package folder

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"

	"labellabs-backend/internal/label"
)

// Store owns one open folder for the lifetime of the process and guards it
// with a single sync.RWMutex. ponytail: writes are synchronous; a
// write-behind flusher would be an optimization, not a correctness fix.
type Store struct {
	cacheRoot     string
	Dir           string
	mu            sync.RWMutex
	journal       *Journal
	closed        bool
	closeErr      error
	failedWrite   bool
	snapshot      []string
	snapshotIndex map[string]int
}

// ErrStaleClasses reports that classes.json changed since the caller read it.
var ErrStaleClasses = errors.New("stale classes")

// ValidateImageName is the path-traversal guard for every image-name
// argument: reject any name containing "..", "/", "\", ":" or NUL. Colons are
// rejected because NTFS treats them as alternate-data-stream separators, which
// would let a label path alias a different stream on Windows. The media
// handlers add a second, independent containment check.
func ValidateImageName(name string) error {
	if name == "" || strings.Contains(name, "..") || strings.ContainsAny(name, "/\\:\x00") {
		return errors.New("invalid image name")
	}
	return nil
}

// OpenStore opens folderPath for exclusive use by this process, replaying
// and returning any crash journal left by an unclean previous shutdown. The
// caller decides what to do with the recovered entries; they must never be
// applied automatically, since the folder may have changed in another tool.
func OpenStore(folderPath, journalPath, cacheRoot string) (*Store, []JournalEntry, error) {
	abs, err := filepath.Abs(folderPath)
	if err != nil {
		return nil, nil, err
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return nil, nil, fmt.Errorf("folder does not exist: %s", folderPath)
	}
	if backup := pendingReindexBackup(abs); backup != "" {
		return nil, nil, fmt.Errorf("folder has pending class recovery backup: %s", backup)
	}

	var recovered []JournalEntry
	var replayErr error
	if NeedsRecovery(journalPath) {
		recovered, replayErr = ReplayJournal(journalPath)
		if replayErr != nil {
			return nil, recovered, replayErr
		}
	}
	j, err := OpenJournal(journalPath)
	if err != nil {
		return nil, recovered, err
	}
	store := &Store{Dir: abs, cacheRoot: cacheRoot, journal: j}
	return store, recovered, replayErr
}

// Close performs the clean-shutdown flush: mark the journal clean so the
// next open doesn't think this run crashed.
func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return s.closeErr
	}
	var closeErr error
	if !s.failedWrite {
		if err := syncMaterializedFiles(s.Dir); err != nil {
			closeErr = err
		} else if err := s.journal.MarkClean(); err != nil {
			closeErr = err
		}
	}
	s.closed = true
	s.closeErr = errors.Join(closeErr, s.journal.Close())
	return s.closeErr
}

// CloseUnclean closes the journal while deliberately leaving it recoverable.
// It is used when forced shutdown cannot drain in-flight work safely.
func (s *Store) CloseUnclean() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return s.closeErr
	}
	s.closed = true
	s.closeErr = s.journal.Close()
	return s.closeErr
}

func (s *Store) ensureOpenLocked() error {
	if s.closed {
		return os.ErrClosed
	}
	return nil
}

func (s *Store) resolve(name string) (string, error) {
	if err := ValidateImageName(name); err != nil {
		return "", err
	}
	abs := filepath.Join(s.Dir, name)
	// Second, independent check: the joined path must still resolve inside
	// s.Dir. Two checks because this is reachable with attacker-influenced
	// filenames (renderer -> API -> here).
	rel, err := filepath.Rel(s.Dir, abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", errors.New("invalid image name")
	}
	return abs, nil
}

// ListImages scans the folder and refreshes the prefetch snapshot.
func (s *Store) ListImages() ([]Image, error) {
	return s.ListImagesWithProgress(nil)
}

// ListImagesWithProgress is ListImages reporting scan progress to onProgress.
func (s *Store) ListImagesWithProgress(onProgress func(done, total int, current string)) ([]Image, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureOpenLocked(); err != nil {
		return nil, err
	}
	images, err := listImages(s.Dir, onProgress, s.cacheRoot)
	if err != nil {
		return nil, err
	}
	s.snapshot = make([]string, len(images))
	s.snapshotIndex = make(map[string]int, len(images))
	for i, image := range images {
		s.snapshot[i] = image.Name
		s.snapshotIndex[image.Name] = i
	}
	return images, nil
}

// GenerateEmptyTxt creates an empty .txt for every image that has none.
func (s *Store) GenerateEmptyTxt() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureOpenLocked(); err != nil {
		return 0, err
	}
	created, err := GenerateEmptyTxt(s.Dir)
	if err != nil {
		s.failedWrite = true
	}
	return created, err
}

// LoadClasses reads classes.json.
func (s *Store) LoadClasses() ([]Class, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.ensureOpenLocked(); err != nil {
		return nil, err
	}
	return loadClasses(s.Dir)
}

// SaveClasses writes classes.json unconditionally.
func (s *Store) SaveClasses(classes []Class) error {
	return s.saveClasses(classes, nil)
}

// SaveClassesIfCurrent writes classes.json only if it still equals expected,
// else returns ErrStaleClasses.
func (s *Store) SaveClassesIfCurrent(classes, expected []Class) error {
	return s.saveClasses(classes, expected)
}

func (s *Store) saveClasses(classes, expected []Class) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureOpenLocked(); err != nil {
		return err
	}
	if expected != nil {
		current, err := loadClasses(s.Dir)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(current, expected) {
			return ErrStaleClasses
		}
	}
	err := SaveClasses(s.Dir, classes)
	if err != nil {
		s.failedWrite = true
	}
	return err
}

// WithRead runs fn while the Store read lock is held, keeping an export or
// other snapshot operation from crossing an application write.
func (s *Store) WithRead(fn func(dir string) error) error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.ensureOpenLocked(); err != nil {
		return err
	}
	if fn == nil {
		return errors.New("read operation is required")
	}
	return fn(s.Dir)
}

// PrefetchNames returns a copy of the names around index from the last
// successful scan. It never rescans the folder.
func (s *Store) PrefetchNames(index, behind, ahead int) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := s.ensureOpenLocked(); err != nil {
		return nil, err
	}
	if index < 0 || index >= len(s.snapshot) {
		return nil, errors.New("image index out of range")
	}
	if behind < 0 {
		behind = 0
	}
	if ahead < 0 {
		ahead = 0
	}
	start, end := index-behind, index+ahead+1
	if start < 0 {
		start = 0
	}
	if end > len(s.snapshot) {
		end = len(s.snapshot)
	}
	return append([]string(nil), s.snapshot[start:end]...), nil
}

// ReadLabels reads imageName's labels.
func (s *Store) ReadLabels(imageName string, imgW, imgH float64) ([]*label.Label, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureOpenLocked(); err != nil {
		return nil, err
	}
	if _, err := s.resolve(imageName); err != nil {
		return nil, err
	}
	return ReadLabels(s.Dir, imageName, imgW, imgH)
}

// WriteLabels journals and then writes imageName's labels.
func (s *Store) WriteLabels(imageName string, labels []*label.Label, imgW, imgH float64) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureOpenLocked(); err != nil {
		return 0, err
	}
	if _, err := s.resolve(imageName); err != nil {
		return 0, err
	}
	if err := s.journal.Append(JournalEntry{Img: imageName, W: imgW, H: imgH, Labels: labels}); err != nil {
		s.failedWrite = true
		return 0, err
	}
	lines, err := WriteLabels(s.Dir, imageName, labels, imgW, imgH)
	if err != nil {
		s.failedWrite = true
	}
	return lines, err
}

// DeleteImage removes the image with its .txt and .ll_meta files.
func (s *Store) DeleteImage(imageName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureOpenLocked(); err != nil {
		return err
	}
	abs, err := s.resolve(imageName)
	if err != nil {
		return err
	}
	if _, err := os.Stat(abs); err != nil {
		return errors.New("image not found")
	}
	if err := os.Remove(abs); err != nil {
		s.failedWrite = true
		return err
	}
	if err := removeIfPresent(TxtPathFor(abs)); err != nil {
		s.failedWrite = true
		return err
	}
	if err := DeleteLabelMeta(s.Dir, imageName); err != nil {
		s.failedWrite = true
		return err
	}
	if idx, ok := s.snapshotIndex[imageName]; ok {
		s.snapshot = append(s.snapshot[:idx], s.snapshot[idx+1:]...)
		delete(s.snapshotIndex, imageName)
		for i := idx; i < len(s.snapshot); i++ {
			s.snapshotIndex[s.snapshot[i]] = i
		}
	}
	return nil
}

// ClearAllLabels deletes every .txt label file and the .ll_meta directory.
func (s *Store) ClearAllLabels() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureOpenLocked(); err != nil {
		return 0, err
	}
	deleted, err := ClearAllLabels(s.Dir)
	if err != nil {
		s.failedWrite = true
	}
	return deleted, err
}

// ReindexClass drops classID from every label file and shifts higher ids down.
func (s *Store) ReindexClass(classID int, onProgress func(done, total int, current string)) (changed, removed, total int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureOpenLocked(); err != nil {
		return 0, 0, 0, err
	}
	changed, removed, total, err = ReindexClassInFolder(s.Dir, classID, onProgress)
	if err != nil {
		s.failedWrite = true
	}
	return changed, removed, total, err
}

// DeleteClass reindexes labels and saves classes (which must equal the current
// list minus classID) as one rollback-able operation.
func (s *Store) DeleteClass(classID int, classes []Class, onProgress func(done, total int, current string)) (changed, removed, total int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureOpenLocked(); err != nil {
		return 0, 0, 0, err
	}
	current, err := loadClasses(s.Dir)
	if err != nil {
		return 0, 0, 0, err
	}
	if classID < 0 || classID >= len(current) || len(classes) != len(current)-1 {
		return 0, 0, 0, errors.New("invalid class deletion")
	}
	if !sameClassesAfterDelete(current, classID, classes) {
		return 0, 0, 0, ErrStaleClasses
	}
	oldClasses, readErr := os.ReadFile(classesFile(s.Dir))
	oldExists := readErr == nil
	if readErr != nil && !os.IsNotExist(readErr) {
		return 0, 0, 0, readErr
	}
	changed, removed, total, err = reindexClassInFolder(s.Dir, classID, onProgress, commitReindexStage, func() error {
		if e := SaveClasses(s.Dir, classes); e != nil {
			var restoreErr error
			if oldExists {
				restoreErr = atomicWriteFile(classesFile(s.Dir), oldClasses, filePerm)
			} else {
				restoreErr = removeIfPresent(classesFile(s.Dir))
			}
			return errors.Join(e, restoreErr)
		}
		return nil
	})
	if err != nil {
		s.failedWrite = true
	}
	return changed, removed, total, err
}

func removeIfPresent(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func sameClassesAfterDelete(current []Class, id int, next []Class) bool {
	want := append([]Class(nil), current[:id]...)
	want = append(want, current[id+1:]...)
	return reflect.DeepEqual(want, next)
}
