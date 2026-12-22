# AGENTS.md — pkg/stdlib/

Built-in trigger, action, and node drivers registered explicitly via `stdlib.RegisterAll(reg, opts...)` in `register.go`. See [../../AGENTS.md](../../AGENTS.md) and [../AGENTS.md](../AGENTS.md).

## Built-in Drivers

- `actions/exec/` — Direct argv `os/exec` driver (no `sh -c`), `stdin` pipe, `limitedBuffer` output cap (default `4 MiB`), `WaitDelay` (`5s`), `parse_stdout: json` (returns exit code `-2` on malformed JSON), and Unix process-group kill on timeout (`pgid_unix.go` / `pgid_other.go`). Check `context.DeadlineExceeded` before `*exec.ExitError` so timed-out killed processes report deadline exceeded.
- `actions/subflow/` — Invokes another graph node (`entry_ref`) as a command with an isolated `steps` scope and shared run hop budget; implements `spi.NodeRefDeclarer` so the compiler verifies `entry_ref`.
- `actions/gofunc/` — Thread-safe registry of native Go callbacks (`HandlerFunc` / `ActionFunc`) and `ExitError` for embedding and deterministic tests.
- `nodes/step/` — Evaluates `with:` expressions, invokes `command_ref`, records `spi.StepResult`, and returns `Transition` carrying `ActionFailed`, `ActionCode`, and `ActionErr`.
- `nodes/branch/` — Evaluates ordered boolean `when:` rules and falls back to `default_ref`; sets `HandledFailure: true` only when an explicit rule matches so unhandled action errors still abort.
- `triggers/http/` — Declares exact path, allowed HTTP methods (default `POST`), `max_body_bytes` (default `1 MiB`), `when`, `lock_key`, `concurrency`, `queue_size` (`*int` so explicit `0` is preserved), `max_hops`, and `response` (default `async`, `200`, empty body).
- `triggers/direct/` — Programmatic Go trigger driver (default `sync`, `*int` `queue_size`).

## Rules When Adding a Driver

1. Put dual `yaml:"..." json:"..."` tags on every `Spec` struct field so both `yamlstore` and `memory` decode strictly.
2. Compile and type-check all expressions during `Compile` via `spi.CompileContext` (never defer expression compilation to runtime).
3. Use pointer fields (`*int`, etc.) whenever `0` has distinct meaning from "omitted".
4. Implement `spi.RefDeclarer` (nodes) or `spi.NodeRefDeclarer` (actions referencing nodes) so the compiler validates every link at boot.
5. Register new built-in drivers in `register.go` and add unit tests in the driver package.

## Verification

```sh
go test -race -shuffle=on -count=1 ./pkg/stdlib/...
```
