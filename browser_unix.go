//go:build darwin || linux

package main

import (
	"context"
	"os/exec"
	"runtime"
)

func openBrowser(ctx context.Context, address string) error {
	command := "xdg-open"
	if runtime.GOOS == "darwin" {
		command = "/usr/bin/open"
	}
	return exec.CommandContext(ctx, command, address).Run()
}
