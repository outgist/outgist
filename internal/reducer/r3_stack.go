package reducer

import (
	"regexp"
	"strings"
)

// R3 — stack folding. Recognises Python, Java, Node, Go and Rust stack frames,
// keeps the top 3 and bottom 8 frames of each block plus every frame whose
// path lies inside the workspace, and folds the rest into "... N frames omitted".
const (
	stackKeepTop    = 3
	stackKeepBottom = 8
	maxFramesPerBlk = 2000
)

// Frame is one kept stack frame.
type Frame struct {
	Text      string
	LineNo    int
	Workspace bool
	Section   bool // Caused by / "N more" / goroutine header: not counted as a frame
}

// StackBlock is one folded stack trace.
type StackBlock struct {
	Header       string
	HeaderLine   int
	Frames       []Frame
	Omitted      int
	TotalFrames  int
	OriginalKind string
	Count        int // number of identical blocks folded into this one
}

type stackState struct {
	kind       string
	header     string
	headerLine int
	wsRoot     string

	frames    []Frame
	total     int
	pendingGo int
}

func newStackState(kind, header string, headerLine int, wsRoot string) *stackState {
	return &stackState{kind: kind, header: header, headerLine: headerLine, wsRoot: wsRoot, pendingGo: -1}
}

var (
	rePyFrame     = regexp.MustCompile(`^\s+File "(.+?)", line (\d+)(?:, in (.+))?$`)
	reGoGoroutine = regexp.MustCompile(`^goroutine \d+ \[[^\]]*\]:$`)
	reGoPathLine  = regexp.MustCompile(`^\s+(?:/|[A-Za-z]:[\\/]|[^\s]+[/\\])[^\s]*:\d+(?:\s+\+0x[0-9a-fA-F]+)?\s*$`)
	reIndentedAt  = regexp.MustCompile(`^\s+at\s+\S.*:\d+`)
	reJavaAtParen = regexp.MustCompile(`^\s+at\s+[\w.$<>/ ]+\([^)]*\)\s*$`)
	reJavaMore    = regexp.MustCompile(`^\.\.\.\s+\d+\s+more$`)
	reRustFrame   = regexp.MustCompile(`^\s+\d+:\s+\S`)
	reRustAt      = regexp.MustCompile(`^\s+at\s+\S`)
	reNodeLoc     = regexp.MustCompile(`\([^()]+:\d+:\d+\)|\bat\s+\S+:\d+:\d+`)
	reFileQ       = regexp.MustCompile(`File "([^"]+)"`)
	reParenLoc    = regexp.MustCompile(`\(([^()]+?):\d+(?::\d+)?\)`)
	reBareAbsLoc  = regexp.MustCompile(`(?:^|\s)((?:[A-Za-z]:[\\/]|/)[^\s:()]+):\d+`)
	rePanicHeader = regexp.MustCompile(`^panic:`)
)

// Look for a new stack block starting at clean. It returns nil when the line
// is not a stack header or a bare frame line.
func (p *Pipeline) maybeStartStack(clean string) *stackState {
	t := strings.TrimSpace(clean)
	ws := p.cfg.Workspace
	if ws == "" {
		ws = p.cfg.Cwd
	}
	switch {
	case t == "Traceback (most recent call last):":
		return newStackState("python", clean, p.No, ws)
	case reGoGoroutine.MatchString(t):
		header := "goroutine"
		if rePanicHeader.MatchString(strings.TrimSpace(p.prevClean)) {
			header = strings.TrimSpace(p.prevClean)
		}
		st := newStackState("go", header, p.prevLineNo, ws)
		st.addSection(clean, p.No)
		return st
	case t == "stack backtrace:":
		return newStackState("rust", clean, p.No, ws)
	}
	// A bare "at ..." frame line starts a Java/Node trace using the previous
	// error line as its header when one is available.
	if reIndentedAt.MatchString(clean) || reJavaAtParen.MatchString(clean) {
		header := ""
		hl := 0
		if p.prevClean != "" && looksLikeErrorHeader(p.prevClean) {
			header = strings.TrimSpace(p.prevClean)
			hl = p.prevLineNo
		}
		kind := "java"
		if reNodeLoc.MatchString(clean) {
			kind = "node"
		}
		st := newStackState(kind, header, hl, ws)
		st.addFrame(clean, p.No)
		return st
	}
	return nil
}

func looksLikeErrorHeader(s string) bool {
	return strongErrRe.MatchString(s)
}

