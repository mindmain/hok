# Expressions & Built-in Helpers

All expressions compile at boot via `github.com/expr-lang/expr` against a typed `EvalEnv`. Undefined identifiers, wrong argument counts, and return-type mismatches (for example non-`bool` in `when:` or non-`string` in `exec.args` / `lock_key`) fail validation immediately.

## `EvalEnv` Fields

| Field | Type | Description |
| --- | --- | --- |
| `trigger.headers` | `map[string]string` | Request headers with **lowercased** keys (e.g., `trigger.headers["x-signature"]`). |
| `trigger.query` | `map[string]string` | URL query parameters (first value per key). |
| `trigger.body` | `any` | Parsed JSON request body when present. |
| `trigger.raw_body` | `string` | Raw request payload string (use this for HMAC verification). |
| `trigger.method` | `string` | HTTP method (e.g., `"POST"`). |
| `trigger.path` | `string` | Request path. |
| `trigger.source` | `string` | Trigger source (e.g., `"http"`). |
| `env` | `map[string]string` | Immutable snapshot of process environment variables taken at server startup. |
| `inputs` | `map[string]any` | Evaluated `with:` map passed from the calling step into a command (or into a subflow entry). |
| `steps` | `map[string]StepResult` | Results of previous steps in the current run, indexed by qualified ID (`"ns.id"`) and local ID (`"id"`, preferring current namespace then `global`). |
| `curr` | `StepResult` | Result of the most recently executed step. |
| `hops` | `int` | 1-based hop counter across the run (including subflows). |
| `run_id` | `string` | UUIDv7 identifier for the current execution. |
| `dry_run` | `bool` | `true` when the engine runs in dry-run mode (`--dry-run` / `WithDryRun(true)`). |

`StepResult` fields:

- `exit_code` (`int`): `0` success, non-zero exit code, `-1` execution/timeout error, `-2` malformed JSON stdout.
- `stdout` (`string`)
- `stderr` (`string`)
- `out` (`any`): parsed JSON value when `parse_stdout: json`, or subflow output.

## Built-in Helper Functions

| Signature | Description |
| --- | --- |
| `sprintf(format string, ...any) string` | Formats a string via `fmt.Sprintf`. |
| `trimPrefix(s string, prefix string) string` | Removes a leading prefix if present. |
| `trimSuffix(s string, suffix string) string` | Removes a trailing suffix if present. |
| `lower(s string) string` | Converts string to lowercase. |
| `upper(s string) string` | Converts string to uppercase. |
| `hmacSHA256(payload string, secret string) string` | Returns lowercase hex HMAC-SHA256 digest. |
| `hmacEqual(a string, b string) bool` | Constant-time equality check (`crypto/subtle.ConstantTimeCompare`). |
| `safeJoin(baseDir string, relPath string) string` | Joins paths while rejecting empty inputs, NUL bytes, backslashes, absolute `relPath`, `.`, `..`, and any traversal escaping `baseDir`. |
| `toJSON(v any) string` | Marshals a value to JSON. |
| `fromJSON(s string) any` | Unmarshals a JSON string into a value. |

## Custom `func` Resources

Custom functions defined under `funcs:` are parsed, checked for circular dependencies (including self-recursion), and compiled in topological order before routes, steps, branches, and commands.

```yaml
namespace: clickup
funcs:
  strip_sig:
    params: ["header"]
    expr: 'trimPrefix(header, "sha256=")'
  verify_sig:
    params: ["raw", "header", "secret"]
    expr: 'hmacEqual(hmacSHA256(raw, secret), strip_sig(header))'
```

Functions defined in `<namespace>` shadow functions of the same name in `global`. Because parameter types are inferred as `any` and return types are preserved from the compiled expression, downstream callers still get compile-time arity and return-type checks.
