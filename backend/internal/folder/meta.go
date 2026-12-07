package folder

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"labellabs-backend/internal/label"
	"labellabs-backend/internal/logging"
	"labellabs-backend/internal/parallel"
)

const (
	metaDir     = ".ll_meta"
	metaVersion = 3
)

type metaFile struct {
	V      int               `json:"v"`
	Labels []label.MetaEntry `json:"labels"`
}

func metaPathFor(folderPath, imageName string) string {
	stem := strings.TrimSuffix(imageName, filepath.Ext(imageName))
	return filepath.Join(folderPath, metaDir, stem+".json")
}

// readLabelMetaFile returns the per-label extras for imageName. No file means
// every label was hand-drawn; a malformed file is an error so AI badges are
// never dropped silently.
func readLabelMetaFile(folderPath, imageName string) ([]label.MetaEntry, error) {
	b, err := os.ReadFile(metaPathFor(folderPath, imageName))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return parseMetaFile(b)
}

func parseMetaFile(b []byte) ([]label.MetaEntry, error) {
	var mf metaFile
	if err := json.Unmarshal(b, &mf); err != nil {
		return nil, err
	}
	return mf.Labels, nil
}

func labelMetaBytes(labels []*label.Label, imgW, imgH float64) ([]byte, error) {
	entries := label.BuildLabelMetaEntries(labels, imgW, imgH)
	if len(entries) == 0 {
		return nil, nil
	}
	var buf strings.Builder
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(metaFile{V: metaVersion, Labels: entries}); err != nil {
		return nil, err
	}
	return []byte(strings.TrimSuffix(buf.String(), "\n")), nil
}

// DeleteLabelMeta removes the metadata file for imageName, if any.
func DeleteLabelMeta(folderPath, imageName string) error {
	return removeIfPresent(metaPathFor(folderPath, imageName))
}

// ReindexClassInFolder drops classID from every .txt in the folder, shifts the
// ids above it down by one, and rewrites the matching .ll_meta entries. Every
// change is staged first and rolled back if any commit fails.
func ReindexClassInFolder(folderPath string, classID int, onProgress func(done, total int, current string)) (changed, removed, total int, err error) {
	return reindexClassInFolder(folderPath, classID, onProgress, commitReindexStage, nil)
}

func reindexClassInFolder(folderPath string, classID int, onProgress func(done, total int, current string), commit func(reindexStage) error, finalize func() error) (changed, removed, total int, err error) {
	logging.Warn("FOLDER", "Reindexing classes after deleting class")
	entries, err := os.ReadDir(folderPath)
	if err != nil {
		return 0, 0, 0, err
	}
	names := uniqueStemImageNames(entries)
	total = len(names)

	// Each image's .txt and .ll_meta are rewritten independently, so this runs
	// across the pool. Progress is an atomic tick rather than the loop index —
	// completions arrive out of order, but "done" still only ever climbs.
	var changedN, removedN, doneN atomic.Int64
	var progressMu sync.Mutex
	staged := make([]reindexStage, len(names))
	err = parallel.Each(len(names), func(i int) error {
		var e error
		staged[i], e = stageReindexEntry(folderPath, names[i], classID)
		return e
	})
	if err != nil {
		return 0, 0, total, err
	}
	backup, err := createReindexBackup(staged)
	if err != nil {
		return 0, 0, total, err
	}
	tick := func(i int) {
		if onProgress != nil {
			progressMu.Lock()
			onProgress(int(doneN.Add(1)), total, names[i])
			progressMu.Unlock()
		}
	}
	attempted := make([]bool, len(staged))
	var attemptedMu sync.Mutex
	var commitErr error
	err = parallel.Each(len(staged), func(i int) error {
		if !staged[i].changed {
			tick(i)
			return nil
		}
		attemptedMu.Lock()
		attempted[i] = true
		attemptedMu.Unlock()
		if e := commit(staged[i]); e != nil {
			attemptedMu.Lock()
			commitErr = errors.Join(commitErr, e)
			attemptedMu.Unlock()
			return e
		}
		changedN.Add(1)
		removedN.Add(int64(staged[i].dropped))
		tick(i)
		return nil
	})
	if err == nil && finalize != nil {
		err = finalize()
	}
	if err != nil {
		if commitErr != nil {
			err = commitErr
		}
		var rollbackErr error
		for i := range staged {
			if attempted[i] {
				rollbackErr = errors.Join(rollbackErr, rollbackReindexStage(staged[i]))
			}
		}
		if rollbackErr != nil {
			// Keep the backup: it is the only copy of what the rollback failed to restore.
			err = errors.Join(err, fmt.Errorf("reindex rollback failed; recovery backup: %s: %w", backup, rollbackErr))
			return int(changedN.Load()), int(removedN.Load()), total, err
		}
	}
	_ = os.RemoveAll(backup)
	return int(changedN.Load()), int(removedN.Load()), total, err
}

