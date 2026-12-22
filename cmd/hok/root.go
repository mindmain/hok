package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

// newRootCmd builds a fresh, isolated root Cobra command tree with local flags and Viper instance.
func newRootCmd(opts ...option) *cobra.Command {
	state := &rootState{
		v: newViper(),
		cfg: config{
			LogLevel:  "info",
			LogFormat: "text",
		},
		buildInfo: buildInfo{
			Version: "dev",
			Commit:  "none",
			Date:    "unknown",
		},
	}
	for _, opt := range opts {
		if opt != nil {
			opt(state)
		}
	}

	root := &cobra.Command{
		Use:               "hok",
		Short:             "Polymorphic event-driven execution graph engine",
		Long:              "hok validates, inspects, and serves flat YAML event-driven execution graphs.\nRun `hok docs` to read the complete offline operator and agent manual.",
		Example:           "  hok docs --list\n  hok validate -c ./examples/base -o ./examples/overlays/local.yaml\n  hok serve -c ./examples/base --listen 127.0.0.1:8090 --health-listen 127.0.0.1:8091",
		SilenceUsage:      true,
		SilenceErrors:     true,
		DisableAutoGenTag: true,
		PersistentPreRunE: func(cmd *cobra.Command, _ []string) error {
			return state.resolveConfig(cmd)
		},
	}

	pf := root.PersistentFlags()
	pf.StringSliceVarP(&state.cfg.ConfigPaths, "config", "c", nil, "base YAML resource files or directories")
	pf.StringSliceVarP(&state.cfg.OverlayPaths, "overlay", "o", nil, "ordered YAML overlay files or directories")
	pf.StringVar(&state.cfg.AppConfigFile, "app-config", "", "optional CLI configuration file (yaml, json, or toml)")
	pf.StringVar(&state.cfg.LogLevel, "log-level", state.cfg.LogLevel, "log level (debug, info, warn, error)")
	pf.StringVar(&state.cfg.LogFormat, "log-format", state.cfg.LogFormat, "log format (text, json)")

	if err := state.v.BindPFlags(pf); err != nil {
		// Binding static flag names never fails; surface explicitly if a flag name conflicts.
		panic(fmt.Sprintf("bind persistent flags: %v", err))
	}

	root.AddCommand(
		newServeCmd(state),
		newValidateCmd(state),
		newGraphCmd(state),
		newDocsCmd(),
		newVersionCmd(state),
	)
	for _, c := range root.Commands() {
		c.DisableAutoGenTag = true
	}
	return root
}
