package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/outgist/outgist/internal/store"
)

func (a *app) showCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "show <id>",
		Short: "Show the digest and statistics of one run",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			st, err := a.openStore()
			if err != nil {
				return err
			}
			defer st.Close()

			run, err := st.GetRun(cmd.Context(), id)
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return fmt.Errorf("run %q not found (try: outgist list)", id)
				}
				return err
			}
			body, facts, derr := st.GetDigest(cmd.Context(), id)
			out := cmd.OutOrStdout()

			if derr == nil && body != "" {
				fmt.Fprint(out, body)
				if !strings.HasSuffix(body, "\n") {
					fmt.Fprintln(out)
				}
			} else {
				fmt.Fprintf(out, "(no digest body stored for run %s)\n", id)
			}

			chunks, stored, _ := st.BlobStats(cmd.Context(), id)
			indexed, _ := st.IndexedLineCount(cmd.Context(), id)

			fmt.Fprintln(out)
			fmt.Fprintf(out, "--- run %s %s\n", run.ID, strings.Repeat("-", 56))
			fmt.Fprintf(out, "cmd        %s\n", run.Cmd)
			fmt.Fprintf(out, "cwd        %s\n", orDash(run.Cwd))
			fmt.Fprintf(out, "when       %s\n", time.UnixMilli(run.TS).Format("2006-01-02 15:04:05"))
			fmt.Fprintf(out, "exit       %d · duration %s · mode %s · kind %s\n", run.ExitCode, formatDurMs(run.DurationMs), orDash(run.Mode), orDash(run.Kind))
			fmt.Fprintf(out, "raw        %s · %s lines · ~%s tokens (est.)\n", humanBytesShort(run.RawBytes), commaInt64(run.RawLines), humanTokensInt(run.EstRawTokens))
			cut := 0.0
			if run.RawBytes > 0 && run.DigestBytes > 0 {
				cut = (1 - float64(run.DigestBytes)/float64(run.RawBytes)) * 100
				if cut < 0 {
					cut = 0
				}
			}
			saved := run.EstRawTokens - run.DigestTokens
			if saved < 0 {
				saved = 0
			}
			fmt.Fprintf(out, "digest     %s · %s tokens · %.1f%% cut · ~%s tokens saved\n", humanBytesShort(run.DigestBytes), commaInt64(int64(run.DigestTokens)), cut, humanTokensInt(saved))
			if chunks > 0 {
				fmt.Fprintf(out, "original   %d chunks · %s zstd stored locally · %d FTS lines\n", chunks, humanBytesShort(stored), indexed)
			} else {
				fmt.Fprintf(out, "original   not stored (--no-store, binary output, or small pass-through)\n")
			}
			if strings.TrimSpace(facts) != "" && facts != "{}" {
				var f map[string]any
				if json.Unmarshal([]byte(facts), &f) == nil {
					if locs, ok := f["locations"].([]any); ok && len(locs) > 0 {
						fmt.Fprintf(out, "facts      location %v · first_error %v\n", locs[0], truncateDisplay(fmt.Sprint(f["first_error"]), 90))
					}
				}
			}
			fmt.Fprintf(out, "recall     outgist recall %s --lines 1-120   |   outgist recall %s --grep \"<term>\" -C 3\n", run.ID, run.ID)

			if strings.TrimSpace(run.ReducerStats) != "" {
				var m map[string]float64
				if json.Unmarshal([]byte(run.ReducerStats), &m) == nil && len(m) > 0 {
					keys := make([]string, 0, len(m))
					for k := range m {
						keys = append(keys, k)
					}
					sort.Strings(keys)
					var parts []string
					for _, k := range keys {
						parts = append(parts, fmt.Sprintf("%s=%s", k, strings.TrimSuffix(strings.TrimSuffix(fmt.Sprintf("%.0f", m[k]), ".0"), ".")))
					}
					fmt.Fprintf(out, "reducers   %s\n", strings.Join(parts, " "))
				}
			}
			return nil
		},
	}
}
