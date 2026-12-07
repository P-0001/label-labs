// HTTP endpoints for folder/label state.
package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"labellabs-backend/internal/folder"
	"labellabs-backend/internal/label"
)

const (
	maxJSONBody      int64 = 1 << 20
	maxBatchJSONBody int64 = 64 << 20
	progressThrottle       = 100 * time.Millisecond
)

type folderGeneration struct {
	store      *folder.Store
	generation uint64
	ctx        context.Context
	cancel     context.CancelFunc
	refs       int
	retiring   bool
	done       chan struct{}
}

type folderLease struct {
	gen   *folderGeneration
	state *FolderState
	once  sync.Once
}

func (l *folderLease) Store() *folder.Store     { return l.gen.store }
func (l *folderLease) Context() context.Context { return l.gen.ctx }
func (l *folderLease) retain() *folderLease {
	l.state.mu.Lock()
	defer l.state.mu.Unlock()
	if l.gen.retiring {
		return nil
	}
	l.gen.refs++
	return &folderLease{gen: l.gen, state: l.state}
}
func (l *folderLease) Release() {
	l.once.Do(func() {
		l.state.mu.Lock()
		l.gen.refs--
		if l.gen.retiring && l.gen.refs == 0 {
			close(l.gen.done)
		}
		l.state.mu.Unlock()
	})
}

// FolderState owns admission and transitions for the one open folder. The
// transition mutex serializes Open/Close while mu only protects admission.
type FolderState struct {
	cacheDir     string
	mu           sync.Mutex
	transition   sync.Mutex
	current      *folderGeneration
	nextGen      uint64
	journalDir   string
	onOpen       func()
	beforeRetire func()
}

// NewFolderState creates a FolderState; the optional first cacheDirs entry is the thumbnail cache root.
func NewFolderState(journalDir string, cacheDirs ...string) *FolderState {
	cacheDir := ""
	if len(cacheDirs) > 0 {
		cacheDir = cacheDirs[0]
	}
	return &FolderState{journalDir: journalDir, cacheDir: cacheDir}
}

func (fs *FolderState) journalPathFor(folderPath string) string {
	abs, _ := filepath.Abs(folderPath)
	sum := sha256.Sum256([]byte(abs))
	return filepath.Join(fs.journalDir, hex.EncodeToString(sum[:])[:16]+".jsonl")
}

func validateCandidate(folderPath string) (string, error) {
	abs, err := filepath.Abs(folderPath)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return "", errors.New("folder does not exist: " + folderPath)
	}
	if _, err := os.ReadDir(abs); err != nil {
		return "", err
	}
	return abs, nil
}

func sameFolder(a, b string) bool { return strings.EqualFold(filepath.Clean(a), filepath.Clean(b)) }

func (fs *FolderState) acquire() *folderLease {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if fs.current == nil || fs.current.retiring {
		return nil
	}
	fs.current.refs++
	return &folderLease{gen: fs.current, state: fs}
}

func (fs *FolderState) retireCurrent() error {
	fs.mu.Lock()
	g := fs.current
	if g == nil {
		fs.mu.Unlock()
		return nil
	}
	fs.current = nil
	g.retiring = true
	g.cancel()
	if g.refs == 0 {
		close(g.done)
	}
	done := g.done
	fs.mu.Unlock()
	if fs.beforeRetire != nil {
		fs.beforeRetire()
	}
	<-done
	if fs.beforeRetire != nil {
		fs.beforeRetire()
	}
	return g.store.Close()
}

func (fs *FolderState) retireCurrentUnclean() error {
	fs.mu.Lock()
	g := fs.current
	if g == nil {
		fs.mu.Unlock()
		return nil
	}
	fs.current = nil
	g.retiring = true
	g.cancel()
	if g.refs == 0 {
		close(g.done)
	}
	done := g.done
	fs.mu.Unlock()
	if fs.beforeRetire != nil {
		fs.beforeRetire()
	}
	<-done
	if fs.beforeRetire != nil {
		fs.beforeRetire()
	}
	return g.store.CloseUnclean()
}

// OpenLease validates the candidate before changing state and returns a lease
// held by the caller through the initial listing.
func (fs *FolderState) OpenLease(folderPath string) ([]folder.JournalEntry, *folderLease, error) {
	return fs.openLease(context.Background(), folderPath)
}

