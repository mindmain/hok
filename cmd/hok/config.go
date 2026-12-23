package main

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

// buildInfo carries build-time version metadata displayed by "hok version".
type buildInfo struct {
	Version string
	Commit  string
	Date    string
}

type config struct {
	ConfigPaths       []string
	OverlayPaths      []string
	AppConfigFile     string
	LogLevel          string
	LogFormat         string
	Listen            string
	HealthListen      string
	ShutdownTimeout   time.Duration
	ReadHeaderTimeout time.Duration
	DryRun            bool
	DryRunLog         string
	GraphFormat       string
}

type rootState struct {
	v         *viper.Viper
	cfg       config
	buildInfo buildInfo
}

// option customizes a freshly constructed root command tree.
type option func(*rootState)

// withBuildInfo configures version metadata for "hok version".
func withBuildInfo(info buildInfo) option {
	return func(s *rootState) {
		s.buildInfo = info
	}
}

func newViper() *viper.Viper {
	v := viper.New()
	v.SetEnvPrefix("HOK")
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_", ".", "_"))
	v.AutomaticEnv()
	return v
}

func (s *rootState) resolveConfig(cmd *cobra.Command) error {
	if s.cfg.AppConfigFile != "" {
		s.v.SetConfigFile(s.cfg.AppConfigFile)
		if err := s.v.ReadInConfig(); err != nil {
			return fmt.Errorf("read app config %q: %w", s.cfg.AppConfigFile, err)
		}
	}

	if !flagChanged(cmd, "config") && s.v.IsSet("config") {
		s.cfg.ConfigPaths = s.v.GetStringSlice("config")
	}
	if !flagChanged(cmd, "overlay") && s.v.IsSet("overlay") {
		s.cfg.OverlayPaths = s.v.GetStringSlice("overlay")
	}
	if !flagChanged(cmd, "log-level") && s.v.IsSet("log-level") {
		s.cfg.LogLevel = s.v.GetString("log-level")
	}
	if !flagChanged(cmd, "log-format") && s.v.IsSet("log-format") {
		s.cfg.LogFormat = s.v.GetString("log-format")
	}
	if !flagChanged(cmd, "listen") && s.v.IsSet("listen") {
		s.cfg.Listen = s.v.GetString("listen")
	}
	if !flagChanged(cmd, "health-listen") && s.v.IsSet("health-listen") {
		s.cfg.HealthListen = s.v.GetString("health-listen")
	}
	if !flagChanged(cmd, "shutdown-timeout") && s.v.IsSet("shutdown-timeout") {
		raw := s.v.GetString("shutdown-timeout")
		d, err := time.ParseDuration(raw)
		if err != nil {
			return fmt.Errorf("invalid shutdown-timeout %q: %w", raw, err)
		}
		s.cfg.ShutdownTimeout = d
	}
	if !flagChanged(cmd, "read-header-timeout") && s.v.IsSet("read-header-timeout") {
		raw := s.v.GetString("read-header-timeout")
		d, err := time.ParseDuration(raw)
		if err != nil {
			return fmt.Errorf("invalid read-header-timeout %q: %w", raw, err)
		}
		s.cfg.ReadHeaderTimeout = d
	}
	if !flagChanged(cmd, "dry-run") && s.v.IsSet("dry-run") {
		raw := strings.TrimSpace(s.v.GetString("dry-run"))
		enabled, err := strconv.ParseBool(raw)
		if err != nil {
			return fmt.Errorf("invalid dry-run %q: %w", raw, err)
		}
		s.cfg.DryRun = enabled
	}
	if !flagChanged(cmd, "dry-run-log") && s.v.IsSet("dry-run-log") {
		s.cfg.DryRunLog = s.v.GetString("dry-run-log")
	}
	if !flagChanged(cmd, "format") && s.v.IsSet("format") {
		s.cfg.GraphFormat = s.v.GetString("format")
	}

	if err := validateLogConfig(s.cfg.LogLevel, s.cfg.LogFormat); err != nil {
		return err
	}
	return nil
}

func flagChanged(cmd *cobra.Command, name string) bool {
	if cmd == nil {
		return false
	}
	if f := cmd.Flags().Lookup(name); f != nil && f.Changed {
		return true
	}
	if f := cmd.InheritedFlags().Lookup(name); f != nil && f.Changed {
		return true
	}
	return false
}

func validateLogConfig(level, format string) error {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "", "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("invalid log-level %q (expected debug, info, warn, or error)", level)
	}
	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "text", "json":
	default:
		return fmt.Errorf("invalid log-format %q (expected text or json)", format)
	}
	return nil
}

func newLogger(cmd *cobra.Command, levelRaw, formatRaw string) *slog.Logger {
	level := slog.LevelInfo
	switch strings.ToLower(strings.TrimSpace(levelRaw)) {
	case "debug":
		level = slog.LevelDebug
	case "warn":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	opts := &slog.HandlerOptions{Level: level}
	out := cmd.ErrOrStderr()
	if strings.ToLower(strings.TrimSpace(formatRaw)) == "json" {
		return slog.New(slog.NewJSONHandler(out, opts))
	}
	return slog.New(slog.NewTextHandler(out, opts))
}
