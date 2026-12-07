// Package api is the HTTP surface of the Go backend: auth, /health, SSE, and
// (in later phases) the folder/label/export/ai routes. Binds
// 127.0.0.1:0 only — never 0.0.0.0 — to avoid the Windows Firewall prompt and
// to keep the label API off the LAN.
package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"sync/atomic"

	"labellabs-backend/internal/cache"
	"labellabs-backend/internal/gpu"
	"labellabs-backend/internal/infer"
	"labellabs-backend/internal/logging"
)

const defaultPrefetchConcurrency = 8

// Version is the backend version, overridable at build time.
var Version = "dev"

// Server is the folder, media, AI and export service behind both HTTP and Wails.
type Server struct {
	token            string
	version          string
	sse              *sseHub
	mux              *http.ServeMux
	shutdown         chan struct{}
	shutdownOnce     sync.Once
	closeOnce        sync.Once
	stopping         atomic.Bool
	operationMu      sync.Mutex
	operationWG      sync.WaitGroup
	installMu        sync.Mutex
	installing       atomic.Bool
	installCancel    context.CancelFunc
	serverCtx        context.Context
	serverCancel     context.CancelFunc
	folders          *FolderState
	imageLRU         *cache.ImageLRU
	thumbs           *cache.ThumbCache
	ai               *infer.Manager
	addons           *gpu.Addons
	prefetchCancel   context.CancelFunc
	prefetchMu       sync.Mutex
	prefetchWG       sync.WaitGroup
	prefetchSem      chan struct{}
	prefetchStopping bool
	eventMu          sync.RWMutex
	eventSink        func(string, map[string]any)
}

// New builds the server. journalDir is where the crash journal for whatever
// folder gets opened is written (§3.4); cacheDir is the root for thumbnails
// (§3.2) — both empty in tests that pass their own temp dirs.
func New(token, journalDir, cacheDir string) *Server {
	addons := gpu.NewAddons(cacheDir) // <userData>/runtime holds the selected-tier file
	serverCtx, serverCancel := context.WithCancel(context.Background())
	s := &Server{
		token:        token,
		version:      Version,
		sse:          newSSEHub(),
		mux:          http.NewServeMux(),
		shutdown:     make(chan struct{}),
		folders:      NewFolderState(journalDir, filepath.Join(cacheDir, "cache")),
		imageLRU:     cache.NewImageLRU(cache.DefaultMaxSlots, cache.DefaultMaxBytes, cache.DefaultMaxFileSize),
		thumbs:       cache.NewThumbCache(filepath.Join(cacheDir, "cache")),
		ai:           infer.NewManager(cacheDir, addons),
		addons:       addons,
		serverCtx:    serverCtx,
		serverCancel: serverCancel,
		prefetchSem:  make(chan struct{}, defaultPrefetchConcurrency),
	}
	// Drop what the old downloaded CUDA/DirectML add-ons left on disk.
	if err := addons.CleanupLegacy(); err != nil {
		logging.Warn("AI", "legacy add-on cleanup: "+err.Error())
	}
	s.ai.Emit = func(p gpu.Progress) { s.Broadcast("ai.install", progressPayload(p)) }
	s.folders.onOpen = s.folderOpened
	s.folders.beforeRetire = s.stopBackgroundWork
	s.routes()
	return s
}

func (s *Server) routes() {
	s.mux.HandleFunc("/health", s.handleHealth)
	s.mux.HandleFunc("/shutdown", s.handleShutdown)
	s.mux.HandleFunc("/events", s.handleEvents)
	s.routesFolder()
	s.routesMedia()
	s.routesExport()
	s.routesAI()
}

// CloseFolder flushes and marks the currently open folder's journal clean.
// Call before process exit so a graceful shutdown never looks like a crash
// on next open.
func (s *Server) CloseFolder() {
	s.closeOnce.Do(func() {
		s.requestShutdown()
		s.operationWG.Wait()
		s.stopBackgroundWork()
		if err := s.folders.CloseCurrent(); err != nil {
			logging.Error("FOLDER", "close failed: "+err.Error())
		}
		s.ai.Close()
	})
}

