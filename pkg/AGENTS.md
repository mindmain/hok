# AGENTS.md — pkg/

Core library packages and pluggable adapters for `hok`. See the repository root [AGENTS.md](../AGENTS.md) for shared rules and philosophy.

## Package Layout

- `pkg/spi/` — Pure public contracts (`envelope.go`, `context.go`, `driver.go`, `ports.go`): `RawResource`, `SpecDecoder`, `QualifiedID`, `CompileContext`, `EvalEnv`, `RunState`, `Transition`, `ActionDriver`, `NodeDriver`, `TriggerDriver`, `RefDeclarer`, `NodeRefDeclarer`, `Coordinator`, `RunObserver`, and sentinel errors.
- `pkg/registry/` — Thread-safe, instance-scoped `Registry` and fluent `Builder`. Supports custom node kinds and defensive `Clone()`.
- `pkg/exprvm/` — Typed `expr-lang/expr` wrapper: built-in safe helpers (`builtins.go`: `sprintf`, `trimPrefix`, `trimSuffix`, `lower`, `upper`, `hmacSHA256`, `hmacEqual`, `safeJoin`, `toJSON`, `fromJSON`) and topological compilation of custom `func` resources with cycle detection (`env.go`). Uses a dynamic `reflect.StructOf` env typed as `any` so undefined variables fail at compile time without collapsing params to `nil`.
- `pkg/compiler/` — 6-pass static linker (`compiler.go`, `snapshot.go`): normalizes namespaces, detects duplicates, compiles `func` resources, compiles actions/nodes/routes, verifies every `ActionRef`/`NextNodeRef`/`NodeRef`/`EntryNodeRef`, and rejects HTTP `(path, method)` collisions.
- `pkg/engine/` — Runtime orchestrator (`engine.go`, `runner.go`, `http_handler.go`): `atomic.Pointer[compiler.Snapshot]`, `Reload`, `Trigger`, dynamic `HTTPHandler`, shared hop budget across subflows, unhandled action failure abort (`ErrActionFailed`), and graceful drain guarded by `lifecycleMu` + `sync.WaitGroup`.
- `pkg/store/yamlstore/` — Loads grouped YAML maps and envelope lists/multi-docs, expands directories lexicographically, rejects duplicate keys within a layer, validates envelope keys strictly, and merges ordered overlay layers. Uses `isNullNode` helper for null checks and `KnownFields(true)` on stage-2 spec structs.
- `pkg/store/memory/` — Thread-safe in-memory `RawResourceStore`, strict JSON `SpecDecoder` (`DisallowUnknownFields`), `NewResource`, and `Chain` overlay composition.
- `pkg/coord/memcoord/` — Bounded non-blocking queue admission (`ErrQueueFull`), concurrency semaphores (`golang.org/x/sync/semaphore`), and reference-counted keyed mutexes (`lock_key`) acquired *before* the semaphore to prevent head-of-line blocking and auto-GC'd when `refs == 0`.
- `pkg/observe/slogobs/` — Structured `log/slog` `RunObserver`.
- `pkg/observe/metrics/` — Lock-free atomic counter `RunObserver` serving JSON snapshots via `HTTPHandler()`.
- `pkg/observe/multiobs/` — Fan-out composite `RunObserver`.

## Dependency Rules

- `pkg/spi` must not import any other `hok` package.
- Nothing in `pkg/*` may import the root facade (`github.com/mindmain/hok`), `cmd/hok`, Cobra, or Viper.
- Keep built-in concrete drivers inside `pkg/stdlib/` rather than referencing them from `pkg/compiler`, `pkg/engine`, or `pkg/spi`.

## Verification

```sh
go test -race -shuffle=on -count=1 ./pkg/...
```
