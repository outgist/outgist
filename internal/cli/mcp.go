package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/outgist/outgist/internal/mcp"
	"github.com/outgist/outgist/internal/version"
)

func (a *app) mcpCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mcp",
		Short: "Run the stdio MCP server exposing run, recall and list_runs",
		Long: `Starts a Model Context Protocol server on stdin/stdout (newline-delimited
JSON-RPC 2.0). Only protocol messages are written to stdout; diagnostics go
to stderr.

Tools:
  run         run a shell command, return its digest and store the original
  recall      fetch the digest, grep or line range from a stored run
  list_runs   list recent runs with ids and compression ratios

Add it to an MCP client with e.g.:  claude mcp add outgist -- outgist mcp`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if a.cfgErr != nil {
				fmt.Fprintf(os.Stderr, "outgist mcp: warning: config: %v (using defaults)\n", a.cfgErr)
			}
			st, err := a.openStore()
			if err != nil {
				fmt.Fprintf(os.Stderr, "outgist mcp: warning: %v; history disabled\n", err)
				st = nil
			} else {
				defer st.Close()
			}
			cwd, _ := os.Getwd()
			return mcp.Serve(cmd.Context(), mcp.Options{
				Store: st, Cfg: a.cfg, Version: version.Version,
				In: os.Stdin, Out: os.Stdout, Log: os.Stderr, Cwd: cwd,
			})
		},
	}
}
