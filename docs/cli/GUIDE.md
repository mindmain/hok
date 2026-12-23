# hok CLI Guide

This reference is embedded inside the `hok` binary (`hok docs`) and generated to `docs/cli/GUIDE.md`.

## Topics

- `cli`: Commands, flags, HOK_* env vars, precedence, and exit codes
- `yaml`: Flat resource graph, YAML formats, namespaces, and overlays
- `drivers`: Schemas and defaults for exec, subflow, step, branch, http, and direct
- `expr`: Typed EvalEnv, built-in helpers, and custom func resources
- `ops`: Server lifecycle, SIGHUP reload, health/metrics, Docker, and troubleshooting

---

# CLI Reference

`hok` is a standalone, single-binary event-driven execution graph engine. You can validate, inspect, and serve declarative YAML workflows without writing Go code.

## Subcommands

| Command | Purpose |
| --- | --- |
| `hok serve` | Compile YAML configs/overlays and run the HTTP trigger server with `SIGHUP` hot-reload and graceful shutdown. |
| `hok validate` | Load configs/overlays, decode schemas strictly, compile expressions and functions, and verify every link without binding ports. |
| `hok graph` | Render the compiled execution graph as `text`, `json`, or Graphviz `dot`. |
| `hok docs [topic]` | Print embedded documentation (`cli`, `yaml`, `drivers`, `expr`, `ops`), list topics (`--list`), or generate Markdown files (`--generate-dir`). Aliases: `doc`, `guide`. |
| `hok version` | Print version, commit, build date, Go runtime, and OS/arch. |

## Global Flags

| Flag | Short | Default | Description |
| --- | --- | --- | --- |
| `--config` | `-c` | none | Base YAML resource file or directory (repeatable or comma-separated). |
| `--overlay` | `-o` | none | Ordered YAML overlay file or directory replacing matching `(Namespace, Kind, ID)` resources. |
| `--app-config` | — | `""` | Optional CLI configuration file (YAML, JSON, or TOML) loaded via Viper. |
| `--log-level` | — | `info` | Log level: `debug`, `info`, `warn`, `error`. |
| `--log-format` | — | `text` | Log format: `text` or `json`. |

## Command-Specific Flags

### `hok serve`

| Flag | Default | Description |
| --- | --- | --- |
| `--listen` | `127.0.0.1:8090` | HTTP trigger listen address. |
| `--health-listen` | `""` | Optional health, readiness, and metrics address (`GET /healthz`, `GET /readyz`, `GET /metrics`). |
| `--shutdown-timeout` | `15s` | Maximum duration to drain in-flight runs and HTTP connections on shutdown. |
| `--read-header-timeout` | `10s` | HTTP server `ReadHeaderTimeout`. |
| `--dry-run` | `false` | Enable dry-run mode (propagate `dry_run=true` to all commands; `exec` simulates commands without spawning processes). |
| `--dry-run-log` | `""` | Optional file path to append dry-run command records (requires `--dry-run`). |

### `hok graph`

| Flag | Default | Description |
| --- | --- | --- |
| `--format` | `text` | Output format: `text`, `json`, or `dot`. |

### `hok docs`

| Flag | Default | Description |
| --- | --- | --- |
| `--list` | `false` | List available embedded documentation topics. |
| `--generate-dir` | `""` | Write `GUIDE.md` and `commands/hok*.md` into the target directory. |

## Configuration Precedence & Environment Variables

Viper binds CLI flags, environment variables prefixed with `HOK_`, and `--app-config` files. Key names replace `-` and `.` with `_`.

Precedence (highest to lowest):

1. Explicit CLI flag (for example `--listen 0.0.0.0:8090`)
2. Environment variable (for example `HOK_CONFIG`, `HOK_OVERLAY`, `HOK_LISTEN`, `HOK_HEALTH_LISTEN`, `HOK_LOG_FORMAT=json`, `HOK_LOG_LEVEL=debug`, `HOK_SHUTDOWN_TIMEOUT=30s`, `HOK_READ_HEADER_TIMEOUT=10s`, `HOK_DRY_RUN=true`, `HOK_DRY_RUN_LOG=./hok-dry-run.log`, `HOK_FORMAT=dot`)
3. `--app-config` file
4. Built-in default

