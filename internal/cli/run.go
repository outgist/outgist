package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/outgist/outgist/internal/engine"
	"github.com/outgist/outgist/internal/store"
)

type runJSONView struct {
	ID           string   `json:"id"`
	ExitCode     int      `json:"exit_code"`
	Mode         string   `json:"mode"`
	Kind         string   `json:"kind,omitempty"`
	Digest       string   `json:"digest"`
	BytesIn      int64    `json:"bytes_in"`
	BytesOut     int      `json:"bytes_out"`
	TokensIn     int      `json:"tokens_in"`
	TokensOut    int      `json:"tokens_out"`
	Truncated    bool     `json:"truncated"`
	DurationMs   int64    `json:"duration_ms"`
	WallMs       int64    `json:"wall_ms"`
	RawLines     int64    `json:"raw_lines"`
	Stored       bool     `json:"stored"`
	FactsMissing []string `json:"facts_missing,omitempty"`
	Warnings     []string `json:"warnings,omitempty"`
}

func (a *app) runCmd() *cobra.Command {
	var (
		budget   int
		label    string
		raw      bool
		noStore  bool
		useLLM   bool
		jsonOut  bool
		timeoutS float64
	)
	cmd := &cobra.Command{
		Use:   "run [flags] -- <command> [args...]",
		Short: "Run a command and print a compact digest of its output",
		Long: `Runs COMMAND, captures stdout and stderr (merged in arrival order, stderr lines
tagged with "[stderr] "), stores the original output compressed locally, and
prints a digest of at most --budget tokens.

The exit code of outgist equals the exit code of COMMAND (124 on --timeout, 128+N
when terminated by signal N). Small outputs (below half the budget) are passed
through unchanged. Use --raw to bypass capture entirely for interactive tools.`,
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return errors.New("no command given; usage: outgist run [flags] -- <command> [args...]")
			}
			if raw && jsonOut {
				return errors.New("--raw and --json cannot be combined")
			}
			if timeoutS < 0 {
				return errors.New("--timeout must be >= 0")
			}
			if a.cfgErr != nil {
				fmt.Fprintf(os.Stderr, "outgist: warning: config: %v (using defaults)\n", a.cfgErr)
			}

			timeoutSec := timeoutS
			if timeoutSec == 0 && a.cfg.DefaultTimeoutSec > 0 {
				timeoutSec = float64(a.cfg.DefaultTimeoutSec)
			}
			var timeout time.Duration
			if timeoutSec > 0 {
				timeout = time.Duration(timeoutSec * float64(time.Second))
			}

			st, stErr := a.openStore()
			if stErr != nil {
				fmt.Fprintf(os.Stderr, "outgist: warning: %v; running without history\n", stErr)
				st = nil
			} else {
				defer st.Close()
			}

			dir, _ := os.Getwd()
			var stdin io.Reader
			if fi, err := os.Stdin.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
				stdin = os.Stdin
			}

			opt := engine.Options{
				Args: args, Dir: dir, Stdin: stdin,
				Budget: budget, Label: label, NoStore: noStore, Raw: raw, Timeout: timeout,
				UseLLM: useLLM, Cfg: a.cfg, Store: st,
				Stdout: os.Stdout, Stderr: os.Stderr, RawStdin: os.Stdin,
			}
			res := engine.Run(cmd.Context(), opt)
			for _, w := range res.Warnings {
				fmt.Fprintln(os.Stderr, "outgist: warning: "+w)
			}
			if res.StartErr != nil {
				fmt.Fprintf(os.Stderr, "outgist: failed to start %q: %v\n", args[0], res.StartErr)
				return &ExitError{Code: 127}
			}

			if jsonOut {
				view := runJSONView{
					ID: res.RunID, ExitCode: res.ExitCode, Mode: res.Mode, Kind: res.Kind,
					Digest: res.Digest, BytesIn: res.RawBytes, BytesOut: res.DigestBytes,
					TokensIn: res.EstRawTokens, TokensOut: res.DigestTokens, Truncated: res.Truncated,
					DurationMs: res.DurationMs, WallMs: res.WallMs, RawLines: res.RawLines, Stored: res.Stored,
					FactsMissing: res.FactsMissing, Warnings: res.Warnings,
				}
				enc := json.NewEncoder(os.Stdout)
				enc.SetEscapeHTML(false)
				if err := enc.Encode(view); err != nil {
					return err
				}
			} else if res.Mode != "raw" {
				if _, err := os.Stdout.WriteString(res.Digest); err != nil {
					return err
				}
			}

			code := engine.ExitCodeForProcess(res.ExitCode)
			if code == 0 {
				return nil
			}
			return &ExitError{Code: code}
		},
	}
	cmd.Flags().SetInterspersed(false)
	cmd.Flags().IntVar(&budget, "budget", 0, "digest token budget, 300-8000 (default: config budget_tokens or 1500)")
	cmd.Flags().StringVar(&label, "label", "", "label stored with the run (default: command name)")
	cmd.Flags().BoolVar(&raw, "raw", false, "pass output through untouched: no capture, no digest, no storage")
	cmd.Flags().BoolVar(&noStore, "no-store", false, "keep the digest only; do not store the original output")
	cmd.Flags().Float64Var(&timeoutS, "timeout", 0, "kill the command after this many seconds (0 = none)")
	cmd.Flags().BoolVar(&useLLM, "llm", false, "polish the digest with the configured LLM (requires [llm] enabled; output is fact-checked)")
	cmd.Flags().BoolVar(&jsonOut, "json", false, "print a JSON object instead of the digest text")
	return cmd
}

// keep store import used for documentation references / future flags
var _ = store.ErrNotFound
