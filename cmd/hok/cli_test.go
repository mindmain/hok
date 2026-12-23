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

	for _, name := range []string{"serve", "validate", "graph", "docs", "version"} {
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

func TestDocsCommandAndGeneratedSync(t *testing.T) {
	t.Parallel()

	// Verify aliases resolve directly to docs.
	for _, alias := range []string{"doc", "guide"} {
		r := newRootCmd()
		cmd, _, err := r.Find([]string{alias})
		if err != nil || cmd == nil || cmd.Name() != "docs" || cmd.Parent() != r {
			t.Fatalf("expected alias %q to resolve to docs child, got cmd=%v err=%v", alias, cmd, err)
		}
	}

	// --list output.
	var listOut bytes.Buffer
	listRoot := newRootCmd()
	listRoot.SetOut(&listOut)
	listRoot.SetArgs([]string{"docs", "--list"})
	if err := listRoot.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("docs --list failed: %v", err)
	}
	for _, topic := range []string{"cli", "yaml", "drivers", "expr", "ops"} {
		if !strings.Contains(listOut.String(), topic) {
			t.Fatalf("expected topic %q in docs --list output: %q", topic, listOut.String())
		}
	}

	// Single topic output.
	var topicOut bytes.Buffer
	topicRoot := newRootCmd()
	topicRoot.SetOut(&topicOut)
	topicRoot.SetArgs([]string{"docs", "yaml"})
	if err := topicRoot.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("docs yaml failed: %v", err)
	}
	if !strings.Contains(topicOut.String(), "# YAML Schema, Namespaces, and Overlays") {
		t.Fatalf("unexpected yaml topic output: %q", topicOut.String())
	}

	// Combined output.
	var fullOut bytes.Buffer
	fullRoot := newRootCmd()
	fullRoot.SetOut(&fullOut)
	fullRoot.SetArgs([]string{"docs"})
	if err := fullRoot.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("docs full output failed: %v", err)
	}
	if !strings.Contains(fullOut.String(), "# hok CLI Guide") || !strings.Contains(fullOut.String(), "# Operations, Server Lifecycle & Containers") {
		t.Fatalf("combined docs missing expected headings")
	}

	// Invalid topic and incompatible flag combinations.
	for _, args := range [][]string{
		{"docs", "nonexistent"},
		{"docs", "--list", "yaml"},
		{"docs", "--list", "--generate-dir", t.TempDir()},
		{"docs", "--generate-dir", t.TempDir(), "yaml"},
	} {
		bad := newRootCmd()
		bad.SetOut(&bytes.Buffer{})
		bad.SetErr(&bytes.Buffer{})
		bad.SetArgs(args)
		if err := bad.ExecuteContext(context.Background()); err == nil {
			t.Fatalf("expected error for args %v", args)
		}
	}

	// Generate into temp dir and compare byte-for-byte with committed docs/cli/.
	genDir := t.TempDir()
	genRoot := newRootCmd()
	genRoot.SetOut(&bytes.Buffer{})
	genRoot.SetArgs([]string{"docs", "--generate-dir", genDir})
	if err := genRoot.ExecuteContext(context.Background()); err != nil {
		t.Fatalf("docs --generate-dir failed: %v", err)
	}

	committedDir := filepath.Join("..", "..", "docs", "cli")
	assertDirsEqual(t, genDir, committedDir)
}

func assertDirsEqual(t *testing.T, wantDir, gotDir string) {
	t.Helper()
	wantFiles := collectRelFiles(t, wantDir)
	gotFiles := collectRelFiles(t, gotDir)

	if len(wantFiles) != len(gotFiles) {
		t.Fatalf("docs/cli file count mismatch: generated=%v committed=%v (run `task docs`)", sortedKeys(wantFiles), sortedKeys(gotFiles))
	}
	for rel, wantData := range wantFiles {
		gotData, ok := gotFiles[rel]
		if !ok {
			t.Fatalf("missing committed doc file %q (run `task docs`)", rel)
		}
		if !bytes.Equal(wantData, gotData) {
			t.Fatalf("generated doc %q is out of sync with committed copy (run `task docs`)", rel)
		}
	}
}

func collectRelFiles(t *testing.T, root string) map[string][]byte {
	t.Helper()
	files := make(map[string][]byte)
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = data
		return nil
	})
	if err != nil {
		t.Fatalf("walk %q failed: %v", root, err)
	}
	return files
}

func sortedKeys(m map[string][]byte) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	// Simple sort without extra import.
	for i := range keys {
		for j := i + 1; j < len(keys); j++ {
			if keys[j] < keys[i] {
				keys[i], keys[j] = keys[j], keys[i]
			}
		}
	}
	return keys
}

