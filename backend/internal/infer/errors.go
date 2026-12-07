package infer

import "errors"

// ErrProviderUnavailable reports an execution provider the platform lacks.
var ErrProviderUnavailable = errors.New("execution provider unavailable on this platform")
