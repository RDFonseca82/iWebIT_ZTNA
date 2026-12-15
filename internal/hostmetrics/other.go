//go:build !linux

package hostmetrics

// Sample is intentionally empty on non-Linux targets. The gateway release is
// Linux, while this fallback keeps shared packages portable for tooling/tests.
type Sample struct{}

type Sampler struct{}

func (s *Sampler) Sample() Sample { return Sample{} }
