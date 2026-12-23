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
