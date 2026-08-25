# Fleet ACP Plugin

An MIT-licensed Fleet plugin that lets a Fleet Tool operator delegate one task to any local coding agent that implements [Agent Client Protocol v1](https://agentclientprotocol.com/).

The plugin is a client bridge, not an AI agent. You install an ACP-compatible agent separately on the remote machine, register its stdio command as a profile, then delegate a prompt through Fleet.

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

## Standalone

```bash
go build ./...
go test ./...
./fleet-acp-plugin manifest
```

Fleet supplies `FLEET_PLUGIN_DATA_DIR`, so profile configuration stays inside the plugin's private data directory.

## License

MIT
