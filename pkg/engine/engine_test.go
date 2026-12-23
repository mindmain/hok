package engine_test

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mindmain/hok/pkg/coord/memcoord"
	"github.com/mindmain/hok/pkg/engine"
	"github.com/mindmain/hok/pkg/observe/metrics"
	"github.com/mindmain/hok/pkg/observe/slogobs"
	"github.com/mindmain/hok/pkg/registry"
	"github.com/mindmain/hok/pkg/spi"
	"github.com/mindmain/hok/pkg/stdlib"
	execaction "github.com/mindmain/hok/pkg/stdlib/actions/exec"
	"github.com/mindmain/hok/pkg/stdlib/actions/gofunc"
	"github.com/mindmain/hok/pkg/store/memory"
	"github.com/mindmain/hok/pkg/store/yamlstore"
)

func newEngineWithGoFuncs(t *testing.T, gf *gofunc.Driver, env map[string]string, coord spi.Coordinator, obs spi.RunObserver) *engine.Engine {
	t.Helper()
	reg := registry.New()
	if err := stdlib.RegisterAll(reg, stdlib.WithGoFuncDriver(gf)); err != nil {
		t.Fatalf("stdlib.RegisterAll failed: %v", err)
	}
	opts := []engine.Option{engine.WithEnv(env)}
	if coord != nil {
		opts = append(opts, engine.WithCoordinator(coord))
	}
	if obs != nil {
		opts = append(opts, engine.WithObserver(obs))
	}
	eng, err := engine.New(reg, opts...)
	if err != nil {
		t.Fatalf("engine.New failed: %v", err)
	}
	return eng
}

