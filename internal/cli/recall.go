package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/outgist/outgist/internal/recall"
	"github.com/outgist/outgist/internal/store"
)

type recallJSONView struct {
	ID            string         `json:"id"`
	Mode          string         `json:"mode"`
	Text          string         `json:"text"`
	Matches       []recall.Match `json:"matches,omitempty"`
	Lines         int            `json:"lines"`
	TotalMatches  int            `json:"total_matches,omitempty"`
	Truncated     bool           `json:"truncated"`
	NextAfterLine int            `json:"next_after_line,omitempty"`
	Note          string         `json:"note,omitempty"`
}

// parseLinesSpec parses "A-B" or "A" (1-based inclusive).
func parseLinesSpec(s string) (start, end int, err error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, 0, nil
	}
	parts := strings.SplitN(s, "-", 2)
	start, err = strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || start < 1 {
		return 0, 0, fmt.Errorf("invalid --lines %q: expected A-B or A (1-based line numbers)", s)
	}
	if len(parts) == 1 || strings.TrimSpace(parts[1]) == "" {
		return start, start, nil
	}
	end, err = strconv.Atoi(strings.TrimSpace(parts[1]))
	if err != nil || end < start {
		return 0, 0, fmt.Errorf("invalid --lines %q: end must be >= start", s)
	}
	return start, end, nil
}

func (a *app) recallCmd() *cobra.Command {
	var (
		grep      string
		useRegex  bool
		linesSpec string
		ctxLines  int
		afterLine int
		maxBytes  int
		jsonOut   bool
	)
	cmd := &cobra.Command{
		Use:   "recall <id> [flags]",
		Short: "Retrieve the digest or original output lines for a run",
		Long: `Fetches stored output for run <id>.

  outgist recall <id>                            show the stored digest
  outgist recall <id> --grep "KeyError" -C 3     search the original output with context
  outgist recall <id> --lines 12000-12040        fetch an exact line range
  outgist recall <id> --grep foo --after-line N  continue after a truncated result

Search checks the FTS5 index of information lines first and falls back to a
streaming scan of the compressed original when the index yields no verified hit.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id := args[0]
			start, end, err := parseLinesSpec(linesSpec)
			if err != nil {
				return err
			}
			if grep == "" && linesSpec == "" && afterLine > 0 {
				return errors.New("--after-line requires --grep or --lines")
			}
			if maxBytes < 0 {
				return errors.New("--max-bytes must be >= 0")
			}
			if ctxLines < 0 || ctxLines > 20 {
				return errors.New("--context must be between 0 and 20")
			}

			st, err := a.openStore()
			if err != nil {
				return err
			}
			defer st.Close()

			res, err := recall.Recall(cmd.Context(), st, recall.Options{
				ID: id, Grep: grep, Regex: useRegex, StartLine: start, EndLine: end,
				Context: ctxLines, AfterLine: afterLine, MaxBytes: maxBytes,
			})
			if err != nil {
				if errors.Is(err, store.ErrNotFound) {
					return fmt.Errorf("run %q not found (try: outgist list)", id)
				}
				return err
			}
			if jsonOut {
				view := recallJSONView{
					ID: res.ID, Mode: res.Mode, Text: res.Text, Matches: res.Matches, Lines: res.Lines,
					TotalMatches: res.TotalMatches, Truncated: res.Truncated, NextAfterLine: res.NextAfterLine, Note: res.Note,
				}
				enc := json.NewEncoder(os.Stdout)
				enc.SetEscapeHTML(false)
				return enc.Encode(view)
			}
			_, err = os.Stdout.WriteString(res.Text)
			return err
		},
	}
	cmd.Flags().StringVar(&grep, "grep", "", "case-insensitive substring to search in the original output")
	cmd.Flags().BoolVar(&useRegex, "regex", false, "treat --grep as a regular expression (full scan)")
	cmd.Flags().StringVar(&linesSpec, "lines", "", "line range A-B (or a single line A), 1-based inclusive")
	cmd.Flags().IntVarP(&ctxLines, "context", "C", 0, "lines of context around each match (0-20)")
	cmd.Flags().IntVar(&afterLine, "after-line", 0, "continue pagination after this line number")
	cmd.Flags().IntVar(&maxBytes, "max-bytes", 0, "maximum text bytes returned (default 8192)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print a JSON object instead of text")
	return cmd
}