// CloseFolderUnclean shuts down like CloseFolder but leaves the journal marked unclean.
func (s *Server) CloseFolderUnclean() {
	s.closeOnce.Do(func() {
		s.requestShutdown()
		s.operationWG.Wait()
		s.stopBackgroundWork()
		if err := s.folders.CloseCurrentUnclean(); err != nil {
			logging.Error("FOLDER", "unclean close failed: "+err.Error())
		}
		s.ai.Close()
	})
}

func (s *Server) stopBackgroundWork() {
	s.thumbs.StopWarm()
	s.prefetchMu.Lock()
	s.prefetchStopping = true
	if s.prefetchCancel != nil {
		s.prefetchCancel()
		s.prefetchCancel = nil
	}
	s.prefetchMu.Unlock()
	s.prefetchWG.Wait()
}

func (s *Server) folderOpened() {
	s.imageLRU.Flush()
	s.prefetchMu.Lock()
	if !s.stopping.Load() {
		s.prefetchStopping = false
	}
	s.prefetchMu.Unlock()
}

var errServerStopping = errors.New("server is shutting down")

func mergeContext(ctx, lifetime context.Context) (context.Context, func()) {
	merged, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(lifetime, cancel)
	if lifetime.Err() != nil {
		cancel()
	}
	return merged, func() { stop(); cancel() }
}

func (s *Server) operationContextError(ctx context.Context, lease *folderLease) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.stopping.Load() {
		return context.Canceled
	}
	if lease != nil {
		return lease.Context().Err()
	}
	return nil
}

func (s *Server) beginOperation(ctx context.Context) (context.Context, func(), error) {
	s.operationMu.Lock()
	defer s.operationMu.Unlock()
	if s.stopping.Load() {
		return ctx, nil, errServerStopping
	}
	if err := ctx.Err(); err != nil {
		return ctx, nil, err
	}
	ctx, cancel := mergeContext(ctx, s.serverCtx)
	s.operationWG.Add(1)
	return ctx, func() { cancel(); s.operationWG.Done() }, nil
}

func (s *Server) requestShutdown() {
	s.shutdownOnce.Do(func() {
		s.operationMu.Lock()
		s.stopping.Store(true)
		s.serverCancel()
		s.operationMu.Unlock()
		close(s.shutdown)
	})
}

// authMiddleware checks the Bearer token on every request except /events,
// which carries it as ?t=... because <img>/EventSource cannot set headers.
func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var supplied string
		if h := r.Header.Get("Authorization"); len(h) > 7 && h[:7] == "Bearer " {
			supplied = h[7:]
		} else {
			supplied = r.URL.Query().Get("t")
		}
		if subtle.ConstantTimeCompare([]byte(supplied), []byte(s.token)) != 1 {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if s.stopping.Load() && r.URL.Path != "/shutdown" {
			http.Error(w, "server is shutting down", http.StatusServiceUnavailable)
			return
		}
		requestCtx, cancel := context.WithCancel(r.Context())
		stopCancel := context.AfterFunc(s.serverCtx, cancel)
		defer func() { stopCancel(); cancel() }()
		r = r.WithContext(requestCtx)
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(`{"ok":true,"version":"` + s.version + `"}`))
}

// handleShutdown lets a supervisor ask for a graceful stop before killing
// the process. Responds first, then signals main to exit.
func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Write([]byte(`{"ok":true}`))
	s.requestShutdown()
}

// ShutdownRequested is closed when a shutdown has been requested.
func (s *Server) ShutdownRequested() <-chan struct{} { return s.shutdown }

// Listen binds an OS-assigned loopback port, per the plan's handshake design.
func Listen() (net.Listener, error) {
	return net.Listen("tcp", "127.0.0.1:0")
}

// Handler returns the authenticated HTTP handler.
func (s *Server) Handler() http.Handler {
	return s.authMiddleware(s.mux)
}

// Broadcast sends an event to SSE clients and the event sink.
func (s *Server) Broadcast(topic string, data map[string]any) {
	s.sse.Broadcast(topic, data)
	s.eventMu.RLock()
	defer s.eventMu.RUnlock()
	sink := s.eventSink
	if sink != nil {
		copyData := make(map[string]any, len(data))
		for k, v := range data {
			copyData[k] = v
		}
		sink(topic, copyData)
	}
}

// SetEventSink receives progress events alongside SSE clients.
func (s *Server) SetEventSink(sink func(string, map[string]any)) {
	s.eventMu.Lock()
	s.eventSink = sink
	s.eventMu.Unlock()
}