func TestMultiBranchLoopMaxHopsAndUnhandledErrors(t *testing.T) {
	t.Parallel()

	var devCount atomic.Int32
	gf := gofunc.New()
	gf.Register("check_docs", func(_ context.Context, inputs map[string]any) (any, error) {
		return map[string]any{"status": inputs["status"], "message": "need details"}, nil
	})
	gf.Register("ask_clarification", func(_ context.Context, inputs map[string]any) (any, error) {
		return map[string]any{"asked": inputs["message"]}, nil
	})
	gf.Register("develop", func(_ context.Context, _ map[string]any) (any, error) {
		n := devCount.Add(1)
		return map[string]any{"attempt": n}, nil
	})
	gf.Register("review", func(_ context.Context, _ map[string]any) (any, error) {
		return map[string]any{"approved": devCount.Load() >= 2}, nil
	})
	gf.Register("fail_cmd", func(_ context.Context, _ map[string]any) (any, error) {
		return nil, &gofunc.ExitError{Code: 3, Stderr: "boom"}
	})
	gf.Register("notify_error", func(_ context.Context, inputs map[string]any) (any, error) {
		return map[string]any{"notified_code": inputs["code"]}, nil
	})

	store := memory.New(
		memory.NewResource("global", spi.KindCommand, "gofunc", "check_docs", nil),
		memory.NewResource("global", spi.KindCommand, "gofunc", "ask_clarification", nil),
		memory.NewResource("global", spi.KindCommand, "gofunc", "develop", nil),
		memory.NewResource("global", spi.KindCommand, "gofunc", "review", nil),
		memory.NewResource("global", spi.KindCommand, "gofunc", "fail_cmd", nil),
		memory.NewResource("global", spi.KindCommand, "gofunc", "notify_error", nil),

		memory.NewResource("global", spi.KindStep, "", "check_docs", map[string]any{
			"command_ref": "check_docs",
			"with":        map[string]string{"status": "trigger.body.status"},
			"next_ref":    "route_docs",
		}),
		memory.NewResource("global", spi.KindBranch, "", "route_docs", map[string]any{
			"rules": []map[string]string{
				{"when": `curr.out.status == "missing_info"`, "target_ref": "ask_clarification"},
				{"when": `curr.out.status == "ready"`, "target_ref": "develop"},
			},
			"default_ref": "stop",
		}),
		memory.NewResource("global", spi.KindStep, "", "ask_clarification", map[string]any{
			"command_ref": "ask_clarification",
			"with":        map[string]string{"message": `steps["check_docs"].out.message`},
			"next_ref":    "stop",
		}),
		memory.NewResource("global", spi.KindStep, "", "develop", map[string]any{
			"command_ref": "develop",
			"next_ref":    "review",
		}),
		memory.NewResource("global", spi.KindStep, "", "review", map[string]any{
			"command_ref": "review",
			"next_ref":    "route_review",
		}),
		memory.NewResource("global", spi.KindBranch, "", "route_review", map[string]any{
			"rules": []map[string]string{
				{"when": "curr.out.approved == true", "target_ref": "stop"},
			},
			"default_ref": "develop",
		}),
		memory.NewResource("global", spi.KindStep, "", "handled_fail", map[string]any{
			"command_ref": "fail_cmd",
			"next_ref":    "error_branch",
		}),
		memory.NewResource("global", spi.KindBranch, "", "error_branch", map[string]any{
			"rules": []map[string]string{
				{"when": "curr.exit_code != 0", "target_ref": "notify_error"},
			},
			"default_ref": "stop",
		}),
		memory.NewResource("global", spi.KindStep, "", "notify_error", map[string]any{
			"command_ref": "notify_error",
			"with":        map[string]string{"code": `steps["handled_fail"].exit_code`},
			"next_ref":    "stop",
		}),
		memory.NewResource("global", spi.KindStep, "", "unhandled_fail", map[string]any{
			"command_ref": "fail_cmd",
			"next_ref":    "stop",
		}),
		memory.NewResource("global", spi.KindRoute, "direct", "workflow", map[string]any{
			"entry_ref": "check_docs",
			"max_hops":  10,
		}),
		memory.NewResource("global", spi.KindRoute, "direct", "workflow_short_hops", map[string]any{
			"entry_ref": "develop",
			"max_hops":  3,
		}),
		memory.NewResource("global", spi.KindRoute, "direct", "handled_err_route", map[string]any{
			"entry_ref": "handled_fail",
		}),
		memory.NewResource("global", spi.KindRoute, "direct", "unhandled_err_route", map[string]any{
			"entry_ref": "unhandled_fail",
		}),
	)

	obs := metrics.New()
	eng := newEngineWithGoFuncs(t, gf, map[string]string{}, nil, obs)
	if err := eng.Reload(context.Background(), store); err != nil {
		t.Fatalf("Reload failed: %v", err)
	}

	// Branch 1: missing_info -> ask_clarification.
	ack1, err := eng.Trigger(context.Background(), "workflow", spi.TriggerEvent{
		Body: map[string]any{"status": "missing_info"},
	})
	if err != nil {
		t.Fatalf("missing_info trigger failed: %v", err)
	}
	if got := ack1.Outcome.Curr.Out.(map[string]any)["asked"]; got != "need details" {
		t.Fatalf("unexpected ask output: %#v", ack1.Outcome.Curr.Out)
	}

	// Branch 2: ready -> develop -> review -> develop -> review -> stop.
	devCount.Store(0)
	ack2, err := eng.Trigger(context.Background(), "workflow", spi.TriggerEvent{
		Body: map[string]any{"status": "ready"},
	})
	if err != nil {
		t.Fatalf("ready trigger failed: %v", err)
	}
	if devCount.Load() != 2 || ack2.Outcome.Hops != 8 {
		t.Fatalf("expected 2 dev attempts and 8 hops, got dev=%d hops=%d", devCount.Load(), ack2.Outcome.Hops)
	}

	// Max hops termination.
	devCount.Store(-100)
	if _, err := eng.Trigger(context.Background(), "workflow_short_hops", spi.TriggerEvent{}); !errors.Is(err, spi.ErrMaxHopsExceeded) {
		t.Fatalf("expected ErrMaxHopsExceeded, got: %v", err)
	}

	// Handled failure continues cleanly via branch rule.
	ack3, err := eng.Trigger(context.Background(), "handled_err_route", spi.TriggerEvent{})
	if err != nil {
		t.Fatalf("expected handled error branch to succeed, got: %v", err)
	}
	if ack3.Outcome.Curr.Out.(map[string]any)["notified_code"] != 3 {
		t.Fatalf("unexpected notified output: %#v", ack3.Outcome.Curr.Out)
	}

	// Unhandled failure aborts with ErrActionFailed.
	if _, err := eng.Trigger(context.Background(), "unhandled_err_route", spi.TriggerEvent{}); !errors.Is(err, spi.ErrActionFailed) {
		t.Fatalf("expected ErrActionFailed, got: %v", err)
	}

	if snap := obs.Snapshot(); snap.RunsCompleted != 3 || snap.RunsFailed != 2 || snap.InFlight != 0 {
		t.Fatalf("unexpected metrics snapshot: %+v", snap)
	}
}

