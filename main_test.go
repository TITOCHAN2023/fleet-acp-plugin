package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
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
	r.captureUpdate(json.RawMessage(`{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hello"}}}`))
	if r.text.String() != "hello" {
		t.Fatalf("text=%q", r.text.String())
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
