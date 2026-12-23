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
