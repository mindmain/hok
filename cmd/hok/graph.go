package main

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/mindmain/hok"
)

func newGraphCmd(state *rootState) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "graph",
		Short:   "Inspect the compiled execution graph in text, JSON, or Graphviz DOT format",
		Long:    "Compile base configs and overlays and emit all routes, nodes, actions, and directed edges (entry, action, next, subflow) in text, JSON, or Graphviz DOT format.",
		Example: "  hok graph -c ./examples/base\n  hok graph -c ./examples/base --format json\n  hok graph -c ./examples/base -o ./examples/overlays/local.yaml --format dot",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if len(state.cfg.ConfigPaths) == 0 {
				return fmt.Errorf("at least one --config (-c) path is required")
			}
			format := strings.ToLower(strings.TrimSpace(state.cfg.GraphFormat))
			if format == "" {
				format = "text"
			}
			if format != "text" && format != "json" && format != "dot" {
				return fmt.Errorf("invalid --format %q (expected text, json, or dot)", state.cfg.GraphFormat)
			}

			snap, err := hok.ValidateYAML(cmd.Context(), state.cfg.ConfigPaths, state.cfg.OverlayPaths)
			if err != nil {
				return err
			}

			info := snap.GraphInfo()
			out := cmd.OutOrStdout()
			switch format {
			case "json":
				enc := json.NewEncoder(out)
				enc.SetIndent("", "  ")
				return enc.Encode(info)
			case "dot":
				if _, err := fmt.Fprintln(out, "digraph hok {"); err != nil {
					return err
				}
				for _, n := range info.Nodes {
					label := fmt.Sprintf("%s (%s)", n.ID, n.Kind)
					if n.Type != "" {
						label = fmt.Sprintf("%s (%s:%s)", n.ID, n.Kind, n.Type)
					}
					if _, err := fmt.Fprintf(out, "  %q [label=%q];\n", n.ID, label); err != nil {
						return err
					}
				}
				for _, e := range info.Edges {
					if _, err := fmt.Fprintf(out, "  %q -> %q [label=%q];\n", e.From, e.To, e.Kind); err != nil {
						return err
					}
				}
				_, err := fmt.Fprintln(out, "}")
				return err
			default:
				if _, err := fmt.Fprintf(out, "Graph: funcs=%d actions=%d nodes=%d routes=%d\n",
					info.Summary.Funcs, info.Summary.Actions, info.Summary.Nodes, info.Summary.Routes,
				); err != nil {
					return err
				}
				for _, e := range info.Edges {
					if _, err := fmt.Fprintf(out, "  %s --[%s]--> %s\n", e.From, e.Kind, e.To); err != nil {
						return err
					}
				}
				return nil
			}
		},
	}

	cmd.Flags().StringVar(&state.cfg.GraphFormat, "format", "text", "output format (text, json, dot)")
	if err := state.v.BindPFlag("format", cmd.Flags().Lookup("format")); err != nil {
		panic(fmt.Sprintf("bind graph format flag: %v", err))
	}
	return cmd
}
