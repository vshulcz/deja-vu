package harness

import "fmt"

// CustomSpec adapts a non-standard harness integration (multi-file installers,
// comment-preserving JSONC editors, patch layers, or manifest-backed plugins)
// onto the uniform Spec contract without losing target-specific behavior.
type CustomSpec struct {
	HarnessName   string
	Path          string
	PathFn        func() string
	DetectFn      func(path string) (DetectResult, error)
	ProbeFn       func(path string) (ProbeResult, error)
	WireFn        func() (WireResult, error)
	UnwireFn      func() (UnwireResult, error)
	HasDupesProbe bool
}

// Name returns the canonical harness identifier.
func (s *CustomSpec) Name() string {
	return s.HarnessName
}

// TargetPath resolves the dynamic path callback when set, otherwise Path.
func (s *CustomSpec) TargetPath() string {
	if s.PathFn != nil {
		return s.PathFn()
	}
	return s.Path
}

// Detect reports whether the target exists using DetectFn or default detectPath.
func (s *CustomSpec) Detect() (DetectResult, error) {
	path := s.TargetPath()
	if path == "" {
		return DetectResult{}, fmt.Errorf("custom spec %q has empty TargetPath", s.HarnessName)
	}
	if s.DetectFn != nil {
		return s.DetectFn(path)
	}
	return detectPath(path)
}

// Probe evaluates wiring state via ProbeFn and backfills TargetPath when empty.
func (s *CustomSpec) Probe() (ProbeResult, error) {
	path := s.TargetPath()
	if s.ProbeFn == nil {
		return ProbeResult{Path: path}, fmt.Errorf("custom spec %q has nil ProbeFn", s.HarnessName)
	}
	res, err := s.ProbeFn(path)
	if res.Path == "" {
		res.Path = path
	}
	return res, err
}

// Wire runs WireFn and backfills TargetPath when empty.
func (s *CustomSpec) Wire() (WireResult, error) {
	path := s.TargetPath()
	if s.WireFn == nil {
		return WireResult{Path: path}, fmt.Errorf("custom spec %q has nil WireFn", s.HarnessName)
	}
	res, err := s.WireFn()
	if res.Path == "" {
		res.Path = path
	}
	return res, err
}

// Unwire runs UnwireFn and backfills TargetPath when empty.
func (s *CustomSpec) Unwire() (UnwireResult, error) {
	path := s.TargetPath()
	if s.UnwireFn == nil {
		return UnwireResult{Path: path}, fmt.Errorf("custom spec %q has nil UnwireFn", s.HarnessName)
	}
	res, err := s.UnwireFn()
	if res.Path == "" {
		res.Path = path
	}
	return res, err
}
