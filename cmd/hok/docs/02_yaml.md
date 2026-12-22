# YAML Schema, Namespaces, and Overlays

`hok` models workflows as **flat, addressable resources** rather than deeply nested YAML trees. Every resource is identified by `(namespace, kind, id)`.

## Supported Resource Kinds

- `func`: reusable compiled expression functions.
- `command`: polymorphic actions executed by steps (`exec`, `subflow`).
- `step`: graph node that evaluates `with:` inputs, executes `command_ref`, records `StepResult`, and transitions to `next_ref`.
- `branch`: pure decision node evaluating ordered boolean `when:` rules with fallback `default_ref`.
- `route`: trigger binding external events (`http`, `direct`) to an `entry_ref` node.

Terminal sentinel: `stop` (or empty `next_ref`/`target_ref`/`default_ref`) ends the current graph or subflow.

## File Formats

### 1. Grouped Map Format (Recommended)

```yaml
namespace: clickup # optional; defaults to "global"

funcs:
  verify_sig:
    params: ["raw", "header_sig", "secret"]
    expr: 'hmacEqual(hmacSHA256(raw, secret), trimPrefix(header_sig, "sha256="))'

commands:
  inspect_docs:
    type: exec
    spec:
      bin: /bin/echo
      args: ['"{\"status\":\"ready\"}"']
      parse_stdout: json
      timeout: 30s

steps:
  check_docs:
    spec:
      command_ref: inspect_docs
      with:
        task_id: 'trigger.body.task_id'
      next_ref: route_after_docs

branches:
  route_after_docs:
    spec:
      rules:
        - when: 'curr.exit_code != 0'
          target_ref: stop
        - when: 'curr.out.status == "ready"'
          target_ref: stop
      default_ref: stop

routes:
  clickup_webhook:
    type: http
    spec:
      path: /webhooks/clickup
      methods: ["POST"]
      when: 'verify_sig(trigger.raw_body, trigger.headers["x-signature"], env["MY_SPECIAL_ENV_VAR"])'
      lock_key: 'trigger.body.task_id'
      entry_ref: check_docs
```

`funcs` accepts either inline `params`/`expr` or nested `spec: { params, expr }`.

### 2. Multi-Document / List-of-Envelopes Format

Useful for mixed or custom node kinds:

```yaml
---
namespace: demo
kind: command
type: exec
id: ping
labels:
  team: platform
spec:
  bin: /bin/echo
  args: ['"pong"']
---
- namespace: demo
  kind: step
  id: start
  spec:
    command_ref: ping
    next_ref: stop
```

## Directory Loading & Strict Validation

- Passing a directory to `-c` or `-o` loads all `*.yaml` and `*.yml` files in lexicographical order (non-recursive).
- Top-level keys, envelope keys, and stage-2 `spec` structs are strictly validated (`KnownFields(true)`). Typos fail compilation immediately with `file:line` diagnostics.
- IDs and namespaces must be non-empty and must not contain `.`. The node ID `stop` is reserved.
- Duplicate `(namespace, kind, id)` entries within the **same** layer return an error.
- Graph nodes (`step`, `branch`, custom node kinds) share one `(namespace, id)` namespace; reusing the same ID for a step and a branch in one namespace fails compilation.

## Namespace Resolution

Inside a resource in namespace `ns`:

1. Bare reference `foo` resolves to `ns.foo` first.
2. If absent, it falls back to `global.foo`.
3. Explicit qualified reference `shared.foo` resolves directly to namespace `shared` and ID `foo`.

## Ordered Overlays (`-o`)

Each `-o` path forms a subsequent layer merged in order over the base `-c` layer. An overlay replaces matching `(namespace, kind, id)` entries without editing `steps`, `branches`, or `routes`:

```yaml
namespace: clickup
commands:
  inspect_docs:
    type: exec
    spec:
      bin: /usr/local/bin/local-stub
      args: ['inputs.task_id']
      parse_stdout: json
```

Always validate both base and overlay layers before serving traffic:

```sh
hok validate -c ./base -o ./overlays/local.yaml
```
