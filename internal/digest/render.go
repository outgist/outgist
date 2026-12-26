package digest

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/outgist/outgist/internal/reducer"
	"github.com/outgist/outgist/internal/token"
)

type block struct {
	name      string
	prio      int
	headerFor func(shown int) string
	items     [][]string
	totals    int
	more      func(hidden int) string
}

type renderCtx struct {
	in     Input
	f      *reducer.Findings
	id     string
	budget int
	hits   int

	cmd       string
	firstErr  string
	summary   string
	lineA     int
	lineB     int
	omittedIn int
}

func plural(n int, word string) string {
	if n == 1 {
		return word
	}
	return word + "s"
}

func (rc *renderCtx) rd(s string) string {
	out, n := reducer.Redact(s)
	rc.hits += n
	return out
}

func (rc *renderCtx) rdTrunc(s string, max int) string {
	return truncateRunes(rc.rd(s), max)
}

func oneLine(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	return strings.Join(strings.Fields(s), " ")
}

// summaryFor derives the primary summary line from structured findings when
// the output itself did not contain one.
func summaryFor(f *reducer.Findings) string {
	if f.Tests != nil {
		s := f.Tests.SummaryLine
		if s == "" && f.Tests.TotalFailed > 0 {
			s = fmt.Sprintf("%d failed", f.Tests.TotalFailed)
			if f.Tests.TotalPassed > 0 {
				s += fmt.Sprintf(", %d passed", f.Tests.TotalPassed)
			}
		}
		if s != "" {
			if len(f.Tests.SummaryExtra) > 0 {
				s += " · " + strings.Join(f.Tests.SummaryExtra, " · ")
			}
			return s
		}
	}
	if f.Diffs != nil && (f.Kind == "diff" || f.SummaryLine == "") && f.Diffs.TotalFiles > 0 {
		return fmt.Sprintf("%d files changed, +%d -%d", f.Diffs.TotalFiles, f.Diffs.TotalAdded, f.Diffs.TotalRemoved)
	}
	if f.JSON != nil && (f.Kind == "json" || f.SummaryLine == "") {
		if f.JSON.Overflow {
			s := "JSON document (>4 MB)"
			if len(f.JSON.TopKeys) > 0 {
				s += " · top-level keys: " + strings.Join(f.JSON.TopKeys, ", ")
			}
			return s
		}
		if tops := jsonTopLevelNames(f.JSON.Lines); len(tops) > 0 {
			return "JSON object · top-level: " + strings.Join(tops, ", ")
		}
		if len(f.JSON.Lines) > 0 {
			return "JSON document · " + f.JSON.Lines[0]
		}
	}
	if f.SummaryLine != "" {
		return f.SummaryLine
	}
	return ""
}

func jsonTopLevelNames(lines []string) []string {
	var out []string
	for _, ln := range lines {
		if ln == "" || strings.HasPrefix(ln, " ") {
			continue
		}
		if i := strings.Index(ln, ":"); i > 0 {
			k := ln[:i]
			if k == "root" {
				continue
			}
			out = append(out, k)
			if len(out) >= 6 {
				break
			}
		}
	}
	return out
}

func (rc *renderCtx) prepare() {
	f := rc.f
	budget := rc.budget

	cmdMax := 64
	if budget < 600 {
		cmdMax = 40
	}
	cmd := oneLine(rc.in.Cmd)
	if cmd == "" {
		cmd = "(command)"
	}
	rc.cmd = truncateRunes(rc.rd(cmd), cmdMax)

	rc.summary = truncateRunes(rc.rd(oneLine(summaryFor(f))), 380)
	if f.FirstError != "" {
		rc.firstErr = truncateRunes(rc.rd(oneLine(f.FirstError)), 240)
	}

	// recall --lines window around the first error
	ln := 0
	if f.FirstErrorLine > 0 {
		ln = f.FirstErrorLine
	} else if f.Tests != nil && len(f.Tests.Failures) > 0 && f.Tests.Failures[0].SrcLine > 0 {
		ln = f.Tests.Failures[0].SrcLine
	}
	if ln > 0 {
		rc.lineA = ln - 10
		if rc.lineA < 1 {
			rc.lineA = 1
		}
	} else {
		rc.lineA = 1
	}
	rc.lineB = rc.lineA + 40
	if f.TotalLines > 0 && rc.lineB > f.TotalLines {
		rc.lineB = f.TotalLines
	}
	if rc.lineB < rc.lineA {
		rc.lineB = rc.lineA
	}
}

