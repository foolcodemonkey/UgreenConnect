//go:build android

package main

import coreruntime "github.com/metacubex/mihomo/runtime"

func initAndroidProtectHook() {
	coreruntime.InitAndroidProtectHook()
}