func (fs *FolderState) openLease(ctx context.Context, folderPath string) ([]folder.JournalEntry, *folderLease, error) {
	fs.transition.Lock()
	defer fs.transition.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	abs, err := validateCandidate(folderPath)
	if err != nil {
		return nil, nil, err
	}
	fs.mu.Lock()
	old := fs.current
	oldSame := old != nil && sameFolder(old.store.Dir, abs)
	fs.mu.Unlock()

	var store *folder.Store
	var recovered []folder.JournalEntry
	if !oldSame {
		store, recovered, err = folder.OpenStore(abs, fs.journalPathFor(abs), fs.cacheDir)
		if err != nil {
			return nil, nil, err
		}
	}
	if err := fs.retireCurrent(); err != nil {
		if store != nil {
			_ = store.Close()
		}
		return nil, nil, err
	}
	if store == nil {
		store, recovered, err = folder.OpenStore(abs, fs.journalPathFor(abs), fs.cacheDir)
		if err != nil {
			return nil, nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		_ = store.Close()
		return nil, nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	fs.mu.Lock()
	fs.nextGen++
	fs.current = &folderGeneration{store: store, generation: fs.nextGen, ctx: ctx, cancel: cancel, done: make(chan struct{})}
	fs.mu.Unlock()
	if fs.onOpen != nil {
		fs.onOpen()
	}
	return recovered, fs.acquire(), nil
}

// Open opens folderPath, replacing any currently open folder.
func (fs *FolderState) Open(folderPath string) ([]folder.JournalEntry, error) {
	recovered, lease, err := fs.OpenLease(folderPath)
	if lease != nil {
		lease.Release()
	}
	return recovered, err
}

// CloseCurrent closes the open folder and marks its journal clean.
func (fs *FolderState) CloseCurrent() error {
	fs.transition.Lock()
	defer fs.transition.Unlock()
	return fs.retireCurrent()
}

// CloseCurrentUnclean closes the open folder without marking its journal clean.
func (fs *FolderState) CloseCurrentUnclean() error {
	fs.transition.Lock()
	defer fs.transition.Unlock()
	return fs.retireCurrentUnclean()
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, err error) {
	if errors.Is(err, errServerStopping) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		status = http.StatusServiceUnavailable
	}
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		status = http.StatusRequestEntityTooLarge
	}
	writeJSON(w, status, map[string]string{"error": err.Error()})
}

func decodeBody(w http.ResponseWriter, r *http.Request, v any, limit int64) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return jsonErr("invalid JSON body")
		}
		return err
	}
	return nil
}

func (s *Server) requireFolder(w http.ResponseWriter) *folderLease {
	lease := s.folders.acquire()
	if lease == nil {
		writeErr(w, http.StatusBadRequest, errNoFolder)
		return nil
	}
	return lease
}

var errNoFolder = jsonErr("No folder opened")

type jsonErrType string

func (e jsonErrType) Error() string { return string(e) }
func jsonErr(msg string) error      { return jsonErrType(msg) }

type progressEmitter struct {
	server   *Server
	topic    string
	mu       sync.Mutex
	last     time.Time
	lastDone int
}

func (p *progressEmitter) emit(done, total int, current string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if done != 0 && done != total && !p.last.IsZero() && now.Sub(p.last) < progressThrottle {
		return
	}
	if done < p.lastDone {
		return
	}
	p.last, p.lastDone = now, done
	p.server.Broadcast(p.topic, map[string]any{"done": done, "total": total, "current": current})
}

func (s *Server) routesFolder() {
	s.mux.HandleFunc("/folder/open", s.handleFolderOpen)
	s.mux.HandleFunc("/folder/refresh", s.handleFolderRefresh)
	s.mux.HandleFunc("/folder/generate-empty-txt", s.handleGenerateEmptyTxt)
	s.mux.HandleFunc("/folder/delete-image", s.handleDeleteImage)
	s.mux.HandleFunc("/classes", s.handleClasses)
	s.mux.HandleFunc("/classes/reindex", s.handleClassesReindex)
	s.mux.HandleFunc("/classes/delete", s.handleClassesDelete)
	s.mux.HandleFunc("/labels", s.handleLabels)
	s.mux.HandleFunc("/labels/batch", s.handleLabelsBatch)
	s.mux.HandleFunc("/labels/all", s.handleLabelsClearAll)
}