func (rc *renderCtx) buildCore() []string {
	var core []string
	if rc.summary != "" {
		core = append(core, "summary  "+rc.summary)
	}
	if rc.firstErr != "" {
		core = append(core, "first_error  "+rc.firstErr)
	} else if rc.in.ExitCode != 0 {
		core = append(core, fmt.Sprintf("first_error  (none detected; exit %d)", rc.in.ExitCode))
	}
	if rc.in.Note != "" {
		core = append(core, "note  "+rc.rdTrunc(oneLine(rc.in.Note), 200))
	}
	return core
}

func runeLen(s string) int { return utf8.RuneCountInString(s) }

func padRight(s string, w int) string {
	n := runeLen(s)
	if n >= w {
		return s
	}
	return s + strings.Repeat(" ", w-n)
}

// failureLine renders one failure row: ordinal, file:line, test, message.
func (rc *renderCtx) failureLine(n int, fl reducer.Failure) string {
	loc := formatLoc(fl.File, fl.Line)
	if loc == "" {
		loc = "(no file:line)"
	}
	test := truncateRunes(rc.rd(fl.Test), 44)
	msg := truncateRunes(rc.rd(fl.Message), 150)
	s := fmt.Sprintf("  %2d. %s", n, padRight(loc, 26))
	if test != "" || msg != "" {
		s += " " + padRight(test, 22)
	}
	if msg != "" {
		s += " " + msg
	}
	return strings.TrimRight(s, " ")
}

