package reducer

import (
	"regexp"
	"strings"
)

// R7 — compiler / linter diagnostics. Groups errors by file, keeps the error
// code and first message line, and drops hint/snippet lines.
//
// Recognised formats: rustc (`error[E0308]: ...` + `--> src/main.rs:12:5`),
// tsc (`src/a.ts(12,5): error TS2322: ...` and `src/a.ts:12:5 - error TS2322: ...`),
// gcc/clang (`src/a.c:12:5: error: ...`) and go vet (`./main.go:12:5: undefined: x`).

// DiagItem is one diagnostic.
type DiagItem struct {
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Col     int    `json:"col,omitempty"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message,omitempty"`
	SrcLine int    `json:"src_line,omitempty"`
}

// DiagGroup collects diagnostics reported for one file.
type DiagGroup struct {
	File  string
	Count int
	Items []DiagItem
}

type pendingDiag struct {
	code string
	msg  string
	src  int
	wait int
}

type diagState struct {
	groups      map[string]*DiagGroup
	order       []string
	total       int
	pending     *pendingDiag
	snippetLeft int
}

const (
	maxDiagFiles     = 300
	maxDiagPerGroup  = 6
	maxDiagItemRunes = 220
)

var (
	reRustHeader   = regexp.MustCompile(`^(error|warning)(?:\[([A-Z]\d+)\])?:\s+(.+)$`)
	reRustArrow    = regexp.MustCompile(`^-->\s+(.+?):(\d+):(\d+)\s*$`)
	reTSParen      = regexp.MustCompile(`^(\S+?)\((\d+),(\d+)\):\s*(error|warning)\s+([A-Z]+\d+)?:?\s*(.*)$`)
	reTSPretty     = regexp.MustCompile(`^(\S+?):(\d+):(\d+)\s+-\s+(error|warning)\s+([A-Z]+\d+):\s*(.*)$`)
	reGCC          = regexp.MustCompile(`^(\S+?):(\d+):(\d+):\s*(fatal error|error|warning|note):\s*(?:([A-Za-z]{1,4}\d+):\s*)?(.*)$`)
	reColonGeneric = regexp.MustCompile(`^(\S+?):(\d+):(\d+):\s+(.+)$`)
	reColonNoCol   = regexp.MustCompile(`^(\S+?):(\d+):\s*(error|warning|undefined|fatal error):?\s*(.*)$`)
	reRustSnippet  = regexp.MustCompile(`^\s*(\d+\s*)?\||^\s*=+\s*(help|note|warning)|^\s*\^+\s*$`)
)

func atoi(s string) int {
	n := 0
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			break
		}
		n = n*10 + int(s[i]-'0')
	}
	return n
}

func looksLikeDiagPath(f string) bool {
	if f == "" || len(f) > 200 || len(f) < 3 {
		return false
	}
	l := strings.ToLower(f)
	if strings.HasPrefix(l, "http://") || strings.HasPrefix(l, "https://") {
		return false
	}
	return strings.ContainsAny(f, "./\\")
}

func (d *diagState) add(it DiagItem) {
	if it.Message == "" && it.Code == "" {
		return
	}
	file := normalizePath(it.File)
	if file == "" {
		file = "(unknown)"
	}
	it.File = file
	it.Message = truncateRunes(cleanMsg(it.Message), maxDiagItemRunes)
	if d.groups == nil {
		d.groups = make(map[string]*DiagGroup)
	}
	g, ok := d.groups[file]
	if !ok {
		if len(d.order) >= maxDiagFiles {
			return
		}
		g = &DiagGroup{File: file}
		d.groups[file] = g
		d.order = append(d.order, file)
	}
	g.Count++
	d.total++
	if len(g.Items) < maxDiagPerGroup {
		// Avoid identical duplicates inside the stored sample.
		for _, old := range g.Items {
			if old.Line == it.Line && old.Code == it.Code && old.Message == it.Message {
				return
			}
		}
		g.Items = append(g.Items, it)
	}
}

