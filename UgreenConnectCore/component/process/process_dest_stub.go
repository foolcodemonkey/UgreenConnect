//go:build !android

package process

import "net/netip"

func findProcessNameWithDestOverride(_ string, _ netip.Addr, _ int, _ netip.Addr, _ int) (uint32, string, error) {
	return 0, "", ErrPlatformNotSupport
}