func (rc *renderCtx) buildBlocks() []*block {
	f := rc.f
	id := rc.id
	var blocks []*block

	// --- failures (priority 100) ---
	if f.Tests != nil && len(f.Tests.Failures) > 0 {
		fls := f.Tests.Failures
		showMax := len(fls)
		if showMax > 25 {
			showMax = 25
		}
		items := make([][]string, 0, showMax)
		for i := 0; i < showMax; i++ {
			items = append(items, []string{rc.failureLine(i+1, fls[i])})
		}
		total := f.Tests.TotalFailed
		if total < len(fls) {
			total = len(fls)
		}
		hint := truncateRunes(rc.rd(strings.ReplaceAll(fls[0].Test, `"`, `'`)), 40)
		b := &block{name: "failures", prio: 100, items: items, totals: total}
		b.headerFor = func(shown int) string {
			return fmt.Sprintf("failures (%d total; 1-%d of %d, format: file:line · test · message)", total, shown, total)
		}
		b.more = func(hidden int) string {
			if hint != "" {
				return fmt.Sprintf("  ... +%d more failures; outgist recall %s --grep %q", hidden, id, hint)
			}
			return fmt.Sprintf("  ... +%d more failures; outgist recall %s --lines 1-200", hidden, id)
		}
		blocks = append(blocks, b)
	}

	// --- diagnostics (priority 96) ---
	if f.DiagTotal > 0 && len(f.Diags) > 0 {
		var items [][]string
		groups := 0
		for _, g := range f.Diags {
			if groups >= 10 || len(items) >= 30 {
				break
			}
			groups++
			items = append(items, []string{fmt.Sprintf("  %s  (%d)", truncateRunes(rc.rd(g.File), 70), g.Count)})
			for _, it := range g.Items {
				if len(items) >= 30 {
					break
				}
				loc := formatLoc(it.File, it.Line)
				if it.Col > 0 {
					loc += ":" + strconv.Itoa(it.Col)
				}
				code := ""
				if it.Code != "" {
					code = "[" + it.Code + "] "
				}
				items = append(items, []string{"    " + truncateRunes(rc.rd(loc), 70) + "  " + code + truncateRunes(rc.rd(it.Message), 140)})
			}
		}
		b := &block{name: "diagnostics", prio: 96, items: items, totals: len(items)}
		b.headerFor = func(shown int) string {
			return fmt.Sprintf("diagnostics (%d total in %d files; grouped by file)", f.DiagTotal, len(f.Diags))
		}
		b.more = func(hidden int) string {
			return fmt.Sprintf("  ... +%d more diagnostic lines; outgist recall %s --grep %q", hidden, id, "error")
		}
		blocks = append(blocks, b)
	}

	// --- stack traces (priority 94) ---
	if len(f.Stacks) > 0 {
		var items [][]string
		for bi, sb := range f.Stacks {
			if bi >= 4 {
				break
			}
			var lines []string
			hdr := truncateRunes(rc.rd(oneLine(sb.Header)), 200)
			if sb.Count > 1 {
				lines = append(lines, fmt.Sprintf("  (×%d identical blocks)", sb.Count))
			}
			if hdr != "" && hdr != rc.firstErr {
				lines = append(lines, "  "+hdr)
			}
			for _, fr := range sb.Frames {
				txt := truncateRunes(strings.TrimSpace(rc.rd(fr.Text)), 180)
				if txt == "" {
					continue
				}
				lines = append(lines, "    "+txt)
			}
			if sb.Omitted > 0 {
				lines = append(lines, fmt.Sprintf("    ... %d frames omitted", sb.Omitted))
			}
			if len(lines) > 0 {
				items = append(items, lines)
			}
		}
		if len(items) > 0 {
			b := &block{name: "stack", prio: 94, items: items, totals: len(items)}
			b.headerFor = func(shown int) string {
				return fmt.Sprintf("stack (kept top 3 + bottom 8 frames per block, workspace frames always kept; %d %s)", f.StackBlocks, plural(f.StackBlocks, "block"))
			}
			b.more = func(hidden int) string {
				return fmt.Sprintf("  ... +%d more stack %s; outgist recall %s --lines %d-%d", hidden, plural(hidden, "block"), id, rc.lineA, rc.lineB)
			}
			blocks = append(blocks, b)
		}
	}

	// --- diff (priority 90) ---
	if f.Diffs != nil && len(f.Diffs.Files) > 0 {
		d := f.Diffs
		idx := make([]int, len(d.Files))
		for i := range idx {
			idx[i] = i
		}
		sort.SliceStable(idx, func(i, j int) bool {
			a, b := d.Files[idx[i]], d.Files[idx[j]]
			return a.Added+a.Removed > b.Added+b.Removed
		})
		top := make(map[int]bool, 3)
		for i := 0; i < len(idx) && i < 3; i++ {
			top[idx[i]] = true
		}
		var items [][]string
		for i, file := range d.Files {
			if len(items) >= 40 {
				break
			}
			flags := ""
			switch {
			case file.Binary:
				flags = "  (binary)"
			case file.NewFile:
				flags = "  (new)"
			case file.Deleted:
				flags = "  (deleted)"
			}
			lines := []string{fmt.Sprintf("  %s  +%d -%d%s", truncateRunes(rc.rd(file.Path), 90), file.Added, file.Removed, flags)}
			if top[i] && len(file.Hunks) > 0 {
				n := len(file.Hunks)
				if n > 4 {
					n = 4
				}
				for _, h := range file.Hunks[:n] {
					lines = append(lines, "      "+truncateRunes(rc.rd(h), 130))
				}
			}
			items = append(items, lines)
		}
		b := &block{name: "diff", prio: 90, items: items, totals: d.TotalFiles}
		b.headerFor = func(shown int) string {
			return fmt.Sprintf("diff (%d files changed, +%d -%d; hunks shown for top 3 files by churn)", d.TotalFiles, d.TotalAdded, d.TotalRemoved)
		}
		b.more = func(hidden int) string {
			return fmt.Sprintf("  ... +%d more files; outgist recall %s --lines %d-%d", hidden, id, rc.lineA, rc.lineB)
		}
		blocks = append(blocks, b)
	}

	// --- JSON shape (priority 88) ---
	if f.JSON != nil {
		js := f.JSON
		var items [][]string
		if js.Overflow {
			items = append(items, []string{"  document larger than 4 MB; top-level keys: " + truncateRunes(rc.rd(strings.Join(js.TopKeys, ", ")), 200)})
		} else {
			for _, ln := range js.Lines {
				items = append(items, []string{"  " + truncateRunes(rc.rd(ln), 230)})
			}
		}
		if len(items) > 0 {
			b := &block{name: "json", prio: 88, items: items, totals: len(items)}
			b.headerFor = func(shown int) string {
				return "json (shape: depth <= 3, arrays show length + first item fields, strings cut at 200 chars)"
			}
			b.more = func(hidden int) string {
				return fmt.Sprintf("  ... +%d more shape lines; use outgist recall %s --grep to inspect raw JSON", hidden, id)
			}
			blocks = append(blocks, b)
		}
	}

	// --- duplicates (priority 70) ---
	if len(f.Dupes) > 0 && f.DupFolded > 0 {
		n := len(f.Dupes)
		if n > 5 {
			n = 5
		}
		items := make([][]string, 0, n)
		for i := 0; i < n; i++ {
			d := f.Dupes[i]
			items = append(items, []string{fmt.Sprintf("  ×%s  %s", commaInt(int64(d.Count)), truncateRunes(rc.rd(d.Text), 150))})
		}
		b := &block{name: "duplicates", prio: 70, items: items, totals: n}
		b.headerFor = func(shown int) string {
			return fmt.Sprintf("duplicates (%s repeated lines folded; top shown)", commaInt(int64(f.DupFolded)))
		}
		blocks = append(blocks, b)
	}

	structured := (f.Tests != nil && len(f.Tests.Failures) > 0) || f.DiagTotal > 0 || len(f.Stacks) > 0 || f.Diffs != nil || f.JSON != nil

	// --- notes / key lines ---
	if len(f.KeyLines) > 0 && (!structured || f.Tests == nil || len(f.Tests.Failures) == 0) {
		firstRaw := strings.TrimSpace(f.FirstError)
		var items [][]string
		for _, kl := range f.KeyLines {
			t := strings.TrimSpace(kl.Text)
			// The first error is already rendered as "first_error"; skip it here.
			if firstRaw != "" && (t == firstRaw || strings.HasPrefix(t, firstRaw) || (len(t) > 24 && strings.HasPrefix(firstRaw, t))) {
				continue
			}
			items = append(items, []string{"  " + truncateRunes(rc.rd(t), 190)})
			if len(items) >= 10 {
				break
			}
		}
		if len(items) > 0 {
			prio := 66
			if !structured {
				prio = 92
			}
			n := len(items)
			b := &block{name: "notes", prio: prio, items: items, totals: n}
			b.headerFor = func(shown int) string {
				return fmt.Sprintf("notes (key error/warning lines; line numbers via outgist recall %s --grep)", id)
			}
			blocks = append(blocks, b)
		}
	}

	// --- tail (priority 50) ---
	wantTail := (f.Tests == nil || len(f.Tests.Failures) == 0) && f.DiagTotal == 0 && f.Diffs == nil && f.JSON == nil && len(f.Stacks) == 0
	if wantTail && len(f.Tail) > 0 {
		tail := f.Tail
		if len(tail) > 6 {
			tail = tail[len(tail)-6:]
		}
		items := make([][]string, 0, len(tail))
		for _, tl := range tail {
			items = append(items, []string{"  " + truncateRunes(rc.rd(tl.Text), 170)})
		}
		b := &block{name: "tail", prio: 50, items: items, totals: len(tail)}
		b.headerFor = func(shown int) string {
			return fmt.Sprintf("tail (last %d lines)", len(tail))
		}
		blocks = append(blocks, b)
	}

	sort.SliceStable(blocks, func(i, j int) bool { return blocks[i].prio > blocks[j].prio })
	return blocks
}

