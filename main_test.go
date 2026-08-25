package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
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
