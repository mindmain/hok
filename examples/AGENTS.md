# AGENTS.md — examples/

Sample declarative YAML workflows demonstrating `hok`'s flat resource graph, namespace resolution, custom expression functions, subflows, and environment overlays. See [../AGENTS.md](../AGENTS.md).

## Layout

- `base/funcs.yaml` — Custom compiled expression function (`verify_sig` using `hmacSHA256`, `hmacEqual`, `trimPrefix`).
- `base/commands.yaml` — `exec` commands (`inspect_docs`, `post_comment`, `run_review_cmd`) and a `subflow` command (`review_subflow`).
- `base/flows.yaml` — `step` nodes (`check_docs`, `ask_clarification`, `develop_feature`, `run_review`, `notify_error`) and `branch` node (`route_after_docs`).
- `base/routes.yaml` — `http` route (`clickup_webhook`) with HMAC `when:` guard, `lock_key`, bounded queue/concurrency, and default `async` `200 OK` empty body response.
- `overlays/local.yaml` — Overlay replacing `clickup.command.post_comment` without modifying steps, branches, or routes.

## Rules

- Keep all examples strictly valid against `KnownFields(true)` and all static link/expression checks.
- Every edit in `examples/` must pass:

```sh
task validate:examples
```
