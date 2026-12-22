# AGENTS.md — hok

`hok` is a library-first, embeddable **polymorphic event-driven execution graph engine** written in Go (`go 1.27.5`), paired with a thin Cobra + Viper CLI binary in `cmd/hok`.

## Philosophy

1. **Library-first, CLI-second:** Import `github.com/mindmain/hok` for everyday embedding (`hok.go`, `options.go`). Use `pkg/*` only when writing custom drivers, stores, coordinators, or observers. Keep `cmd/hok` thin.
2. **Flat resource graph:** Workflows are flat addressable resources (`func`, `command`, `step`, `branch`, `route`, plus custom node kinds) compiled into an immutable `compiler.Snapshot`, never deeply nested YAML trees.
3. **Polymorphic & explicit:** Core packages contain zero hardcoded `net/http` route handling or `os/exec` logic. Drivers register into an instance-scoped `*registry.Registry` (no global mutable `init()` state).
4. **Namespace overlays:** Bare references resolve in `<namespace>` first and fall back to `global`. Ordered overlay layers replace matching `(Namespace, Kind, ID)` entries without altering steps, branches, or routes.
5. **Compile-time safety & atomic reload:** Schemas, references, and `expr-lang/expr` expressions (including topologically sorted custom `func` resources with cycle detection) compile before serving traffic. Runtime swaps snapshots lock-free via `atomic.Pointer[compiler.Snapshot]`.

## Stack & Dependency Boundaries

- **Go:** `go 1.27.5` (`go.mod`).
- **Root (`github.com/mindmain/hok`) & `pkg/*`:** only Go stdlib plus `github.com/expr-lang/expr`, `gopkg.in/yaml.v3`, `golang.org/x/sync`, and `github.com/google/uuid` (UUIDv7 run IDs). Never import Cobra or Viper here.
- **CLI (`cmd/hok`):** adds `github.com/spf13/cobra` and `github.com/spf13/viper` with local per-root state and `HOK_` env prefix.
- **Tooling:** `Taskfile.yml` and `.golangci.yml` (`run.go: "1.27"`). Lint and vulnerability checks run via `go run` pinned versions (`golangci-lint@v2.16.0`, `govulncheck@v1.11.0`) so they match Go `1.27.5` regardless of older host binaries.

## Repository Map

| Path | Scope | Guide |
| --- | --- | --- |
| `hok.go`, `options.go`, `hok_test.go` | Root embedding facade (`github.com/mindmain/hok`): `New`, `Open`, `OpenYAML`, `Compile`, `ValidateYAML`, store helpers, type aliases, sentinel errors | This file |
| `pkg/` | Core SPI contracts, registry, expression VM, compiler, engine, stores, coordinator, and observers | [pkg/AGENTS.md](pkg/AGENTS.md) |
| `pkg/stdlib/` | Built-in `exec`, `subflow`, `gofunc`, `step`, `branch`, `http`, and `direct` drivers | [pkg/stdlib/AGENTS.md](pkg/stdlib/AGENTS.md) |
| `cmd/hok/` | Standalone Cobra + Viper CLI (`serve`, `validate`, `graph`, `version`) | [cmd/hok/AGENTS.md](cmd/hok/AGENTS.md) |
| `examples/` | Sample base YAML resources and overlay validated by CI/local checks | [examples/AGENTS.md](examples/AGENTS.md) |

## Engineering Rules

- Write all code, identifiers, error messages, and doc comments in idiomatic English.
- Propagate `context.Context` through every I/O or blocking operation; never run async graph executions on HTTP request contexts.
- Keep every goroutine lifecycle deterministic (`sync.WaitGroup` + context cancellation) and test with `-race -shuffle=on`.
- Return defensive copies (`maps.Clone`, `slices.Clone`) across package boundaries.
- Wrap errors with `%w` and never silently discard errors.
- Keep YAML decoding strict (`KnownFields(true)` on stage-2 specs, explicit key checks on envelope nodes).
- Never use `sh -c` in action execution; keep `exec` strictly argv-based with bounded output capture and process-group termination.

## Verification

```sh
task check               # go build ./..., bin/hok, go test -race -shuffle=on -count=1 ./..., golangci-lint@v2.16.0, govulncheck@v1.11.0
task validate:examples   # validates examples/base and examples/overlays/local.yaml
go test -race -shuffle=on -count=1 ./...
```

Remove `bin/` after manual `task build` / `task check` runs (ignored by `.gitignore`).
