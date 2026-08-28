package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	version           = "0.1.2"
	maxOneShotBytes   = 1 << 20
	maxConfigBytes    = 1 << 20
	maxACPFrameBytes  = 1 << 20
	maxACPOutputBytes = 512 << 10
	maxACPUpdates     = 4096
)

type request struct {
	Action string          `json:"action"`
	Input  json.RawMessage `json:"input"`
}

type response struct {
	OK     bool   `json:"ok"`
	Result any    `json:"result,omitempty"`
	Error  string `json:"error,omitempty"`
}

type profile struct {
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
}

type config struct {
	Profiles map[string]profile `json:"profiles"`
}

type configureInput struct {
	Profile string   `json:"profile"`
	Command string   `json:"command"`
	Args    []string `json:"args,omitempty"`
}

type delegateInput struct {
	Profile               string   `json:"profile"`
	CWD                   string   `json:"cwd"`
	Prompt                string   `json:"prompt"`
	AdditionalDirectories []string `json:"additional_directories,omitempty"`
	PermissionMode        string   `json:"permission_mode,omitempty"`
	TimeoutSeconds        int      `json:"timeout_seconds,omitempty"`
}

type rpcMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type acpRun struct {
	writer  io.Writer
	reader  *bufio.Reader
	updates []json.RawMessage
	text    strings.Builder
	bytes   int
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), terminationSignals()...)
	defer stop()
	runMain(ctx)
}

func runMain(ctx context.Context) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version", "--version", "-v":
			fmt.Println(version)
			return
		case "manifest":
			write(response{OK: true, Result: pluginManifest()})
			return
		}
	}
	var req request
	if err := decodeOneShot(os.Stdin, &req); err != nil {
		write(response{OK: false, Error: "invalid request: " + err.Error()})
		return
	}
	result, err := dispatch(ctx, req)
	if err != nil {
		write(response{OK: false, Error: err.Error()})
		return
	}
	write(response{OK: true, Result: result})
}

func pluginManifest() map[string]any {
	return map[string]any{
		"schema_version": 1,
		"id":             "fleet.acp",
		"name":           "Fleet ACP",
		"version":        version,
		"runtime":        "task",
		"actions":        []string{"configure", "profiles", "delegate"},
		"action_specs": map[string]any{
			"configure": map[string]string{"runtime": "task"},
			"profiles":  map[string]string{"runtime": "task"},
			"delegate":  map[string]string{"runtime": "task"},
		},
	}
}

func decodeOneShot(reader io.Reader, dst any) error {
	raw, err := io.ReadAll(io.LimitReader(reader, maxOneShotBytes+1))
	if err != nil {
		return err
	}
	if len(raw) > maxOneShotBytes {
		return fmt.Errorf("request exceeds %d bytes", maxOneShotBytes)
	}
	return decodeJSON(raw, dst)
}

func decodeJSON(raw []byte, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
}

func dispatch(ctx context.Context, req request) (any, error) {
	switch req.Action {
	case "configure":
		var in configureInput
		if err := json.Unmarshal(req.Input, &in); err != nil {
			return nil, err
		}
		return configure(in)
	case "profiles":
		cfg, err := loadConfig()
		if err != nil {
			return nil, err
		}
		return cfg.Profiles, nil
	case "delegate":
		var in delegateInput
		if err := json.Unmarshal(req.Input, &in); err != nil {
			return nil, err
		}
		return delegate(ctx, in)
	default:
		return nil, fmt.Errorf("unknown action %q", req.Action)
	}
}

func configure(in configureInput) (any, error) {
	name, err := cleanName(in.Profile)
	if err != nil {
		return nil, err
	}
	in.Command = strings.TrimSpace(in.Command)
	if in.Command == "" {
		return nil, errors.New("command required")
	}
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	cfg.Profiles[name] = profile{Command: in.Command, Args: append([]string(nil), in.Args...)}
	if err := saveConfig(cfg); err != nil {
		return nil, err
	}
	return map[string]any{"profile": name, "command": in.Command, "args": in.Args}, nil
}

func delegate(parent context.Context, in delegateInput) (any, error) {
	name, err := cleanName(in.Profile)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Prompt) == "" {
		return nil, errors.New("prompt required")
	}
	if !filepath.IsAbs(in.CWD) {
		return nil, errors.New("cwd must be an absolute path")
	}
	for _, dir := range in.AdditionalDirectories {
		if !filepath.IsAbs(dir) {
			return nil, fmt.Errorf("additional directory must be absolute: %s", dir)
		}
	}
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	p, ok := cfg.Profiles[name]
	if !ok {
		return nil, fmt.Errorf("profile %q is not configured", name)
	}
	timeout := in.TimeoutSeconds
	if timeout <= 0 {
		timeout = 900
	}
	if timeout > 3600 {
		timeout = 3600
	}
	ctx, cancel := context.WithTimeout(parent, time.Duration(timeout)*time.Second)
	defer cancel()
	return runACP(ctx, p, in)
}

