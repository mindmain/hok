package execaction_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/mindmain/hok/pkg/exprvm"
	"github.com/mindmain/hok/pkg/spi"
	execaction "github.com/mindmain/hok/pkg/stdlib/actions/exec"
	"github.com/mindmain/hok/pkg/store/memory"
)

type compileCtxAdapter struct {
	spi.ExprCompiler
	ns string
}

func (c compileCtxAdapter) ResolveRef(_ string, _ spi.ResourceKind, _ string) (spi.QualifiedID, error) {
	return spi.QualifiedID{}, nil
}
func (c compileCtxAdapter) Namespace() string { return c.ns }

func compileExec(t *testing.T, spec execaction.Spec) spi.CompiledAction {
	t.Helper()
	cs, err := exprvm.NewCompilerSet(nil, nil)
	if err != nil {
		t.Fatalf("NewCompilerSet failed: %v", err)
	}
	raw := memory.NewResource("global", spi.KindCommand, "exec", "cmd", spec)
	act, err := execaction.New().Compile(compileCtxAdapter{
		ExprCompiler: cs.ForNamespace("global"),
		ns:           "global",
	}, raw)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	return act
}

func TestExecShellMetacharactersAndJSONParsing(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("unix shell helper test")
	}

	marker := filepath.Join(t.TempDir(), "should-not-exist")
	payload := `$(touch ` + marker + `)`

	act := compileExec(t, execaction.Spec{
		Bin:  "/bin/echo",
		Args: []string{`"-n"`, `inputs.msg`},
	})
	res, err := act.Execute(context.Background(), spi.ActionInput{
		Inputs: map[string]any{"msg": payload},
	})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if res.Code != 0 || res.Stdout != payload {
		t.Fatalf("expected literal argv echo %q, got code=%d stdout=%q", payload, res.Code, res.Stdout)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("shell command injection executed: marker file exists")
	}

	// Valid JSON parsing.
	jsonAct := compileExec(t, execaction.Spec{
		Bin:         "/bin/cat",
		Stdin:       `inputs.body`,
		ParseStdout: "json",
	})
	jsonRes, err := jsonAct.Execute(context.Background(), spi.ActionInput{
		Inputs: map[string]any{"body": `{"status":"ready","count":2}`},
	})
	if err != nil || jsonRes.Code != 0 {
		t.Fatalf("expected valid JSON exit 0, got code=%d err=%v", jsonRes.Code, err)
	}
	obj, ok := jsonRes.Out.(map[string]any)
	if !ok || obj["status"] != "ready" {
		t.Fatalf("unexpected parsed JSON output: %#v", jsonRes.Out)
	}

	// Malformed JSON yields exit code -2.
	badRes, err := jsonAct.Execute(context.Background(), spi.ActionInput{
		Inputs: map[string]any{"body": `{not-json`},
	})
	if err != nil {
		t.Fatalf("Execute should return result code -2 rather than fatal error, got: %v", err)
	}
	if badRes.Code != execaction.MalformedJSONExitCode || badRes.Err == nil {
		t.Fatalf("expected code -2 and error, got code=%d err=%v", badRes.Code, badRes.Err)
	}
}

func TestExecOutputCapAndSafeJoinRejection(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("unix helper test")
	}

	act := compileExec(t, execaction.Spec{
		Bin:            "/usr/bin/printf",
		Args:           []string{`inputs.fmt`},
		MaxOutputBytes: 10,
	})
	res, err := act.Execute(context.Background(), spi.ActionInput{
		Inputs: map[string]any{"fmt": "0123456789ABCDEFGH"},
	})
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if len(res.Stdout) != 10 || res.Stdout != "0123456789" {
		t.Fatalf("expected output capped at 10 bytes, got %q (%d)", res.Stdout, len(res.Stdout))
	}

	dir := t.TempDir()
	safeAct := compileExec(t, execaction.Spec{
		Bin:     "/bin/pwd",
		Workdir: `safeJoin(inputs.base, inputs.repo)`,
	})
	if _, err := safeAct.Execute(context.Background(), spi.ActionInput{
		Inputs: map[string]any{"base": dir, "repo": "../../etc"},
	}); err == nil || !strings.Contains(err.Error(), "escapes base directory") {
		t.Fatalf("expected safeJoin path traversal error, got: %v", err)
	}
}