func (rc *renderCtx) maxHidden(blocks []*block) int {
	sum := 0
	for _, b := range blocks {
		sum += b.totals
	}
	return sum
}

var stopTokens = map[string]bool{
	"error": true, "errors": true, "exception": true, "assert": true, "assertionerror": true,
	"failed": true, "failure": true, "traceback": true, "most": true, "recent": true, "call": true,
	"last": true, "panic": true, "fatal": true, "file": true, "line": true, "the": true, "and": true,
	"for": true, "from": true, "with": true, "expected": true, "got": true, "when": true, "while": true,
	"during": true, "handling": true, "above": true, "another": true, "occurred": true, "this": true,
	"that": true, "throwable": true, "caused": true, "by": true, "at": true, "of": true, "or": true,
	"to": true, "is": true, "on": true, "in": true, "not": true, "was": true, "were": true, "but": true,
	"panic:": true, "goroutine": true, "thread": true, "recently": true,
}

var reWordToken = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_.\-]{2,60}`)

func (rc *renderCtx) recallHint() string {
	f := rc.f
	if f.Tests != nil && len(f.Tests.Failures) > 0 && f.Tests.Failures[0].Test != "" {
		h := strings.ReplaceAll(f.Tests.Failures[0].Test, `"`, `'`)
		return truncateRunes(h, 40)
	}
	if f.FirstError != "" {
		for _, m := range reWordToken.FindAllString(f.FirstError, -1) {
			if len(m) < 3 {
				continue
			}
			if stopTokens[strings.ToLower(m)] {
				continue
			}
			if strings.HasSuffix(m, ".") || strings.HasSuffix(m, "-") {
				m = strings.TrimRight(m, ".-")
			}
			if len(m) >= 3 {
				return truncateRunes(strings.ReplaceAll(m, `"`, `'`), 40)
			}
		}
	}
	return ""
}

