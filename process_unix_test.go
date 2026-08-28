//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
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

func TestSignalAwareMainHelper(t *testing.T) {
	if os.Getenv("FLEET_ACP_SIGNAL_MAIN") != "1" {
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), terminationSignals()...)
	defer stop()
	runMain(ctx)
}

func TestSignalACPChildHelper(t *testing.T) {
	if os.Getenv("FLEET_ACP_SIGNAL_CHILD") != "1" {
		return
	}
	if err := os.WriteFile(os.Getenv("FLEET_ACP_SIGNAL_PID_FILE"), []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		os.Exit(2)
	}
	decoder := json.NewDecoder(os.Stdin)
	encoder := json.NewEncoder(os.Stdout)
	for {
		var message map[string]any
		if decoder.Decode(&message) != nil {
			return
		}
		id := message["id"]
		switch message["method"] {
		case "initialize":
			_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"protocolVersion": 1}})
		case "session/new":
			_ = encoder.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"sessionId": "signal-test"}})
		case "session/prompt":
			time.Sleep(time.Hour)
		}
	}
}

func TestSIGTERMToWrapperCleansIndependentACPProcessGroup(t *testing.T) {
	root := t.TempDir()
	pidFile := filepath.Join(root, "acp.pid")
	config := fmt.Sprintf(`{"profiles":{"default":{"command":%q,"args":["-test.run=TestSignalACPChildHelper"]}}}`, os.Args[0])
	if err := os.WriteFile(filepath.Join(root, "config.json"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	request := fmt.Sprintf(`{"action":"delegate","input":{"profile":"default","cwd":%q,"prompt":"hang","timeout_seconds":60}}`, root)
	cmd := exec.Command(os.Args[0], "-test.run=TestSignalAwareMainHelper")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Env = append(os.Environ(),
		"FLEET_ACP_SIGNAL_MAIN=1",
		"FLEET_ACP_SIGNAL_CHILD=1",
		"FLEET_ACP_SIGNAL_PID_FILE="+pidFile,
		"FLEET_PLUGIN_DATA_DIR="+root,
	)
	cmd.Stdin = strings.NewReader(request)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	childPID := waitPIDFile(t, pidFile, 3*time.Second)
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		t.Fatal("SIGTERM-aware wrapper did not exit")
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(childPID, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = syscall.Kill(childPID, syscall.SIGKILL)
	t.Fatalf("independent ACP process group leader %d survived wrapper SIGTERM", childPID)
}

func waitPIDFile(t *testing.T, path string, timeout time.Duration) int {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		raw, err := os.ReadFile(path)
		if err == nil {
			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(raw)))
			if parseErr == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("process pid was not recorded")
	return 0
}