type reindexBackup struct {
	Folder string              `json:"folder"`
	Files  []reindexBackupFile `json:"files"`
}

type reindexBackupFile struct {
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
	Bytes  []byte `json:"bytes,omitempty"`
}

func createReindexBackup(staged []reindexStage) (string, error) {
	b := reindexBackup{Files: make([]reindexBackupFile, 0, len(staged)*2)}
	if len(staged) > 0 {
		b.Folder = filepath.Dir(staged[0].txt)
	}
	for _, s := range staged {
		if !s.changed {
			continue
		}
		for _, f := range []struct {
			path   string
			exists bool
			data   []byte
		}{
			{s.txt, s.txtExists, s.oldTxt}, {s.meta, s.metaExists, s.oldMeta},
		} {
			rel, err := filepath.Rel(b.Folder, f.path)
			if err != nil {
				return "", err
			}
			b.Files = append(b.Files, reindexBackupFile{Path: rel, Exists: f.exists, Bytes: f.data})
		}
	}
	if b.Folder != "" {
		classesPath := classesFile(b.Folder)
		classesBytes, classesExists, err := readOptional(classesPath)
		if err != nil {
			return "", err
		}
		if classesExists {
			b.Files = append(b.Files, reindexBackupFile{
				Path: filepath.Base(classesPath), Exists: true, Bytes: classesBytes,
			})
		}
	}
	d := filepath.Join(b.Folder, ".ll_recovery")
	if err := os.MkdirAll(d, 0700); err != nil {
		return "", err
	}
	d, err := os.MkdirTemp(d, "class-delete-")
	if err != nil {
		return "", err
	}
	path := filepath.Join(d, "backup.json")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		_ = os.RemoveAll(d)
		return "", err
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	writeErr := enc.Encode(b)
	closeErr := f.Close()
	if writeErr != nil || closeErr != nil {
		_ = os.RemoveAll(d)
		return "", errors.Join(writeErr, closeErr)
	}
	return d, nil
}

func pendingReindexBackup(folderPath string) string {
	entries, err := os.ReadDir(filepath.Join(folderPath, ".ll_recovery"))
	if err != nil {
		return ""
	}
	for _, entry := range entries {
		if entry.IsDir() && strings.HasPrefix(entry.Name(), "class-delete-") {
			return filepath.Join(folderPath, ".ll_recovery", entry.Name())
		}
	}
	return ""
}

type reindexStage struct {
	txt, meta             string
	oldTxt, oldMeta       []byte
	txtExists, metaExists bool
	newTxt, newMeta       []byte
	removeMeta, changed   bool
	dropped               int
}

func stageReindexEntry(folderPath, name string, classID int) (reindexStage, error) {
	s := reindexStage{txt: TxtPathFor(filepath.Join(folderPath, name)), meta: metaPathFor(folderPath, name)}
	var err error
	s.oldTxt, s.txtExists, err = readOptional(s.txt)
	if err != nil || !s.txtExists {
		return s, err
	}
	r := label.ReindexTxtContent(string(s.oldTxt), classID)
	if r.Content == string(s.oldTxt) {
		s.oldTxt = nil // nothing changed: don't pin the file's bytes in staged for the whole operation
		return s, nil
	}
	s.oldMeta, s.metaExists, err = readOptional(s.meta)
	if err != nil {
		return s, err
	}
	var entries []label.MetaEntry
	if s.metaExists {
		if entries, err = parseMetaFile(s.oldMeta); err != nil {
			return s, err
		}
	}
	s.newTxt, s.dropped = []byte(r.Content), r.Dropped
	idx := make(map[int]int, len(r.Map))
	for _, p := range r.Map {
		idx[p[0]] = p[1]
	}
	next := label.ReindexMetaEntries(entries, classID, idx)
	if len(next) == 0 {
		s.removeMeta = s.metaExists
	} else if s.newMeta, err = json.Marshal(metaFile{V: metaVersion, Labels: next}); err != nil {
		return s, err
	}
	s.changed = true
	return s, nil
}

func readOptional(path string) ([]byte, bool, error) {
	b, err := os.ReadFile(path)
	if err == nil {
		return b, true, nil
	}
	if os.IsNotExist(err) {
		return nil, false, nil
	}
	return nil, false, err
}

func commitReindexStage(s reindexStage) error {
	if err := atomicWriteFile(s.txt, s.newTxt, filePerm); err != nil {
		return err
	}
	if s.removeMeta {
		return removeIfPresent(s.meta)
	}
	if s.newMeta != nil {
		return atomicWriteFile(s.meta, s.newMeta, filePerm)
	}
	return nil
}

func rollbackReindexStage(s reindexStage) error {
	var err error
	if s.txtExists {
		err = atomicWriteFile(s.txt, s.oldTxt, filePerm)
	}
	if s.metaExists {
		err = errors.Join(err, atomicWriteFile(s.meta, s.oldMeta, filePerm))
	} else {
		err = errors.Join(err, removeIfPresent(s.meta))
	}
	return err
}