func (st *stackState) isWorkspace(text string) bool {
	if st.wsRoot == "" {
		return false
	}
	pth := framePath(text)
	if pth == "" {
		return false
	}
	pth = strings.ReplaceAll(pth, `\`, "/")
	root := strings.ReplaceAll(st.wsRoot, `\`, "/")
	root = strings.TrimRight(root, "/")
	if len(pth) >= 2 && pth[1] == ':' {
		pth = strings.ToLower(pth)
		root = strings.ToLower(root)
	}
	return pth == root || strings.HasPrefix(pth, root+"/")
}

func framePath(text string) string {
	if m := reFileQ.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	if m := reParenLoc.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	if m := reBareAbsLoc.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}

func (st *stackState) addSection(text string, no int) {
	if len(st.frames) >= maxFramesPerBlk {
		return
	}
	st.frames = append(st.frames, Frame{Text: strings.TrimRight(text, " \t"), LineNo: no, Workspace: true, Section: true})
}

func (st *stackState) addFrame(text string, no int) {
	st.total++
	if len(st.frames) >= maxFramesPerBlk {
		return
	}
	trimmed := strings.TrimRight(text, " \t")
	st.frames = append(st.frames, Frame{Text: trimmed, LineNo: no, Workspace: st.isWorkspace(text)})
}

// feed consumes one normalised line. consumed reports whether the line belongs
// to the stack block; ended reports that the block finished (the caller must
// flush it, and if !consumed also process the line as a regular line).
func (st *stackState) feed(line string, no int) (consumed, ended bool) {
	switch st.kind {
	case "python":
		if line == "" {
			return true, true
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			t := strings.TrimSpace(line)
			if m := rePyFrame.FindStringSubmatch(line); m != nil {
				text := `File "` + m[1] + `", line ` + m[2]
				if m[3] != "" {
					text += ", in " + m[3]
				}
				st.addFrame("  "+text, no)
				return true, false
			}
			// Source lines, caret markers (^^^^), tildes and other indented
			// decorations belong to the traceback and carry no extra facts.
			_ = t
			return true, false
		}
		return false, true

	case "java", "node":
		if line == "" {
			return true, true
		}
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "at ") && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") || st.kind == "node") {
			st.addFrame(line, no)
			return true, false
		}
		if strings.HasPrefix(t, "Caused by:") || strings.HasPrefix(t, "Suppressed:") {
			st.addSection(t, no)
			return true, false
		}
		if reJavaMore.MatchString(t) {
			st.addSection("  "+t, no)
			return true, false
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			// Indented detail line inside the trace (e.g. Node error props).
			return true, false
		}
		return false, true

	case "go":
		if line == "" {
			return true, true
		}
		t := strings.TrimSpace(line)
		if reGoGoroutine.MatchString(t) {
			st.addSection("  "+t, no)
			st.pendingGo = -1
			return true, false
		}
		if strings.HasPrefix(line, "\t") || reGoPathLine.MatchString(line) {
			pth := t
			if st.pendingGo >= 0 && st.pendingGo < len(st.frames) {
				st.frames[st.pendingGo].Text += " (" + pth + ")"
				if st.isWorkspace(pth) {
					st.frames[st.pendingGo].Workspace = true
				}
			} else {
				st.addFrame("  "+pth, no)
			}
			st.pendingGo = -1
			return true, false
		}
		st.addFrame("  "+t, no)
		st.pendingGo = len(st.frames) - 1
		return true, false

	case "rust":
		if line == "" {
			return true, true
		}
		if reRustFrame.MatchString(line) {
			st.addFrame(line, no)
			return true, false
		}
		if reRustAt.MatchString(line) {
			if n := len(st.frames); n > 0 && !st.frames[n-1].Section {
				st.frames[n-1].Text += " (" + strings.TrimSpace(line) + ")"
				if st.isWorkspace(line) {
					st.frames[n-1].Workspace = true
				}
			} else {
				st.addFrame(line, no)
			}
			return true, false
		}
		if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
			return true, false
		}
		return false, true
	}
	return false, true
}

// build folds the collected frames into a StackBlock.
func (st *stackState) build() (StackBlock, bool) {
	if st.total == 0 || len(st.frames) == 0 {
		return StackBlock{}, false
	}
	n := len(st.frames)
	keep := make([]bool, n)
	if st.total <= stackKeepTop+stackKeepBottom {
		for i := range keep {
			keep[i] = true
		}
	} else {
		for i := 0; i < n && i < stackKeepTop; i++ {
			keep[i] = true
		}
		for i := n - 1; i >= 0 && i >= n-stackKeepBottom; i-- {
			keep[i] = true
		}
	}
	for i, fr := range st.frames {
		if fr.Workspace || fr.Section {
			keep[i] = true
		}
	}
	kept := make([]Frame, 0, n)
	keptNonSection := 0
	for i, fr := range st.frames {
		if keep[i] {
			kept = append(kept, fr)
			if !fr.Section {
				keptNonSection++
			}
		}
	}
	omitted := st.total - keptNonSection
	if omitted < 0 {
		omitted = 0
	}
	header := strings.TrimSpace(st.header)
	if header == "" {
		header = "stack trace"
	}
	return StackBlock{
		Header:       header,
		HeaderLine:   st.headerLine,
		Frames:       kept,
		Omitted:      omitted,
		TotalFrames:  st.total,
		OriginalKind: st.kind,
	}, true
}

func stackSignature(blk StackBlock) string {
	var b strings.Builder
	b.WriteString(blk.Header)
	b.WriteByte('\n')
	for _, fr := range blk.Frames {
		b.WriteString(fr.Text)
		b.WriteByte('\n')
	}
	return b.String()
}

func (p *Pipeline) finishStack() {
	st := p.stack
	p.stack = nil
	if st == nil {
		return
	}
	blk, ok := st.build()
	if !ok {
		return
	}
	p.f.StackBlocks++
	p.f.StackOmitted += blk.Omitted
	if p.stackSeen == nil {
		p.stackSeen = make(map[string]int)
	}
	sig := stackSignature(blk)
	if idx, seen := p.stackSeen[sig]; seen {
		p.f.Stacks[idx].Count++
		return
	}
	blk.Count = 1
	p.stackSeen[sig] = len(p.f.Stacks)
	p.f.Stacks = append(p.f.Stacks, blk)
}
