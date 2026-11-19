//go:build !android

package coreruntime

func StartAndroidTunBridge() {}

func ApplyAndroidTunBridgeAttach(fd int) error {
	return nil
}

func ApplyAndroidTunBridgeDetach() error {
	return nil
}
