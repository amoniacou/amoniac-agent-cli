package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

const errorPrefixKey = "errorPrefix"

func newRootCommand(cfg config) *cobra.Command {
	root := &cobra.Command{
		Use:           "amoniac-agent-cli",
		Short:         "Commands of the amoniac agent skills",
		Args:          cobra.NoArgs,
		RunE:          requireSubcommand,
		SilenceUsage:  true,
		SilenceErrors: true,
		Annotations:   map[string]string{errorPrefixKey: "amoniac-agent-cli"},
	}
	root.AddCommand(newVersionCommand(), newReviewCommand(cfg), newPlanCommand())
	return root
}

func requireSubcommand(cmd *cobra.Command, _ []string) error {
	return fmt.Errorf("a command is necessary: run %s --help", cmd.CommandPath())
}

func errorPrefix(command *cobra.Command) string {
	for current := command; current != nil; current = current.Parent() {
		if prefix, ok := current.Annotations[errorPrefixKey]; ok {
			return prefix
		}
	}
	return "amoniac-agent-cli"
}
