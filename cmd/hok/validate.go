package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/mindmain/hok"
)

func newValidateCmd(state *rootState) *cobra.Command {
	return &cobra.Command{
		Use:   "validate",
		Short: "Load YAML configs and overlays, compile the graph, and verify all references",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if len(state.cfg.ConfigPaths) == 0 {
				return fmt.Errorf("at least one --config (-c) path is required")
			}
			snap, err := hok.ValidateYAML(cmd.Context(), state.cfg.ConfigPaths, state.cfg.OverlayPaths)
			if err != nil {
				return err
			}
			sum := snap.Summary()
			_, err = fmt.Fprintf(cmd.OutOrStdout(),
				"valid: funcs=%d actions=%d nodes=%d routes=%d\n",
				sum.Funcs, sum.Actions, sum.Nodes, sum.Routes,
			)
			return err
		},
	}
}