## Exit Codes

- `0`: success (`validate` passed, `graph`/`docs`/`version` printed, or `serve` drained cleanly).
- `1`: validation/compile failure, invalid flags, listener bind failure, or shutdown error.

## Quick Workflow for Agents

```sh
# 1. Read the offline manual shipped inside the binary
hok docs --list
hok docs yaml

# 2. Validate before starting or reloading a server
hok validate -c ./configs -o ./overlays/local.yaml

# 3. Inspect routes, nodes, actions, and subflow edges
hok graph -c ./configs -o ./overlays/local.yaml --format json

# 4. Run the server with health/metrics enabled
hok serve -c ./configs -o ./overlays/local.yaml --listen 127.0.0.1:8090 --health-listen 127.0.0.1:8091
```

---

# YAML Schema, Namespaces, and Overlays

`hok` models workflows as **flat, addressable resources** rather than deeply nested YAML trees. Every resource is identified by `(namespace, kind, id)`.

## Supported Resource Kinds

- `func`: reusable compiled expression functions.
- `command`: polymorphic actions executed by steps (`exec`, `subflow`).
- `step`: graph node that evaluates `with:` inputs, executes `command_ref`, records `StepResult`, and transitions to `next_ref`.
- `branch`: pure decision node evaluating ordered boolean `when:` rules with fallback `default_ref`.
- `route`: trigger binding external events (`http`, `direct`) to an `entry_ref` node.

Terminal sentinel: `stop` (or empty `next_ref`/`target_ref`/`default_ref`) ends the current graph or subflow.

## File Formats

### 1. Grouped Map Format (Recommended)

```yaml
namespace: clickup # optional; defaults to "global"

funcs:
  verify_sig:
    params: ["raw", "header_sig", "secret"]
    expr: 'hmacEqual(hmacSHA256(raw, secret), trimPrefix(header_sig, "sha256="))'

commands:
  inspect_docs:
    type: exec
    spec:
      bin: /bin/echo
      args: ['"{\"status\":\"ready\"}"']
      parse_stdout: json
      timeout: 30s

steps:
  check_docs:
    spec:
      command_ref: inspect_docs
      with:
        task_id: 'trigger.body.task_id'
      next_ref: route_after_docs

branches:
  route_after_docs:
    spec:
      rules:
        - when: 'curr.exit_code != 0'
          target_ref: stop
        - when: 'curr.out.status == "ready"'
          target_ref: stop
      default_ref: stop

routes:
  clickup_webhook:
    type: http
    spec:
      path: /webhooks/clickup
      methods: ["POST"]
      when: 'verify_sig(trigger.raw_body, trigger.headers["x-signature"], env["MY_SPECIAL_ENV_VAR"])'
      lock_key: 'trigger.body.task_id'
      entry_ref: check_docs
```

`funcs` accepts either inline `params`/`expr` or nested `spec: { params, expr }`.

### 2. Multi-Document / List-of-Envelopes Format

Useful for mixed or custom node kinds:

```yaml
---
namespace: demo
kind: command
type: exec
id: ping
labels:
  team: platform
spec:
  bin: /bin/echo
  args: ['"pong"']
---
- namespace: demo
  kind: step
  id: start
  spec:
    command_ref: ping
    next_ref: stop
```

## Directory Loading & Strict Validation

- Passing a directory to `-c` or `-o` loads all `*.yaml` and `*.yml` files in lexicographical order (non-recursive).
- Top-level keys, envelope keys, and stage-2 `spec` structs are strictly validated (`KnownFields(true)`). Typos fail compilation immediately with `file:line` diagnostics.
- IDs and namespaces must be non-empty and must not contain `.`. The node ID `stop` is reserved.
- Duplicate `(namespace, kind, id)` entries within the **same** layer return an error.
- Graph nodes (`step`, `branch`, custom node kinds) share one `(namespace, id)` namespace; reusing the same ID for a step and a branch in one namespace fails compilation.