func TestYAMLOverlayReplacesExecWithGoFuncAndRunsSubflow(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	baseYAML := `namespace: demo
commands:
  worker:
    type: exec
    spec:
      bin: /nonexistent/binary
      args: ['inputs.value']
  run_sub:
    type: subflow
    spec:
      entry_ref: sub_step
      output_expr: 'curr.out'
steps:
  sub_step:
    spec:
      command_ref: worker
      with:
        value: 'sprintf("sub:%s", inputs.item)'
      next_ref: stop
  main_step:
    spec:
      command_ref: run_sub
      with:
        item: 'trigger.body.name'
      next_ref: stop
routes:
  entry:
    type: direct
    spec:
      entry_ref: main_step
`
	overlayYAML := `namespace: demo
commands:
  worker:
    type: gofunc
    spec:
      handler: mock_worker
`
	basePath := filepath.Join(dir, "base.yaml")
	overlayPath := filepath.Join(dir, "overlay.yaml")
	if err := os.WriteFile(basePath, []byte(baseYAML), 0o644); err != nil {
		t.Fatalf("write base failed: %v", err)
	}
	if err := os.WriteFile(overlayPath, []byte(overlayYAML), 0o644); err != nil {
		t.Fatalf("write overlay failed: %v", err)
	}

	gf := gofunc.New()
	gf.Register("mock_worker", func(_ context.Context, inputs map[string]any) (any, error) {
		return map[string]any{"echo": inputs["value"]}, nil
	})
	eng := newEngineWithGoFuncs(t, gf, map[string]string{}, nil, nil)
	if err := eng.Reload(context.Background(), yamlstore.New([]string{basePath}, overlayPath)); err != nil {
		t.Fatalf("Reload with overlay failed: %v", err)
	}

	ack, err := eng.Trigger(context.Background(), "demo.entry", spi.TriggerEvent{
		Body: map[string]any{"name": "hok"},
	})
	if err != nil {
		t.Fatalf("Trigger failed: %v", err)
	}
	out := ack.Outcome.Curr.Out.(map[string]any)
	if out["echo"] != "sub:hok" {
		t.Fatalf("expected subflow echo 'sub:hok', got %#v", out)
	}
}

