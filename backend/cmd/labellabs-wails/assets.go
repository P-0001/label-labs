package main

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"strings"

	"labellabs-backend/internal/api"
)

var mediaPrefixes = [...]string{"/img/", "/thumb/"}

type loadMediaFunc func(context.Context, string) (api.ImageResult, error)

func newAssetHandler(frontendFS fs.FS, loadMedia loadMediaFunc) http.Handler {
	frontend := http.FileServer(http.FS(frontendFS))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}

		if mediaPath, ok := validMediaPath(r.URL.Path); ok {
			serveMedia(w, r, mediaPath, loadMedia)
			return
		}
		if isMediaPath(r.URL.Path) {
			http.NotFound(w, r)
			return
		}

		switch {
		case r.URL.Path == "/favicon.ico":
			w.WriteHeader(http.StatusNoContent)
		case r.URL.Path == "/":
			frontend.ServeHTTP(w, r)
		default:
			serveFile(frontendFS, frontend, w, r)
		}
	})
}

func isMediaPath(path string) bool {
	for _, prefix := range mediaPrefixes {
		if strings.HasPrefix(path, prefix) {
			return true
		}
	}
	return false
}

func validMediaPath(path string) (string, bool) {
	for _, prefix := range mediaPrefixes {
		if !strings.HasPrefix(path, prefix) {
			continue
		}
		name := strings.TrimPrefix(path, prefix)
		if name == "" || strings.Contains(name, "..") || strings.ContainsAny(name, "/\\:\x00") {
			return "", false
		}
		return prefix + name, true
	}
	return "", false
}

func serveMedia(w http.ResponseWriter, r *http.Request, path string, loadMedia loadMediaFunc) {
	if loadMedia == nil {
		http.NotFound(w, r)
		return
	}
	result, err := loadMedia(r.Context(), path)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			http.Error(w, "media request canceled", http.StatusServiceUnavailable)
		} else {
			http.NotFound(w, r)
		}
		return
	}
	defer result.Close()

	name := path[strings.LastIndexByte(path, '/')+1:]
	w.Header().Set("Content-Type", result.MIME)
	w.Header().Set("Cache-Control", result.CacheControl)
	http.ServeContent(w, r, name, result.ModTime, result.Reader())
}

func serveFile(fileSystem fs.FS, handler http.Handler, w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/")
	info, err := fs.Stat(fileSystem, name)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	handler.ServeHTTP(w, r)
}