## Namespace Resolution

Inside a resource in namespace `ns`:

1. Bare reference `foo` resolves to `ns.foo` first.
2. If absent, it falls back to `global.foo`.
3. Explicit qualified reference `shared.foo` resolves directly to namespace `shared` and ID `foo`.

## Ordered Overlays (`-o`)

Each `-o` path forms a subsequent layer merged in order over the base `-c` layer. An overlay replaces matching `(namespace, kind, id)` entries without editing `steps`, `branches`, or `routes`:

```yaml
namespace: clickup
commands:
  inspect_docs:
    type: exec
    spec:
      bin: /usr/local/bin/local-stub
      args: ['inputs.task_id']
      parse_stdout: json
```

Always validate both base and overlay layers before serving traffic:

```sh
hok validate -c ./base -o ./overlays/local.yaml
```

---

# Built-in Drivers & Schemas

All built-in drivers are pre-registered in the standalone `hok` executable.

## `command` — `type: exec`

Executes a binary directly via `os/exec` with **zero shell interpolation** (`sh -c` is never invoked).

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `bin` | string | required | Executable path or name resolved in `PATH`. |
| `workdir` | string expr | `""` | Working directory expression (recommended: `safeJoin(base, inputs.repo)`). |
| `args` | `[]string` expr | `[]` | Each element is an `expr` returning `string`, passed directly as an argv element. |
| `env` | `map[string]string` expr | `{}` | Extra env vars overlaid on the engine's env snapshot. |
| `stdin` | string expr | `""` | Optional data piped into stdin. |
| `parse_stdout` | string | `""` | `""`, `"text"`, or `"json"`. On `"json"` with exit code `0`, invalid JSON sets `exit_code = -2`. |
| `timeout` | duration string | none | Per-command timeout (e.g., `30s`, `3m`). Must be positive. |
| `max_output_bytes` | int64 | `4194304` (4 MiB) | Cap applied separately to stdout and stderr buffers; excess bytes are discarded safely. |

Security and lifecycle guarantees:

- Shell metacharacters like `$(...)`, `;`, or `|` inside expressions remain inert literal argv strings.
- On Unix, commands run in their own process group (`Setpgid: true`). On timeout or cancellation, `SIGKILL` is sent to `-pid` so child processes are terminated. `WaitDelay` is `5s`.
- Non-zero exits, timeouts (`exit_code: -1`), and malformed JSON (`exit_code: -2`) are returned to the calling step so a following `branch` can handle `curr.exit_code != 0`.
- **Dry-run mode (`--dry-run` / `hok.WithDryRun(true)`):** expressions (`workdir`, `args`, `stdin`, `env`) are still evaluated, but **no OS process is spawned** (even if `bin` does not exist). The command is logged via `slog` (`exec dry-run`, `dry_run=true`, `action_id`, `bin`, `args`, `command`, and optional `run_id`, `workdir`, `env_keys`, `stdin_bytes`) — environment values are never logged. When `--dry-run-log` (or `hok.WithDryRunWriter`) is configured, one line is appended per invocation:
  `<RFC3339 UTC> [hok] dry-run action=<id> [run_id=...] [workdir=...] [env_keys=...] [stdin_bytes=...] cmd=<formatted command>`.
  Tokens containing spaces, shell metacharacters, or control characters are quoted safely. Plain mode returns `exit_code: 0` with stdout `"[dry-run] <formatted command>"`. When `parse_stdout: json` is set, dry-run returns valid JSON in `stdout` and decoded `out` (`{"dry_run":true,"action":...,"bin":...,"args":...,"command":...}` plus optional `"workdir"`), capped by `max_output_bytes`.

## `command` — `type: subflow`

Invokes another graph entry node as a reusable command with an isolated child `steps` map and the parent run's shared hop budget.

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `entry_ref` | string | required | Entry graph node ID (validated statically at compile time). |
| `output_expr` | any expr | `curr.out` | Expression evaluated against the subflow's final `EvalEnv` to produce `ActionResult.Out`. |

