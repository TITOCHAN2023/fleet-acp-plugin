//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package main

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestProcessTreeGrandchildHelper(t *testing.T) {
	if os.Getenv("FLEET_ACP_TREE_GRANDCHILD") != "1" {
		return
	}
	time.Sleep(time.Hour)
}

func TestProcessTreeParentHelper(t *testing.T) {
	if os.Getenv("FLEET_ACP_TREE_PARENT") != "1" {
		return
	}
	child := exec.Command(os.Args[0], "-test.run=TestProcessTreeGrandchildHelper")
	child.Env = append(os.Environ(), "FLEET_ACP_TREE_GRANDCHILD=1")
	if err := child.Start(); err != nil {
		os.Exit(2)
	}
	pidFile := os.Getenv("FLEET_ACP_TREE_PID_FILE")
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(child.Process.Pid)), 0o600); err != nil {
		_ = child.Process.Kill()
		os.Exit(3)
	}
	time.Sleep(time.Hour)
}

func TestCancelProcessKillsDescendants(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	cmd := exec.CommandContext(context.Background(), os.Args[0], "-test.run=TestProcessTreeParentHelper")
	cmd.Env = append(os.Environ(), "FLEET_ACP_TREE_PARENT=1", "FLEET_ACP_TREE_PID_FILE="+pidFile)
	configureProcessTree(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}

	var childPID int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(pidFile)
		if err == nil {
			childPID, err = strconv.Atoi(strings.TrimSpace(string(raw)))
			if err == nil && childPID > 0 {
				break
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	if childPID <= 0 {
		terminateProcessTree(cmd)
		_ = cmd.Wait()
		t.Fatal("grandchild did not start")
	}

	cancelProcess(cmd, io.NopCloser(strings.NewReader("")))
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		err := syscall.Kill(childPID, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = syscall.Kill(childPID, syscall.SIGKILL)
	t.Fatalf("grandchild process %d survived cancellation", childPID)
}
