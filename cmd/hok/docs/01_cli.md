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