func TestExecProcessGroupTerminationOnTimeout(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("unix process group test")
	}

	pidFile := filepath.Join(t.TempDir(), "child.pid")
	script := `sleep 30 & echo $! > "` + pidFile + `"; wait`
	act := compileExec(t, execaction.Spec{
		Bin:     "/bin/sh",
		Args:    []string{`"-c"`, `inputs.script`},
		Timeout: "150ms",
	})

	res, err := act.Execute(context.Background(), spi.ActionInput{
		Inputs: map[string]any{"script": script},
	})
	if err != nil {
		t.Fatalf("expected timeout result without fatal error, got: %v", err)
	}
	if res.Code == 0 || !errors.Is(res.Err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline exceeded timeout, got code=%d err=%v", res.Code, res.Err)
	}

	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("read child pid file failed: %v", err)
	}
	childPID, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("parse child pid %q failed: %v", string(data), err)
	}

	// Poll briefly to allow OS reaping of the killed child process.
	deadline := time.Now().Add(1 * time.Second)
	for time.Now().Before(deadline) {
		err := syscall.Kill(childPID, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("grandchild process %d is still alive after process-group kill on timeout", childPID)
}

type failingWriter struct {
	err error
}

func (w failingWriter) Write([]byte) (int, error) {
	return 0, w.err
}

func compileExecWithOptions(t *testing.T, id string, spec execaction.Spec, opts ...execaction.Option) spi.CompiledAction {
	t.Helper()
	drv := execaction.New(opts...)
	return compileExecWithDriver(t, drv, id, spec)
}

func compileExecWithDriver(t *testing.T, drv *execaction.Driver, id string, spec execaction.Spec) spi.CompiledAction {
	t.Helper()
	cs, err := exprvm.NewCompilerSet(nil, nil)
	if err != nil {
		t.Fatalf("NewCompilerSet failed: %v", err)
	}
	raw := memory.NewResource("global", spi.KindCommand, "exec", id, spec)
	act, err := drv.Compile(compileCtxAdapter{
		ExprCompiler: cs.ForNamespace("global"),
		ns:           "global",
	}, raw)
	if err != nil {
		t.Fatalf("Compile failed: %v", err)
	}
	return act
}

func TestExecDryRunTextLoggingAndSecretSafety(t *testing.T) {
	t.Parallel()

	var logBuf bytes.Buffer
	var fileBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	baseDir := t.TempDir()
	act := compileExecWithOptions(t, "deploy", execaction.Spec{
		Bin:     "/nonexistent/deploy-cli",
		Workdir: `safeJoin(inputs.base, inputs.repo)`,
		Args:    []string{`"-m"`, `inputs.msg`, `""`},
		Env:     map[string]string{"API_TOKEN": `inputs.secret`, "MODE": `"staging"`},
		Stdin:   `inputs.body`,
	}, execaction.WithLogger(logger), execaction.WithDryRunWriter(&fileBuf))

	res, err := act.Execute(context.Background(), spi.ActionInput{
		RunID:  "run-123",
		DryRun: true,
		Env:    map[string]string{"GLOBAL_SECRET": "super-secret-global"},
		Inputs: map[string]any{
			"base":   baseDir,
			"repo":   "app",
			"msg":    "hello world\n$(rm -rf /)",
			"secret": "super-secret-spec",
			"body":   "payload-data",
		},
	})
	if err != nil {
		t.Fatalf("dry-run Execute failed: %v", err)
	}
	if res.Code != 0 {
		t.Fatalf("expected exit code 0, got %d (err=%v)", res.Code, res.Err)
	}
	wantCmd := `/nonexistent/deploy-cli -m "hello world\n$(rm -rf /)" ""`
	if res.Stdout != "[dry-run] "+wantCmd {
		t.Fatalf("unexpected dry-run stdout: %q (want %q)", res.Stdout, "[dry-run] "+wantCmd)
	}

	line := fileBuf.String()
	if !strings.HasSuffix(line, "\n") || strings.Count(line, "\n") != 1 {
		t.Fatalf("expected single newline-terminated dry-run line, got %q", line)
	}
	ts, _, ok := strings.Cut(line, " ")
	if !ok {
		t.Fatalf("missing timestamp in dry-run line: %q", line)
	}
	if _, err := time.Parse(time.RFC3339, ts); err != nil {
		t.Fatalf("invalid RFC3339 timestamp %q: %v", ts, err)
	}
	for _, want := range []string{
		"[hok] dry-run",
		"action=global.deploy",
		"run_id=run-123",
		"workdir=" + filepath.Join(baseDir, "app"),
		"env_keys=API_TOKEN,MODE",
		"stdin_bytes=12",
		"cmd=" + wantCmd,
	} {
		if !strings.Contains(line, want) {
			t.Fatalf("expected %q in dry-run line %q", want, line)
		}
	}

	logOut := logBuf.String()
	for _, want := range []string{"exec dry-run", "dry_run=true", "action_id=global.deploy", "env_keys=\"[API_TOKEN MODE]\""} {
		if !strings.Contains(logOut, want) {
			t.Fatalf("expected %q in slog output %q", want, logOut)
		}
	}

	for _, secret := range []string{"super-secret-global", "super-secret-spec"} {
		if strings.Contains(res.Stdout, secret) || strings.Contains(line, secret) || strings.Contains(logOut, secret) {
			t.Fatalf("secret %q leaked into dry-run output/logs", secret)
		}
	}
}

func TestExecDryRunJSONAndErrorPropagation(t *testing.T) {
	t.Parallel()

	act := compileExecWithOptions(t, "inspect", execaction.Spec{
		Bin:     "/nonexistent/inspect",
		Workdir: `safeJoin(inputs.base, inputs.repo)`,
		Args:    []string{`"--json"`, `inputs.id`},
		ParseStdout: "json",
	})

	baseDir := t.TempDir()
	res, err := act.Execute(context.Background(), spi.ActionInput{
		DryRun: true,
		Inputs: map[string]any{"base": baseDir, "repo": "svc", "id": "42"},
	})
	if err != nil {
		t.Fatalf("dry-run JSON Execute failed: %v", err)
	}
	if res.Code != 0 {
		t.Fatalf("expected exit code 0, got %d", res.Code)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(res.Stdout), &decoded); err != nil {
		t.Fatalf("dry-run stdout is not valid JSON: %q (%v)", res.Stdout, err)
	}
	out, ok := res.Out.(map[string]any)
	if !ok {
		t.Fatalf("expected map[string]any Out, got %T", res.Out)
	}
	if out["dry_run"] != true || out["bin"] != "/nonexistent/inspect" || out["workdir"] != filepath.Join(baseDir, "svc") {
		t.Fatalf("unexpected dry-run JSON out: %#v", out)
	}
	args, ok := out["args"].([]any)
	if !ok || len(args) != 2 || args[0] != "--json" || args[1] != "42" {
		t.Fatalf("unexpected dry-run JSON args: %#v", out["args"])
	}

	// Expression errors (like safeJoin traversal) still surface in dry-run mode.
	if _, err := act.Execute(context.Background(), spi.ActionInput{
		DryRun: true,
		Inputs: map[string]any{"base": baseDir, "repo": "../../etc", "id": "42"},
	}); err == nil || !strings.Contains(err.Error(), "escapes base directory") {
		t.Fatalf("expected safeJoin traversal error in dry-run mode, got: %v", err)
	}

	// Writer failures surface explicitly.
	wantErr := errors.New("disk full")
	errAct := compileExecWithOptions(t, "write_fail", execaction.Spec{
		Bin: "/nonexistent/tool",
	}, execaction.WithDryRunWriter(failingWriter{err: wantErr}))
	writeRes, err := errAct.Execute(context.Background(), spi.ActionInput{DryRun: true})
	if !errors.Is(err, wantErr) || writeRes.Code != -1 {
		t.Fatalf("expected write error %v and code -1, got code=%d err=%v", wantErr, writeRes.Code, err)
	}

	// Canceled context fails cleanly without spawning or writing.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := act.Execute(canceledCtx, spi.ActionInput{
		DryRun: true,
		Inputs: map[string]any{"base": baseDir, "repo": "svc", "id": "42"},
	}); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}
}

