//go:build linux || darwin

package infer

import (
	"errors"
	"fmt"
	"image"
	"time"

	"labellabs-backend/internal/cache"
)

// DefaultIoUThreshold is the NMS IoU threshold used for prediction.
const DefaultIoUThreshold = 0.7

// Prepared is one image turned into model input: the letterboxed NCHW tensor
// plus the transform needed to map detections back to original pixels.
// Splitting this out lets a caller do the CPU half (decode, letterbox,
// normalize — ~33 ms for a 1080p frame) on several images at once while the
// GPU works on another, instead of leaving the accelerator idle for two
// thirds of every image.
type Prepared struct {
	Input     []float32
	Transform Transform
	session   *Session
}

// RunTimings splits a run into native and postprocess durations.
type RunTimings struct{ Native, Postprocess time.Duration }

// Prepare is the CPU half of Predict. Safe to call from several goroutines.
func (s *Session) Prepare(img image.Image) (Prepared, error) {
	w, h := s.InputSize()
	input, transform, err := Preprocess(img, w, h)
	if err != nil {
		return Prepared{}, err
	}
	return Prepared{Input: input, Transform: transform, session: s}, nil
}

// RunPrepared is the accelerator half. Callers keep this serial — one warm
// session, one inference at a time.
func (s *Session) RunPrepared(p Prepared, confidence float32) ([]Label, error) {
	return s.runPrepared(p, confidence, nil)
}

// RunPreparedMeasured runs a prepared image and reports timings.
func (s *Session) RunPreparedMeasured(p Prepared, confidence float32) ([]Label, RunTimings, error) {
	var t RunTimings
	a, err := s.runPrepared(p, confidence, &t)
	return a, t, err
}

func (s *Session) runPrepared(p Prepared, confidence float32, timings *RunTimings) ([]Label, error) {
	if p.session != s {
		return nil, errors.New("prepared input does not belong to this session")
	}
	var start time.Time
	if timings != nil {
		start = time.Now()
	}
	output, shape, err := s.Run(p.Input)
	if timings != nil {
		timings.Native = time.Since(start)
	}
	if err != nil {
		return nil, err
	}
	if timings != nil {
		start = time.Now()
	}
	a, err := s.decodePrepared(output, shape, p.Transform, confidence)
	if timings != nil {
		timings.Postprocess = time.Since(start)
	}
	return a, err
}

func (s *Session) decodePrepared(output []float32, shape []int64, transform Transform, confidence float32) ([]Label, error) {
	if len(shape) != 3 || shape[0] != 1 || shape[1] >= shape[2] {
		return nil, fmt.Errorf("unsupported YOLO output shape %v", shape)
	}
	return Decode(output, int(shape[1]), int(shape[2]), len(s.classNames), transform, confidence, DefaultIoUThreshold)
}

// Predict runs inference on img.
func (s *Session) Predict(img image.Image, confidence float32) ([]Label, error) {
	p, err := s.Prepare(img)
	if err != nil {
		return nil, err
	}
	return s.RunPrepared(p, confidence)
}

// PredictFile decodes the image at path and runs inference.
func (s *Session) PredictFile(path string, confidence float32) ([]Label, error) {
	img, err := cache.DecodeImage(path)
	if err != nil {
		return nil, err
	}
	return s.Predict(img, confidence)
}