func runACP(ctx context.Context, p profile, in delegateInput) (map[string]any, error) {
	cmd := exec.CommandContext(ctx, p.Command, p.Args...)
	configureProcessTree(cmd)
	cmd.Dir = in.CWD
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start ACP agent: %w", err)
	}

	var stderrText strings.Builder
	var stderrMu sync.Mutex
	go func() {
		buffer := make([]byte, 32<<10)
		for {
			n, readErr := stderr.Read(buffer)
			if n > 0 {
				stderrMu.Lock()
				if remaining := (64 << 10) - stderrText.Len(); remaining > 0 {
					if n < remaining {
						remaining = n
					}
					stderrText.Write(buffer[:remaining])
				}
				stderrMu.Unlock()
			}
			if readErr != nil {
				return
			}
		}
	}()

	r := &acpRun{writer: stdin, reader: bufio.NewReaderSize(stdout, maxACPFrameBytes+1)}
	initParams := map[string]any{
		"protocolVersion": 1,
		"clientCapabilities": map[string]any{
			"fs":       map[string]bool{"readTextFile": false, "writeTextFile": false},
			"terminal": false,
		},
		"clientInfo": map[string]string{"name": "fleet-acp-plugin", "title": "Fleet ACP Plugin", "version": version},
	}
	var initialized struct {
		ProtocolVersion int `json:"protocolVersion"`
	}
	if err := r.call(ctx, 1, "initialize", initParams, &initialized, in.PermissionMode); err != nil {
		cancelProcess(cmd, stdin)
		return nil, withStderr(err, &stderrMu, &stderrText)
	}
	if initialized.ProtocolVersion != 1 {
		cancelProcess(cmd, stdin)
		return nil, fmt.Errorf("ACP protocol version %d is not supported", initialized.ProtocolVersion)
	}
	newParams := map[string]any{"cwd": in.CWD, "mcpServers": []any{}}
	if len(in.AdditionalDirectories) > 0 {
		newParams["additionalDirectories"] = in.AdditionalDirectories
	}
	var session struct {
		SessionID string `json:"sessionId"`
	}
	if err := r.call(ctx, 2, "session/new", newParams, &session, in.PermissionMode); err != nil {
		cancelProcess(cmd, stdin)
		return nil, withStderr(err, &stderrMu, &stderrText)
	}
	if session.SessionID == "" {
		cancelProcess(cmd, stdin)
		return nil, errors.New("ACP agent returned an empty sessionId")
	}
	var promptResult struct {
		StopReason string `json:"stopReason"`
	}
	err = r.call(ctx, 3, "session/prompt", map[string]any{
		"sessionId": session.SessionID,
		"prompt":    []any{map[string]any{"type": "text", "text": in.Prompt}},
	}, &promptResult, in.PermissionMode)
	cancelProcess(cmd, stdin)
	if err != nil {
		return nil, withStderr(err, &stderrMu, &stderrText)
	}
	return map[string]any{
		"session_id":  session.SessionID,
		"stop_reason": promptResult.StopReason,
		"text":        r.text.String(),
		"updates":     r.updates,
	}, nil
}

func (r *acpRun) call(ctx context.Context, id int, method string, params any, out any, permissionMode string) error {
	if err := r.writeRPC(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		return err
	}
	want := fmt.Sprintf("%d", id)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		var msg rpcMessage
		if err := r.readRPC(&msg); err != nil {
			return fmt.Errorf("ACP transport closed: %w", err)
		}
		if msg.Method == "session/update" {
			if err := r.captureUpdate(msg.Params); err != nil {
				return err
			}
			continue
		}
		if msg.Method == "session/request_permission" && len(msg.ID) > 0 {
			if err := r.replyPermission(msg, permissionMode); err != nil {
				return err
			}
			continue
		}
		if msg.Method != "" && len(msg.ID) > 0 {
			if err := r.writeRPC(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(msg.ID), "error": map[string]any{"code": -32601, "message": "method not supported by Fleet ACP client"}}); err != nil {
				return err
			}
			continue
		}
		if string(msg.ID) != want {
			continue
		}
		if msg.Error != nil {
			return fmt.Errorf("ACP %s error %d: %s", method, msg.Error.Code, msg.Error.Message)
		}
		if len(msg.Result) == 0 {
			return fmt.Errorf("ACP %s returned no result", method)
		}
		if err := json.Unmarshal(msg.Result, out); err != nil {
			return fmt.Errorf("decode ACP %s result: %w", method, err)
		}
		return nil
	}
}

