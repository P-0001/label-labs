package api

import (
	"bytes"
	"context"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"labellabs-backend/internal/parallel"
)

// ImageResult is the transport-neutral equivalent of the /img response.
type ImageResult struct {
	Data         []byte            `json:"-"`
	MIME         string            `json:"mime"`
	Body         io.ReadSeekCloser `json:"-"`
	ModTime      time.Time         `json:"-"`
	CacheControl string            `json:"-"`
}

// Reader returns the image bytes as a ReadSeeker.
func (r ImageResult) Reader() io.ReadSeeker {
	if r.Body != nil {
		return r.Body
	}
	return bytes.NewReader(r.Data)
}

// Close releases the underlying stream, if any.
func (r ImageResult) Close() error {
	if r.Body != nil {
		return r.Body.Close()
	}
	return nil
}

type mediaStream struct {
	reader  *io.SectionReader
	file    *os.File
	check   func() error
	release func()
	once    sync.Once
	err     error
}

func (m *mediaStream) Read(p []byte) (int, error) {
	if err := m.check(); err != nil {
		return 0, err
	}
	return m.reader.Read(p)
}

func (m *mediaStream) Seek(offset int64, whence int) (int64, error) {
	if err := m.check(); err != nil {
		return 0, err
	}
	return m.reader.Seek(offset, whence)
}

func (m *mediaStream) Close() error {
	m.once.Do(func() {
		m.err = m.file.Close()
		m.release()
	})
	return m.err
}

