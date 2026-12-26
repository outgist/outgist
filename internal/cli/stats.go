package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/outgist/outgist/internal/stats"
	"github.com/outgist/outgist/internal/store"
)

func (a *app) statsCmd() *cobra.Command {
	var (
		since string
		asMD  bool
	)
	cmd := &cobra.Command{
		Use:   "stats",
		Short: "Show aggregate compression and token statistics",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := a.openStore()
			if err != nil {
				return err
			}
			defer st.Close()
			runs, err := st.AllRuns(cmd.Context())
			if err != nil {
				return err
			}
			label := "all runs"
			if strings.TrimSpace(since) != "" && strings.ToLower(strings.TrimSpace(since)) != "all" {
				age, perr := parseAge(since)
				if perr != nil {
					return perr
				}
				cutoff := time.Now().Add(-age).UnixMilli()
				filtered := runs[:0]
				for _, r := range runs {
					if r.TS >= cutoff {
						filtered = append(filtered, r)
					}
				}
				runs = filtered
				label = "since " + since
			}
			sum := stats.Aggregate(runs)
			out := cmd.OutOrStdout()
			if asMD {
				fmt.Fprint(out, stats.RenderMarkdown(sum, label))
				return nil
			}
			fmt.Fprint(out, stats.RenderText(sum, label))
			if sum.Runs == 0 {
				fmt.Fprintln(out, "  (no runs recorded yet; try: outgist run -- <command>)")
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&since, "since", "", "only include runs newer than this (e.g. 7d, 24h, all)")
	cmd.Flags().BoolVar(&asMD, "md", false, "output a markdown table")
	return cmd
}

// ensure store import stays meaningful for future stats filters.
var _ = store.ErrNotFound
