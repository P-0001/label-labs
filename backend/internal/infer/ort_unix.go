//go:build linux || darwin

package infer

import (
	"errors"
	"fmt"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
)

// Session is a loaded ONNX Runtime inference session.
type Session struct {
	lib                   uintptr
	api                   *ortAPI
	env                   *ortEnv
	session               *ortSession
	memoryInfo            *ortMemoryInfo
	alloc                 *ortAllocator
	inputName, outputName string
	inputShape            []int64
	classNames            []string
	lifeMu, runMu         sync.Mutex
	runs                  sync.WaitGroup
	closed                bool
}

// OpenSession opens a session with the default thread count.
func OpenSession(libPath, modelPath, provider string) (*Session, error) {
	return OpenSessionWithThreads(libPath, modelPath, provider, 0)
}

// OpenSessionWithThreads opens a session with an explicit intra-op thread count.
func OpenSessionWithThreads(path, model, provider string, threads int) (s *Session, err error) {
	if !strings.EqualFold(provider, "") && !strings.EqualFold(provider, "cpu") {
		return nil, fmt.Errorf("%w: execution provider %q is unavailable on this platform", ErrProviderUnavailable, provider)
	}
	if !strings.HasSuffix(strings.ToLower(model), ".onnx") {
		return nil, errors.New("onnx_model_required")
	}
	if threads < 0 || threads > 1<<20 {
		return nil, errors.New("intra-op threads must be between 0 and 1048576")
	}
	lib, api, err := loadORT(path)
	if err != nil {
		return nil, err
	}
	sess := &Session{lib: lib, api: api}
	// Not s: a `return nil, err` clears the named result before this runs.
	defer func() {
		if err != nil {
			sess.Close()
		}
	}()
	s = sess
	name := cString("labellabs")
	err = api.check(api.createEnv(ortLoggingLevelError, &name[0], &s.env))
	runtime.KeepAlive(name)
	if err != nil {
		return nil, err
	}
	var opts *ortSessionOptions
	if err = api.check(api.createSessionOpts(&opts)); err != nil {
		return nil, err
	}
	if opts == nil {
		return nil, errors.New("ONNX Runtime returned null session options")
	}
	defer api.releaseOptions(opts)
	for _, step := range []func() *ortStatus{
		func() *ortStatus { return api.setGraphOptLevel(opts, ortEnableAll) },
		func() *ortStatus { return api.setExecutionMode(opts, ortSequential) },
		func() *ortStatus { return api.setInterOpThreads(opts, 1) },
	} {
		if err = api.check(step()); err != nil {
			return nil, err
		}
	}
	if threads > 0 {
		if err = api.check(api.setIntraOpThreads(opts, int32(threads))); err != nil {
			return nil, err
		}
	}
	mp := cString(model)
	err = api.check(api.createSession(s.env, &mp[0], opts, &s.session))
	runtime.KeepAlive(mp)
	if err != nil {
		return nil, err
	}
	if s.session == nil {
		return nil, errors.New("ONNX Runtime returned null session")
	}
	var count uintptr
	if err = api.check(api.getInputCount(s.session, &count)); err != nil || count != 1 {
		if err == nil {
			err = errors.New("unsupported model: expected one input")
		}
		return nil, err
	}
	if err = api.check(api.getOutputCount(s.session, &count)); err != nil || count != 1 {
		if err == nil {
			err = errors.New("unsupported model: expected one output")
		}
		return nil, err
	}
	if err = api.check(api.getDefaultAllocator(&s.alloc)); err != nil {
		return nil, err
	}
	if s.alloc == nil {
		return nil, errors.New("ONNX Runtime returned null allocator")
	}
	if s.inputName, err = s.readName(true); err != nil {
		return nil, err
	}
	if s.outputName, err = s.readName(false); err != nil {
		return nil, err
	}
	if s.inputShape, err = s.sessionInputShape(); err != nil {
		return nil, err
	}
	if len(s.inputShape) != 4 || s.inputShape[1] != 3 {
		return nil, fmt.Errorf("unsupported input shape %v", s.inputShape)
	}
	if s.inputShape[0] <= 0 {
		s.inputShape[0] = 1
	}
	if s.inputShape[2] <= 0 {
		s.inputShape[2] = 640
	}
	if s.inputShape[3] <= 0 {
		s.inputShape[3] = 640
	}
	if s.inputShape[0] != 1 {
		return nil, fmt.Errorf("unsupported input shape %v", s.inputShape)
	}
	if names, e := s.metadataValue("names"); e == nil {
		s.classNames, err = parseClassNames(names)
		if err != nil {
			return nil, err
		}
	}
	if len(s.classNames) == 0 {
		return nil, errors.New("model has no class names metadata")
	}
	if err = api.check(api.createCPUMemoryInfo(ortArenaAllocator, ortMemTypeDefault, &s.memoryInfo)); err != nil {
		return nil, err
	}
	return s, nil
}

