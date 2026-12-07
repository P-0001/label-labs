package api

import (
	"context"
	"errors"
	"net/http"

	"labellabs-backend/internal/gpu"
	"labellabs-backend/internal/infer"
)

const defaultAIConfidence = 0.25

var (
	errAICancelled   = errors.New("ai_cancelled")
	errImageNotFound = errors.New("image_not_found")
	errBadImage      = errors.New("bad_image")
	errNoModelLoaded = errors.New("no_model_loaded")
)

func aiLoadErrStatus(err error) int {
	if errors.Is(err, infer.ErrAIBusy) {
		return http.StatusConflict
	}
	return http.StatusBadRequest
}

func (s *Server) routesAI() {
	s.mux.HandleFunc("GET /ai/status", s.handleAIStatus)
	s.mux.HandleFunc("GET /ai/gpu-check", s.handleAIGPUCheck)
	s.mux.HandleFunc("POST /ai/load-model", s.handleAILoadModel)
	s.mux.HandleFunc("POST /ai/predict", s.handleAIPredict)
	s.mux.HandleFunc("POST /ai/predict-batch", s.handleAIPredictBatch)
	s.mux.HandleFunc("POST /ai/unload", s.handleAIUnload)
	s.mux.HandleFunc("POST /ai/install-addon", s.handleAIInstallAddon)
	s.mux.HandleFunc("POST /ai/install-cancel", s.handleAIInstallCancel)
	s.mux.HandleFunc("POST /ai/select-tier", s.handleAISelectTier)
	s.mux.HandleFunc("DELETE /ai/addon/{tier}", s.handleAIRemoveAddon)
	s.mux.HandleFunc("POST /ai/converter/install", s.handleAIInstallConverter)
	s.mux.HandleFunc("DELETE /ai/converter", s.handleAIRemoveConverter)
}

func (s *Server) handleAIStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.AIStatus(r.Context()))
}

type aiTier struct {
	ID        gpu.Tier `json:"id"`
	Available bool     `json:"available"`
	Installed bool     `json:"installed"`
	Active    bool     `json:"active"`
	SizeMB    int      `json:"size_mb"`          // always 0: nothing is downloaded by this app
	Reason    string   `json:"reason,omitempty"` // why Available is false — shown greyed, never hidden
	Detail    string   `json:"detail,omitempty"` // winml: the chosen execution provider, or why it is not ready
}

// aiTiers maps the capability report onto the CPU / DirectML / Windows ML
// tiers. ready answers "installed" and supplies the detail text; nil means
// "only CPU".
func aiTiers(r gpu.Report, ready func(gpu.Tier) (bool, string), active gpu.Tier) []aiTier {
	if ready == nil {
		ready = func(t gpu.Tier) (bool, string) { return t == gpu.TierCPU, "" }
	}
	dml := aiTier{ID: gpu.TierDirectML, Available: r.HasDX12}
	if !dml.Available {
		if r.Source == "dxgi" || r.Source == "none" {
			dml.Reason = "No DirectX 12 capable GPU detected"
		} else {
			dml.Reason = "Could not verify DirectX 12 support (" + r.Source + " fallback)"
		}
	}
	winml := aiTier{ID: gpu.TierWinML, Available: r.WinMLSupported()}
	if !winml.Available {
		winml.Reason = "Requires Windows 11 24H2 (build 26100) or later"
	}
	tiers := []aiTier{{ID: gpu.TierCPU, Available: true}, dml, winml}
	for i := range tiers {
		tiers[i].Installed, tiers[i].Detail = ready(tiers[i].ID)
		tiers[i].Active = tiers[i].ID == active
	}
	return tiers
}

func (s *Server) handleAIGPUCheck(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.AIGPUCheck(r.Context()))
}

func (s *Server) handleAIInstallAddon(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Tier gpu.Tier `json:"tier"`
	}
	if err := decodeBody(w, r, &body, maxJSONBody); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.AIInstallTier(r.Context(), body.Tier); err != nil {
		writeErr(w, addonErrStatus(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "tier": body.Tier})
}

