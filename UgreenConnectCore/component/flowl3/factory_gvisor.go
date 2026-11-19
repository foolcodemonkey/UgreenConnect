//go:build with_gvisor

package flowl3

func buildAvailable() bool {
	return true
}

func newBuildEngine(config Config) (Engine, error) {
	return newGVisorEngine(config)
}
