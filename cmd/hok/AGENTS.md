# AGENTS.md — cmd/hok/

Thin standalone CLI daemon (`package main`) built with Cobra and Viper on top of the root facade `github.com/mindmain/hok`. See [../../AGENTS.md](../../AGENTS.md) for shared repository rules.

## Files

- `main.go` — Minimal entrypoint wiring `signal.NotifyContext` (`SIGINT`, `SIGTERM`), build metadata (`version`, `commit`, `date`), and `newRootCmd(...).ExecuteContext(ctx)`.
- `root.go` — Fresh root command factory (`newRootCmd`) with `DisableAutoGenTag = true` on root and subcommands, persistent flags (`-c/--config`, `-o/--overlay`, `--app-config`, `--log-level`, `--log-format`), and subcommand registration.
- `config.go` — Per-root `rootState`, instance-scoped `viper.New()` (`HOK_` env prefix, key replacer `-`/`.` -> `_`), precedence resolution (flag > env > `--app-config` > default), log validation, and `slog.Logger` builder.
- `serve.go` — `hok serve`: opens the engine via `hok.Open`, binds HTTP listener (`--listen`) and optional health/readiness/metrics server (`--health-listen`: `/healthz`, `/readyz`, `/metrics`), watches `SIGHUP` for atomic reloads, and drains gracefully on cancellation.
- `signals_unix.go` / `signals_other.go` — Platform-specific `SIGHUP` reload watcher.
- `validate.go` — `hok validate`: calls `hok.ValidateYAML` and prints summary counts.
- `graph.go` — `hok graph`: renders compiled `Snapshot.GraphInfo()` as `text`, `json`, or Graphviz `dot`.
- `docs.go` & `docs/*.md` — `hok docs [topic]` (`--list`, `--generate-dir`; aliases `doc`, `guide`): embeds offline operator/agent manuals via `//go:embed docs/*.md` and generates `docs/cli/GUIDE.md` plus `docs/cli/commands/hok*.md` via `cobra/doc.GenMarkdownTree`.
- `version.go` — `hok version`: prints version, commit, build date, Go version, and OS/arch.
- `cli_test.go` — Fresh-root tests covering parentage, aliases, dual-root flag isolation, Viper `HOK_CONFIG` override, `graph` formats, `docs` validation, byte-for-byte `TestDocsCommandAndGeneratedSync`, rejected inputs, and `serve` readiness/webhook/shutdown lifecycle.

## CLI Rules

- Use `github.com/mindmain/hok` rather than duplicating compiler/engine/registry/store wiring (only import `pkg/observe/metrics` for `/metrics`).
- Return a fresh `*cobra.Command` from every factory; keep all flag values inside `rootState` (no package-level mutable flags or global Viper singleton).
- Check `BindPFlags` / `BindPFlag` errors explicitly.
- Validate flags and compile the graph before binding network sockets; shut down the engine if listener binding fails after `hok.Open`.
- Keep construction and `--help` free of side effects.

## Verification

```sh
task docs
go test -race -shuffle=on -count=1 ./cmd/hok
go run ./cmd/hok validate -c ./examples/base
```
