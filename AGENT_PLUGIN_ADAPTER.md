# Agent Plugin Adapter Guide

This guide defines a minimal, stable adapter contract for Looper agent plugins. The adapter is the
only code Looper executes, so it must be reliable, predictable, and strict about JSON-RPC.

**Goals**
- Keep JSON-RPC stdout clean (no extra logs on stdout).
- Convert Looper `run` requests into a single vendor CLI/API call.
- Return a structured result even on failure.

**Required Behavior**
1. Read exactly one JSON-RPC request from stdin.
2. Support `method: "run"` and return a JSON-RPC response on stdout.
3. Treat any non-JSON stdout as a protocol violation.
4. Exit cleanly after writing the response.

**Recommended Response Shape**
- `task_id` string (if provided in context)
- `status` string (`done` or `blocked`)
- `summary` string (short, human-readable)
- `files` array (optional)
- `blockers` array (optional)

**Adapter Control Surface (Suggested)**
- Use environment variables to keep the adapter generic.
- Accept `work_dir` or `context.work_dir` for running in the correct directory.
- Allow extra CLI args via a single environment variable.

**Reference Adapter (Pseudocode)**
```text
read JSON from stdin
if method != "run": return JSON-RPC error
extract prompt + context
build command: vendor-cli run <prompt> (plus env-configured flags)
run command, capture stdout/stderr and exit code
return JSON-RPC result with status + summary
```

**Notes**
- If you need logs, write them to stderr or a log file, not stdout.
- If the vendor CLI has a JSON output mode, prefer it.
- If the vendor CLI is long-running, consider a timeout env var.
