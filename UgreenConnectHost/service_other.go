//go:build !windows

package main

import "fmt"

func handleServiceCommand(cfg config) (bool, error) {
	if cfg.serviceCommand == "" {
		return false, nil
	}
	return true, fmt.Errorf("service command %q is only supported on windows", cfg.serviceCommand)
}
