// Package slogobs provides a structured log/slog implementation of spi.RunObserver.
package slogobs

import (
	"context"
	"log/slog"

	"github.com/mindmain/hok/pkg/spi"
)

// Observer writes structured engine run and reload events to a *slog.Logger.
type Observer struct {
	logger *slog.Logger
}

// New returns an Observer backed by logger (or slog.Default() if nil).
func New(logger *slog.Logger) *Observer {
	if logger == nil {
		logger = slog.Default()
	}
	return &Observer{logger: logger}
}

// OnEvent logs ev at an appropriate severity level using structured attributes.
func (o *Observer) OnEvent(ctx context.Context, ev spi.RunEvent) {
	attrs := []slog.Attr{
		slog.String("event", string(ev.Type)),
	}
	if ev.RunID != "" {
		attrs = append(attrs, slog.String("run_id", ev.RunID))
	}
	if !ev.RouteID.IsZero() {
		attrs = append(attrs, slog.String("route_id", ev.RouteID.String()))
	}
	if !ev.NodeID.IsZero() {
		attrs = append(attrs, slog.String("node_id", ev.NodeID.String()))
	}
	if !ev.ActionID.IsZero() {
		attrs = append(attrs, slog.String("action_id", ev.ActionID.String()))
	}
	if ev.Hops > 0 {
		attrs = append(attrs, slog.Int("hops", ev.Hops))
	}
	if ev.Type == spi.EventActionExecuted || ev.ExitCode != 0 {
		attrs = append(attrs, slog.Int("exit_code", ev.ExitCode))
	}
	if ev.Duration > 0 {
		attrs = append(attrs, slog.Duration("duration", ev.Duration))
	}
	if ev.Err != nil {
		attrs = append(attrs, slog.String("error", ev.Err.Error()))
	}
	if ev.Message != "" {
		attrs = append(attrs, slog.String("message", ev.Message))
	}
	if ev.DryRun {
		attrs = append(attrs, slog.Bool("dry_run", true))
	}

	level := slog.LevelInfo
	switch ev.Type {
	case spi.EventRunFailed, spi.EventReloadFailed:
		level = slog.LevelError
	case spi.EventRunRejected:
		level = slog.LevelWarn
	case spi.EventNodeExecuted, spi.EventActionExecuted:
		level = slog.LevelDebug
	}

	o.logger.LogAttrs(ctx, level, string(ev.Type), attrs...)
}
