package cli

import (
	"fmt"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
)

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func (a *app) listCmd() *cobra.Command {
	n := 20
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List recent runs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := a.openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			runs, err := st.ListRuns(cmd.Context(), n)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(runs) == 0 {
				fmt.Fprintln(out, "no runs recorded yet. Try: outgist run -- <command>")
				return nil
			}
			tw := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tWHEN\tEXIT\tKIND\tMODE\tCUT\tRAW\tCOMMAND")
			for _, r := range runs {
				cut := "-"
				if r.Mode == "digest" || r.Mode == "llm" {
					cut = fmt.Sprintf("%.1f%%", r.Ratio()*100)
				}
				fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\n",
					r.ID, time.UnixMilli(r.TS).Format("2006-01-02 15:04"), r.ExitCode,
					orDash(r.Kind), orDash(r.Mode), cut, humanBytesShort(r.RawBytes),
					truncateDisplay(r.Cmd, 64))
			}
			return tw.Flush()
		},
	}
	cmd.Flags().IntVarP(&n, "number", "n", 20, "number of runs to show")
	return cmd
}
