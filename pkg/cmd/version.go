package cmd

import (
	"fmt"

	"github.com/spf13/cobra"
)

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the Promux CLI version",
		RunE: func(cmd *cobra.Command, args []string) error {
			if JSONOut {
				return writeJSON(cmd.OutOrStdout(), map[string]string{"version": Version})
			}
			_, err := fmt.Fprintf(cmd.OutOrStdout(), "promux version %s\n", Version)
			return err
		},
	}
}
