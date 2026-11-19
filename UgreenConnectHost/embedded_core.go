//go:build !android

package main

import "errors"

func startEmbeddedCoreRuntime(cfg config, kind controllerKind, addr string) (embeddedCoreRuntime, error) {
	return nil, errors.New("embedded core runtime is not available on this platform")
}
