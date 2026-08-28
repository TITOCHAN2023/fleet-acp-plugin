//go:build !darwin && !dragonfly && !freebsd && !linux && !netbsd && !openbsd && !windows

package main

import (
	"os"
	"os/exec"
	"time"
)

func configureProcessTree(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		terminateProcessTree(cmd)
		return nil
	}
	cmd.WaitDelay = 500 * time.Millisecond
}

func terminationSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}

func terminateProcessTree(cmd *exec.Cmd) {
	if cmd != nil && cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}