func TestServeDryRunAppendsLogAndValidatesFlags(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "dryrun.yaml")
	content := `namespace: demo
commands:
  missing_bin:
    type: exec
    spec:
      bin: /nonexistent/hok-dry-run-bin
      args: ['"--msg"', 'inputs.msg']
steps:
  start:
    spec:
      command_ref: missing_bin
      with:
        msg: 'trigger.body.msg'
      next_ref: stop
routes:
  hook:
    type: http
    spec:
      path: /webhooks/dry
      methods: ["POST"]
      entry_ref: start
      response:
        mode: sync
        status: 200
`
	if err := os.WriteFile(cfgPath, []byte(content), 0o644); err != nil {
		t.Fatalf("write dry-run config failed: %v", err)
	}

	logPath := filepath.Join(dir, "nested", "dry-run.log")
	if err := os.MkdirAll(filepath.Dir(logPath), 0o750); err != nil {
		t.Fatalf("mkdir log dir failed: %v", err)
	}
	existing := "2026-01-01T00:00:00Z [hok] dry-run existing=true\n"
	if err := os.WriteFile(logPath, []byte(existing), 0o600); err != nil {
		t.Fatalf("seed dry-run log failed: %v", err)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve listen port failed: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	healthLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve health port failed: %v", err)
	}
	healthAddr := healthLn.Addr().String()
	_ = healthLn.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var stderrBuf bytes.Buffer
	root := newRootCmd()
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&stderrBuf)
	root.SetArgs([]string{
		"serve",
		"-c", cfgPath,
		"--listen", addr,
		"--health-listen", healthAddr,
		"--dry-run",
		"--dry-run-log", logPath,
		"--shutdown-timeout", "2s",
	})

	errCh := make(chan error, 1)
	go func() {
		errCh <- root.ExecuteContext(ctx)
	}()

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
		t.Fatalf("dry-run server did not become ready on %s", healthAddr)
	}

	for _, msg := range []string{"first", "second event"} {
		resp, reqErr := client.Post("http://"+addr+"/webhooks/dry", "application/json", strings.NewReader(`{"msg":"`+msg+`"}`))
		if reqErr != nil {
			cancel()
			t.Fatalf("POST webhook %q failed: %v", msg, reqErr)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			cancel()
			t.Fatalf("expected 200 in dry-run mode for %q, got status=%d body=%q", msg, resp.StatusCode, string(body))
		}
	}

	cancel()
	select {
	case serveErr := <-errCh:
		if serveErr != nil {
			t.Fatalf("dry-run serve returned error on shutdown: %v", serveErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatalf("dry-run serve did not shut down within deadline")
	}

	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read dry-run log failed: %v", err)
	}
	gotLog := string(data)
	if !strings.HasPrefix(gotLog, existing) {
		t.Fatalf("expected dry-run log to preserve existing content in append mode, got %q", gotLog)
	}
	lines := strings.Split(strings.TrimSuffix(gotLog, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 lines (1 existing + 2 appended), got %d: %q", len(lines), gotLog)
	}
	if !strings.Contains(lines[1], "action=demo.missing_bin") || !strings.Contains(lines[1], "cmd=/nonexistent/hok-dry-run-bin --msg first") {
		t.Fatalf("unexpected first appended line: %q", lines[1])
	}
	if !strings.Contains(lines[2], "action=demo.missing_bin") || !strings.Contains(lines[2], `cmd=/nonexistent/hok-dry-run-bin --msg "second event"`) {
		t.Fatalf("unexpected second appended line: %q", lines[2])
	}
	if !strings.Contains(stderrBuf.String(), "dry_run=true") {
		t.Fatalf("expected server startup log to include dry_run=true, got %q", stderrBuf.String())
	}

	// Flag validation errors.
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{
			name: "dry-run-log without dry-run",
			args: []string{"serve", "-c", cfgPath, "--dry-run-log", filepath.Join(dir, "out.log")},
			want: "--dry-run-log requires --dry-run",
		},
		{
			name: "blank dry-run-log",
			args: []string{"serve", "-c", cfgPath, "--dry-run", "--dry-run-log", "   "},
			want: "--dry-run-log must not be blank",
		},
	} {
		bad := newRootCmd()
		bad.SetOut(&bytes.Buffer{})
		bad.SetErr(&bytes.Buffer{})
		bad.SetArgs(tc.args)
		if err := bad.ExecuteContext(context.Background()); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: expected error containing %q, got %v", tc.name, tc.want, err)
		}
	}
}

func TestServeDryRunViperEnvValidation(t *testing.T) {
	cfgPath := writeSampleConfig(t)

	// Invalid HOK_DRY_RUN fails cleanly.
	t.Setenv("HOK_DRY_RUN", "maybe")
	bad := newRootCmd()
	bad.SetOut(&bytes.Buffer{})
	bad.SetErr(&bytes.Buffer{})
	bad.SetArgs([]string{"serve", "-c", cfgPath})
	if err := bad.ExecuteContext(context.Background()); err == nil || !strings.Contains(err.Error(), "invalid dry-run") {
		t.Fatalf("expected invalid dry-run error, got %v", err)
	}

	// Valid HOK_DRY_RUN=true enables dry-run mode without --dry-run flag.
	t.Setenv("HOK_DRY_RUN", "true")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve listen port failed: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	healthLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("reserve health port failed: %v", err)
	}
	healthAddr := healthLn.Addr().String()
	_ = healthLn.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var stderrBuf bytes.Buffer
	okRoot := newRootCmd()
	okRoot.SetOut(&bytes.Buffer{})
	okRoot.SetErr(&stderrBuf)
	okRoot.SetArgs([]string{
		"serve",
		"-c", cfgPath,
		"--listen", addr,
		"--health-listen", healthAddr,
		"--shutdown-timeout", "2s",
	})

	errCh := make(chan error, 1)
	go func() {
		errCh <- okRoot.ExecuteContext(ctx)
	}()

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
	cancel()
	if !ready {
		t.Fatalf("server with HOK_DRY_RUN=true did not become ready on %s", healthAddr)
	}
	if err := <-errCh; err != nil {
		t.Fatalf("serve returned error: %v", err)
	}
	if !strings.Contains(stderrBuf.String(), "dry_run=true") {
		t.Fatalf("expected HOK_DRY_RUN=true to appear in startup log, got %q", stderrBuf.String())
	}
}