Maximum nested subflow recursion depth defaults to `8` (`ErrMaxSubflowDepth`).

## `step`

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `command_ref` | string | required | Target `command` ID (bare or qualified). |
| `with` | `map[string]string` expr | `{}` | Evaluated input expressions exposed as `inputs` inside the target command. |
| `next_ref` | string | `stop` | Next graph node ID or `stop`. |

Unhandled action failure rule: if a step records a non-zero exit code (or malformed JSON `-2`) and transitions directly to `stop` or a non-`branch` node, the engine aborts the run with `ErrActionFailed`.

## `branch`

Pure decision node with no side effects.

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `rules` | `[]Rule` | `[]` | Ordered list of `{ when: <bool expr>, target_ref: <node ID or stop> }`. |
| `default_ref` | string | `stop` | Fallback target when no rule matches. |

If a preceding step failed and a `branch` matches an explicit `when:` rule, the failure is considered handled and execution continues. If no rule matches and the branch falls through to `default_ref`, the engine aborts the run with `ErrActionFailed`.

## `route` — `type: http`

Binds an exact HTTP path and method set to an entry node. Duplicate `(path, method)` pairs fail compilation.

| Field | Type | Default | Description |
| --- | --- | --- | --- |
| `path` | string | required | Exact URL path starting with `/`. |
| `methods` | `[]string` | `["POST"]` | Allowed HTTP methods (case-insensitive, normalized to uppercase). |
| `when` | bool expr | always true | Admission guard evaluated before queuing; `false` returns `403 Forbidden`. |
| `lock_key` | string expr | `""` | Non-empty key serializes runs sharing the same entity key while distinct keys run concurrently. |
| `concurrency` | int | `4` | Maximum concurrent executing runs for this route. |
| `queue_size` | int | `16` | Bounded waiting queue size (explicit `0` is preserved and disables waiting buffer). |
| `max_hops` | int | `15` | Maximum total node hops across the run, including subflows. |
| `max_body_bytes` | int64 | `1048576` (1 MiB) | Maximum accepted request body size via `http.MaxBytesReader`. |
| `entry_ref` | string | required | Entry graph node ID. |
| `response.mode` | string | `"async"` | `"async"` returns immediately without waiting for graph completion; `"sync"` waits. |
| `response.status` | int | `200` | HTTP status code (`100..599`). |
| `response.body` | string | `""` | Static response body. When empty in `async` mode, sets `Content-Length: 0`. |

HTTP status mapping:

- `200` (or configured `response.status`): accepted (`async`) or completed (`sync`; JSON-encoded `curr.out` if `response.body` is empty and `curr.out != nil`).
- `400`: invalid JSON body when `Content-Type` contains `application/json`.
- `403`: `when` guard evaluated to `false`.
- `404`: path not matched.
- `405`: path matched, method disallowed (sets `Allow` header).
- `413`: body exceeded `max_body_bytes`.
- `429`: route queue is full (`concurrency + queue_size` saturated).
- `500`: evaluation error or failed `sync` execution.
- `503`: engine shutting down or no snapshot loaded.

## `route` — `type: direct`

Programmatic trigger route (primarily for embedded Go usage; validated identically by `hok validate`). Defaults: `mode: "sync"`, `concurrency: 4`, `queue_size: 16`, `max_hops: 15`.

---

# Expressions & Built-in Helpers

All expressions compile at boot via `github.com/expr-lang/expr` against a typed `EvalEnv`. Undefined identifiers, wrong argument counts, and return-type mismatches (for example non-`bool` in `when:` or non-`string` in `exec.args` / `lock_key`) fail validation immediately.

## `EvalEnv` Fields

