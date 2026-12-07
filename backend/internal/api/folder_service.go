package api

// Typed folder services are the transport-neutral seam used by Wails.
import (
	"context"
	"path/filepath"
	"strconv"
	"sync/atomic"

	"labellabs-backend/internal/folder"
	"labellabs-backend/internal/label"
	"labellabs-backend/internal/logging"
	"labellabs-backend/internal/parallel"
)

// FolderOpenResult is returned by OpenFolder.
type FolderOpenResult struct {
	Folder    string                `json:"folder"`
	Images    []folder.Image        `json:"images"`
	Count     int                   `json:"count"`
	Recovered []folder.JournalEntry `json:"recovered"`
}

// FolderRefreshResult is returned by RefreshFolder.
type FolderRefreshResult struct {
	Folder string         `json:"folder"`
	Images []folder.Image `json:"images"`
	Count  int            `json:"count"`
}

// ClassesResult holds the folder's classes.
type ClassesResult struct {
	Classes []folder.Class `json:"classes"`
}

// LabelResult holds one image's labels.
type LabelResult struct {
	Labels []*label.Label `json:"labels"`
}

// BatchLabelItem is one image's labels in a batch save.
type BatchLabelItem struct {
	ImageName   string         `json:"image_name"`
	ImageWidth  float64        `json:"image_width"`
	ImageHeight float64        `json:"image_height"`
	Labels      []*label.Label `json:"labels"`
}

// BatchLabelResult summarizes a batch save.
type BatchLabelResult struct {
	OK          bool `json:"ok"`
	Saved       int  `json:"saved"`
	TotalLabels int  `json:"total_labels"`
}

type folderLeaseContextKey struct{}

func (s *Server) serviceFolder(ctx context.Context) (context.Context, *folderLease, func(), error) {
	ctx, finish, err := s.beginOperation(ctx)
	if err != nil {
		return ctx, nil, nil, err
	}
	lease, borrowed := ctx.Value(folderLeaseContextKey{}).(*folderLease)
	borrowed = borrowed && lease.state == s.folders
	if !borrowed {
		lease = s.folders.acquire()
	}
	if lease == nil {
		finish()
		return ctx, nil, nil, errNoFolder
	}
	ctx, cancel := mergeContext(ctx, lease.Context())
	release := func() {
		cancel()
		if !borrowed {
			lease.Release()
		}
		finish()
	}
	if err := s.operationContextError(ctx, lease); err != nil {
		release()
		return ctx, nil, nil, err
	}
	return ctx, lease, release, nil
}

type folderOpenError struct{ err error }

func (e *folderOpenError) Error() string { return e.err.Error() }
func (e *folderOpenError) Unwrap() error { return e.err }

var errInvalidClassID = jsonErr("invalid class id")

// OpenFolder opens path and lists its images.
func (s *Server) OpenFolder(ctx context.Context, path string) (FolderOpenResult, error) {
	ctx, finish, admissionErr := s.beginOperation(ctx)
	if admissionErr != nil {
		return FolderOpenResult{}, admissionErr
	}
	defer finish()
	if path == "" {
		return FolderOpenResult{}, &folderOpenError{jsonErr("path is required")}
	}
	// openLease retires the current folder before the listing runs, so reject an
	// unreadable directory first; otherwise the backend would stay on a folder
	// the renderer reports as failed to open.
	if err := folder.CheckReadable(path); err != nil {
		logging.Error("FOLDER", "open failed: "+err.Error())
		return FolderOpenResult{}, &folderOpenError{err}
	}
	recovered, lease, err := s.folders.openLease(ctx, path)
	if err != nil {
		logging.Error("FOLDER", "open failed: "+err.Error())
		return FolderOpenResult{}, &folderOpenError{err}
	}
	defer lease.Release()
	ctx, cancel := mergeContext(ctx, lease.Context())
	defer cancel()
	p := &progressEmitter{server: s, topic: "folder"}
	images, err := lease.Store().ListImagesWithProgress(func(d, t int, c string) { p.emit(d, t, c) })
	if err != nil {
		// Not a folderOpenError: the folder opened fine and the listing failed
		// under us, which is an internal fault rather than a bad request.
		logging.Error("FOLDER", "open failed: "+err.Error())
		return FolderOpenResult{}, err
	}
	logging.Info("FOLDER", "Opened folder")
	if ctx.Err() == nil {
		s.warmThumbs(lease.Store().Dir, images)
	}
	return FolderOpenResult{Folder: path, Images: nonNilImages(images), Count: len(images), Recovered: recovered}, nil
}

// RefreshFolder re-lists the open folder and drops its decoded-image cache. Thumbnails are kept and
// regenerated per source stamp.
func (s *Server) RefreshFolder(ctx context.Context) (FolderRefreshResult, error) {
	ctx, lease, release, admissionErr := s.serviceFolder(ctx)
	if admissionErr != nil {
		return FolderRefreshResult{}, admissionErr
	}
	defer release()
	st := lease.Store()
	p := &progressEmitter{server: s, topic: "folder"}
	images, err := st.ListImagesWithProgress(func(d, t int, c string) { p.emit(d, t, c) })
	if err != nil {
		return FolderRefreshResult{}, err
	}
	s.imageLRU.Flush()
	if ctx.Err() == nil {
		s.warmThumbs(st.Dir, images)
	}
	return FolderRefreshResult{Folder: st.Dir, Images: nonNilImages(images), Count: len(images)}, nil
}

// LoadClasses reads the folder's classes.
func (s *Server) LoadClasses(ctx context.Context) (ClassesResult, error) {
	_, l, release, admissionErr := s.serviceFolder(ctx)
	if admissionErr != nil {
		return ClassesResult{}, admissionErr
	}
	defer release()
	c, e := l.Store().LoadClasses()
	return ClassesResult{Classes: c}, e
}