// diagHints cheaply pre-filter lines before the diagnostic regexes.
var diagHints = []string{
	"error", "warning", "fatal", "-->", "note:", ".go:", ".rs:", ".ts:", ".tsx:", ".js:", ".jsx:",
	".py:", ".c:", ".cc:", ".cpp:", ".h:", ".hpp:", ".java:", ".kt:", ".cs:", ".php:", ".rb:", ".swift:",
}

// diagFeed inspects a normalised line. It returns true when the line was part
// of a diagnostic block (so the caller skips duplicate folding for it).
func (p *Pipeline) diagFeed(clean, low string, no int) bool {
	t := strings.TrimSpace(clean)
	d := &p.d

	// Consume compiler snippet/caret/help lines that follow a resolved diagnostic.
	if d.snippetLeft > 0 {
		if t == "" || reRustSnippet.MatchString(clean) || strings.HasPrefix(t, "For more information") || strings.HasPrefix(t, "help:") || strings.HasPrefix(t, "note:") {
			d.snippetLeft--
			return true
		}
		d.snippetLeft = 0
	}

	if !containsAny(low, diagHints) {
		return false
	}

	if d.pending != nil {
		pd := d.pending
		if m := reRustArrow.FindStringSubmatch(t); m != nil {
			d.add(DiagItem{File: m[1], Line: atoi(m[2]), Col: atoi(m[3]), Code: pd.code, Message: pd.msg, SrcLine: pd.src})
			d.pending = nil
			d.snippetLeft = 6
			return true
		}
		// Consume rustc snippet decoration lines while waiting for "-->".
		if pd.wait > 0 && (t == "" || strings.ContainsAny(t, "|^=") || strings.HasPrefix(t, "help:") || strings.HasPrefix(t, "note:") || strings.HasPrefix(t, "...") || strings.HasPrefix(t, "For more information")) {
			pd.wait--
			return true
		}
		d.pending = nil
	}

	if m := reRustHeader.FindStringSubmatch(t); m != nil {
		// Remember a possible rustc header and let the line continue through
		// the normal pipeline (so generic "warning: ..." lines still get
		// folded as duplicates). If an "--> file:line:col" follows, the
		// pending header is promoted to a diagnostic.
		d.pending = &pendingDiag{code: m[2], msg: m[3], src: no, wait: 6}
		return false
	}
	if m := reTSParen.FindStringSubmatch(t); m != nil {
		d.add(DiagItem{File: m[1], Line: atoi(m[2]), Col: atoi(m[3]), Code: m[5], Message: m[6], SrcLine: no})
		d.snippetLeft = 4
		return true
	}
	if m := reTSPretty.FindStringSubmatch(t); m != nil {
		d.add(DiagItem{File: m[1], Line: atoi(m[2]), Col: atoi(m[3]), Code: m[5], Message: m[6], SrcLine: no})
		d.snippetLeft = 4
		return true
	}
	if m := reGCC.FindStringSubmatch(t); m != nil {
		sev := m[4]
		if sev == "note" {
			return true
		}
		d.add(DiagItem{File: m[1], Line: atoi(m[2]), Col: atoi(m[3]), Code: m[5], Message: m[6], SrcLine: no})
		d.snippetLeft = 4
		return true
	}
	if m := reColonNoCol.FindStringSubmatch(t); m != nil && looksLikeDiagPath(m[1]) {
		if m[3] == "note" {
			return true
		}
		d.add(DiagItem{File: m[1], Line: atoi(m[2]), Message: m[4], SrcLine: no})
		return true
	}
	if m := reColonGeneric.FindStringSubmatch(t); m != nil && looksLikeDiagPath(m[1]) {
		// go vet / generic "file:line:col: message" diagnostics
		d.add(DiagItem{File: m[1], Line: atoi(m[2]), Col: atoi(m[3]), Message: m[4], SrcLine: no})
		return true
	}
	return false
}

func (p *Pipeline) finishDiags() {
	d := &p.d
	if d.total == 0 {
		return
	}
	groups := make([]DiagGroup, 0, len(d.order))
	for _, f := range d.order {
		g := d.groups[f]
		groups = append(groups, *g)
	}
	p.f.Diags = groups
	p.f.DiagTotal = d.total
}