| Field | Type | Description |
| --- | --- | --- |
| `trigger.headers` | `map[string]string` | Request headers with **lowercased** keys (e.g., `trigger.headers["x-signature"]`). |
| `trigger.query` | `map[string]string` | URL query parameters (first value per key). |
| `trigger.body` | `any` | Parsed JSON request body when present. |
| `trigger.raw_body` | `string` | Raw request payload string (use this for HMAC verification). |
| `trigger.method` | `string` | HTTP method (e.g., `"POST"`). |
| `trigger.path` | `string` | Request path. |
| `trigger.source` | `string` | Trigger source (e.g., `"http"`). |
| `env` | `map[string]string` | Immutable snapshot of process environment variables taken at server startup. |
| `inputs` | `map[string]any` | Evaluated `with:` map passed from the calling step into a command (or into a subflow entry). |
| `steps` | `map[string]StepResult` | Results of previous steps in the current run, indexed by qualified ID (`"ns.id"`) and local ID (`"id"`, preferring current namespace then `global`). |
| `curr` | `StepResult` | Result of the most recently executed step. |
| `hops` | `int` | 1-based hop counter across the run (including subflows). |
| `run_id` | `string` | UUIDv7 identifier for the current execution. |
| `dry_run` | `bool` | `true` when the engine runs in dry-run mode (`--dry-run` / `WithDryRun(true)`). |

`StepResult` fields:

- `exit_code` (`int`): `0` success, non-zero exit code, `-1` execution/timeout error, `-2` malformed JSON stdout.
- `stdout` (`string`)
- `stderr` (`string`)
- `out` (`any`): parsed JSON value when `parse_stdout: json`, or subflow output.

## Built-in Helper Functions

| Signature | Description |
| --- | --- |
| `sprintf(format string, ...any) string` | Formats a string via `fmt.Sprintf`. |
| `trimPrefix(s string, prefix string) string` | Removes a leading prefix if present. |
| `trimSuffix(s string, suffix string) string` | Removes a trailing suffix if present. |
| `lower(s string) string` | Converts string to lowercase. |
| `upper(s string) string` | Converts string to uppercase. |
| `hmacSHA256(payload string, secret string) string` | Returns lowercase hex HMAC-SHA256 digest. |
| `hmacEqual(a string, b string) bool` | Constant-time equality check (`crypto/subtle.ConstantTimeCompare`). |
| `safeJoin(baseDir string, relPath string) string` | Joins paths while rejecting empty inputs, NUL bytes, backslashes, absolute `relPath`, `.`, `..`, and any traversal escaping `baseDir`. |
| `toJSON(v any) string` | Marshals a value to JSON. |
| `fromJSON(s string) any` | Unmarshals a JSON string into a value. |

## Custom `func` Resources

Custom functions defined under `funcs:` are parsed, checked for circular dependencies (including self-recursion), and compiled in topological order before routes, steps, branches, and commands.

```yaml
namespace: clickup
funcs:
  strip_sig:
    params: ["header"]
    expr: 'trimPrefix(header, "sha256=")'
  verify_sig:
    params: ["raw", "header", "secret"]
    expr: 'hmacEqual(hmacSHA256(raw, secret), strip_sig(header))'
```

Functions defined in `<namespace>` shadow functions of the same name in `global`. Because parameter types are inferred as `any` and return types are preserved from the compiled expression, downstream callers still get compile-time arity and return-type checks.

---

# Operations, Server Lifecycle & Containers

## Starting the Server

```sh
hok serve \
  -c /etc/hok/base \
  -o /etc/hok/overlays/prod.yaml \
  --listen 0.0.0.0:8090 \
  --health-listen 0.0.0.0:8091 \
  --log-format json \
  --log-level info \
  --shutdown-timeout 30s
```

`hok serve` validates flags and compiles the full execution graph **before** binding any listening socket. If listener binding fails, the engine is shut down cleanly before exiting.

## Dry-Run Mode (`--dry-run`)

Start the server in dry-run mode to validate trigger routing, guards, expressions, branches, and command arguments without spawning real OS processes:

```sh
hok serve \
  -c /etc/hok/base \
  --listen 127.0.0.1:8090 \
  --dry-run \
  --dry-run-log /var/log/hok/dry-run.log
```

