//go:build !windows

package tun

func (m *defaultInterfaceMonitor) startPlatformNetworkPolling() {}

func (m *defaultInterfaceMonitor) stopPlatformNetworkPolling() {}
