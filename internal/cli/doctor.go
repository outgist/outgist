package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/spf13/cobra"

	"github.com/outgist/outgist/internal/config"
	"github.com/outgist/outgist/internal/encoding"
	"github.com/outgist/outgist/internal/store"
	"github.com/outgist/outgist/internal/version"
)

type doctorCheck struct {
	name string
	ok   bool
	info string
}

func (a *app) doctorCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "doctor",
		Short: "Check store, FTS5, compression, encoding and permissions",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, cancel := context.WithTimeout(cmd.Context(), 30*time.Second)
			defer cancel()
			var checks []doctorCheck
			add := func(name string, ok bool, info string) {
				checks = append(checks, doctorCheck{name: name, ok: ok, info: info})
			}
			add("version", true, version.String())

			if a.cfgErr != nil {
				add("config", false, a.cfgErr.Error())
			} else if a.cfgFound {
				add("config", true, config.Path(a.home)+" (loaded)")
			} else {
				add("config", true, config.Path(a.home)+" (defaults; file not present)")
			}

			// Data directory writable.
			if err := os.MkdirAll(a.home, 0o700); err != nil {
				add("data directory", false, fmt.Sprintf("%s: %v", a.home, err))
			} else {
				probe := filepath.Join(a.home, fmt.Sprintf(".doctor-probe-%d", os.Getpid()))
				if werr := os.WriteFile(probe, []byte("ok"), 0o600); werr != nil {
					add("data directory", false, fmt.Sprintf("%s not writable: %v", a.home, werr))
				} else {
					_ = os.Remove(probe)
					add("data directory", true, a.home+" (writable)")
				}
			}

			// Store.
			st, err := a.openStore()
			if err != nil {
				add("store", false, err.Error())
			} else {
				add("store", true, st.Path())
				add("fts5 (existing db)", st.HasFTS(), "lines_fts virtual table")
				st.Close()
			}

			// FTS5 roundtrip on a fresh temporary store.
			tmp, terr := os.MkdirTemp("", "outgist-doctor-*")
			if terr != nil {
				add("fts5 roundtrip", false, terr.Error())
			} else {
				tst, oerr := store.Open(tmp)
				if oerr != nil {
					add("fts5 roundtrip", false, oerr.Error())
				} else if !tst.HasFTS() {
					add("fts5 roundtrip", false, "FTS5 virtual table could not be created")
				} else {
					ierr := tst.InsertInfoLines(ctx, "chk000", []store.InfoLine{{LineNo: 7, Text: "DoctorError: 数据库连接失败 refactor test"}})
					var hits []int
					var serr error
					if ierr == nil {
						hits, serr = tst.SearchFTS(ctx, "chk000", "DoctorError", 10)
					}
					ok := ierr == nil && serr == nil && len(hits) == 1 && hits[0] == 7
					info := "insert + MATCH \"DoctorError\" -> line 7"
					if !ok {
						info = fmt.Sprintf("insert err=%v, search err=%v, hits=%v", ierr, serr, hits)
					}
					add("fts5 roundtrip", ok, info)
				}
				tst.Close()
				_ = os.RemoveAll(tmp)
			}

			// zstd roundtrip.
			sample := []byte("outgist zstd roundtrip: 压缩测试 1234567890 " + string(bytes.Repeat([]byte("abc"), 200)))
			enc, eerr := zstd.NewWriter(nil)
			var zok bool
			var zinfo string
			if eerr != nil {
				zinfo = eerr.Error()
			} else {
				comp := enc.EncodeAll(sample, nil)
				enc.Close()
				dec, derr := zstd.NewReader(nil)
				if derr != nil {
					zinfo = derr.Error()
				} else {
					out, xerr := dec.DecodeAll(comp, nil)
					dec.Close()
					zok = xerr == nil && bytes.Equal(out, sample)
					zinfo = fmt.Sprintf("%d -> %d bytes", len(sample), len(comp))
					if !zok {
						zinfo = fmt.Sprintf("roundtrip mismatch (err=%v)", xerr)
					}
				}
			}
			add("zstd roundtrip", zok, zinfo)

			// GBK decoding.
			want := "中文日志测试: 连接失败"
			gbk, gerr := encoding.GBKEncode(want)
			if gerr != nil {
				add("GBK decoding", false, gerr.Error())
			} else {
				got := encoding.DecodeLine(gbk)
				add("GBK decoding", got == want, fmt.Sprintf("%d GBK bytes -> %q", len(gbk), got))
			}
			san := encoding.Sanitize("10%\r50%\r100%")
			add("ANSI/CR cleanup", san == "100%", fmt.Sprintf("progress frames -> %q", san))

			out := cmd.OutOrStdout()
			failed := 0
			fmt.Fprintln(out, "outgist doctor")
			for _, c := range checks {
				mark := "FAIL"
				if c.ok {
					mark = "ok"
				} else {
					failed++
				}
				fmt.Fprintf(out, "  [%s] %-22s %s\n", mark, c.name, c.info)
			}
			if failed > 0 {
				return fmt.Errorf("%d check(s) failed", failed)
			}
			return nil
		},
	}
}

var _ = errors.Is
