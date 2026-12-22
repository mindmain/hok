## hok

Polymorphic event-driven execution graph engine

### Synopsis

hok validates, inspects, and serves flat YAML event-driven execution graphs.
Run `hok docs` to read the complete offline operator and agent manual.

### Examples

```
  hok docs --list
  hok validate -c ./examples/base -o ./examples/overlays/local.yaml
  hok serve -c ./examples/base --listen 127.0.0.1:8090 --health-listen 127.0.0.1:8091
```

### Options

```
      --app-config string   optional CLI configuration file (yaml, json, or toml)
  -c, --config strings      base YAML resource files or directories
  -h, --help                help for hok
      --log-format string   log format (text, json) (default "text")
      --log-level string    log level (debug, info, warn, error) (default "info")
  -o, --overlay strings     ordered YAML overlay files or directories
```

### SEE ALSO

* [hok docs](hok_docs.md)	 - Print embedded CLI documentation or generate Markdown reference files
* [hok graph](hok_graph.md)	 - Inspect the compiled execution graph in text, JSON, or Graphviz DOT format
* [hok serve](hok_serve.md)	 - Compile resources and serve event triggers with atomic SIGHUP hot-reload
* [hok validate](hok_validate.md)	 - Load YAML configs and overlays, compile the graph, and verify all references
* [hok version](hok_version.md)	 - Print version, commit, build date, and Go runtime