// Close releases the session and its native resources.
func (s *Session) Close() {
	if s == nil {
		return
	}
	s.lifeMu.Lock()
	if s.closed {
		s.lifeMu.Unlock()
		return
	}
	s.closed = true
	s.lifeMu.Unlock()
	s.runs.Wait()
	if s.memoryInfo != nil {
		s.api.releaseMemoryInfo(s.memoryInfo)
		s.memoryInfo = nil
	}
	if s.session != nil {
		s.api.releaseSession(s.session)
		s.session = nil
	}
	if s.env != nil {
		s.api.releaseEnv(s.env)
		s.env = nil
	}
	if s.lib != 0 {
		purego.Dlclose(s.lib)
		s.lib = 0
	}
}

func (s *Session) readName(input bool) (string, error) {
	var p *byte
	var st *ortStatus
	if input {
		st = s.api.getInputName(s.session, 0, s.alloc, &p)
	} else {
		st = s.api.getOutputName(s.session, 0, s.alloc, &p)
	}
	if err := s.api.check(st); err != nil {
		return "", err
	}
	if p == nil {
		return "", errors.New("ONNX Runtime returned a null name")
	}
	defer s.api.freeNative(s.alloc, p)
	return nativeString(p), nil
}

func (s *Session) sessionInputShape() ([]int64, error) {
	var ti *ortTypeInfo
	err := s.api.check(s.api.getInputTypeInfo(s.session, 0, &ti))
	if ti != nil {
		defer s.api.releaseTypeInfo(ti)
	}
	if err != nil {
		return nil, err
	}
	if ti == nil {
		return nil, errors.New("null input type info")
	}
	var shape *ortTensorShapeInfo
	if err = s.api.check(s.api.castToTensorInfo(ti, &shape)); err != nil {
		return nil, err
	}
	if shape == nil {
		return nil, errors.New("null input tensor shape info")
	}
	// borrowed: owned by the parent OrtTypeInfo, must not be released.
	return s.dimensions(shape)
}

func (s *Session) dimensions(info *ortTensorShapeInfo) ([]int64, error) {
	var n uintptr
	if err := s.api.check(s.api.getDimensionsCount(info, &n)); err != nil || n == 0 || n > 64 {
		if err == nil {
			err = errors.New("invalid tensor dimensions")
		}
		return nil, err
	}
	d := make([]int64, n)
	err := s.api.check(s.api.getDimensions(info, &d[0], n))
	runtime.KeepAlive(d)
	if err != nil {
		return nil, err
	}
	return d, nil
}

func (s *Session) metadataValue(key string) (string, error) {
	var m *ortModelMetadata
	if err := s.api.check(s.api.getModelMetadata(s.session, &m)); err != nil {
		return "", err
	}
	if m == nil {
		return "", errors.New("null model metadata")
	}
	defer s.api.releaseMetadata(m)
	var out *byte
	k := cString(key)
	err := s.api.check(s.api.lookupMetadata(m, s.alloc, &k[0], &out))
	runtime.KeepAlive(k)
	if err != nil {
		return "", err
	}
	if out == nil {
		return "", errors.New("metadata key not found")
	}
	defer s.api.freeNative(s.alloc, out)
	return nativeString(out), nil
}