// Image returns the full image bytes or a stream for large files.
func (s *Server) Image(ctx context.Context, name string) (ImageResult, error) {
	if err := s.operationContextError(ctx, nil); err != nil {
		return ImageResult{}, err
	}
	ctx, lease, release, admissionErr := s.serviceFolder(ctx)
	if admissionErr != nil {
		return ImageResult{}, admissionErr
	}
	retained := false
	defer func() {
		if !retained {
			release()
		}
	}()
	abs, err := resolveImagePath(lease.Store().Dir, name)
	if err != nil {
		return ImageResult{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return ImageResult{}, err
	}
	contentType := mime.TypeByExtension(strings.ToLower(filepath.Ext(name)))
	if !s.imageLRU.CanCacheSize(info.Size()) {
		f, err := os.Open(abs)
		if err != nil {
			return ImageResult{}, err
		}
		info, err = f.Stat()
		if err != nil || !info.Mode().IsRegular() {
			_ = f.Close()
			if err == nil {
				err = os.ErrPermission
			}
			return ImageResult{}, err
		}
		if contentType == "" {
			var sniff [512]byte
			n, _ := f.ReadAt(sniff[:], 0)
			contentType = http.DetectContentType(sniff[:n])
		}
		if err := s.operationContextError(ctx, lease); err != nil {
			_ = f.Close()
			return ImageResult{}, err
		}
		retained = true
		return ImageResult{
			MIME: contentType, CacheControl: "no-cache", ModTime: info.ModTime(),
			Body: &mediaStream{reader: io.NewSectionReader(f, 0, info.Size()), file: f,
				check: func() error { return s.operationContextError(ctx, lease) }, release: release},
		}, nil
	}
	data, err := s.imageLRU.GetOrRead(abs)
	if err != nil {
		return ImageResult{}, err
	}
	if err := s.operationContextError(ctx, lease); err != nil {
		return ImageResult{}, err
	}
	if contentType == "" {
		contentType = http.DetectContentType(data)
	}
	return ImageResult{Data: data, MIME: contentType, CacheControl: "no-cache"}, nil
}

// Thumbnail returns a JPEG thumbnail for an image.
func (s *Server) Thumbnail(ctx context.Context, name string) (ImageResult, error) {
	if err := s.operationContextError(ctx, nil); err != nil {
		return ImageResult{}, err
	}
	ctx, lease, release, admissionErr := s.serviceFolder(ctx)
	if admissionErr != nil {
		return ImageResult{}, admissionErr
	}
	defer release()
	abs, err := resolveImagePath(lease.Store().Dir, name)
	if err != nil {
		return ImageResult{}, err
	}
	thumbPath, err := s.thumbs.GetOrGenerate(lease.Store().Dir, name, abs)
	if err != nil {
		return ImageResult{}, err
	}
	data, err := os.ReadFile(thumbPath)
	if err != nil {
		return ImageResult{}, err
	}
	if err := s.operationContextError(ctx, lease); err != nil {
		return ImageResult{}, err
	}
	info, err := os.Stat(thumbPath)
	if err != nil {
		return ImageResult{}, err
	}
	return ImageResult{Data: data, MIME: "image/jpeg", CacheControl: "no-cache", ModTime: info.ModTime()}, nil
}

// Thumbnails returns data URIs for a batch of thumbnails keyed by name.
func (s *Server) Thumbnails(ctx context.Context, names []string) (map[string]string, error) {
	if err := s.operationContextError(ctx, nil); err != nil {
		return nil, err
	}
	ctx, lease, release, admissionErr := s.serviceFolder(ctx)
	if admissionErr != nil {
		return nil, admissionErr
	}
	defer release()
	if len(names) > maxThumbBatch {
		names = names[:maxThumbBatch]
	}
	out := make(map[string]string, len(names))
	var mu sync.Mutex
	err := parallel.Each(len(names), func(i int) error {
		if err := s.operationContextError(ctx, lease); err != nil {
			return err
		}
		name := names[i]
		abs, ok := safeJoin(lease.Store().Dir, name)
		if !ok {
			return nil
		}
		uri, err := s.thumbs.DataURI(lease.Store().Dir, name, abs)
		if err == nil {
			mu.Lock()
			out[name] = uri
			mu.Unlock()
		}
		return s.operationContextError(ctx, lease)
	})
	if err == nil {
		err = s.operationContextError(ctx, lease)
	}
	return out, err
}

// Prefetch warms the image cache around index in the background.
func (s *Server) Prefetch(ctx context.Context, index int) error {
	if err := s.operationContextError(ctx, nil); err != nil {
		return err
	}
	ctx, lease, finish, admissionErr := s.serviceFolder(ctx)
	if admissionErr != nil {
		return admissionErr
	}
	owned := lease.retain()
	if owned == nil {
		finish()
		return context.Canceled
	}
	release := func() { owned.Release(); finish() }
	retained := false
	defer func() {
		if !retained {
			release()
		}
	}()
	images, err := lease.Store().PrefetchNames(index, prefetchBehind, prefetchAhead)
	if err != nil {
		return err
	}
	s.prefetchMu.Lock()
	defer s.prefetchMu.Unlock()
	if s.prefetchStopping || s.operationContextError(ctx, lease) != nil {
		return context.Canceled
	}
	if s.prefetchCancel != nil {
		s.prefetchCancel()
	}
	select {
	case s.prefetchSem <- struct{}{}:
	default:
		return nil
	}
	workCtx, cancel := context.WithCancel(lease.Context())
	stopCaller := context.AfterFunc(ctx, cancel)
	stopServer := context.AfterFunc(s.serverCtx, cancel)
	s.prefetchCancel = cancel
	s.prefetchWG.Add(1)
	retained = true
	go func() {
		defer s.prefetchWG.Done()
		defer release()
		defer func() { <-s.prefetchSem }()
		defer cancel()
		defer stopCaller()
		defer stopServer()
		for _, name := range images {
			if workCtx.Err() != nil {
				return
			}
			abs, ok := safeJoin(lease.Store().Dir, name)
			if !ok {
				continue
			}
			info, err := os.Stat(abs)
			if err == nil && s.imageLRU.CanCacheSize(info.Size()) && workCtx.Err() == nil {
				_, _ = s.imageLRU.GetOrRead(abs)
			}
		}
	}()
	return nil
}
