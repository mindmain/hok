package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/mindmain/hok"
)

func newValidateCmd(state *rootState) *cobra.Command {
	return &cobra.Command{
		Use:     "validate",
		Short:   "Load YAML configs and overlays, compile the graph, and verify all references",
		Long:    "Decode YAML resources strictly (KnownFields), compile custom funcs in topological order, type-check all expr expressions, verify every node/action/subflow/route link, and check HTTP route collisions without binding ports.",
		Example: "  hok validate -c ./examples/base\n  hok validate -c ./examples/base -o ./examples/overlays/local.yaml",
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