func (s *Server) handleClassesDelete(w http.ResponseWriter, r *http.Request) {
	lease := s.requireFolder(w)
	if lease == nil {
		return
	}
	defer lease.Release()
	var body struct {
		ClassID int            `json:"classId"`
		Classes []folder.Class `json:"classes"`
	}
	if err := decodeBody(w, r, &body, maxJSONBody); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	result, err := s.DeleteClass(context.WithValue(r.Context(), folderLeaseContextKey{}, lease), body.ClassID, body.Classes)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, errInvalidClassID) {
			status = http.StatusBadRequest
		}
		writeErr(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleFolderOpen(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if err := decodeBody(w, r, &body, maxJSONBody); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	result, err := s.OpenFolder(r.Context(), body.Path)
	if err != nil {
		status := http.StatusInternalServerError
		var openErr *folderOpenError
		if errors.As(err, &openErr) {
			status = http.StatusBadRequest
		}
		writeErr(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func nonNilImages(images []folder.Image) []folder.Image {
	if images == nil {
		return []folder.Image{}
	}
	return images
}

func (s *Server) handleFolderRefresh(w http.ResponseWriter, r *http.Request) {
	lease := s.requireFolder(w)
	if lease == nil {
		return
	}
	defer lease.Release()
	result, err := s.RefreshFolder(context.WithValue(r.Context(), folderLeaseContextKey{}, lease))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleGenerateEmptyTxt(w http.ResponseWriter, r *http.Request) {
	lease := s.requireFolder(w)
	if lease == nil {
		return
	}
	defer lease.Release()
	created, err := s.GenerateEmptyLabels(context.WithValue(r.Context(), folderLeaseContextKey{}, lease))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"created": created})
}

func (s *Server) handleDeleteImage(w http.ResponseWriter, r *http.Request) {
	lease := s.requireFolder(w)
	if lease == nil {
		return
	}
	defer lease.Release()
	var body struct {
		ImageName string `json:"image_name"`
	}
	if err := decodeBody(w, r, &body, maxJSONBody); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.DeleteImage(context.WithValue(r.Context(), folderLeaseContextKey{}, lease), body.ImageName); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleClasses(w http.ResponseWriter, r *http.Request) {
	lease := s.requireFolder(w)
	if lease == nil {
		return
	}
	defer lease.Release()
	ctx := context.WithValue(r.Context(), folderLeaseContextKey{}, lease)
	switch r.Method {
	case http.MethodGet:
		result, err := s.LoadClasses(ctx)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	case http.MethodPost, http.MethodPut:
		var body struct {
			Classes         []folder.Class `json:"classes"`
			ExpectedClasses []folder.Class `json:"expectedClasses"`
		}
		if err := decodeBody(w, r, &body, maxJSONBody); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		if err := s.SaveClassesChecked(ctx, body.Classes, body.ExpectedClasses); err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, folder.ErrStaleClasses) {
				status = http.StatusConflict
			}
			writeErr(w, status, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleClassesReindex(w http.ResponseWriter, r *http.Request) {
	lease := s.requireFolder(w)
	if lease == nil {
		return
	}
	defer lease.Release()
	var body struct {
		ClassID int `json:"classId"`
	}
	if err := decodeBody(w, r, &body, maxJSONBody); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	result, err := s.ReindexClasses(context.WithValue(r.Context(), folderLeaseContextKey{}, lease), body.ClassID)
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, errInvalidClassID) {
			status = http.StatusBadRequest
		}
		writeErr(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleLabels(w http.ResponseWriter, r *http.Request) {
	lease := s.requireFolder(w)
	if lease == nil {
		return
	}
	defer lease.Release()
	ctx := context.WithValue(r.Context(), folderLeaseContextKey{}, lease)
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		result, err := s.ReadLabels(ctx, q.Get("imageName"), parseDim(q.Get("imgW")), parseDim(q.Get("imgH")))
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	case http.MethodPut:
		var body struct {
			ImageName string         `json:"imageName"`
			Labels    []*label.Label `json:"labels"`
			ImgW      float64        `json:"imgW"`
			ImgH      float64        `json:"imgH"`
		}
		if err := decodeBody(w, r, &body, maxJSONBody); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		lines, err := s.WriteLabels(ctx, body.ImageName, body.Labels, body.ImgW, body.ImgH)
		if err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "lines": lines})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleLabelsBatch(w http.ResponseWriter, r *http.Request) {
	lease := s.requireFolder(w)
	if lease == nil {
		return
	}
	defer lease.Release()
	if r.Method != http.MethodPut {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Mode  string `json:"mode"`
		Items []struct {
			ImageName   string         `json:"image_name"`
			ImageWidth  float64        `json:"image_width"`
			ImageHeight float64        `json:"image_height"`
			Labels      []*label.Label `json:"labels"`
		} `json:"items"`
	}
	if err := decodeBody(w, r, &body, maxBatchJSONBody); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	items := make([]BatchLabelItem, len(body.Items))
	for i, item := range body.Items {
		items[i] = BatchLabelItem(item)
	}
	result, err := s.SaveLabelsBatch(context.WithValue(r.Context(), folderLeaseContextKey{}, lease), body.Mode, items)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleLabelsClearAll(w http.ResponseWriter, r *http.Request) {
	lease := s.requireFolder(w)
	if lease == nil {
		return
	}
	defer lease.Release()
	if r.Method != http.MethodDelete {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	deleted, err := s.ClearLabels(context.WithValue(r.Context(), folderLeaseContextKey{}, lease))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": deleted})
}

func nonNilLabels(a []*label.Label) []*label.Label {
	if a == nil {
		return []*label.Label{}
	}
	return a
}
func parseDim(s string) float64 { f, _ := strconv.ParseFloat(s, 64); return f }