func (rc *renderCtx) lineRange() string {
	return fmt.Sprintf("%d-%d", rc.lineA, rc.lineB)
}

func (rc *renderCtx) buildFooter(omitted int64, hidden int) []string {
	om := fmt.Sprintf("omitted  %s lines · %s duplicate lines folded · %d stack frames · %d items not shown",
		commaInt(omitted), commaInt(int64(rc.f.DupFolded)), rc.f.StackOmitted, hidden)
	if rc.f.TruncatedLines > 0 {
		om += fmt.Sprintf(" · %d long lines truncated", rc.f.TruncatedLines)
	}
	var full string
	if hint := rc.recallHint(); hint != "" {
		full = fmt.Sprintf("full     outgist recall %s --grep %q   |   outgist recall %s --lines %s", rc.id, hint, rc.id, rc.lineRange())
	} else {
		full = fmt.Sprintf("full     outgist recall %s --lines %s", rc.id, rc.lineRange())
	}
	return []string{om, full}
}

func (rc *renderCtx) makeHeader(digestBytes int64, digestTokens int) string {
	exitPart := fmt.Sprintf("exit %d", rc.in.ExitCode)
	sizePart := fmt.Sprintf("%s / %s lines", humanBytes(rc.in.RawBytes), commaInt(int64(rc.in.RawLines)))
	cut := 0.0
	if rc.in.RawBytes > 0 {
		cut = (1 - float64(digestBytes)/float64(rc.in.RawBytes)) * 100
		if cut < 0 {
			cut = 0
		}
	}
	saved := int64(rc.in.EstRawTokens - digestTokens)
	if saved < 0 {
		saved = 0
	}
	tokPart := fmt.Sprintf("(~%.1f%% cut, ~%s tokens saved)", cut, humanTokens(saved))
	dur := formatDuration(rc.in.DurationMs)
	return fmt.Sprintf("[outgist %s] %s   %s   %s -> %s  %s   %s", rc.id, rc.cmd, exitPart, sizePart, humanBytes(digestBytes), tokPart, dur)
}

func (rc *renderCtx) blockCost(blk *block, k int) int {
	cost := 0
	if blk.headerFor != nil {
		cost += token.Estimate(blk.headerFor(k)) + 1
	}
	for i := 0; i < k; i++ {
		for _, ln := range blk.items[i] {
			cost += token.Estimate(ln) + 1
		}
	}
	hidden := blk.totals - k
	if hidden > 0 && blk.more != nil {
		cost += token.Estimate(blk.more(hidden)) + 1
	}
	return cost
}

func (rc *renderCtx) selectBlocks(blocks []*block, contentBudget int) (sel map[*block]int, hiddenItems int, lines []string, represented int) {
	sel = make(map[*block]int)
	rem := contentBudget
	for _, blk := range blocks {
		if len(blk.items) == 0 {
			continue
		}
		best, bestCost := 0, 0
		for k := 1; k <= len(blk.items); k++ {
			c := rc.blockCost(blk, k)
			if c <= rem {
				best, bestCost = k, c
			} else {
				break
			}
		}
		if best == 0 {
			hiddenItems += blk.totals
			continue
		}
		sel[blk] = best
		rem -= bestCost
		if hidden := blk.totals - best; hidden > 0 {
			hiddenItems += hidden
		}
	}
	for _, blk := range blocks {
		k := sel[blk]
		if k == 0 {
			continue
		}
		if blk.headerFor != nil {
			lines = append(lines, blk.headerFor(k))
		}
		for i := 0; i < k; i++ {
			lines = append(lines, blk.items[i]...)
			represented += len(blk.items[i])
		}
		if hidden := blk.totals - k; hidden > 0 && blk.more != nil {
			lines = append(lines, blk.more(hidden))
		}
	}
	return sel, hiddenItems, lines, represented
}

func (rc *renderCtx) finalize(content, footer []string) (body string, header string, tokens int, bytes int) {
	all := make([]string, 0, len(content)+len(footer))
	all = append(all, content...)
	all = append(all, footer...)
	rest := strings.Join(all, "\n") + "\n"
	restTok := token.Estimate(rest)

	dBytes := int64(len(rest)) + 120
	dTok := restTok + 100
	header = ""
	for i := 0; i < 8; i++ {
		h := rc.makeHeader(dBytes, dTok)
		nb := int64(len(h)) + 1 + int64(len(rest))
		nt := token.Estimate(h) + 1 + restTok
		if h == header && nb == dBytes && nt == dTok {
			break
		}
		header = h
		dBytes, dTok = nb, nt
	}
	body = header + "\n" + rest
	return body, header, token.Estimate(body), len(body)
}

