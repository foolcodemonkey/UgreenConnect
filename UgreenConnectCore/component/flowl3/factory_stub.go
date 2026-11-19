//go:build !with_gvisor

package flowl3

func buildAvailable() bool {
	return false
}

func newBuildEngine(Config) (Engine, error) {
	return nil, ErrNotAvailable
}