func (r *acpRun) writeRPC(value any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(encoded) > maxACPFrameBytes {
		return fmt.Errorf("ACP frame exceeds %d bytes", maxACPFrameBytes)
	}
	encoded = append(encoded, '\n')
	written, err := r.writer.Write(encoded)
	if err == nil && written != len(encoded) {
		return io.ErrShortWrite
	}
	return err
}

func (r *acpRun) readRPC(dst any) error {
	line, err := r.reader.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return fmt.Errorf("ACP frame exceeds %d bytes", maxACPFrameBytes)
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	line = bytes.TrimSuffix(line, []byte{'\n'})
	line = bytes.TrimSuffix(line, []byte{'\r'})
	if len(line) == 0 {
		if errors.Is(err, io.EOF) {
			return io.EOF
		}
		return errors.New("empty ACP frame")
	}
	if len(line) > maxACPFrameBytes {
		return fmt.Errorf("ACP frame exceeds %d bytes", maxACPFrameBytes)
	}
	return decodeJSON(line, dst)
}

func (r *acpRun) captureUpdate(raw json.RawMessage) error {
	var p struct {
		Update struct {
			SessionUpdate string                      `json:"sessionUpdate"`
			Content       struct{ Type, Text string } `json:"content"`
		} `json:"update"`
	}
	text := ""
	if json.Unmarshal(raw, &p) == nil && p.Update.SessionUpdate == "agent_message_chunk" && p.Update.Content.Type == "text" {
		text = p.Update.Content.Text
	}
	additional := len(raw) + len(text)
	if len(r.updates) >= maxACPUpdates || additional > maxACPOutputBytes-r.bytes {
		return fmt.Errorf("ACP output exceeds %d bytes or %d updates", maxACPOutputBytes, maxACPUpdates)
	}
	copyRaw := append(json.RawMessage(nil), raw...)
	r.updates = append(r.updates, copyRaw)
	r.text.WriteString(text)
	r.bytes += additional
	return nil
}

func (r *acpRun) replyPermission(msg rpcMessage, mode string) error {
	var p struct {
		Options []struct{ OptionID, Kind string } `json:"options"`
	}
	if err := json.Unmarshal(msg.Params, &p); err != nil {
		return err
	}
	selected := ""
	want := "reject_once"
	if mode == "allow_once" {
		want = "allow_once"
	}
	for _, option := range p.Options {
		if option.Kind == want {
			selected = option.OptionID
			break
		}
	}
	var outcome any = map[string]any{"outcome": "cancelled"}
	if selected != "" {
		outcome = map[string]any{"outcome": "selected", "optionId": selected}
	}
	return r.writeRPC(map[string]any{"jsonrpc": "2.0", "id": json.RawMessage(msg.ID), "result": map[string]any{"outcome": outcome}})
}

func cleanName(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		s = "default"
	}
	if len(s) > 64 {
		return "", errors.New("profile name too long")
	}
	for _, r := range s {
		if !(r == '-' || r == '_' || r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return "", errors.New("profile may contain only letters, numbers, dot, dash, and underscore")
		}
	}
	return s, nil
}

func dataDir() (string, error) {
	if dir := strings.TrimSpace(os.Getenv("FLEET_PLUGIN_DATA_DIR")); dir != "" {
		return dir, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "fleet-acp-plugin"), nil
}

func configPath() (string, error) {
	dir, err := dataDir()
	return filepath.Join(dir, "config.json"), err
}

func loadConfig() (config, error) {
	cfg := config{Profiles: map[string]profile{}}
	path, err := configPath()
	if err != nil {
		return cfg, err
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	defer file.Close()
	b, err := io.ReadAll(io.LimitReader(file, maxConfigBytes+1))
	if err != nil {
		return cfg, err
	}
	if len(b) > maxConfigBytes {
		return cfg, fmt.Errorf("config exceeds %d bytes", maxConfigBytes)
	}
	if err := decodeJSON(b, &cfg); err != nil {
		return cfg, err
	}
	if cfg.Profiles == nil {
		cfg.Profiles = map[string]profile{}
	}
	return cfg, nil
}

func saveConfig(cfg config) error {
	path, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	if len(b) > maxConfigBytes {
		return fmt.Errorf("config exceeds %d bytes", maxConfigBytes)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		_ = os.Remove(path)
	}
	return os.Rename(tmp, path)
}

func cancelProcess(cmd *exec.Cmd, stdin io.Closer) {
	_ = stdin.Close()
	terminateProcessTree(cmd)
	_ = cmd.Wait()
}

func withStderr(err error, mu *sync.Mutex, text *strings.Builder) error {
	mu.Lock()
	defer mu.Unlock()
	s := strings.TrimSpace(text.String())
	if s == "" {
		return err
	}
	return fmt.Errorf("%w: %s", err, s)
}

func write(v response) { _ = json.NewEncoder(os.Stdout).Encode(v) }
