// Package execaction implements the secure "exec" ActionDriver using direct argv execution
// with zero shell interpolation, bounded output capture, and process-group termination.
package execaction

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os/exec"
	"slices"
	"strings"
	"time"

	"github.com/expr-lang/expr/vm"

	"github.com/mindmain/hok/pkg/exprvm"
	"github.com/mindmain/hok/pkg/spi"
)

const (
	// DefaultMaxOutputBytes caps captured stdout and stderr per invocation at 4 MiB.
	DefaultMaxOutputBytes int64 = 4 << 20
	// DefaultWaitDelay bounds how long Wait waits for I/O pipes to close after Cancel.
	DefaultWaitDelay = 5 * time.Second
	// MalformedJSONExitCode is returned when parse_stdout is "json" and stdout is invalid JSON.
	MalformedJSONExitCode = -2
)

// Spec defines the configuration for a command with type "exec".
type Spec struct {
	Bin            string            `yaml:"bin" json:"bin"`
	Workdir        string            `yaml:"workdir" json:"workdir"`
	Args           []string          `yaml:"args" json:"args"`
	Env            map[string]string `yaml:"env" json:"env"`
	Stdin          string            `yaml:"stdin" json:"stdin"`
	ParseStdout    string            `yaml:"parse_stdout" json:"parse_stdout"`
	Timeout        string            `yaml:"timeout" json:"timeout"`
	MaxOutputBytes int64             `yaml:"max_output_bytes" json:"max_output_bytes"`
}

// Driver compiles "exec" command resources.
type Driver struct{}

// New returns a new exec ActionDriver.
func New() *Driver {
	return &Driver{}
}

// Compile strictly decodes Spec and pre-compiles all string expressions.
func (d *Driver) Compile(ctx spi.CompileContext, raw spi.RawResource) (spi.CompiledAction, error) {
	if raw.Spec == nil {
		return nil, fmt.Errorf("missing spec")
	}
	var spec Spec
	if err := raw.Spec.Decode(&spec); err != nil {
		return nil, fmt.Errorf("decode exec spec: %w", err)
	}
	if strings.TrimSpace(spec.Bin) == "" {
		return nil, fmt.Errorf("exec spec: bin must not be empty")
	}

	parseMode := strings.ToLower(strings.TrimSpace(spec.ParseStdout))
	if parseMode != "" && parseMode != "text" && parseMode != "json" {
		return nil, fmt.Errorf("exec spec: unsupported parse_stdout %q (expected \"\", \"text\", or \"json\")", spec.ParseStdout)
	}

	var timeout time.Duration
	if strings.TrimSpace(spec.Timeout) != "" {
		var err error
		timeout, err = time.ParseDuration(spec.Timeout)
		if err != nil {
			return nil, fmt.Errorf("exec spec: invalid timeout %q: %w", spec.Timeout, err)
		}
		if timeout <= 0 {
			return nil, fmt.Errorf("exec spec: timeout must be positive, got %s", timeout)
		}
	}

	maxOut := spec.MaxOutputBytes
	if maxOut == 0 {
		maxOut = DefaultMaxOutputBytes
	}
	if maxOut < 0 {
		return nil, fmt.Errorf("exec spec: max_output_bytes must be non-negative, got %d", maxOut)
	}

	var workdirProg *vm.Program
	if spec.Workdir != "" {
		var err error
		workdirProg, err = ctx.CompileString(spec.Workdir)
		if err != nil {
			return nil, fmt.Errorf("exec spec workdir: %w", err)
		}
	}

	argProgs := make([]*vm.Program, len(spec.Args))
	for i, exprSrc := range spec.Args {
		prog, err := ctx.CompileString(exprSrc)
		if err != nil {
			return nil, fmt.Errorf("exec spec args[%d]: %w", i, err)
		}
		argProgs[i] = prog
	}

	envProgs := make(map[string]*vm.Program, len(spec.Env))
	for _, k := range slices.Sorted(maps.Keys(spec.Env)) {
		prog, err := ctx.CompileString(spec.Env[k])
		if err != nil {
			return nil, fmt.Errorf("exec spec env[%q]: %w", k, err)
		}
		envProgs[k] = prog
	}

	var stdinProg *vm.Program
	if spec.Stdin != "" {
		var err error
		stdinProg, err = ctx.CompileString(spec.Stdin)
		if err != nil {
			return nil, fmt.Errorf("exec spec stdin: %w", err)
		}
	}

	return &compiledAction{
		id:             raw.QualifiedID(),
		typ:            raw.Type,
		bin:            spec.Bin,
		workdirProg:    workdirProg,
		argProgs:       argProgs,
		envProgs:       envProgs,
		stdinProg:      stdinProg,
		parseJSON:      parseMode == "json",
		timeout:        timeout,
		maxOutputBytes: maxOut,
	}, nil
}

type compiledAction struct {
	id             spi.QualifiedID
	typ            string
	bin            string
	workdirProg    *vm.Program
	argProgs       []*vm.Program
	envProgs       map[string]*vm.Program
	stdinProg      *vm.Program
	parseJSON      bool
	timeout        time.Duration
	maxOutputBytes int64
}

