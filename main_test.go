package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConfigureRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FLEET_PLUGIN_DATA_DIR", dir)
	if _, err := configure(configureInput{Profile: "codex", Command: "codex-acp", Args: []string{"--stdio"}}); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Profiles["codex"].Command != "codex-acp" {
		t.Fatalf("bad config: %#v", cfg)
	}
	info, err := os.Stat(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("config permissions too broad: %o", info.Mode().Perm())
	}
}

func TestConfigDecoderHasHardLimit(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FLEET_PLUGIN_DATA_DIR", dir)
	if err := os.WriteFile(filepath.Join(dir, "config.json"), bytes.Repeat([]byte{'x'}, maxConfigBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadConfig(); err == nil || !strings.Contains(err.Error(), "config exceeds") {
		t.Fatalf("oversized config error = %v", err)
	}
}

func TestCleanName(t *testing.T) {
	if got, err := cleanName(""); err != nil || got != "default" {
		t.Fatalf("got %q %v", got, err)
	}
	if _, err := cleanName("../bad"); err == nil {
		t.Fatal("expected invalid profile")
	}
}

func TestCaptureText(t *testing.T) {
	r := &acpRun{}
	if err := r.captureUpdate(json.RawMessage(`{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hello"}}}`)); err != nil {
		t.Fatal(err)
	}
	if r.text.String() != "hello" {
		t.Fatalf("text=%q", r.text.String())
	}
}

func TestCaptureUpdateRejectsOutputOverflow(t *testing.T) {
	r := &acpRun{}
	raw, err := json.Marshal(map[string]any{
		"sessionId": "s",
		"update": map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": strings.Repeat("x", maxACPOutputBytes)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.captureUpdate(raw); err == nil {
		t.Fatal("oversized ACP output was accepted")
	}
	if len(r.updates) != 0 || r.text.Len() != 0 || r.bytes != 0 {
		t.Fatalf("overflow mutated output: updates=%d text=%d bytes=%d", len(r.updates), r.text.Len(), r.bytes)
	}
}

func TestCaptureUpdateRejectsTooManyFrames(t *testing.T) {
	r := &acpRun{}
	for i := 0; i < maxACPUpdates; i++ {
		if err := r.captureUpdate(json.RawMessage(`{}`)); err != nil {
			t.Fatalf("update %d: %v", i, err)
		}
	}
	if err := r.captureUpdate(json.RawMessage(`{}`)); err == nil {
		t.Fatal("update count overflow was accepted")
	}
}

func TestACPFrameLimits(t *testing.T) {
	oversized := append(bytes.Repeat([]byte{'x'}, maxACPFrameBytes+1), '\n')
	r := &acpRun{reader: bufio.NewReaderSize(bytes.NewReader(oversized), maxACPFrameBytes+1)}
	var message rpcMessage
	if err := r.readRPC(&message); err == nil || !strings.Contains(err.Error(), "frame exceeds") {
		t.Fatalf("oversized inbound frame error = %v", err)
	}

	var output bytes.Buffer
	r = &acpRun{writer: &output}
	if err := r.writeRPC(map[string]string{"value": strings.Repeat("x", maxACPFrameBytes)}); err == nil || !strings.Contains(err.Error(), "frame exceeds") {
		t.Fatalf("oversized outbound frame error = %v", err)
	}
}

func TestOneShotDecoderHasHardLimitAndSingleValue(t *testing.T) {
	var req request
	if err := decodeOneShot(bytes.NewReader(bytes.Repeat([]byte{'x'}, maxOneShotBytes+1)), &req); err == nil {
		t.Fatal("oversized one-shot request was accepted")
	}
	if err := decodeOneShot(strings.NewReader(`{"action":"profiles","input":{}} {}`), &req); err == nil {
		t.Fatal("multiple one-shot JSON values were accepted")
	}
}

func TestManifestDeclaresLegacyTaskRuntime(t *testing.T) {
	manifest := pluginManifest()
	if manifest["schema_version"] != 1 || manifest["version"] != version || manifest["runtime"] != "task" {
		t.Fatalf("manifest = %#v", manifest)
	}
	raw, err := os.ReadFile("fleet-plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	var fileManifest map[string]any
	if err := json.Unmarshal(raw, &fileManifest); err != nil {
		t.Fatal(err)
	}
	if fileManifest["schema_version"] != float64(1) || fileManifest["version"] != version || fileManifest["runtime"] != "task" {
		t.Fatalf("fleet-plugin.json = %#v", fileManifest)
	}
}

func TestACPHelper(t *testing.T) {
	if os.Getenv("FLEET_ACP_TEST_HELPER") != "1" {
		return
	}
	dec := json.NewDecoder(os.Stdin)
	enc := json.NewEncoder(os.Stdout)
	for {
		var msg map[string]any
		if err := dec.Decode(&msg); err != nil {
			return
		}
		id := msg["id"]
		switch msg["method"] {
		case "initialize":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{}}})
		case "session/new":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"sessionId": "session-test"}})
		case "session/prompt":
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "method": "session/update", "params": map[string]any{"sessionId": "session-test", "update": map[string]any{"sessionUpdate": "agent_message_chunk", "content": map[string]any{"type": "text", "text": "fixed"}}}})
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": 91, "method": "session/request_permission", "params": map[string]any{"sessionId": "session-test", "toolCall": map[string]any{"toolCallId": "tool-1"}, "options": []any{map[string]any{"optionId": "yes", "name": "Allow once", "kind": "allow_once"}, map[string]any{"optionId": "no", "name": "Reject", "kind": "reject_once"}}}})
			var permission map[string]any
			if err := dec.Decode(&permission); err != nil {
				os.Exit(2)
			}
			result, _ := permission["result"].(map[string]any)
			outcome, _ := result["outcome"].(map[string]any)
			if outcome["outcome"] != "selected" || outcome["optionId"] != "yes" {
				os.Exit(3)
			}
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "result": map[string]any{"stopReason": "end_turn"}})
		}
	}
}

func TestRunACPProtocolTurn(t *testing.T) {
	t.Setenv("FLEET_ACP_TEST_HELPER", "1")
	cwd := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result, err := runACP(ctx, profile{Command: os.Args[0], Args: []string{"-test.run=TestACPHelper"}}, delegateInput{
		CWD: cwd, Prompt: "fix it", PermissionMode: "allow_once",
	})
	if err != nil {
		t.Fatal(err)
	}
	if result["session_id"] != "session-test" || result["text"] != "fixed" || result["stop_reason"] != "end_turn" {
		t.Fatalf("result=%#v", result)
	}
}
