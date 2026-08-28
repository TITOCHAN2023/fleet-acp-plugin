# Fleet ACP Plugin

An MIT-licensed Fleet plugin that lets a Fleet Tool operator delegate one task to any local coding agent that implements [Agent Client Protocol v1](https://agentclientprotocol.com/).

The plugin is a client bridge, not an AI agent. You install an ACP-compatible agent separately on the remote machine, register its stdio command as a profile, then delegate a prompt through Fleet.

Fleet runs this plugin through the existing one-request/one-response task ABI. The manifest declares `runtime: task`; ACP is intentionally not a peer session and does not depend on Fleet's direct transport.

## Fleet actions

- `configure`: save an ACP executable and arguments under a named profile.
- `profiles`: list configured profiles.
- `delegate`: start the configured ACP agent, run `initialize` → `session/new` → `session/prompt`, collect `session/update` messages, and return the final text and structured updates.

Example request on stdin:

```json
{"action":"configure","input":{"profile":"default","command":"my-agent-acp","args":[]}}
```

```json
{"action":"delegate","input":{"profile":"default","cwd":"/absolute/project","prompt":"Run the tests and fix the failure","permission_mode":"allow_once"}}
```

`permission_mode` defaults to rejecting nested ACP tool permissions. `allow_once` selects only an ACP option explicitly marked `allow_once`; it never grants a remembered permission. Fleet's own device permit/confirmation still applies before the plugin action starts.

ACP stdio is newline-delimited JSON-RPC. Version 0.1.2 rejects inbound or outbound frames larger than 1 MiB, rejects one-shot Fleet requests or configuration files larger than 1 MiB, and fails the delegate action once collected ACP output exceeds 512 KiB or 4096 updates. Limits are hard errors rather than silent truncation. Cancellation propagates SIGINT/SIGTERM into the delegate context before terminating the ACP process tree (a process group on Unix and `taskkill /T` from the fixed System32 path on Windows), so nested ACP tools cannot survive Fleet shutdown. Stderr is drained continuously while only the first 64 KiB is retained for diagnostics.

## Standalone

```bash
go build ./...
go test ./...
./fleet-acp-plugin manifest
```

Build six stripped release binaries without embedding mutable Git worktree
metadata, and write their SHA-256 checksum manifest:

```bash
sh scripts/build.sh
```

Windows PowerShell may use `scripts/build.ps1`. Before changing registry
digests, verify that two clean builds are byte-for-byte identical:

```bash
sh scripts/verify-reproducible.sh
```

Fleet supplies `FLEET_PLUGIN_DATA_DIR`, so profile configuration stays inside the plugin's private data directory.

## License

MIT
