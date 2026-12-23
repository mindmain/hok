## hok serve

Compile resources and serve event triggers with atomic SIGHUP hot-reload

### Synopsis

Load base YAML resources and ordered overlays, compile and link the graph before binding sockets, and serve HTTP trigger routes with atomic SIGHUP reload and graceful SIGINT/SIGTERM drain.

```
hok serve [flags]
```

### Examples

```
  hok serve -c ./examples/base -o ./examples/overlays/local.yaml --listen 127.0.0.1:8090 --health-listen 127.0.0.1:8091
  hok serve -c ./examples/base --dry-run --dry-run-log ./hok-dry-run.log
  HOK_LOG_FORMAT=json hok serve -c /etc/hok/base --listen 0.0.0.0:8090
```

### Options

```
      --dry-run                        enable dry-run mode (propagate dry_run=true to all commands; exec simulates commands without spawning processes)
      --dry-run-log string             optional file path to append dry-run command records (requires --dry-run)
      --health-listen string           optional health/readiness/metrics listen address
  -h, --help                           help for serve
      --listen string                  HTTP trigger listen address (default "127.0.0.1:8090")
      --read-header-timeout duration   HTTP server ReadHeaderTimeout (default 10s)
      --shutdown-timeout duration      maximum duration to wait for graceful drain (default 15s)
```

### Options inherited from parent commands

```
      --app-config string   optional CLI configuration file (yaml, json, or toml)
  -c, --config strings      base YAML resource files or directories
      --log-format string   log format (text, json) (default "text")
      --log-level string    log level (debug, info, warn, error) (default "info")
  -o, --overlay strings     ordered YAML overlay files or directories
```

### SEE ALSO

* [hok](hok.md)	 - Polymorphic event-driven execution graph engine