// Render produces the digest. It is deterministic: identical inputs produce
// byte-identical output.
func Render(in Input) Output {
	budget := in.Budget
	if budget <= 0 {
		budget = 1500
	}
	if budget < 300 {
		budget = 300
	}
	if budget > 8000 {
		budget = 8000
	}

	rc := &renderCtx{in: in, f: in.Findings, id: in.RunID, budget: budget}
	if rc.f == nil {
		rc.f = &reducer.Findings{}
	}
	if rc.id == "" {
		rc.id = "000000"
	}
	rc.prepare()

	core := rc.buildCore()
	blocks := rc.buildBlocks()

	// Worst-case footer (used only to reserve budget).
	footerMax := rc.buildFooter(int64(rc.f.TotalLines), rc.maxHidden(blocks))
	footerReserve := token.Estimate(strings.Join(footerMax, "\n")) + 6

	// Typical header (used to reserve budget).
	hdrProbe := rc.makeHeader(int64(budget)*4, budget)
	hdrReserve := token.Estimate(hdrProbe) + 10

	coreTok := 0
	if len(core) > 0 {
		coreTok = token.Estimate(strings.Join(core, "\n")) + len(core)
	}
	contentBudget := budget - hdrReserve - footerReserve - coreTok
	if contentBudget < 0 {
		contentBudget = 0
	}

	var (
		body       string
		contentAll []string
		footer     []string
		selected   map[*block]int
		hidden     int
		dTok       int
		omitted    int64
		realloc    bool
	)
	for attempt := 0; attempt < 3; attempt++ {
		sel, hiddenN, lines, represented := rc.selectBlocks(blocks, contentBudget)
		rep := len(core) + represented
		om := int64(rc.f.TotalLines - rep)
		if om < 0 {
			om = 0
		}
		foot := rc.buildFooter(om, hiddenN)
		content := make([]string, 0, len(core)+len(lines))
		content = append(content, core...)
		content = append(content, lines...)
		b, _, tok, _ := rc.finalize(content, foot)
		body, contentAll, footer, selected, hidden, dTok, omitted = b, content, foot, sel, hiddenN, tok, om
		if tok <= budget || attempt == 2 {
			break
		}
		over := tok - budget + 2
		contentBudget -= over
		if contentBudget < 0 {
			contentBudget = 0
		}
		realloc = true
	}

	facts := buildFacts(in, rc.summary, rc.firstErr)
	missing := Verify(body, facts)
	if len(missing) > 0 {
		var repairs []string
		for _, m := range missing {
			switch m {
			case "location":
				if len(facts.Locations) > 0 {
					repairs = append(repairs, "location  "+facts.Locations[0])
				}
			case "summary_line":
				repairs = append(repairs, "summary  "+facts.SummaryLine)
			case "first_error":
				repairs = append(repairs, "first_error  "+facts.FirstError)
			}
		}
		if len(repairs) > 0 {
			nc := make([]string, 0, len(contentAll)+len(repairs))
			nc = append(nc, core...)
			nc = append(nc, repairs...)
			nc = append(nc, contentAll[len(core):]...)
			b, _, tok, _ := rc.finalize(nc, footer)
			body, contentAll, dTok = b, nc, tok
			if tok > budget {
				realloc = true
			}
			missing = Verify(body, facts)
		}
	}

	facts.RecallHintOK = strings.Contains(body, "outgist recall "+rc.id)
	facts.OmittedMarker = strings.Contains(body, "\nomitted  ")

	shownFailures := 0
	var sections []string
	for _, blk := range blocks {
		if k := selected[blk]; k > 0 {
			sections = append(sections, blk.name)
			if blk.name == "failures" {
				shownFailures = k
			}
		}
	}
	_ = dTok

	return Output{
		Body:          body,
		DigestBytes:   len(body),
		DigestTokens:  token.Estimate(body),
		Facts:         facts,
		FactsMissing:  missing,
		OmittedLines:  int(omitted),
		HiddenItems:   hidden,
		RedactHits:    rc.hits,
		BudgetRealloc: realloc,
		ShownFailures: shownFailures,
		Sections:      sections,
	}
}