- `dry_run` is exposed to expressions (`EvalEnv.DryRun`), action drivers (`ActionInput.DryRun`), context helpers (`hok.IsDryRun(ctx)` / `spi.IsDryRun(ctx)`), nested subflows, and `RunObserver` events (`RunEvent.DryRun`).
- `--dry-run-log` requires `--dry-run`, creates missing parent directories (`0750`), opens the log file in append mode (`0600`), serializes concurrent writes, and closes the file only after graceful engine shutdown completes.
- Environment variable values are never written to dry-run logs (only sorted key names declared in `exec.spec.env`).

## Atomic Hot-Reload (`SIGHUP`)

On Unix, send `SIGHUP` to reload YAML configs and overlays without restarting or dropping traffic:

```sh
kill -HUP <hok-pid>
```

- The new `Snapshot` is loaded, validated, and compiled off-thread.
- If compilation fails, the error is logged and the previous `Snapshot` stays active untouched.
- If compilation succeeds, the snapshot pointer swaps atomically via `atomic.Pointer`.
- In-flight runs finish against the `Snapshot` they captured when triggered.

## Graceful Shutdown (`SIGINT` / `SIGTERM`)

1. Stops accepting new HTTP requests and triggers.
2. Drains active HTTP connections and in-flight async/sync runs up to `--shutdown-timeout`.
3. Cancels remaining run contexts if the shutdown deadline expires.

## Health, Readiness & Metrics (`--health-listen`)

When `--health-listen` is set, a dedicated HTTP server exposes:

- `GET /healthz` — `200 OK` empty body while the process is alive.
- `GET /readyz` — `200 OK` when a compiled `Snapshot` is active, `503` otherwise.
- `GET /metrics` — JSON snapshot containing:
  - `runs_accepted`, `runs_rejected`, `runs_completed`, `runs_failed`
  - `in_flight`
  - `nodes_executed`, `actions_executed`
  - `reloads_succeeded`, `reloads_failed`

## Concurrency & Loop Protection

- **Admission queue:** non-blocking check bounded by `concurrency + queue_size`; excess traffic fails immediately with HTTP `429`.
- **Keyed locks (`lock_key`):** runs sharing the same evaluated non-empty key execute strictly sequentially while distinct keys run concurrently. Locks are acquired before the concurrency semaphore (avoiding head-of-line blocking) and garbage-collected when idle.
- **Hop budget:** `max_hops` (default `15`) spans the entire run including nested subflows.
- **Subflow recursion cap:** defaults to `8`.

## Installing on a Host

Install a prebuilt Linux/macOS binary (`amd64`/`arm64`) with SHA-256 verification:

```sh
curl -fsSL https://raw.githubusercontent.com/mindmain/hok/main/install.sh | sh
```

Pin a version or directory with `HOK_VERSION=v0.1.0 HOK_INSTALL_DIR=/usr/local/bin` (or `sh -s -- --version v0.1.0 --dir /path`). Without `HOK_INSTALL_DIR`, the script uses `/usr/local/bin` when writable and otherwise `~/.local/bin`.

## Running with Docker

Published release images live at `ghcr.io/mindmain/hok`:

```sh
docker run --rm \
  -p 8090:8090 \
  -p 8091:8091 \
  -v "$(pwd)/examples:/configs:ro" \
  -e MY_SPECIAL_ENV_VAR=dev \
  ghcr.io/mindmain/hok:latest \
  serve -c /configs/base -o /configs/overlays/local.yaml \
  --listen 0.0.0.0:8090 --health-listen 0.0.0.0:8091
```

## Troubleshooting Checklist

1. Run `hok validate -c ... -o ...` to get exact `file:line` diagnostics for typos, missing references, cyclic functions, or expression type errors.
2. Run `hok graph -c ... -o ... --format text` (or `json` / `dot`) to verify routes, entry nodes, actions, and branches.
3. Confirm `trigger.headers` keys are lowercased in `when:` expressions (e.g., `x-signature`, not `X-Signature`).
4. Confirm `exec` args are quoted expr strings (e.g., `'"-p"'`), not bare CLI tokens.
5. Check `env[...]` variables were present in the process environment when `hok serve` started (the env map is snapshotted at startup).
