package cli

import (
	"os"

	"github.com/spf13/cobra"
)

// replayCmd is a hidden helper used by the benchmark harness to emit fixture
// bytes through a real child process (and optionally exit non-zero).
func (a *app) replayCmd() *cobra.Command {
	var exitCode int
	cmd := &cobra.Command{
		Use:    "__replay [file]",
		Hidden: true,
		Args:   cobra.ExactArgs(1),
		Short:  "internal: write a fixture file to stdout (benchmark helper)",
		RunE: func(cmd *cobra.Command, args []string) error {
			data, err := os.ReadFile(args[0])
			if err != nil {
				return err
			}
			if _, err := os.Stdout.Write(data); err != nil {
				return err
			}
			if exitCode != 0 {
				return &ExitError{Code: exitCode}
			}
			return nil
		},
	}
	cmd.Flags().IntVar(&exitCode, "exit", 0, "exit code to return after writing the file")
	return cmd
}
