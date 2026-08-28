//go:build windows

package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

const (
	createNewProcessGroup = 0x00000200
	processStopGrace      = 500 * time.Millisecond
)

func configureProcessTree(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup}
	cmd.Cancel = func() error {
		terminateProcessTree(cmd)
		return nil
	}
	cmd.WaitDelay = processStopGrace * 2
}

func terminationSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}

func terminateProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return
	}
	systemRoot := os.Getenv("SystemRoot")
	taskkill := filepath.Join(systemRoot, "System32", "taskkill.exe")
	if systemRoot != "" && filepath.IsAbs(taskkill) {
		info, err := os.Stat(taskkill)
		if err != nil || info.IsDir() {
			_ = cmd.Process.Kill()
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), processStopGrace)
		defer cancel()
		killer := exec.CommandContext(ctx, taskkill, "/PID", strconv.Itoa(cmd.Process.Pid), "/T", "/F")
		if killer.Run() == nil {
			return
		}
	}
	_ = cmd.Process.Kill()
}
