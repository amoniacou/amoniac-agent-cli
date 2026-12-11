package main

import (
	"fmt"

	"github.com/spf13/cobra"
	"golang.org/x/mod/semver"
)

func newVersionCommand() *cobra.Command {
	var required string
	command := &cobra.Command{
		Use:   "version",
		Short: "Print the version, or check that it is not older than --require",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			shown := version
			if shown == "" {
				shown = "unknown"
			}
			if !cmd.Flags().Changed("require") {
				fmt.Fprintln(cmd.OutOrStdout(), shown)
				return nil
			}
			if !semver.IsValid(required) {
				return fmt.Errorf("--require %q is not a valid version", required)
			}
			if semver.Compare(version, required) < 0 {
				return &exitError{code: 1, message: fmt.Sprintf("version %s is not %s or newer", shown, required)}
			}
			return nil
		},
	}
	command.Flags().StringVar(&required, "require", "", "exit 1 when the version is older than this version, for example v0.1.0")
	return command
}