func (a *compiledAction) ID() spi.QualifiedID { return a.id }
func (a *compiledAction) Type() string        { return a.typ }

func (a *compiledAction) Execute(ctx context.Context, input spi.ActionInput) (spi.ActionResult, error) {
	evalEnv := input.EvalEnv
	evalEnv.Inputs = maps.Clone(input.Inputs)
	if evalEnv.Env == nil {
		evalEnv.Env = maps.Clone(input.Env)
	}
	if evalEnv.RunID == "" {
		evalEnv.RunID = input.RunID
	}

	var workdir string
	if a.workdirProg != nil {
		var err error
		workdir, err = exprvm.EvalString(a.workdirProg, evalEnv)
		if err != nil {
			return spi.ActionResult{Code: -1, Err: err}, fmt.Errorf("eval workdir: %w", err)
		}
	}

	args := make([]string, len(a.argProgs))
	for i, prog := range a.argProgs {
		val, err := exprvm.EvalString(prog, evalEnv)
		if err != nil {
			return spi.ActionResult{Code: -1, Err: err}, fmt.Errorf("eval args[%d]: %w", i, err)
		}
		args[i] = val
	}

	var stdinStr string
	if a.stdinProg != nil {
		var err error
		stdinStr, err = exprvm.EvalString(a.stdinProg, evalEnv)
		if err != nil {
			return spi.ActionResult{Code: -1, Err: err}, fmt.Errorf("eval stdin: %w", err)
		}
	}

	mergedEnv := make(map[string]string, len(input.Env)+len(a.envProgs))
	maps.Copy(mergedEnv, input.Env)
	for _, k := range slices.Sorted(maps.Keys(a.envProgs)) {
		val, err := exprvm.EvalString(a.envProgs[k], evalEnv)
		if err != nil {
			return spi.ActionResult{Code: -1, Err: err}, fmt.Errorf("eval env[%q]: %w", k, err)
		}
		mergedEnv[k] = val
	}
	cmdEnv := make([]string, 0, len(mergedEnv))
	for _, k := range slices.Sorted(maps.Keys(mergedEnv)) {
		cmdEnv = append(cmdEnv, k+"="+mergedEnv[k])
	}

	cmdCtx := ctx
	var cancel context.CancelFunc
	if a.timeout > 0 {
		cmdCtx, cancel = context.WithTimeout(ctx, a.timeout)
		defer cancel()
	}

	// #nosec G204 -- direct argv execution without shell interpolation is the explicit design.
	cmd := exec.CommandContext(cmdCtx, a.bin, args...)
	if workdir != "" {
		cmd.Dir = workdir
	}
	cmd.Env = cmdEnv
	if a.stdinProg != nil {
		cmd.Stdin = strings.NewReader(stdinStr)
	}

	stdoutBuf := &limitedBuffer{limit: a.maxOutputBytes}
	stderrBuf := &limitedBuffer{limit: a.maxOutputBytes}
	cmd.Stdout = stdoutBuf
	cmd.Stderr = stderrBuf
	cmd.WaitDelay = DefaultWaitDelay
	configureProcessGroup(cmd)

	runErr := cmd.Run()
	stdout := stdoutBuf.String()
	stderr := stderrBuf.String()

	if runErr != nil {
		// Propagate caller cancellation immediately during shutdown.
		if ctx.Err() != nil {
			return spi.ActionResult{Code: -1, Stdout: stdout, Stderr: stderr, Err: runErr}, fmt.Errorf("exec %s canceled: %w", a.bin, ctx.Err())
		}
		if errors.Is(cmdCtx.Err(), context.DeadlineExceeded) {
			err := fmt.Errorf("exec %s timed out after %s: %w", a.bin, a.timeout, context.DeadlineExceeded)
			return spi.ActionResult{Code: -1, Stdout: stdout, Stderr: stderr, Err: err}, nil
		}
		if exitErr, ok := errors.AsType[*exec.ExitError](runErr); ok {
			return spi.ActionResult{
				Code:   exitErr.ExitCode(),
				Stdout: stdout,
				Stderr: stderr,
				Err:    runErr,
			}, nil
		}
		return spi.ActionResult{Code: -1, Stdout: stdout, Stderr: stderr, Err: runErr}, nil
	}

	result := spi.ActionResult{
		Code:   0,
		Stdout: stdout,
		Stderr: stderr,
	}
	if a.parseJSON {
		var parsed any
		if err := json.Unmarshal([]byte(stdout), &parsed); err != nil {
			result.Code = MalformedJSONExitCode
			result.Err = fmt.Errorf("parse stdout as JSON: %w", err)
			return result, nil
		}
		result.Out = parsed
	}
	return result, nil
}

// limitedBuffer captures at most limit bytes and discards any remainder without
// returning a write error so noisy child processes are bounded without SIGPIPE failures.
type limitedBuffer struct {
	buf   bytes.Buffer
	limit int64
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.limit <= 0 {
		return len(p), nil
	}
	remaining := b.limit - int64(b.buf.Len())
	if remaining <= 0 {
		return len(p), nil
	}
	toWrite := p
	if int64(len(p)) > remaining {
		toWrite = p[:remaining]
	}
	_, _ = b.buf.Write(toWrite)
	return len(p), nil
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}
