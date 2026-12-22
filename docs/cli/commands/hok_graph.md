## hok graph

Inspect the compiled execution graph in text, JSON, or Graphviz DOT format

### Synopsis

Compile base configs and overlays and emit all routes, nodes, actions, and directed edges (entry, action, next, subflow) in text, JSON, or Graphviz DOT format.

```
hok graph [flags]
```

### Examples

```
  hok graph -c ./examples/base
  hok graph -c ./examples/base --format json
  hok graph -c ./examples/base -o ./examples/overlays/local.yaml --format dot
```

### Options

```
      --format string   output format (text, json, dot) (default "text")
  -h, --help            help for graph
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

