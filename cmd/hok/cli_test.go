package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mindmain/hok/pkg/compiler"
)

func writeSampleConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	content := `namespace: demo
funcs:
  always_true:
    params: ["x"]
    expr: 'x != ""'
commands:
  greet:
    type: exec
    spec:
      bin: /bin/echo
      args: ['"-n"', 'inputs.msg']
steps:
  start:
    spec:
      command_ref: greet
      with:
        msg: 'trigger.body.msg'
      next_ref: stop
routes:
  hook:
    type: http
    spec:
      path: /webhooks/demo
      methods: ["POST"]
      when: 'always_true(trigger.body.msg)'
      entry_ref: start
`
	path := filepath.Join(dir, "demo.yaml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write sample config failed: %v", err)
	}
	return path
}

func TestRootCommandStructureAndFlagIsolation(t *testing.T) {
	t.Parallel()

	r1 := newRootCmd()
	r2 := newRootCmd()

	for _, name := range []string{"serve", "validate", "graph", "version"} {
		cmd, _, err := r1.Find([]string{name})
		if err != nil || cmd == nil || cmd.Parent() != r1 {
			t.Fatalf("expected direct child command %q, got cmd=%v err=%v", name, cmd, err)
		}
	}

	var out1 bytes.Buffer
	r1.SetOut(&out1)
	r1.SetArgs([]string{"version"})
	if err := r1.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("version command failed: %v", err)
	}
	if !strings.Contains(out1.String(), "hok dev") {
		t.Fatalf("unexpected version output: %q", out1.String())
	}

	// Mutating flags on r1 must not leak into r2.
	if err := r1.PersistentFlags().Set("log-format", "json"); err != nil {
		t.Fatalf("set flag on r1 failed: %v", err)
	}
	got, err := r2.PersistentFlags().GetString("log-format")
	if err != nil {
		t.Fatalf("get flag on r2 failed: %v", err)
	}
	if got != "text" {
		t.Fatalf("flag state leaked between roots: expected 'text', got %q", got)
	}
}

func TestValidateGraphAndViperEnvOverride(t *testing.T) {
	cfgPath := writeSampleConfig(t)
	t.Setenv("HOK_CONFIG", cfgPath)

	var out bytes.Buffer
	root := newRootCmd()
	root.SetOut(&out)
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{"validate"})
	if err := root.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("validate using HOK_CONFIG failed: %v", err)
	}
	if !strings.Contains(out.String(), "valid: funcs=1 actions=1 nodes=1 routes=1") {
		t.Fatalf("unexpected validate output: %q", out.String())
	}

	var graphOut bytes.Buffer
	graphRoot := newRootCmd()
	graphRoot.SetOut(&graphOut)
	graphRoot.SetArgs([]string{"graph", "-c", cfgPath, "--format", "json"})
	if err := graphRoot.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("graph json failed: %v", err)
	}
	var info compiler.GraphInfo
	if err := json.Unmarshal(graphOut.Bytes(), &info); err != nil {
		t.Fatalf("unmarshal graph json failed: %v", err)
	}
	if info.Summary.Routes != 1 || info.Summary.Nodes != 1 {
		t.Fatalf("unexpected graph summary: %+v", info.Summary)
	}

	var dotOut bytes.Buffer
	dotRoot := newRootCmd()
	dotRoot.SetOut(&dotOut)
	dotRoot.SetArgs([]string{"graph", "-c", cfgPath, "--format", "dot"})
	if err := dotRoot.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("graph dot failed: %v", err)
	}
	if !strings.Contains(dotOut.String(), "digraph hok") {
		t.Fatalf("expected DOT output, got %q", dotOut.String())
	}

	// Missing --config fails cleanly.
	t.Setenv("HOK_CONFIG", "")
	badRoot := newRootCmd()
	badRoot.SetArgs([]string{"validate"})
	if err := badRoot.ExecuteContext(context.Background()); err == nil {
		t.Fatalf("expected error when --config is omitted")
	}
}

func TestServeLifecycleAndGracefulShutdown(t *testing.T) {
	t.Parallel()

	cfgPath := writeSampleConfig(t)

	// Reserve two ephemeral loopback ports briefly to avoid fixed-port collisions.
	ln1, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 1 failed: %v", err)
	}
	addr := ln1.Addr().String()
	_ = ln1.Close()

	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen 2 failed: %v", err)
	}
	healthAddr := ln2.Addr().String()
	_ = ln2.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	root := newRootCmd()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})
	root.SetArgs([]string{
		"serve",
		"-c", cfgPath,
		"--listen", addr,
		"--health-listen", healthAddr,
		"--shutdown-timeout", "2s",
	})

	errCh := make(chan error, 1)
	go func() {
		errCh <- root.ExecuteContext(ctx)
	}()

	// Wait for /readyz to return 200.
	client := &http.Client{Timeout: 500 * time.Millisecond}
	deadline := time.Now().Add(3 * time.Second)
	ready := false
	for time.Now().Before(deadline) {
		resp, reqErr := client.Get("http://" + healthAddr + "/readyz")
		if reqErr == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !ready {
		cancel()
		t.Fatalf("server did not become ready on %s", healthAddr)
	}

	resp, err := client.Post("http://"+addr+"/webhooks/demo", "application/json", strings.NewReader(`{"msg":"hello"}`))
	if err != nil {
		cancel()
		t.Fatalf("POST webhook failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(body) != 0 {
		cancel()
		t.Fatalf("expected 200 empty body, got status=%d body=%q", resp.StatusCode, string(body))
	}

	cancel()
	select {
	case serveErr := <-errCh:
		if serveErr != nil {
			t.Fatalf("serve returned error on graceful shutdown: %v", serveErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("serve did not shut down within deadline")
	}
}
