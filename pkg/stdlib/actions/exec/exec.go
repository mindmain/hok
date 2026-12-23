// Package execaction implements the secure "exec" ActionDriver using direct argv execution
// with zero shell interpolation, bounded output capture, and process-group termination.
package execaction

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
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

type dryRunSink struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *dryRunSink) writeLine(line string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := io.WriteString(s.w, line)
	return err
}

// Option configures the exec ActionDriver.
type Option func(*Driver)

// WithLogger attaches a structured slog.Logger used to record simulated exec commands in dry-run mode.
func WithLogger(logger *slog.Logger) Option {
	return func(d *Driver) {
		d.logger = logger
	}
}

// WithDryRunWriter configures an append-safe writer receiving one record line per simulated exec command in dry-run mode.
func WithDryRunWriter(w io.Writer) Option {
	return func(d *Driver) {
		if w == nil {
			d.dryRunSink = nil
			return
		}
		d.dryRunSink = &dryRunSink{w: w}
	}
}

// Driver compiles "exec" command resources.
type Driver struct {
	logger     *slog.Logger
	dryRunSink *dryRunSink
}

// New returns a new exec ActionDriver configured with opts.
func New(opts ...Option) *Driver {
	d := &Driver{}
	for _, opt := range opts {
		if opt != nil {
			opt(d)
		}
	}
	return d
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
		logger:         d.logger,
		dryRunSink:     d.dryRunSink,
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
	logger         *slog.Logger
	dryRunSink     *dryRunSink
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
	if input.DryRun {
		evalEnv.DryRun = true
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

	envKeys := slices.Sorted(maps.Keys(a.envProgs))
	mergedEnv := make(map[string]string, len(input.Env)+len(a.envProgs))
	maps.Copy(mergedEnv, input.Env)
	for _, k := range envKeys {
		val, err := exprvm.EvalString(a.envProgs[k], evalEnv)
		if err != nil {
			return spi.ActionResult{Code: -1, Err: err}, fmt.Errorf("eval env[%q]: %w", k, err)
		}
		mergedEnv[k] = val
	}

	if input.DryRun {
		if err := ctx.Err(); err != nil {
			return spi.ActionResult{Code: -1, Err: err}, fmt.Errorf("exec %s canceled: %w", a.bin, err)
		}
		return a.executeDryRun(ctx, input.RunID, workdir, args, envKeys, len(stdinStr))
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

func (a *compiledAction) executeDryRun(
	ctx context.Context,
	runID string,
	workdir string,
	args []string,
	envKeys []string,
	stdinBytes int,
) (spi.ActionResult, error) {
	cmdLine := formatCommand(a.bin, args)

	if a.logger != nil {
		attrs := []slog.Attr{
			slog.Bool("dry_run", true),
			slog.String("action_id", a.id.String()),
			slog.String("bin", a.bin),
			slog.Any("args", args),
			slog.String("command", cmdLine),
		}
		if runID != "" {
			attrs = append(attrs, slog.String("run_id", runID))
		}
		if workdir != "" {
			attrs = append(attrs, slog.String("workdir", workdir))
		}
		if len(envKeys) > 0 {
			attrs = append(attrs, slog.Any("env_keys", envKeys))
		}
		if stdinBytes > 0 {
			attrs = append(attrs, slog.Int("stdin_bytes", stdinBytes))
		}
		a.logger.LogAttrs(ctx, slog.LevelInfo, "exec dry-run", attrs...)
	}

	if a.dryRunSink != nil {
		var line strings.Builder
		line.WriteString(time.Now().UTC().Format(time.RFC3339))
		line.WriteString(" [hok] dry-run action=")
		line.WriteString(formatToken(a.id.String()))
		if runID != "" {
			line.WriteString(" run_id=")
			line.WriteString(formatToken(runID))
		}
		if workdir != "" {
			line.WriteString(" workdir=")
			line.WriteString(formatToken(workdir))
		}
		if len(envKeys) > 0 {
			line.WriteString(" env_keys=")
			line.WriteString(formatToken(strings.Join(envKeys, ",")))
		}
		if stdinBytes > 0 {
			line.WriteString(" stdin_bytes=")
			line.WriteString(strconv.Itoa(stdinBytes))
		}
		line.WriteString(" cmd=")
		line.WriteString(cmdLine)
		line.WriteByte('\n')
		if err := a.dryRunSink.writeLine(line.String()); err != nil {
			return spi.ActionResult{Code: -1, Err: err}, fmt.Errorf("write dry-run log: %w", err)
		}
	}

	if a.parseJSON {
		payload := map[string]any{
			"dry_run": true,
			"action":  a.id.String(),
			"bin":     a.bin,
			"args":    args,
			"command": cmdLine,
		}
		if workdir != "" {
			payload["workdir"] = workdir
		}
		rawJSON, err := json.Marshal(payload)
		if err != nil {
			return spi.ActionResult{Code: -1, Err: err}, fmt.Errorf("marshal dry-run JSON output: %w", err)
		}
		var parsed any
		if err := json.Unmarshal(rawJSON, &parsed); err != nil {
			return spi.ActionResult{Code: -1, Err: err}, fmt.Errorf("unmarshal dry-run JSON output: %w", err)
		}
		return spi.ActionResult{
			Code:   0,
			Stdout: capOutput(string(rawJSON), a.maxOutputBytes),
			Out:    parsed,
		}, nil
	}

	return spi.ActionResult{
		Code:   0,
		Stdout: capOutput("[dry-run] "+cmdLine, a.maxOutputBytes),
	}, nil
}

func formatCommand(bin string, args []string) string {
	var b strings.Builder
	b.WriteString(formatToken(bin))
	for _, arg := range args {
		b.WriteByte(' ')
		b.WriteString(formatToken(arg))
	}
	return b.String()
}

func formatToken(s string) string {
	if s == "" {
		return strconv.Quote(s)
	}
	for i := range len(s) {
		c := s[i]
		isSafe := (c >= 'a' && c <= 'z') ||
			(c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') ||
			strings.ContainsRune("_./:@%+=,-", rune(c))
		if !isSafe {
			return strconv.Quote(s)
		}
	}
	return s
}

func capOutput(s string, limit int64) string {
	if limit <= 0 {
		return ""
	}
	if int64(len(s)) > limit {
		return s[:limit]
	}
	return s
}
