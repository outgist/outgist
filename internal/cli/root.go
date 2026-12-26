// Package cli implements the outgist command line interface.
package cli

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/outgist/outgist/internal/config"
	"github.com/outgist/outgist/internal/store"
	"github.com/outgist/outgist/internal/version"
)

type app struct {
	homeFlag string
	home     string
	cfg      config.Config
	cfgErr   error
	cfgFound bool
}

// ExitError carries a process exit code out of a command.
type ExitError struct {
	Code int
}

func (e *ExitError) Error() string { return fmt.Sprintf("exit %d", e.Code) }

// Execute runs the CLI and returns the process exit code.
func Execute() int {
	a := &app{}
	root := a.rootCmd()
	if err := root.Execute(); err != nil {
		var ee *ExitError
		if errors.As(err, &ee) {
			return ee.Code
		}
		fmt.Fprintln(os.Stderr, "outgist: "+err.Error())
		return 1
	}
	return 0
}

func (a *app) rootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:   "outgist",
		Short: "Context compressor for coding agents",
		Long: `outgist runs a command, streams its output to a local SQLite store, and prints a
compact digest (at most the token budget, default 1500) that keeps the exit
code, first error, file:line locations, summary counts, original size and a
recall hint. The complete output stays on this machine and can be fetched with
"outgist recall".

Typical use:
  outgist run -- pytest -q
  outgist recall 7f3a2c --grep "test_login_expired" -C 3
  outgist mcp`,
		Version:       version.String(),
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			a.home = config.HomeDir(a.homeFlag)
			cfg, _, found, err := config.Load(a.home)
			if err != nil {
				// A broken config must not stop the command being wrapped.
				if cmd.Name() == "run" || cmd.Name() == "mcp" || cmd.Name() == "__replay" {
					a.cfg = config.Default()
					a.cfgErr = err
					return nil
				}
				return err
			}
			a.cfg = cfg
			a.cfgFound = found
			return nil
		},
	}
	root.PersistentFlags().StringVar(&a.homeFlag, "home", "", "data directory (default: $OUTGIST_HOME or the per-OS user data dir)")
	root.SetOut(os.Stdout)
	root.SetErr(os.Stderr)
	root.AddCommand(
		a.runCmd(), a.recallCmd(), a.listCmd(), a.showCmd(), a.statsCmd(),
		a.mcpCmd(), a.hookCmd(), a.gcCmd(), a.doctorCmd(), a.replayCmd(),
	)
	return root
}

func (a *app) openStore() (*store.Store, error) {
	st, err := store.Open(a.home)
	if err != nil {
		return nil, fmt.Errorf("open store at %s: %w", a.home, err)
	}
	return st, nil
}

// parseAge parses durations like "7d", "2w", "24h", "30m", or "all"/"0".
func parseAge(s string) (time.Duration, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" || s == "all" || s == "0" || s == "off" {
		return 0, nil
	}
	if strings.HasSuffix(s, "d") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid duration %q (use e.g. 7d, 24h, 30m, all)", s)
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	if strings.HasSuffix(s, "w") {
		n, err := strconv.Atoi(strings.TrimSuffix(s, "w"))
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid duration %q (use e.g. 2w, 7d, 24h)", s)
		}
		return time.Duration(n) * 7 * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("invalid duration %q (use e.g. 7d, 24h, 30m, all)", s)
	}
	return d, nil
}

func humanBytesShort(n int64) string {
	if n < 0 {
		n = 0
	}
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	f := float64(n)
	for _, u := range []string{"KB", "MB", "GB", "TB"} {
		f /= 1024
		if f < 1024 {
			if f >= 100 {
				return fmt.Sprintf("%.0f %s", f, u)
			}
			return fmt.Sprintf("%.1f %s", f, u)
		}
	}
	return fmt.Sprintf("%.1f PB", f/1024)
}

func commaInt64(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	if neg {
		s = s[1:]
	}
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

func humanTokensInt(n int) string {
	if n < 0 {
		n = 0
	}
	switch {
	case n < 1000:
		return strconv.Itoa(n)
	case n < 1000000:
		v := float64(n) / 1000
		if v >= 100 {
			return fmt.Sprintf("%.0fk", v)
		}
		return strings.TrimSuffix(fmt.Sprintf("%.1fk", v), ".0k")
	default:
		return strings.TrimSuffix(fmt.Sprintf("%.1fM", float64(n)/1e6), ".0M")
	}
}

func formatDurMs(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	if ms < 60000 {
		return fmt.Sprintf("%.1fs", float64(ms)/1000)
	}
	return fmt.Sprintf("%dm%02ds", ms/60000, (ms%60000)/1000)
}

func truncateDisplay(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max <= 1 {
		return string(r[:max])
	}
	return string(r[:max-1]) + "…"
}