func parseClassNames(v string) ([]string, error) {
	v = strings.TrimSpace(v)
	if len(v) < 2 || v[0] != '{' || v[len(v)-1] != '}' {
		return nil, errors.New("expected a names map")
	}
	v = v[1 : len(v)-1]
	out := []string{}
	for i := 0; i < len(v); {
		for i < len(v) && (v[i] == ' ' || v[i] == ',') {
			i++
		}
		start := i
		for i < len(v) && v[i] >= '0' && v[i] <= '9' {
			i++
		}
		n, e := strconv.Atoi(v[start:i])
		if e != nil || n != len(out) {
			return nil, errors.New("class indexes must be contiguous from zero")
		}
		for i < len(v) && (v[i] == ' ' || v[i] == ':') {
			i++
		}
		if i >= len(v) || (v[i] != '\'' && v[i] != '"') {
			return nil, errors.New("class name must be quoted")
		}
		q := v[i]
		i++
		start = i
		for i < len(v) && v[i] != q {
			i++
		}
		if i >= len(v) {
			return nil, errors.New("unterminated class name")
		}
		out = append(out, v[start:i])
		i++
	}
	return out, nil
}

// InputSize returns the model input width and height.
func (s *Session) InputSize() (int, int) { return int(s.inputShape[3]), int(s.inputShape[2]) }

// ClassNames returns a copy of the model class names.
func (s *Session) ClassNames() []string { return append([]string(nil), s.classNames...) }

// Run executes the model on input and returns the output tensor and its shape.
func (s *Session) Run(input []float32) ([]float32, []int64, error) {
	s.lifeMu.Lock()
	if s.closed || s.session == nil {
		s.lifeMu.Unlock()
		return nil, nil, errors.New("session is closed")
	}
	s.runs.Add(1)
	s.lifeMu.Unlock()
	defer s.runs.Done()
	s.runMu.Lock()
	defer s.runMu.Unlock()
	w, h := s.InputSize()
	if len(input) != 3*w*h {
		return nil, nil, fmt.Errorf("input has %d floats, want %d", len(input), 3*w*h)
	}
	shape := []int64{1, 3, int64(h), int64(w)}
	var iv *ortValue
	st := s.api.createTensor(s.memoryInfo, unsafe.Pointer(&input[0]), uintptr(len(input))*unsafe.Sizeof(float32(0)), &shape[0], uintptr(len(shape)), ortFloatElementType, &iv)
	// ORT wraps input without copying it; keep it alive until Run has returned.
	defer runtime.KeepAlive(input)
	runtime.KeepAlive(shape)
	if iv != nil {
		defer s.api.releaseValue(iv)
	}
	if err := s.api.check(st); err != nil {
		return nil, nil, err
	}
	in, out := cString(s.inputName), cString(s.outputName)
	inNames, outNames := []*byte{&in[0]}, []*byte{&out[0]}
	inVals, outVals := []*ortValue{iv}, []*ortValue{nil}
	st = s.api.run(s.session, nil, &inNames[0], &inVals[0], 1, &outNames[0], 1, &outVals[0])
	runtime.KeepAlive(in)
	runtime.KeepAlive(out)
	runtime.KeepAlive(inNames)
	runtime.KeepAlive(outNames)
	runtime.KeepAlive(inVals)
	if outVals[0] != nil {
		defer s.api.releaseValue(outVals[0])
	}
	if err := s.api.check(st); err != nil {
		return nil, nil, err
	}
	ov := outVals[0]
	if ov == nil {
		return nil, nil, errors.New("null output")
	}
	var info *ortTensorShapeInfo
	st = s.api.getTensorTypeShape(ov, &info)
	if info != nil {
		defer s.api.releaseShapeInfo(info)
	}
	if err := s.api.check(st); err != nil {
		return nil, nil, err
	}
	if info == nil {
		return nil, nil, errors.New("null output tensor type and shape info")
	}
	var elementType int32
	if err := s.api.check(s.api.getTensorElemType(info, &elementType)); err != nil {
		return nil, nil, err
	}
	if elementType != ortFloatElementType {
		return nil, nil, fmt.Errorf("unsupported output element type %d", elementType)
	}
	dims, e := s.dimensions(info)
	if e != nil {
		return nil, nil, e
	}
	count := uint64(1)
	for _, d := range dims {
		if d <= 0 || uint64(d) > ^uint64(0)/count {
			return nil, nil, errors.New("invalid output tensor dimensions")
		}
		count *= uint64(d)
	}
	if count > uint64(int(^uint(0)>>1)) {
		return nil, nil, errors.New("output tensor is too large")
	}
	var p unsafe.Pointer
	if err := s.api.check(s.api.getTensorData(ov, &p)); err != nil {
		return nil, nil, err
	}
	if p == nil {
		return nil, nil, errors.New("null output tensor data")
	}
	return append([]float32(nil), unsafe.Slice((*float32)(p), int(count))...), dims, nil
}