func TestConcurrencyLockKeyAndAtomicHotReload(t *testing.T) {
	t.Parallel()

	var sameActive atomic.Int32
	var sameMax atomic.Int32
	var diffReady atomic.Int32
	diffGate := make(chan struct{})
	inFlightStarted := make(chan struct{})
	releaseInFlight := make(chan struct{})

	gf := gofunc.New()
	gf.Register("v1_slow", func(_ context.Context, inputs map[string]any) (any, error) {
		mode, _ := inputs["mode"].(string)
		switch mode {
		case "same":
			cur := sameActive.Add(1)
			for {
				prev := sameMax.Load()
				if cur <= prev || sameMax.CompareAndSwap(prev, cur) {
					break
				}
			}
			time.Sleep(15 * time.Millisecond)
			sameActive.Add(-1)
		case "diff":
			if diffReady.Add(1) == 2 {
				close(diffGate)
			}
			<-diffGate
		case "reload":
			close(inFlightStarted)
			<-releaseInFlight
		}
		return map[string]any{"version": "v1"}, nil
	})
	gf.Register("v2_fast", func(_ context.Context, _ map[string]any) (any, error) {
		return map[string]any{"version": "v2"}, nil
	})

	makeStore := func(handler string) *memory.Store {
		return memory.New(
			memory.NewResource("global", spi.KindCommand, "gofunc", "op", map[string]any{"handler": handler}),
			memory.NewResource("global", spi.KindStep, "", "s1", map[string]any{
				"command_ref": "op",
				"with":        map[string]string{"mode": "trigger.body.mode"},
				"next_ref":    "stop",
			}),
			memory.NewResource("global", spi.KindRoute, "direct", "r1", map[string]any{
				"entry_ref":   "s1",
				"lock_key":    "trigger.body.key",
				"concurrency": 6,
				"queue_size":  20,
				"mode":        "sync",
			}),
		)
	}

	coord := memcoord.New()
	eng := newEngineWithGoFuncs(t, gf, map[string]string{}, coord, nil)
	if err := eng.Reload(context.Background(), makeStore("v1_slow")); err != nil {
		t.Fatalf("initial Reload failed: %v", err)
	}

	// Same lock_key serializes.
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			if _, err := eng.Trigger(context.Background(), "r1", spi.TriggerEvent{
				Body: map[string]any{"key": "shared", "mode": "same"},
			}); err != nil {
				t.Errorf("same-key trigger failed: %v", err)
			}
		})
	}
	wg.Wait()
	if sameMax.Load() != 1 {
		t.Fatalf("expected max concurrency 1 for same lock_key, got %d", sameMax.Load())
	}

	// Distinct lock_keys run in parallel.
	for _, key := range []string{"k1", "k2"} {
		wg.Go(func() {
			if _, err := eng.Trigger(context.Background(), "r1", spi.TriggerEvent{
				Body: map[string]any{"key": key, "mode": "diff"},
			}); err != nil {
				t.Errorf("diff-key trigger failed: %v", err)
			}
		})
	}
	select {
	case <-diffGate:
	case <-time.After(2 * time.Second):
		t.Fatalf("distinct lock_keys failed to run concurrently")
	}
	wg.Wait()

	// Atomic Reload while a v1 run is in flight: v1 finishes on v1, new run gets v2.
	v1Outcome := make(chan string, 1)
	go func() {
		ack, err := eng.Trigger(context.Background(), "r1", spi.TriggerEvent{
			Body: map[string]any{"key": "inflight", "mode": "reload"},
		})
		if err != nil {
			t.Errorf("in-flight v1 failed: %v", err)
			v1Outcome <- ""
			return
		}
		v1Outcome <- ack.Outcome.Curr.Out.(map[string]any)["version"].(string)
	}()

	<-inFlightStarted

	// Invalid reload must fail and keep v1 active.
	badStore := memory.New(memory.NewResource("global", spi.KindStep, "", "broken", map[string]any{"command_ref": "missing"}))
	if err := eng.Reload(context.Background(), badStore); err == nil {
		t.Fatalf("expected invalid reload to fail")
	}

	// Valid reload swaps to v2 while v1 is still paused.
	if err := eng.Reload(context.Background(), makeStore("v2_fast")); err != nil {
		t.Fatalf("v2 Reload failed: %v", err)
	}

	v2Ack, err := eng.Trigger(context.Background(), "r1", spi.TriggerEvent{
		Body: map[string]any{"key": "new", "mode": "fast"},
	})
	if err != nil {
		t.Fatalf("v2 trigger failed: %v", err)
	}
	if v2Ack.Outcome.Curr.Out.(map[string]any)["version"] != "v2" {
		t.Fatalf("expected new run to execute v2 snapshot")
	}

	close(releaseInFlight)
	if got := <-v1Outcome; got != "v1" {
		t.Fatalf("expected in-flight run to finish on v1 snapshot, got %q", got)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := eng.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	if coord.ActiveKeyCount() != 0 {
		t.Fatalf("expected 0 active lock keys after shutdown, got %d", coord.ActiveKeyCount())
	}
}