// SaveClasses writes the folder's classes.
func (s *Server) SaveClasses(ctx context.Context, classes []folder.Class) error {
	return s.saveClasses(ctx, classes, nil)
}

// SaveClassesChecked writes classes only if the stored classes still equal expected.
func (s *Server) SaveClassesChecked(ctx context.Context, classes, expected []folder.Class) error {
	return s.saveClasses(ctx, classes, expected)
}
func (s *Server) saveClasses(ctx context.Context, classes, expected []folder.Class) error {
	_, l, release, admissionErr := s.serviceFolder(ctx)
	if admissionErr != nil {
		return admissionErr
	}
	defer release()
	if expected != nil {
		return l.Store().SaveClassesIfCurrent(classes, expected)
	}
	return l.Store().SaveClasses(classes)
}

// DeleteClass removes a class and rewrites affected label files.
func (s *Server) DeleteClass(ctx context.Context, id int, classes []folder.Class) (map[string]int, error) {
	_, l, release, admissionErr := s.serviceFolder(ctx)
	if admissionErr != nil {
		return nil, admissionErr
	}
	defer release()
	if id < 0 {
		return nil, errInvalidClassID
	}
	p := &progressEmitter{server: s, topic: "folder"}
	c, r, t, err := l.Store().DeleteClass(id, classes, func(d, tt int, n string) { p.emit(d, tt, n) })
	return map[string]int{"files": c, "removed": r, "total": t}, err
}

// ReadLabels reads one image's labels scaled to w by h.
func (s *Server) ReadLabels(ctx context.Context, name string, w, h float64) (LabelResult, error) {
	_, l, release, admissionErr := s.serviceFolder(ctx)
	if admissionErr != nil {
		return LabelResult{}, admissionErr
	}
	defer release()
	a, e := l.Store().ReadLabels(name, w, h)
	return LabelResult{Labels: nonNilLabels(a)}, e
}

// WriteLabels writes one image's labels and returns the count written.
func (s *Server) WriteLabels(ctx context.Context, name string, a []*label.Label, w, h float64) (int, error) {
	_, l, release, admissionErr := s.serviceFolder(ctx)
	if admissionErr != nil {
		return 0, admissionErr
	}
	defer release()
	return l.Store().WriteLabels(name, a, w, h)
}

// SaveLabelsBatch writes labels for many images in parallel.
func (s *Server) SaveLabelsBatch(ctx context.Context, mode string, items []BatchLabelItem) (BatchLabelResult, error) {
	ctx, l, release, admissionErr := s.serviceFolder(ctx)
	if admissionErr != nil {
		return BatchLabelResult{}, admissionErr
	}
	defer release()
	st := l.Store()
	var n atomic.Int64
	var done atomic.Int64
	p := &progressEmitter{server: s, topic: "save.batch"}
	p.emit(0, len(items), "")
	err := parallel.Each(len(items), func(i int) error {
		if err := s.operationContextError(ctx, l); err != nil {
			return err
		}
		it := items[i]
		a := it.Labels
		if mode == "all-force" {
			if old, e := st.ReadLabels(it.ImageName, it.ImageWidth, it.ImageHeight); e == nil {
				a = append(append([]*label.Label{}, old...), a...)
			}
		}
		if _, e := st.WriteLabels(it.ImageName, a, it.ImageWidth, it.ImageHeight); e != nil {
			return e
		}
		n.Add(int64(len(it.Labels)))
		p.emit(int(done.Add(1)), len(items), it.ImageName)
		return nil
	})
	if err != nil {
		return BatchLabelResult{}, err
	}
	labels := int(n.Load())
	logging.Info("LABELS", "Batch saved "+strconv.Itoa(len(items))+" images, "+strconv.Itoa(labels)+" total labels")
	return BatchLabelResult{OK: true, Saved: len(items), TotalLabels: labels}, nil
}

// ClearLabels removes all label files in the open folder.
func (s *Server) ClearLabels(ctx context.Context) (int, error) {
	_, l, release, admissionErr := s.serviceFolder(ctx)
	if admissionErr != nil {
		return 0, admissionErr
	}
	defer release()
	return l.Store().ClearAllLabels()
}

// GenerateEmptyLabels creates empty label files for unlabeled images.
func (s *Server) GenerateEmptyLabels(ctx context.Context) (int, error) {
	_, l, release, admissionErr := s.serviceFolder(ctx)
	if admissionErr != nil {
		return 0, admissionErr
	}
	defer release()
	return l.Store().GenerateEmptyTxt()
}

// DeleteImage deletes an image and its cached data.
func (s *Server) DeleteImage(ctx context.Context, name string) error {
	_, l, release, admissionErr := s.serviceFolder(ctx)
	if admissionErr != nil {
		return admissionErr
	}
	defer release()
	e := l.Store().DeleteImage(name)
	if e == nil {
		s.imageLRU.Evict(filepath.Join(l.Store().Dir, name))
		s.thumbs.Forget(l.Store().Dir, name)
	}
	return e
}

// ReindexClasses drops labels of class id and shifts higher class ids down.
func (s *Server) ReindexClasses(ctx context.Context, id int) (map[string]int, error) {
	_, l, release, admissionErr := s.serviceFolder(ctx)
	if admissionErr != nil {
		return nil, admissionErr
	}
	defer release()
	if id < 0 {
		return nil, errInvalidClassID
	}
	p := &progressEmitter{server: s, topic: "folder"}
	c, r, t, e := l.Store().ReindexClass(id, func(d, tt int, n string) { p.emit(d, tt, n) })
	return map[string]int{"files": c, "removed": r, "total": t}, e
}
