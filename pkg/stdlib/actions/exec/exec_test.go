package execaction_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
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