func TestHTTPHandlerDefaultEmptyBodyHMACSyncAndQueueFull(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("unix exec test")
	}

	secret := "webhook-secret"
	marker := filepath.Join(t.TempDir(), "inj-marker")
	asyncDone := make(chan string, 1)

	gf := gofunc.New()
	gf.Register("capture", func(_ context.Context, inputs map[string]any) (any, error) {
		val, _ := inputs["val"].(string)
		asyncDone <- val
		return map[string]any{"ok": true, "val": val}, nil
	})
	gate := make(chan struct{})
	gf.Register("hold", func(_ context.Context, _ map[string]any) (any, error) {
		<-gate
		return map[string]any{"done": true}, nil
	})

	store := memory.New(
		memory.NewResource("global", spi.KindFunc, "", "verify_sig", map[string]any{
			"params": []string{"raw", "sig", "secret"},
			"expr":   `hmacEqual(hmacSHA256(raw, secret), trimPrefix(sig, "sha256="))`,
		}),
		memory.NewResource("global", spi.KindCommand, "exec", "echo_literal", map[string]any{
			"bin":  "/bin/echo",
			"args": []string{`"-n"`, `inputs.val`},
		}),
		memory.NewResource("global", spi.KindCommand, "gofunc", "capture", nil),
		memory.NewResource("global", spi.KindCommand, "gofunc", "hold", nil),
		memory.NewResource("global", spi.KindStep, "", "run_echo", map[string]any{
			"command_ref": "echo_literal",
			"with":        map[string]string{"val": "trigger.body.msg"},
			"next_ref":    "run_capture",
		}),
		memory.NewResource("global", spi.KindStep, "", "run_capture", map[string]any{
			"command_ref": "capture",
			"with":        map[string]string{"val": `steps["run_echo"].stdout`},
			"next_ref":    "stop",
		}),
		memory.NewResource("global", spi.KindStep, "", "hold_step", map[string]any{
			"command_ref": "hold",
			"next_ref":    "stop",
		}),
		memory.NewResource("global", spi.KindRoute, "http", "async_hook", map[string]any{
			"path":      "/hooks/async",
			"methods":   []string{"POST"},
			"when":      `verify_sig(trigger.raw_body, trigger.headers["x-signature"], env["SECRET"])`,
			"entry_ref": "run_echo",
		}),
		memory.NewResource("global", spi.KindStep, "", "sync_echo", map[string]any{
			"command_ref": "echo_literal",
			"with":        map[string]string{"val": "trigger.body.msg"},
			"next_ref":    "sync_capture",
		}),
		memory.NewResource("global", spi.KindStep, "", "sync_capture", map[string]any{
			"command_ref": "capture",
			"with":        map[string]string{"val": `steps["sync_echo"].stdout`},
			"next_ref":    "stop",
		}),
		memory.NewResource("global", spi.KindRoute, "http", "sync_hook", map[string]any{
			"path":      "/hooks/sync",
			"methods":   []string{"POST"},
			"entry_ref": "sync_echo",
			"response":  map[string]any{"mode": "sync", "status": 200},
		}),
		memory.NewResource("global", spi.KindRoute, "http", "tiny_queue", map[string]any{
			"path":        "/hooks/tiny",
			"methods":     []string{"POST"},
			"entry_ref":   "hold_step",
			"concurrency": 1,
			"queue_size":  0,
		}),
	)

	eng := newEngineWithGoFuncs(t, gf, map[string]string{"SECRET": secret}, nil, nil)
	if err := eng.Reload(context.Background(), store); err != nil {
		t.Fatalf("Reload failed: %v", err)
	}
	srv := httptest.NewServer(eng.HTTPHandler())
	defer srv.Close()

	payload := `{"msg":"$(touch ` + marker + `)"}`
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	sig := "sha256=" + hex.EncodeToString(mac.Sum(nil))

	// Bad signature -> 403.
	badReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/hooks/async", strings.NewReader(payload))
	badReq.Header.Set("Content-Type", "application/json")
	badReq.Header.Set("X-Signature", "sha256=wrong")
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil {
		t.Fatalf("bad sig request failed: %v", err)
	}
	_ = badResp.Body.Close()
	if badResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for bad HMAC, got %d", badResp.StatusCode)
	}

	// Valid signature -> 200 OK with completely empty body, and shell metacharacters stay inert.
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/hooks/async", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Signature", sig)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("valid request failed: %v", err)
	}
	bodyBytes, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(bodyBytes) != 0 {
		t.Fatalf("expected 200 empty body, got status=%d body=%q", resp.StatusCode, string(bodyBytes))
	}

	select {
	case got := <-asyncDone:
		want := `$(touch ` + marker + `)`
		if got != want {
			t.Fatalf("expected literal payload %q, got %q", want, got)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("async run did not complete")
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("shell metacharacter injection occurred")
	}

	// Sync mode returns JSON output.
	syncResp, err := http.Post(srv.URL+"/hooks/sync", "application/json", strings.NewReader(`{"msg":"sync-ok"}`))
	if err != nil {
		t.Fatalf("sync POST failed: %v", err)
	}
	syncBody, _ := io.ReadAll(syncResp.Body)
	_ = syncResp.Body.Close()
	if syncResp.StatusCode != http.StatusOK || !strings.Contains(string(syncBody), `"sync-ok"`) {
		t.Fatalf("expected 200 sync JSON containing sync-ok, got status=%d body=%q", syncResp.StatusCode, string(syncBody))
	}

	// Wrong HTTP method -> 405.
	getResp, err := http.Get(srv.URL + "/hooks/async")
	if err != nil {
		t.Fatalf("GET failed: %v", err)
	}
	_ = getResp.Body.Close()
	if getResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", getResp.StatusCode)
	}

	// Queue full -> 429.
	r1, err := http.Post(srv.URL+"/hooks/tiny", "application/json", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatalf("tiny 1 failed: %v", err)
	}
	_ = r1.Body.Close()
	if r1.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for first tiny request, got %d", r1.StatusCode)
	}
	r2, err := http.Post(srv.URL+"/hooks/tiny", "application/json", bytes.NewReader([]byte(`{}`)))
	if err != nil {
		t.Fatalf("tiny 2 failed: %v", err)
	}
	_ = r2.Body.Close()
	if r2.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 when queue full, got %d", r2.StatusCode)
	}
	close(gate)

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := eng.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
}

