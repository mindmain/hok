## hok docs

Print embedded CLI documentation or generate Markdown reference files

### Synopsis

Display the offline operator and agent reference bundled directly inside the hok binary.
Pass an optional topic name (cli, yaml, drivers, expr, ops) to print one section,
use --list to view topics, or use --generate-dir to write deterministic Markdown docs
including Cobra command pages.

```
hok docs [topic] [flags]
```

### Examples

```
hok docs --list
  hok docs yaml
  hok docs > hok-guide.md
  hok docs --generate-dir ./docs/cli
```

### Options

```
      --generate-dir string   write GUIDE.md and commands/hok*.md to directory
  -h, --help                  help for docs
      --list                  list available embedded documentation topics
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

