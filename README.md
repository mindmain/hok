# hok

`hok` is a library-first, embeddable **polymorphic event-driven execution graph engine** written in Go (`go 1.27.5`), paired with a Cobra + Viper CLI daemon.

## Architecture

- **Flat Resource Graph:** `func`, `command`, `step`, `branch`, `route`, and custom node kinds are flat addressable resources compiled into an immutable `compiler.Snapshot`.
- **Polymorphic SPI & Registry (`pkg/spi`, `pkg/registry`):** Core packages have no hardcoded HTTP or `os/exec` logic and avoid global mutable state. Triggers, actions, graph nodes, and expression function providers register into an explicit `registry.Registry`.
- **Namespace & Overlay Composition (`pkg/store/yamlstore`, `pkg/store/memory`):** Bare refs resolve in `<namespace>` first and fall back to `global`. Ordered overlay layers replace matching `(Namespace, Kind, ID)` definitions without modifying steps, branches, or routes.
- **Static Compilation & Lock-Free Hot-Reload (`pkg/exprvm`, `pkg/compiler`, `pkg/engine`):** All expressions (including topologically sorted custom `func` resources with cycle detection) compile to bytecode at boot. Runtime reads use `atomic.Pointer[compiler.Snapshot]`.
- **Safe Defaults:** `exec` uses direct argv execution (no shell), bounded stdout/stderr buffers, and Unix process-group termination on timeout. `http` defaults to `200 OK` with an empty body (`Content-Length: 0`), `MaxBytesReader`, lowercased headers, and optional sync mode.

## CLI Usage

```sh
# Validate base resources and optional overlays
go run ./cmd/hok validate -c ./examples/base
go run ./cmd/hok validate -c ./examples/base -o ./examples/overlays/local.yaml

# Inspect compiled graph (text, json, dot)
go run ./cmd/hok graph -c ./examples/base --format dot

# Serve HTTP triggers with optional health/readiness/metrics endpoint
MY_SPECIAL_ENV_VAR=dev go run ./cmd/hok serve \
  -c ./examples/base \
  -o ./examples/overlays/local.yaml \
  --listen 127.0.0.1:8090 \
  --health-listen 127.0.0.1:8091
# Read embedded offline CLI documentation (topics: cli, yaml, drivers, expr, ops)
go run ./cmd/hok docs --list
go run ./cmd/hok docs yaml

# Regenerate static Markdown docs under docs/cli/
task docs
```

Full generated CLI documentation is committed at [docs/cli/GUIDE.md](docs/cli/GUIDE.md) and `docs/cli/commands/`.

Environment variables use the `HOK_` prefix (e.g., `HOK_CONFIG`, `HOK_LISTEN`, `HOK_LOG_FORMAT=json`). Send `SIGHUP` to trigger an atomic hot-reload without dropping in-flight runs; send `SIGINT` or `SIGTERM` for graceful draining.

## Docker & Releases

Release tags (`vX.Y.Z`) are managed via **Google Release Please** (`.github/workflows/release-please.yml`): merging the automated Release PR creates the tag, publishes cross-platform binaries + `checksums.txt`, and pushes multi-arch images to `ghcr.io/mindmain/hok` (`.github/workflows/release.yml`).

```sh
docker run --rm -p 8090:8090 -p 8091:8091 \
  -v "$(pwd)/examples:/configs:ro" \
  -e MY_SPECIAL_ENV_VAR=dev \
  ghcr.io/mindmain/hok:latest \
  serve -c /configs/base -o /configs/overlays/local.yaml \
  --listen 0.0.0.0:8090 --health-listen 0.0.0.0:8091
```

## Embedding as a Go Library

Import `github.com/mindmain/hok` directly for everyday embedding:

```go
eng, err := hok.OpenYAML(
    ctx,
    []string{"./examples/base"},
    []string{"./examples/overlays/local.yaml"},
    hok.WithGoFunc("notify", func(ctx context.Context, inputs map[string]any) (any, error) {
        return map[string]any{"sent": true}, nil
    }),
    hok.WithLogger(slog.Default()),
)
if err != nil {
    return err
}
defer eng.Shutdown(shutdownCtx)
```

### Package Boundaries

- **`github.com/mindmain/hok` (root facade):** Everyday runtime entrypoints (`New`, `Open`, `OpenYAML`, `Compile`, `ValidateYAML`), store helpers (`YAMLStore`, `MemoryStore`, `ChainStores`, `NewResource`), options (`WithGoFunc`, `WithLogger`, `WithObserver`, `WithActionDriver`, `WithNodeDriver`, `WithTriggerDriver`, etc.), and type aliases/errors.
- **`pkg/*` (specialized extension packages):** SPI contracts (`pkg/spi`), registry builder (`pkg/registry`), expression VM (`pkg/exprvm`), compiler (`pkg/compiler`), runtime engine (`pkg/engine`), coordinators (`pkg/coord/memcoord`), observers (`pkg/observe/*`), stores (`pkg/store/*`), and built-in drivers (`pkg/stdlib/*`).

## Verification

```sh
task check
```

Runs `go build ./...`, `go build -o bin/hok ./cmd/hok`, `go test -race -shuffle=on -count=1 ./...`, `golangci-lint run`, and `govulncheck ./...`.