func TestSubflowMaxDepthMalformedJSONAndHTTP404And413(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("unix exec test")
	}

	gf := gofunc.New()
	gf.Register("record_json_err", func(_ context.Context, inputs map[string]any) (any, error) {
		return map[string]any{"exit_code": inputs["code"]}, nil
	})

	store := memory.New(
		memory.NewResource("global", spi.KindCommand, "subflow", "recurse_cmd", map[string]any{
			"entry_ref": "recurse_step",
		}),
		memory.NewResource("global", spi.KindStep, "", "recurse_step", map[string]any{
			"command_ref": "recurse_cmd",
			"next_ref":    "stop",
		}),
		memory.NewResource("global", spi.KindRoute, "direct", "recurse_route", map[string]any{
			"entry_ref": "recurse_step",
			"max_hops":  50,
		}),

		memory.NewResource("global", spi.KindCommand, "exec", "bad_json_cmd", map[string]any{
			"bin":          "/bin/echo",
			"args":         []string{`"-n"`, `"{invalid-json"`},
			"parse_stdout": "json",
		}),
		memory.NewResource("global", spi.KindCommand, "gofunc", "record_json_err", nil),
		memory.NewResource("global", spi.KindStep, "", "bad_json_handled", map[string]any{
			"command_ref": "bad_json_cmd",
			"next_ref":    "json_err_branch",
		}),
		memory.NewResource("global", spi.KindBranch, "", "json_err_branch", map[string]any{
			"rules": []map[string]string{
				{"when": "curr.exit_code == -2", "target_ref": "handle_json_err"},
			},
			"default_ref": "stop",
		}),
		memory.NewResource("global", spi.KindStep, "", "handle_json_err", map[string]any{
			"command_ref": "record_json_err",
			"with":        map[string]string{"code": "curr.exit_code"},
			"next_ref":    "stop",
		}),
		memory.NewResource("global", spi.KindStep, "", "bad_json_unhandled", map[string]any{
			"command_ref": "bad_json_cmd",
			"next_ref":    "stop",
		}),
		memory.NewResource("global", spi.KindRoute, "direct", "json_handled", map[string]any{
			"entry_ref": "bad_json_handled",
		}),
		memory.NewResource("global", spi.KindRoute, "direct", "json_unhandled", map[string]any{
			"entry_ref": "bad_json_unhandled",
		}),
		memory.NewResource("global", spi.KindRoute, "http", "small_body", map[string]any{
			"path":           "/hooks/small",
			"methods":        []string{"POST"},
			"max_body_bytes": 16,
			"entry_ref":      "bad_json_handled",
		}),
	)

	eng := newEngineWithGoFuncs(t, gf, map[string]string{}, nil, nil)
	if err := eng.Reload(context.Background(), store); err != nil {
		t.Fatalf("Reload failed: %v", err)
	}

	// Recursive subflow hits max recursion depth (default 8).
	if _, err := eng.Trigger(context.Background(), "recurse_route", spi.TriggerEvent{}); !errors.Is(err, spi.ErrMaxSubflowDepth) {
		t.Fatalf("expected ErrMaxSubflowDepth, got: %v", err)
	}

	// Malformed JSON (-2) handled by explicit branch rule.
	ack, err := eng.Trigger(context.Background(), "json_handled", spi.TriggerEvent{})
	if err != nil {
		t.Fatalf("expected handled malformed JSON branch to succeed, got: %v", err)
	}
	if got := ack.Outcome.Curr.Out.(map[string]any)["exit_code"]; got != -2 {
		t.Fatalf("expected exit_code -2, got %#v", got)
	}

	// Malformed JSON (-2) without branch aborts with ErrActionFailed.
	if _, err := eng.Trigger(context.Background(), "json_unhandled", spi.TriggerEvent{}); !errors.Is(err, spi.ErrActionFailed) {
		t.Fatalf("expected ErrActionFailed for unhandled malformed JSON, got: %v", err)
	}

	srv := httptest.NewServer(eng.HTTPHandler())
	defer srv.Close()

	// Unknown path -> 404.
	resp404, err := http.Post(srv.URL+"/hooks/does-not-exist", "application/json", strings.NewReader(`{}`))
	if err != nil {
		t.Fatalf("404 POST failed: %v", err)
	}
	_ = resp404.Body.Close()
	if resp404.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", resp404.StatusCode)
	}

	// Oversized payload -> 413.
	oversized := `{"msg":"` + strings.Repeat("a", 64) + `"}`
	resp413, err := http.Post(srv.URL+"/hooks/small", "application/json", strings.NewReader(oversized))
	if err != nil {
		t.Fatalf("413 POST failed: %v", err)
	}
	_ = resp413.Body.Close()
	if resp413.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413, got %d", resp413.StatusCode)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := eng.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
}