func (s *Server) handleAIInstallCancel(w http.ResponseWriter, r *http.Request) {
	s.AICancelInstall(r.Context())
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleAISelectTier switches the active runtime. Any loaded model is
// unloaded first: the session is bound to the previous tier's DLL and must
// be recreated against the new one on the next load.
func (s *Server) handleAISelectTier(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Tier gpu.Tier `json:"tier"`
	}
	if err := decodeBody(w, r, &body, maxJSONBody); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.AISelectTier(r.Context(), body.Tier); err != nil {
		writeErr(w, addonErrStatus(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "active_tier": body.Tier})
}

func (s *Server) handleAIRemoveAddon(w http.ResponseWriter, r *http.Request) {
	tier := gpu.Tier(r.PathValue("tier"))
	active, err := s.AIRemoveTier(r.Context(), tier)
	if err != nil {
		writeErr(w, addonErrStatus(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "active_tier": active})
}

func (s *Server) handleAIInstallConverter(w http.ResponseWriter, r *http.Request) {
	if err := s.AIInstallConverter(r.Context()); err != nil {
		writeErr(w, addonErrStatus(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleAIRemoveConverter(w http.ResponseWriter, r *http.Request) {
	if err := s.AIRemoveConverter(r.Context()); err != nil {
		writeErr(w, addonErrStatus(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func progressPayload(p gpu.Progress) map[string]any {
	out := map[string]any{"type": p.Type}
	if p.Stage != "" {
		out["stage"] = p.Stage
	}
	if p.Type == "progress" || p.Type == "done" {
		out["pct"], out["bytes"], out["total"] = p.Pct, p.Bytes, p.Total
	}
	if p.Line != "" {
		out["line"] = p.Line
	}
	return out
}

func addonErrStatus(err error) int {
	if errors.Is(err, infer.ErrAIBusy) {
		return http.StatusConflict
	}
	if errors.Is(err, infer.ErrProviderUnavailable) {
		return http.StatusBadRequest
	}
	switch {
	case errors.Is(err, gpu.ErrTierUnknown), errors.Is(err, gpu.ErrTierUnavailable), errors.Is(err, gpu.ErrTierNotInstalled):
		return http.StatusBadRequest
	case errors.Is(err, gpu.ErrInstallInProgress):
		return http.StatusConflict
	case errors.Is(err, gpu.ErrInstallCancelled):
		return http.StatusRequestTimeout
	}
	return http.StatusInternalServerError
}

func (s *Server) handleAILoadModel(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if err := decodeBody(w, r, &body, maxJSONBody); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	result, err := s.AILoadModel(r.Context(), body.Path)
	if err != nil {
		writeErr(w, aiLoadErrStatus(err), err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// deviceName is the human label the renderer shows next to the model.
// epName is the Windows ML execution provider, when known.
func deviceName(tier gpu.Tier, epName string) string {
	switch tier {
	case gpu.TierDirectML:
		return "GPU (DirectML)"
	case gpu.TierWinML:
		if epName != "" {
			return "Windows ML (" + epName + ")"
		}
		return "Windows ML"
	}
	return "CPU"
}

// deviceLabel is deviceName with the live Windows ML provider filled in.
func (s *Server) deviceLabel(tier gpu.Tier) string {
	if tier != gpu.TierWinML {
		return deviceName(tier, "")
	}
	if ready, name := s.ai.TierReady(tier); ready {
		return deviceName(tier, name)
	}
	return deviceName(tier, "")
}

func (s *Server) handleAIPredict(w http.ResponseWriter, r *http.Request) {
	lease := s.requireFolder(w)
	if lease == nil {
		return
	}
	defer lease.Release()
	body, ok := decodeAIPredictRequest(w, r)
	if !ok {
		return
	}
	confidence := float32(defaultAIConfidence)
	if body.Confidence != nil {
		confidence = *body.Confidence
	}
	result, err := s.AIPredict(context.WithValue(r.Context(), folderLeaseContextKey{}, lease), body.ImageName, confidence)
	if err != nil {
		writeErr(w, aiPredictErrStatus(err), err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

type aiPredictRequest struct {
	ImageName  string   `json:"image_name"`
	Confidence *float32 `json:"confidence"`
}

func decodeAIPredictRequest(w http.ResponseWriter, r *http.Request) (aiPredictRequest, bool) {
	var body aiPredictRequest
	if err := decodeBody(w, r, &body, maxJSONBody); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return aiPredictRequest{}, false
	}
	return body, true
}

func aiPredictErrStatus(err error) int {
	switch {
	case errors.Is(err, infer.ErrAIBusy):
		return http.StatusConflict
	case errors.Is(err, errAICancelled):
		return http.StatusRequestTimeout
	case errors.Is(err, errImageNotFound), errors.Is(err, errBadImage):
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}

func (s *Server) handleAIPredictBatch(w http.ResponseWriter, r *http.Request) {
	lease := s.requireFolder(w)
	if lease == nil {
		return
	}
	defer lease.Release()
	var body struct {
		Confidence  *float32 `json:"confidence"`
		SkipLabeled *bool    `json:"skip_labeled"`
	}
	if err := decodeBody(w, r, &body, maxJSONBody); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	confidence := float32(defaultAIConfidence)
	if body.Confidence != nil {
		confidence = *body.Confidence
	}
	skipLabeled := true
	if body.SkipLabeled != nil {
		skipLabeled = *body.SkipLabeled
	}
	result, err := s.AIPredictBatch(context.WithValue(r.Context(), folderLeaseContextKey{}, lease), confidence, skipLabeled)
	if err != nil {
		status := http.StatusInternalServerError
		switch {
		case errors.Is(err, infer.ErrAIBusy):
			status = http.StatusConflict
		case errors.Is(err, errNoModelLoaded):
			status = http.StatusBadRequest
		case errors.Is(err, errAICancelled):
			if result == nil {
				result = map[string]any{"items": []map[string]any{}, "total": 0, "processed": 0, "errors": 0, "cancelled": true}
			}
			result["error"] = err.Error()
			writeJSON(w, http.StatusRequestTimeout, result)
			return
		}
		writeErr(w, status, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) handleAIUnload(w http.ResponseWriter, r *http.Request) {
	if err := s.AIUnload(r.Context()); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
