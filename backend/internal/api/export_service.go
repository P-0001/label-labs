package api

import (
	"context"
	"sync"

	exportpkg "labellabs-backend/internal/export"
)

type exportProgressEmitter struct {
	server   *Server
	mu       sync.Mutex
	lastDone int
}

func (e *exportProgressEmitter) emit(p exportpkg.Progress) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if p.Done < e.lastDone {
		return
	}
	e.lastDone = p.Done
	e.server.Broadcast("export", map[string]any{"done": p.Done, "total": p.Total, "current": p.Current, "phase": p.Phase})
}

// ExportPreview computes the train/val split summary without writing files.
func (s *Server) ExportPreview(ctx context.Context, valRatio float64, upTo string, options ...exportpkg.Options) (exportpkg.PreviewResult, error) {
	ctx, lease, release, admissionErr := s.serviceFolder(ctx)
	if admissionErr != nil {
		return exportpkg.PreviewResult{}, admissionErr
	}
	defer release()
	var result exportpkg.PreviewResult
	err := lease.Store().WithRead(func(dir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var err error
		result, err = exportpkg.Preview(dir, valRatio, upTo, options...)
		return err
	})
	return result, err
}

// ExportRun exports the open folder's dataset to outputPath.
func (s *Server) ExportRun(ctx context.Context, outputPath string, valRatio float64, upTo string, options ...exportpkg.Options) (exportpkg.Result, error) {
	ctx, lease, release, admissionErr := s.serviceFolder(ctx)
	if admissionErr != nil {
		return exportpkg.Result{}, admissionErr
	}
	defer release()
	if outputPath == "" {
		return exportpkg.Result{}, jsonErr("Choose an output folder")
	}
	var result exportpkg.Result
	progress := &exportProgressEmitter{server: s}
	err := lease.Store().WithRead(func(dir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var err error
		result, err = exportpkg.Run(dir, outputPath, valRatio, upTo, progress.emit, options...)
		return err
	})
	return result, err
}
