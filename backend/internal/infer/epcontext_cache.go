package infer

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// EPContext cache. A hardware EP such as NvTensorRtRtx compiles the model on
// first use, which is slow; ORT can dump the compiled result as an EPContext
// model and a later session opens that instead. Layout:
//
//	<root>/<key>/model_ctx.onnx   self-contained (embed mode 1) EPContext model
//	<root>/<key>/meta.json        what the entry was built from
//
// <key> hashes the model file bytes, EP name, EP version and ORT version, so a
// changed model, EP update or runtime update simply misses. Everything here is
// best effort: callers never fail a model load because of the cache.
const (
	epContextModelFile = "model_ctx.onnx"
	epContextMetaFile  = "meta.json"
	epContextStagePref = ".stage-"
	// A stage dir only outlives its load if the process died mid-compile.
	epContextStageTTL = time.Hour
)

// ORT session config keys (onnxruntime_session_options_config_keys.h).
const (
	epContextEnableKey    = "ep.context_enable"
	epContextFilePathKey  = "ep.context_file_path"
	epContextEmbedModeKey = "ep.context_embed_mode"
)

type epContextMeta struct {
	ClassNames  []string `json:"class_names"`
	EP          string   `json:"ep"`
	EPVersion   string   `json:"ep_version"`
	ORTVersion  string   `json:"ort_version"`
	ModelSHA256 string   `json:"model_sha256"`
}

// matches reports whether m was built from the same inputs as want.
func (m epContextMeta) matches(want epContextMeta) bool {
	return m.EP == want.EP && m.EPVersion == want.EPVersion &&
		m.ORTVersion == want.ORTVersion && m.ModelSHA256 == want.ModelSHA256
}

// epContextKey names the entry directory: a short hex digest of every input.
func epContextKey(modelSHA256, ep, epVersion, ortVersion string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{modelSHA256, ep, epVersion, ortVersion}, "\x00")))
	return hex.EncodeToString(sum[:12])
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// lookupEpContext returns the cached model path and meta for key. A missing
// entry is (zero, false, nil); an entry that exists but is unusable (corrupt or
// mismatched meta, missing or empty model) is (zero, false, err) and the caller
// should delete it.
func lookupEpContext(root, key string, want epContextMeta) (string, epContextMeta, bool, error) {
	dir := filepath.Join(root, key)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return "", epContextMeta{}, false, nil
	}
	got, err := readEpContextMeta(dir)
	if err != nil {
		return "", epContextMeta{}, false, err
	}
	if !got.matches(want) {
		return "", epContextMeta{}, false, errors.New("EPContext cache entry does not match its key")
	}
	model := filepath.Join(dir, epContextModelFile)
	if st, err := os.Stat(model); err != nil || st.Size() == 0 {
		return "", epContextMeta{}, false, errors.New("EPContext cache entry has no model")
	}
	return model, got, true, nil
}

func readEpContextMeta(dir string) (epContextMeta, error) {
	var meta epContextMeta
	b, err := os.ReadFile(filepath.Join(dir, epContextMetaFile))
	if err != nil {
		return meta, err
	}
	if err := json.Unmarshal(b, &meta); err != nil {
		return meta, fmt.Errorf("corrupt EPContext meta: %w", err)
	}
	return meta, nil
}

// newEpContextStage makes a private dir inside root for ORT to write into, so
// a half-written model is never visible under a real key.
func newEpContextStage(root string) (string, error) {
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	return os.MkdirTemp(root, epContextStagePref+"*")
}

// installEpContext completes a staged entry: it needs a non-empty model_ctx.onnx,
// gets meta.json, and is renamed into place atomically. Entries for the same
// model built with another EP/ORT version are pruned afterwards.
func installEpContext(root, key, stage string, meta epContextMeta) error {
	if st, err := os.Stat(filepath.Join(stage, epContextModelFile)); err != nil || st.Size() == 0 {
		return errors.New("EPContext model was not written")
	}
	b, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(stage, epContextMetaFile), b, 0o644); err != nil {
		return err
	}
	final := filepath.Join(root, key)
	if err := os.RemoveAll(final); err != nil {
		return err
	}
	if err := os.Rename(stage, final); err != nil {
		return err
	}
	pruneEpContext(root, key, meta.ModelSHA256)
	return nil
}

// pruneEpContext deletes entries for modelSHA256 other than keepKey, plus stage
// dirs abandoned by a crashed load.
func pruneEpContext(root, keepKey, modelSHA256 string) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() || e.Name() == keepKey {
			continue
		}
		dir := filepath.Join(root, e.Name())
		if strings.HasPrefix(e.Name(), epContextStagePref) {
			if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > epContextStageTTL {
				_ = os.RemoveAll(dir)
			}
			continue
		}
		if meta, err := readEpContextMeta(dir); err == nil && meta.ModelSHA256 == modelSHA256 {
			_ = os.RemoveAll(dir)
		}
	}
}

// classNamesOrFallback prefers names read from the session itself.
func classNamesOrFallback(names, fallback []string) []string {
	if len(names) > 0 {
		return names
	}
	return slices.Clone(fallback)
}
