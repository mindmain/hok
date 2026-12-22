package main

import (
	"fmt"
	"runtime"

	"github.com/spf13/cobra"
)

func newVersionCmd(state *rootState) *cobra.Command {
	return &cobra.Command{
		Use:     "version",
		Short:   "Print version, commit, build date, and Go runtime",
		Long:    "Print the hok binary version, git commit, build timestamp, Go runtime version, and target OS/architecture.",
		Example: "  hok version",
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintf(
				cmd.OutOrStdout(),
				"hok %s (commit=%s built=%s go=%s %s/%s)\n",
				state.buildInfo.Version,
				state.buildInfo.Commit,
				state.buildInfo.Date,
				runtime.Version(),
				runtime.GOOS,
				runtime.GOARCH,
			)
			return err
		},
	}
}
