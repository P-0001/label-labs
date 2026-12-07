// /export endpoints.
package api

import (
	"context"
	"net/http"

	exportpkg "labellabs-backend/internal/export"
)

func (s *Server) routesExport() {
	s.mux.HandleFunc("POST /export/preview", s.handleExportPreview)
	s.mux.HandleFunc("POST /export/run", s.handleExportRun)
}

func (s *Server) handleExportPreview(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ValRatio float64           `json:"valRatio"`
		Options  exportpkg.Options `json:"options"`
		UpTo     string            `json:"upTo"`
	}
	lease, ok := s.decodeExportRequest(w, r, &body)
	if !ok {
		return
	}
	defer lease.Release()
	result, err := s.ExportPreview(context.WithValue(r.Context(), folderLeaseContextKey{}, lease), body.ValRatio, body.UpTo, body.Options)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleExportRun(w http.ResponseWriter, r *http.Request) {
	var body struct {
		OutputPath string            `json:"outputPath"`
		ValRatio   float64           `json:"valRatio"`
		Options    exportpkg.Options `json:"options"`
		UpTo       string            `json:"upTo"`
	}
	lease, ok := s.decodeExportRequest(w, r, &body)
	if !ok {
		return
	}
	defer lease.Release()
	result, err := s.ExportRun(context.WithValue(r.Context(), folderLeaseContextKey{}, lease), body.OutputPath, body.ValRatio, body.UpTo, body.Options)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) decodeExportRequest(w http.ResponseWriter, r *http.Request, body any) (*folderLease, bool) {
	lease := s.requireFolder(w)
	if lease == nil {
		return nil, false
	}
	if err := decodeBody(w, r, body, maxJSONBody); err != nil {
		lease.Release()
		writeErr(w, http.StatusBadRequest, err)
		return nil, false
	}
	return lease, true
}