func TestExecDryRunConcurrentWriterSerialization(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	drv := execaction.New(execaction.WithDryRunWriter(&buf))
	actA := compileExecWithDriver(t, drv, "cmd_a", execaction.Spec{Bin: "/nonexistent/a", Args: []string{`inputs.n`}})
	actB := compileExecWithDriver(t, drv, "cmd_b", execaction.Spec{Bin: "/nonexistent/b", Args: []string{`inputs.n`}})

	const perAction = 25
	var wg sync.WaitGroup
	for i := range perAction {
		wg.Go(func() {
			if _, err := actA.Execute(context.Background(), spi.ActionInput{
				RunID:  "a-" + strconv.Itoa(i),
				DryRun: true,
				Inputs: map[string]any{"n": strconv.Itoa(i)},
			}); err != nil {
				t.Errorf("actA dry-run failed: %v", err)
			}
		})
		wg.Go(func() {
			if _, err := actB.Execute(context.Background(), spi.ActionInput{
				RunID:  "b-" + strconv.Itoa(i),
				DryRun: true,
				Inputs: map[string]any{"n": strconv.Itoa(i)},
			}); err != nil {
				t.Errorf("actB dry-run failed: %v", err)
			}
		})
	}
	wg.Wait()

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != perAction*2 {
		t.Fatalf("expected %d intact lines, got %d", perAction*2, len(lines))
	}
	for _, line := range lines {
		if !strings.Contains(line, "[hok] dry-run action=") || !strings.Contains(line, " cmd=/nonexistent/") {
			t.Fatalf("corrupted interleaved line: %q", line)
		}
	}
}