type dryRunProbeDriver struct{}

func (dryRunProbeDriver) Compile(_ spi.CompileContext, raw spi.RawResource) (spi.CompiledAction, error) {
	return dryRunProbeAction{id: raw.QualifiedID(), typ: raw.Type}, nil
}

type dryRunProbeAction struct {
	id  spi.QualifiedID
	typ string
}

func (a dryRunProbeAction) ID() spi.QualifiedID { return a.id }
func (a dryRunProbeAction) Type() string        { return a.typ }
func (a dryRunProbeAction) Execute(ctx context.Context, input spi.ActionInput) (spi.ActionResult, error) {
	return spi.ActionResult{
		Code: 0,
		Out: map[string]any{
			"input_dry_run": input.DryRun,
			"ctx_dry_run":   spi.IsDryRun(ctx),
			"env_dry_run":   input.EvalEnv.DryRun,
		},
	}, nil
}

func TestDryRunPropagationAcrossSubflowDriversAndSlog(t *testing.T) {
	t.Parallel()

	var logBuf bytes.Buffer
	var dryBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	gf := gofunc.New()
	gf.Register("check_handler", func(ctx context.Context, _ map[string]any) (any, error) {
		return map[string]any{"ctx_dry_run": spi.IsDryRun(ctx)}, nil
	})
	gf.RegisterAction("check_action", func(ctx context.Context, input spi.ActionInput) (spi.ActionResult, error) {
		return spi.ActionResult{
			Code: 0,
			Out: map[string]any{
				"input_dry_run": input.DryRun,
				"ctx_dry_run":   spi.IsDryRun(ctx),
				"env_dry_run":   input.EvalEnv.DryRun,
			},
		}, nil
	})

	reg := registry.New()
	if err := stdlib.RegisterAll(
		reg,
		stdlib.WithExecDriver(execaction.New(execaction.WithLogger(logger), execaction.WithDryRunWriter(&dryBuf))),
		stdlib.WithGoFuncDriver(gf),
	); err != nil {
		t.Fatalf("stdlib.RegisterAll failed: %v", err)
	}
	if err := reg.RegisterAction("probe", dryRunProbeDriver{}); err != nil {
		t.Fatalf("RegisterAction probe failed: %v", err)
	}

	eng, err := engine.New(reg, engine.WithDryRun(true), engine.WithObserver(slogobs.New(logger)))
	if err != nil {
		t.Fatalf("engine.New failed: %v", err)
	}
	if !eng.DryRun() {
		t.Fatalf("expected eng.DryRun() to be true")
	}

	store := memory.New(
		memory.NewResource("global", spi.KindCommand, "exec", "missing_json", map[string]any{
			"bin":          "/nonexistent/should-not-run",
			"args":         []string{`"--check"`},
			"parse_stdout": "json",
		}),
		memory.NewResource("global", spi.KindCommand, "gofunc", "check_handler", nil),
		memory.NewResource("global", spi.KindCommand, "gofunc", "check_action", nil),
		memory.NewResource("global", spi.KindCommand, "probe", "custom_probe", nil),
		memory.NewResource("global", spi.KindCommand, "subflow", "nested", map[string]any{
			"entry_ref":   "sub_handler",
			"output_expr": `{"handler": steps["sub_handler"].out, "action": steps["sub_action"].out, "probe": steps["sub_probe"].out}`,
		}),
		memory.NewResource("global", spi.KindStep, "", "start", map[string]any{
			"command_ref": "missing_json",
			"next_ref":    "dry_branch",
		}),
		memory.NewResource("global", spi.KindBranch, "", "dry_branch", map[string]any{
			"rules": []map[string]string{
				{"when": `curr.out.status == "prod"`, "target_ref": "stop"},
				{"when": `dry_run == true`, "target_ref": "run_sub"},
			},
			"default_ref": "stop",
		}),
		memory.NewResource("global", spi.KindStep, "", "run_sub", map[string]any{
			"command_ref": "nested",
			"next_ref":    "stop",
		}),
		memory.NewResource("global", spi.KindStep, "", "sub_handler", map[string]any{
			"command_ref": "check_handler",
			"next_ref":    "sub_action",
		}),
		memory.NewResource("global", spi.KindStep, "", "sub_action", map[string]any{
			"command_ref": "check_action",
			"next_ref":    "sub_probe",
		}),
		memory.NewResource("global", spi.KindStep, "", "sub_probe", map[string]any{
			"command_ref": "custom_probe",
			"next_ref":    "stop",
		}),
		memory.NewResource("global", spi.KindRoute, "direct", "entry", map[string]any{
			"when":      `dry_run == true`,
			"entry_ref": "start",
		}),
	)

	if err := eng.Reload(context.Background(), store); err != nil {
		t.Fatalf("Reload failed: %v", err)
	}

	ack, err := eng.Trigger(context.Background(), "entry", spi.TriggerEvent{})
	if err != nil {
		t.Fatalf("Trigger failed: %v", err)
	}

	out := ack.Outcome.Curr.Out.(map[string]any)
	if out["handler"].(map[string]any)["ctx_dry_run"] != true {
		t.Fatalf("expected HandlerFunc ctx dry_run=true, got %#v", out["handler"])
	}
	for _, key := range []string{"action", "probe"} {
		m := out[key].(map[string]any)
		if m["input_dry_run"] != true || m["ctx_dry_run"] != true || m["env_dry_run"] != true {
			t.Fatalf("expected %s to observe dry_run=true across input/ctx/env, got %#v", key, m)
		}
	}

	if !strings.Contains(dryBuf.String(), "[hok] dry-run action=global.missing_json") {
		t.Fatalf("expected exec dry-run record in writer, got %q", dryBuf.String())
	}
	if !strings.Contains(logBuf.String(), "dry_run=true") {
		t.Fatalf("expected slogobs events to include dry_run=true, got %q", logBuf.String())
	}
}
