# agent-forge (workflow plugin)

agent-forge is a minimal meta-workflow that invokes Looper to create or update agent plugins from a URL.
It does not fetch or parse the URL itself. The URL is passed to the bootstrap agent as prompt input.

## Why this is minimal

- No document fetching or normalization in the plugin.
- The agent performs all interpretation and implementation.
- The plugin only orchestrates a Looper run with a URL prompt.

## Install (project scope)

```bash
looper plugin install ./plugins/agent-forge --scope project
```

## Configure

Put this in `.looper/looper.toml`:

```toml
workflow = "agent-forge"

[workflows.agent-forge]
url = "https://docs.vendor.com/agent"
agent_name = "acme-agent"        # use the agent's real name
agent_type = "acme-agent"
agent_display_name = "Acme Agent"
output_dir = "./plugins"
mode = "create"          # create | update
max_iterations = 1
install_scope = "project" # optional: project | user
```

Then run:

```bash
looper run
```

## Settings

Settings are read from `[workflows.agent-forge]`. If the same keys are present in
`[plugins.agent-forge]`, those values override workflow settings.

- `url` (required) - Documentation URL passed to the agent.
- `agent_name` (required) - Plugin name to create/update (use the agent’s real name).
- `agent_type` (optional) - Agent type (defaults to `agent_name`).
- `agent_display_name` (optional) - Human-facing name used in prompts/README.
- `output_dir` (optional) - Where to create the plugin (defaults to `<work_dir>/plugins`).
- `mode` (optional) - `create` or `update` (defaults to `create`).
- `max_iterations` (optional) - Looper iterations for the meta-run (defaults to `1`).
- `install_scope` (optional) - If set, the prompt instructs install after validation.
- `prompt_extra` (optional) - Extra instructions appended to the prompt.
- `looper_bin` (optional) - Override Looper binary path (defaults to `looper`).
- `allow_placeholder_name` (optional) - Set to `true` to allow placeholder names like `example-agent`.

## Behavior notes

- The plugin forces `LOOPER_WORKFLOW=traditional` for the child Looper run to avoid recursion.
- A temporary todo/schema/log directory is used so existing project tasks are not modified.
- The agent is expected to fetch the URL if needed and implement the plugin.
- The plugin writes `AGENT.json` in the temp workspace to preserve source inputs.

## Example

See `plugins/agent-forge/looper.toml.example`.
