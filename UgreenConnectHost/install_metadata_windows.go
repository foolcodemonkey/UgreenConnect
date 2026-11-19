//go:build windows

package main

import (
	"strings"

	"golang.org/x/sys/windows/registry"
)

const ugreenConnectRegistryPath = `Software\UgreenConnect`

func readSelectedWindowsEnvironment() string {
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, ugreenConnectRegistryPath, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()
	value, _, err := key.GetStringValue("SelectedEnvironment")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(value)
}
