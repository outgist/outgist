package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

func (a *app) gcCmd() *cobra.Command {
	var (
		olderThan string
		maxMB     int
	)
	cmd := &cobra.Command{
		Use:   "gc [flags]",
		Short: "Delete old runs and enforce the storage cap",
		Long: `Removes runs older than --older-than and then the oldest remaining runs until
stored blob bytes fit within --max-store-mb. Blobs, FTS index rows and digests
of deleted runs are removed together.

Defaults come from config: retention_days (14) and max_store_mb (500).
Use --older-than 0 to disable age-based deletion.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			st, err := a.openStore()
			if err != nil {
				return err
			}
			defer st.Close()

			age := time.Duration(a.cfg.RetentionDays) * 24 * time.Hour
			if strings.TrimSpace(olderThan) != "" {
				d, perr := parseAge(olderThan)
				if perr != nil {
					return perr
				}
				age = d
			}
			capMB := a.cfg.MaxStoreMB
			if maxMB > 0 {
				capMB = maxMB
			}
			var ageArg time.Duration
			if age > 0 {
				ageArg = age
			}
			res, err := st.GC(cmd.Context(), time.Now(), ageArg, int64(capMB)*1024*1024)
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			fmt.Fprintf(out, "gc: deleted %d run(s), freed %s of stored blobs; kept %d run(s), %s remaining (cap %d MB)\n",
				res.FreedRuns, humanBytesShort(res.FreedStored), res.KeptRuns, humanBytesShort(res.RemainingSum), capMB)
			if len(res.DeletedIDs) > 0 {
				fmt.Fprintf(out, "deleted runs: %s\n", strings.Join(res.DeletedIDs, " "))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&olderThan, "older-than", "", "delete runs older than this (e.g. 14d, 48h; 0 disables age-based deletion)")
	cmd.Flags().IntVar(&maxMB, "max-store-mb", 0, "storage cap in MB (default: config max_store_mb)")
	return cmd
}
