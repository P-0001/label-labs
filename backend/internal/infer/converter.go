package infer

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"labellabs-backend/internal/gpu"
	"labellabs-backend/internal/logging"
)

const converterResultPrefix = "PT_CONVERTER_RESULT "

// converterReleaseURL is the pt-converter release the platform pins
// (converter_<platform>.go) download their asset from.
const converterReleaseURL = "https://github.com/P-0001/pt-converter/releases/download/v1.0.4/"

// converterURL is the asset this platform downloads; converterSHA256 pins
// it. Both come from the platform's converter file. A var, not a const, so
// tests can point the download at an unreachable URL.
var converterURL = converterReleaseURL + converterAsset

type converterRunner func(context.Context, string, ...string) ([]byte, error)

type converterProgressWriter struct {
	writer io.Writer
	total  int64
	done   int64
	last   int
	emit   func(gpu.Progress)
}

// Write forwards converter output as progress events.
func (w *converterProgressWriter) Write(p []byte) (int, error) {
	n, err := w.writer.Write(p)
	w.done += int64(n)
	pct := 0
	if w.total > 0 {
		pct = int(w.done * 100 / w.total)
	}
	if (pct != w.last || w.done == w.total) && w.emit != nil {
		w.last = pct
		w.emit(gpu.Progress{Type: "progress", Stage: "converter", Pct: pct, Bytes: w.done, Total: w.total})
	}
	return n, err
}

type converterResult struct {
	OK     bool   `json:"ok"`
	Output string `json:"output"`
	Code   string `json:"code"`
}

func converterPath(userData string) string {
	exe, err := os.Executable()
	if err == nil {
		return converterPathFor(filepath.Dir(exe), userData)
	}
	return filepath.Join(userData, "runtime", converterName)
}

func converterPathFor(exeDir, userData string) string {
	bundled := filepath.Join(exeDir, converterName)
	if _, err := os.Stat(bundled); err == nil {
		return bundled
	}
	return filepath.Join(userData, "runtime", converterName)
}

func downloadConverter(ctx context.Context, path string, emit func(gpu.Progress)) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("converter_download_failed: %w", err)
	}
	partial := path + ".partial"
	defer os.Remove(partial)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, converterURL, nil)
	if err != nil {
		return fmt.Errorf("converter_download_failed: %w", err)
	}
	client := &http.Client{CheckRedirect: func(req *http.Request, _ []*http.Request) error {
		if req.URL.Scheme != "https" {
			return errors.New("converter_download_failed: redirect target is not HTTPS")
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("converter_download_failed: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("converter_download_failed: HTTP %s", resp.Status)
	}
	// 0o755: Linux and macOS exec the download directly. Windows ignores it.
	file, err := os.OpenFile(partial, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o755)
	if err != nil {
		return fmt.Errorf("converter_download_failed: %w", err)
	}
	hash := sha256.New()
	progress := &converterProgressWriter{writer: io.MultiWriter(file, hash), total: resp.ContentLength, last: -1, emit: emit}
	if emit != nil {
		emit(gpu.Progress{Type: "progress", Stage: "converter", Total: resp.ContentLength})
	}
	_, copyErr := io.Copy(progress, resp.Body)
	closeErr := file.Close()
	if copyErr != nil {
		return fmt.Errorf("converter_download_failed: %w", copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("converter_download_failed: %w", closeErr)
	}
	if fmt.Sprintf("%x", hash.Sum(nil)) != converterSHA256 {
		return errors.New("converter_download_failed: SHA-256 mismatch")
	}
	if err := prepareConverterExecutable(partial); err != nil {
		return fmt.Errorf("converter_download_failed: %w", err)
	}
	if err := os.Rename(partial, path); err != nil {
		return fmt.Errorf("converter_download_failed: %w", err)
	}
	if emit != nil {
		emit(gpu.Progress{Type: "done", Stage: "converter", Pct: 100, Bytes: progress.done, Total: resp.ContentLength})
	}
	return nil
}

func runConverter(ctx context.Context, name string, args ...string) ([]byte, error) {
	if err := verifyConverter(name); err != nil {
		return nil, err
	}
	return exec.CommandContext(ctx, name, args...).CombinedOutput()
}

func verifyConverter(path string) error {
	sum, err := fileSHA256(path)
	if err != nil {
		return fmt.Errorf("converter_integrity_failed: %w", err)
	}
	for _, trusted := range trustedConverterSHA256 {
		if sum == trusted {
			return nil
		}
	}
	return errors.New("converter_integrity_failed: SHA-256 mismatch")
}

func (m *Manager) convertPT(ctx context.Context, input string) (string, error) {
	if _, err := os.Stat(m.converter); err != nil {
		if !os.IsNotExist(err) {
			return "", fmt.Errorf("converter_download_failed: %w", err)
		}
		if err := downloadConverter(ctx, m.converter, m.Emit); err != nil {
			return "", err
		}
	}
	modelsDir := filepath.Join(m.userData, "models")
	if err := os.MkdirAll(modelsDir, 0o755); err != nil {
		return "", fmt.Errorf("conversion_failed: %w", err)
	}
	stem := strings.TrimSuffix(filepath.Base(input), filepath.Ext(input))
	destination := filepath.Join(modelsDir, stem+".onnx")
	tmp, err := os.CreateTemp(modelsDir, "."+stem+"-*.onnx")
	if err != nil {
		return "", fmt.Errorf("conversion_failed: %w", err)
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if closeErr := tmp.Close(); closeErr != nil {
		return "", fmt.Errorf("conversion_failed: %w", closeErr)
	}
	if err := os.Remove(tmpPath); err != nil {
		return "", fmt.Errorf("conversion_failed: %w", err)
	}
	logging.Info("AI", "converting PyTorch model to ONNX")
	output, runErr := m.runner(ctx, m.converter, input, "--output", tmpPath, "--opset", "12")
	result, parseErr := parseConverterResult(output)
	if ctx.Err() != nil {
		return "", managerError("ai_cancelled")
	}
	if parseErr == nil && !result.OK && result.Code != "" {
		return "", managerError(result.Code)
	}
	if runErr != nil || parseErr != nil || !result.OK || !strings.EqualFold(filepath.Clean(result.Output), filepath.Clean(tmpPath)) {
		return "", managerError("conversion_failed")
	}
	info, err := os.Stat(tmpPath)
	if err != nil || info.Size() == 0 {
		return "", managerError("conversion_failed")
	}
	if err := replaceConvertedModel(tmpPath, destination); err != nil {
		return "", fmt.Errorf("conversion_failed: %w", err)
	}
	logging.Info("AI", "PyTorch model converted and stored")
	return destination, nil
}

func parseConverterResult(output []byte) (converterResult, error) {
	var result converterResult
	found := false
	scanner := bufio.NewScanner(bytes.NewReader(output))
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, converterResultPrefix) {
			continue
		}
		if found || json.Unmarshal([]byte(strings.TrimPrefix(line, converterResultPrefix)), &result) != nil {
			return converterResult{}, errors.New("invalid converter result")
		}
		found = true
	}
	if err := scanner.Err(); err != nil {
		return converterResult{}, err
	}
	if !found {
		return converterResult{}, errors.New("missing converter result")
	}
	return result, nil
}
