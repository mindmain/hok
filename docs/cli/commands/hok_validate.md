## hok validate

Load YAML configs and overlays, compile the graph, and verify all references

### Synopsis

Decode YAML resources strictly (KnownFields), compile custom funcs in topological order, type-check all expr expressions, verify every node/action/subflow/route link, and check HTTP route collisions without binding ports.

```
hok validate [flags]
```

### Examples

```
  hok validate -c ./examples/base
  hok validate -c ./examples/base -o ./examples/overlays/local.yaml
```

### Options

```
  -h, --help   help for validate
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

