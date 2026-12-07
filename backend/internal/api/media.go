// Image and thumbnail serving.
package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"labellabs-backend/internal/cache"
	"labellabs-backend/internal/folder"
	"labellabs-backend/internal/logging"
)

// prefetchWindow mirrors §3.3: current, previous 1, next 5.
const (
	prefetchBehind     = 1
	prefetchAhead      = 5
	mediaPathLinkLimit = 64
)

// maxThumbBatch bounds one /thumbs response. 200 x ~7 KB of base64 is about
// 1.4 MB — enough for a couple of list chunks, small enough that a client
// asking for a whole 10k folder at once cannot balloon the response.
const maxThumbBatch = 200

func (s *Server) routesMedia() {
	s.mux.HandleFunc("GET /img/{name}", s.handleImg)
	s.mux.HandleFunc("GET /thumb/{name}", s.handleThumb)
	s.mux.HandleFunc("POST /thumbs", s.handleThumbBatch)
	s.mux.HandleFunc("POST /prefetch", s.handlePrefetch)
}

// safeJoin applies the same two independent checks as resolveImagePath, for
// callers that get a name from a JSON body rather than the URL path.
func safeJoin(dir, name string) (string, bool) {
	abs, err := resolveImagePath(dir, name)
	return abs, err == nil
}

// warmThumbs kicks off background generation for a freshly listed folder, so
// the list scrolls against warm files instead of generating on demand.
func (s *Server) warmThumbs(dir string, images []folder.Image) {
	jobs := make([]cache.ThumbJob, 0, len(images))
	for _, im := range images {
		if abs, ok := safeJoin(dir, im.Name); ok {
			jobs = append(jobs, cache.ThumbJob{Name: im.Name, Path: abs})
		}
	}
	s.thumbs.Warm(dir, jobs, func(generated, total int, took time.Duration) {
		logging.Info("MEDIA", fmt.Sprintf("thumbnails warmed: %d generated of %d in %s",
			generated, total, took.Round(time.Millisecond)))
	})
}

// handleThumbBatch returns a chunk of thumbnails inline as data: URIs. Names
// that cannot be read are simply absent from the response — a broken image
// must not fail the whole chunk.
func (s *Server) handleThumbBatch(w http.ResponseWriter, r *http.Request) {
	lease := s.requireFolder(w)
	if lease == nil {
		return
	}
	defer lease.Release()
	var body struct {
		Names []string `json:"names"`
	}
	if err := decodeBody(w, r, &body, maxJSONBody); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	out, err := s.Thumbnails(context.WithValue(r.Context(), folderLeaseContextKey{}, lease), body.Names)
	if err != nil {
		writeMediaError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"thumbs": out})
}

// resolveImagePath applies the mandatory path-traversal guard (the same
// name rule as everywhere else in the app) PLUS a second, independent check
// that the joined path still resolves inside the open folder — this handler
// is reachable with an attacker-influenced filename.
func resolveImagePath(dir, name string) (string, error) {
	if folder.ValidateImageName(name) != nil || strings.ContainsAny(name, ":\x00") || !folder.IsImage(name) {
		return "", os.ErrPermission
	}
	root, err := canonicalMediaPath(dir, 0)
	if err != nil {
		return "", err
	}
	joined, err := canonicalMediaPath(filepath.Join(root, name), 0)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(root, joined)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", os.ErrPermission
	}
	info, err := os.Stat(joined)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || !folder.IsImage(joined) {
		return "", os.ErrPermission
	}
	return joined, nil
}

func canonicalMediaPath(path string, links int) (string, error) {
	if links > mediaPathLinkLimit {
		return "", os.ErrPermission
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	parent := filepath.Dir(abs)
	if parent == abs {
		return abs, nil
	}
	parent, err = canonicalMediaPath(parent, links)
	if err != nil {
		return "", err
	}
	abs = filepath.Join(parent, filepath.Base(abs))
	info, err := os.Lstat(abs)
	if err != nil {
		return "", err
	}
	target, linkErr := os.Readlink(abs)
	if linkErr == nil {
		if !filepath.IsAbs(target) {
			target = filepath.Join(parent, target)
		}
		return canonicalMediaPath(target, links+1)
	}
	if info.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return "", linkErr
	}
	return abs, nil
}

func (s *Server) handleImg(w http.ResponseWriter, r *http.Request) {
	result, err := s.Image(r.Context(), r.PathValue("name"))
	if err != nil {
		writeMediaError(w, r, err)
		return
	}
	serveImageResult(w, r, r.PathValue("name"), result)
}

func (s *Server) handleThumb(w http.ResponseWriter, r *http.Request) {
	result, err := s.Thumbnail(r.Context(), r.PathValue("name"))
	if err != nil {
		logging.Warn("MEDIA", "thumbnail generation failed for "+r.PathValue("name")+": "+err.Error())
		writeMediaError(w, r, err)
		return
	}
	serveImageResult(w, r, r.PathValue("name"), result)
}

func serveImageResult(w http.ResponseWriter, r *http.Request, name string, result ImageResult) {
	defer result.Close()
	w.Header().Set("Content-Type", result.MIME)
	w.Header().Set("Cache-Control", result.CacheControl)
	http.ServeContent(w, r, name, result.ModTime, result.Reader())
}

func (s *Server) handlePrefetch(w http.ResponseWriter, r *http.Request) {
	lease := s.requireFolder(w)
	if lease == nil {
		return
	}
	defer lease.Release()
	var body struct {
		Index int `json:"index"`
	}
	if err := decodeBody(w, r, &body, maxJSONBody); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.Prefetch(context.WithValue(context.WithoutCancel(r.Context()), folderLeaseContextKey{}, lease), body.Index); err != nil {
		if errors.Is(err, errNoFolder) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			writeMediaError(w, r, err)
		} else {
			writeErr(w, http.StatusInternalServerError, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func writeMediaError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errNoFolder):
		writeErr(w, http.StatusBadRequest, err)
	case errors.Is(err, errServerStopping), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		http.Error(w, "media request canceled", http.StatusServiceUnavailable)
	case errors.Is(err, os.ErrPermission):
		http.Error(w, "forbidden", http.StatusForbidden)
	default:
		http.NotFound(w, r)
	}
}
