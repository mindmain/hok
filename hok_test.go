package hok_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mindmain/hok"
)

func TestOpenYAMLAndValidateYAML(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	snap, err := hok.ValidateYAML(ctx, []string{"./examples/base"}, []string{"./examples/overlays/local.yaml"})
	if err != nil {
		t.Fatalf("ValidateYAML failed: %v", err)
	}
	sum := snap.Summary()
	if sum.Funcs != 1 || sum.Actions != 4 || sum.Nodes != 6 || sum.Routes != 1 {
		t.Fatalf("unexpected example summary: %+v", sum)
	}

	eng, err := hok.OpenYAML(ctx, []string{"./examples/base"}, []string{"./examples/overlays/local.yaml"})
	if err != nil {
		t.Fatalf("OpenYAML failed: %v", err)
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := eng.Shutdown(shutCtx); err != nil {
			t.Errorf("Shutdown failed: %v", err)
		}
	}()

	if eng.Snapshot() == nil {
		t.Fatalf("expected non-nil active snapshot")
	}
}

func TestRootFacadeGoFuncHTTPAndGuardError(t *testing.T) {
	t.Parallel()

	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	eng, err := hok.New(
		hok.WithEnv(map[string]string{"EXPECTED_TOKEN": "secret-token"}),
		hok.WithLogger(logger),
		hok.WithGoFunc("greet", func(_ context.Context, inputs map[string]any) (any, error) {
			name, _ := inputs["name"].(string)
			return map[string]any{"greeting": "hello " + name}, nil
		}),
	)
	if err != nil {
		t.Fatalf("hok.New failed: %v", err)
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := eng.Shutdown(shutCtx); err != nil {
			t.Errorf("Shutdown failed: %v", err)
		}
	}()

	err = eng.ReloadResources(context.Background(),
		hok.NewResource("global", hok.KindCommand, "gofunc", "greet", nil),
		hok.NewResource("global", hok.KindStep, "", "start", map[string]any{
			"command_ref": "greet",
			"with":        map[string]string{"name": "trigger.body.name"},
			"next_ref":    "stop",
		}),
		hok.NewResource("global", hok.KindRoute, "direct", "hello_direct", map[string]any{
			"when":      `trigger.headers["x-token"] == env["EXPECTED_TOKEN"]`,
			"entry_ref": "start",
		}),
		hok.NewResource("global", hok.KindRoute, "http", "hello_http", map[string]any{
			"path":      "/hello",
			"methods":   []string{"POST"},
			"entry_ref": "start",
			"response":  map[string]any{"mode": "sync", "status": 200},
		}),
	)
	if err != nil {
		t.Fatalf("ReloadResources failed: %v", err)
	}

	// Guard rejection is exposed directly via hok.ErrGuardRejected.
	if _, err := eng.Trigger(context.Background(), "hello_direct", hok.TriggerEvent{
		Headers: map[string]string{"X-Token": "wrong"},
		Body:    map[string]any{"name": "world"},
	}); !errors.Is(err, hok.ErrGuardRejected) {
		t.Fatalf("expected ErrGuardRejected, got: %v", err)
	}

	ack, err := eng.Trigger(context.Background(), "hello_direct", hok.TriggerEvent{
		Headers: map[string]string{"X-Token": "secret-token"},
		Body:    map[string]any{"name": "world"},
	})
	if err != nil {
		t.Fatalf("Trigger failed: %v", err)
	}
	if got := ack.Outcome.Curr.Out.(map[string]any)["greeting"]; got != "hello world" {
		t.Fatalf("unexpected greeting: %#v", ack.Outcome.Curr.Out)
	}

	srv := httptest.NewServer(eng.HTTPHandler())
	defer srv.Close()

	resp, err := http.Post(srv.URL+"/hello", "application/json", strings.NewReader(`{"name":"http"}`))
	if err != nil {
		t.Fatalf("HTTP POST failed: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	if logBuf.Len() == 0 {
		t.Fatalf("expected slog output from WithLogger")
	}
}

func TestOpenErrorCleanupAndOptionValidation(t *testing.T) {
	t.Parallel()

	broken := hok.MemoryStore(
		hok.NewResource("global", hok.KindStep, "", "s1", map[string]any{"command_ref": "does_not_exist"}),
	)
	if _, err := hok.Open(context.Background(), broken); err == nil {
		t.Fatalf("expected Open to fail on broken reference")
	}

	reg := &hok.Registry{}
	if _, err := hok.New(
		hok.WithRegistry(reg),
		hok.WithGoFunc("fn", func(_ context.Context, _ map[string]any) (any, error) { return nil, nil }),
	); err == nil || !strings.Contains(err.Error(), "WithRegistry") {
		t.Fatalf("expected explicit conflict error for WithRegistry + WithGoFunc, got: %v", err)
	}

	var dryBuf bytes.Buffer
	if _, err := hok.New(
		hok.WithRegistry(reg),
		hok.WithDryRunWriter(&dryBuf),
	); err == nil || !strings.Contains(err.Error(), "WithDryRunWriter") {
		t.Fatalf("expected explicit conflict error for WithRegistry + WithDryRunWriter, got: %v", err)
	}
}

func TestRootFacadeDryRunAndWriter(t *testing.T) {
	t.Parallel()

	var logBuf bytes.Buffer
	var dryBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	eng, err := hok.New(
		hok.WithDryRun(true),
		hok.WithLogger(logger),
		hok.WithDryRunWriter(&dryBuf),
		hok.WithGoFunc("check_ctx", func(ctx context.Context, _ map[string]any) (any, error) {
			return map[string]any{"dry_run": hok.IsDryRun(ctx)}, nil
		}),
	)
	if err != nil {
		t.Fatalf("hok.New failed: %v", err)
	}
	if !eng.DryRun() {
		t.Fatalf("expected eng.DryRun() to be true")
	}
	defer func() {
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := eng.Shutdown(shutCtx); err != nil {
			t.Errorf("Shutdown failed: %v", err)
		}
	}()

	err = eng.ReloadResources(context.Background(),
		hok.NewResource("global", hok.KindCommand, "exec", "sim", map[string]any{
			"bin":  "/nonexistent/bin",
			"args": []string{`inputs.arg`},
		}),
		hok.NewResource("global", hok.KindCommand, "gofunc", "check_ctx", nil),
		hok.NewResource("global", hok.KindStep, "", "s1", map[string]any{
			"command_ref": "sim",
			"with":        map[string]string{"arg": `"hello"`},
			"next_ref":    "s2",
		}),
		hok.NewResource("global", hok.KindStep, "", "s2", map[string]any{
			"command_ref": "check_ctx",
			"next_ref":    "stop",
		}),
		hok.NewResource("global", hok.KindRoute, "direct", "run", map[string]any{
			"entry_ref": "s1",
		}),
	)
	if err != nil {
		t.Fatalf("ReloadResources failed: %v", err)
	}

	ack, err := eng.Trigger(context.Background(), "run", hok.TriggerEvent{})
	if err != nil {
		t.Fatalf("Trigger failed: %v", err)
	}
	if ack.Outcome.Curr.Out.(map[string]any)["dry_run"] != true {
		t.Fatalf("expected hok.IsDryRun(ctx) to return true, got %#v", ack.Outcome.Curr.Out)
	}
	if !strings.Contains(dryBuf.String(), "[hok] dry-run action=global.sim") {
		t.Fatalf("expected dry-run record in writer, got %q", dryBuf.String())
	}
	if !strings.Contains(logBuf.String(), "exec dry-run") {
		t.Fatalf("expected exec dry-run log entry, got %q", logBuf.String())
	}
}
