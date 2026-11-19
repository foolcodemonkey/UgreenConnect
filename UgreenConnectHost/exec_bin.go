package main

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

func execCommandContext(ctx context.Context, bin string, args ...string) *exec.Cmd {
	if runtime.GOOS == "android" {
		full := append([]string{bin}, args...)
		if os.Getenv("UGREENCONNECT_EXEC_LOG") == "1" {
			hostDebugf("exec: /system/bin/linker64 %s", strings.Join(full, " "))
		}
		return exec.CommandContext(ctx, "/system/bin/linker64", full...)
	}
	return exec.CommandContext(ctx, bin, args...)
}

// execBin starts a native binary. On Android, ELF payloads must be launched via linker64.
func execBin(bin string, args ...string) *exec.Cmd {
	return execCommandContext(context.Background(), bin, args...)
}
