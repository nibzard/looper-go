# OpenCode (opencode) Plugin

Runs OpenCode (`opencode`) as a Looper agent by shelling out to the CLI.

## Requirements
- `opencode` CLI installed and on `PATH`.
- Auth configured (for example, `opencode auth login`).
- Network access to provider APIs.

## Installation
```bash
looper plugin install ./plugins/opencode --scope project
```

## Configure
```toml
[agents.opencode]
binary = "opencode"
# model = "provider/model"

[roles]
iter = "opencode"
```

## Runtime Behavior
The adapter reads a JSON-RPC `run` request from stdin, invokes `opencode run`, and returns a JSON-RPC response.

Prompt extraction:
- `params.prompt` or `params.input`
- `params.messages` (joined as `role: content`)
- `params.context` variants

CLI mapping:
- `model` -> `--model`
- `format` -> `--format`
- `cli_args` -> appended to the command
- `work_dir`/`cwd` -> process working directory
- `timeout_seconds`, `timeout_ms`, `timeout` -> process timeout

## Plugin Environment Variables
- `OPENCODE_BIN` (default `opencode`)
- `OPENCODE_TIMEOUT_SECONDS` (default `120`)
- `OPENCODE_PROMPT_FORMAT` (`arg` or `stdin`)

## OpenCode Environment Variables
OpenCode reads config and auth from its own files and environment variables. Common options include:
- `OPENCODE_CONFIG`
- `OPENCODE_CONFIG_DIR`
- `OPENCODE_CONFIG_CONTENT`
- `OPENCODE_PERMISSION`
- `OPENCODE_SERVER_USERNAME`
- `OPENCODE_SERVER_PASSWORD`

Provider API keys (for example `OPENAI_API_KEY`, `ANTHROPIC_API_KEY`) are handled by OpenCode itself.

## JSON-RPC Example
```bash
echo '{"jsonrpc":"2.0","id":1,"method":"run","params":{"prompt":"Summarize this repo","model":"provider/model"}}' | ./bin/opencode
```

## License
MIT
