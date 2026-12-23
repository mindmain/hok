package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/mindmain/hok"
	"github.com/mindmain/hok/pkg/observe/metrics"
)

func newServeCmd(state *rootState) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "serve",
		Short:   "Compile resources and serve event triggers with atomic SIGHUP hot-reload",
		Long:    "Load base YAML resources and ordered overlays, compile and link the graph before binding sockets, and serve HTTP trigger routes with atomic SIGHUP reload and graceful SIGINT/SIGTERM drain.",
		Example: "  hok serve -c ./examples/base -o ./examples/overlays/local.yaml --listen 127.0.0.1:8090 --health-listen 127.0.0.1:8091\n  hok serve -c ./examples/base --dry-run --dry-run-log ./hok-dry-run.log\n  HOK_LOG_FORMAT=json hok serve -c /etc/hok/base --listen 0.0.0.0:8090",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if len(state.cfg.ConfigPaths) == 0 {
				return fmt.Errorf("at least one --config (-c) path is required")
			}
			if state.cfg.Listen == "" {
				return fmt.Errorf("--listen address must not be empty")
			}
			if state.cfg.ShutdownTimeout <= 0 {
				return fmt.Errorf("--shutdown-timeout must be positive, got %s", state.cfg.ShutdownTimeout)
			}
			if state.cfg.ReadHeaderTimeout <= 0 {
				return fmt.Errorf("--read-header-timeout must be positive, got %s", state.cfg.ReadHeaderTimeout)
			}
			dryRunLogPath := strings.TrimSpace(state.cfg.DryRunLog)
			if state.cfg.DryRunLog != "" && dryRunLogPath == "" {
				return fmt.Errorf("--dry-run-log must not be blank")
			}
			if dryRunLogPath != "" && !state.cfg.DryRun {
				return fmt.Errorf("--dry-run-log requires --dry-run")
			}

			logger := newLogger(cmd, state.cfg.LogLevel, state.cfg.LogFormat)
			collector := metrics.New()
			engOpts := []hok.Option{hok.WithLogger(logger), hok.WithObserver(collector)}

			var dryRunFile *os.File
			var cleanDryRunLogPath string
			if state.cfg.DryRun {
				engOpts = append(engOpts, hok.WithDryRun(true))
				if dryRunLogPath != "" {
					cleanDryRunLogPath = filepath.Clean(dryRunLogPath)
					if dir := filepath.Dir(cleanDryRunLogPath); dir != "" && dir != "." {
						if err := os.MkdirAll(dir, 0o750); err != nil {
							return fmt.Errorf("create dry-run log directory %q: %w", dir, err)
						}
					}
					//nolint:gosec // G304: --dry-run-log is an explicit operator-configured output path
					f, err := os.OpenFile(cleanDryRunLogPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
					if err != nil {
						return fmt.Errorf("open dry-run log %q: %w", cleanDryRunLogPath, err)
					}
					dryRunFile = f
					engOpts = append(engOpts, hok.WithDryRunWriter(dryRunFile))
				}
			}

			closeDryRunFile := func() error {
				if dryRunFile == nil {
					return nil
				}
				err := dryRunFile.Close()
				dryRunFile = nil
				if err != nil {
					return fmt.Errorf("close dry-run log %q: %w", cleanDryRunLogPath, err)
				}
				return nil
			}

			store := hok.YAMLStore(state.cfg.ConfigPaths, state.cfg.OverlayPaths...)
			eng, err := hok.Open(cmd.Context(), store, engOpts...)
			if err != nil {
				if closeErr := closeDryRunFile(); closeErr != nil {
					return errors.Join(fmt.Errorf("initial graph compilation failed: %w", err), closeErr)
				}
				return fmt.Errorf("initial graph compilation failed: %w", err)
			}

			lc := net.ListenConfig{}
			ln, err := lc.Listen(cmd.Context(), "tcp", state.cfg.Listen)
			if err != nil {
				shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(cmd.Context()), state.cfg.ShutdownTimeout)
				defer cancel()
				_ = eng.Shutdown(shutdownCtx)
				if closeErr := closeDryRunFile(); closeErr != nil {
					return errors.Join(fmt.Errorf("listen on %s: %w", state.cfg.Listen, err), closeErr)
				}
				return fmt.Errorf("listen on %s: %w", state.cfg.Listen, err)
			}

			httpSrv := &http.Server{
				Handler:           eng.HTTPHandler(),
				ReadHeaderTimeout: state.cfg.ReadHeaderTimeout,
			}

			var healthSrv *http.Server
			var healthLn net.Listener
			if state.cfg.HealthListen != "" {
				healthLn, err = lc.Listen(cmd.Context(), "tcp", state.cfg.HealthListen)
				if err != nil {
					_ = ln.Close()
					shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(cmd.Context()), state.cfg.ShutdownTimeout)
					defer cancel()
					_ = eng.Shutdown(shutdownCtx)
					if closeErr := closeDryRunFile(); closeErr != nil {
						return errors.Join(fmt.Errorf("listen health on %s: %w", state.cfg.HealthListen, err), closeErr)
					}
					return fmt.Errorf("listen health on %s: %w", state.cfg.HealthListen, err)
				}
				mux := http.NewServeMux()
				mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Length", "0")
					w.WriteHeader(http.StatusOK)
				})
				mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, _ *http.Request) {
					if eng.Snapshot() == nil {
						http.Error(w, "not ready", http.StatusServiceUnavailable)
						return
					}
					w.Header().Set("Content-Length", "0")
					w.WriteHeader(http.StatusOK)
				})
				mux.Handle("GET /metrics", collector.HTTPHandler())
				healthSrv = &http.Server{
					Handler:           mux,
					ReadHeaderTimeout: state.cfg.ReadHeaderTimeout,
				}
			}

			sum := eng.Snapshot().Summary()
			startAttrs := []any{
				"addr", ln.Addr().String(),
				"funcs", sum.Funcs,
				"actions", sum.Actions,
				"nodes", sum.Nodes,
				"routes", sum.Routes,
			}
			if state.cfg.DryRun {
				startAttrs = append(startAttrs, "dry_run", true)
				if cleanDryRunLogPath != "" {
					startAttrs = append(startAttrs, "dry_run_log", cleanDryRunLogPath)
				}
			}
			logger.Info("hok server listening", startAttrs...)
			if healthLn != nil {
				logger.Info("hok health server listening", "addr", healthLn.Addr().String())
			}

			errCh := make(chan error, 2)
			go func() {
				if serveErr := httpSrv.Serve(ln); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
					errCh <- fmt.Errorf("http server: %w", serveErr)
				}
			}()
			if healthSrv != nil {
				go func() {
					if serveErr := healthSrv.Serve(healthLn); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
						errCh <- fmt.Errorf("health server: %w", serveErr)
					}
				}()
			}

			stopReload := startReloadWatcher(cmd.Context(), func() {
				reloadCtx, cancel := context.WithTimeout(cmd.Context(), state.cfg.ShutdownTimeout)
				defer cancel()
				if err := eng.Reload(reloadCtx, store); err != nil {
					logger.Error("reload failed; keeping previous snapshot active", "error", err)
					return
				}
				nextSum := eng.Snapshot().Summary()
				logger.Info("reload succeeded",
					"funcs", nextSum.Funcs,
					"actions", nextSum.Actions,
					"nodes", nextSum.Nodes,
					"routes", nextSum.Routes,
				)
			})
			defer stopReload()

			var serveErr error
			select {
			case <-cmd.Context().Done():
				logger.Info("shutdown signal received; draining")
			case serveErr = <-errCh:
			}

			shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(cmd.Context()), state.cfg.ShutdownTimeout)
			defer cancel()

			var shutdownErr error
			if err := httpSrv.Shutdown(shutdownCtx); err != nil {
				shutdownErr = errors.Join(shutdownErr, fmt.Errorf("shutdown http server: %w", err))
			}
			if healthSrv != nil {
				if err := healthSrv.Shutdown(shutdownCtx); err != nil {
					shutdownErr = errors.Join(shutdownErr, fmt.Errorf("shutdown health server: %w", err))
				}
			}
			if err := eng.Shutdown(shutdownCtx); err != nil {
				shutdownErr = errors.Join(shutdownErr, fmt.Errorf("shutdown engine: %w", err))
			}
			if err := closeDryRunFile(); err != nil {
				shutdownErr = errors.Join(shutdownErr, err)
			}
			return errors.Join(serveErr, shutdownErr)
		},
	}

	f := cmd.Flags()
	f.StringVar(&state.cfg.Listen, "listen", "127.0.0.1:8090", "HTTP trigger listen address")
	f.StringVar(&state.cfg.HealthListen, "health-listen", "", "optional health/readiness/metrics listen address")
	f.DurationVar(&state.cfg.ShutdownTimeout, "shutdown-timeout", 15*time.Second, "maximum duration to wait for graceful drain")
	f.DurationVar(&state.cfg.ReadHeaderTimeout, "read-header-timeout", 10*time.Second, "HTTP server ReadHeaderTimeout")
	f.BoolVar(&state.cfg.DryRun, "dry-run", false, "enable dry-run mode (propagate dry_run=true to all commands; exec simulates commands without spawning processes)")
	f.StringVar(&state.cfg.DryRunLog, "dry-run-log", "", "optional file path to append dry-run command records (requires --dry-run)")

	if err := state.v.BindPFlags(f); err != nil {
		panic(fmt.Sprintf("bind serve flags: %v", err))
	}
	return cmd
}
