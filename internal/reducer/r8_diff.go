package reducer

import (
	"strconv"
	"strings"
)

// R8 — diff summary. Collects the list of changed files with per-file +n/-m,
// and keeps hunk headers ("@@ ... @@ func context") for the files with the most
// changes (the renderer picks the top 3).

// DiffFile is one file in a diff.
type DiffFile struct {
	Path    string
	Added   int
	Removed int
	Hunks   []string
	Binary  bool
	NewFile bool
	Deleted bool
}

// DiffSection is the structured result of R8.
type DiffSection struct {
	Files        []DiffFile
	TotalFiles   int
	TotalAdded   int
	TotalRemoved int
	MoreFiles    int
}

const (
	maxDiffFiles   = 500
	maxHunksStored = 6
	maxHunkRunes   = 160
)

type diffState struct {
	active       bool
	expectPlus   bool
	pendingOld   string
	inHunks      bool
	files        []*DiffFile
	cur          *DiffFile
	totalFiles   int
	totalAdded   int
	totalRemoved int
}

func (x *diffState) startFile(path string) {
	x.active = true
	x.inHunks = false
	x.totalFiles++
	fd := &DiffFile{Path: path}
	if len(x.files) < maxDiffFiles {
		x.files = append(x.files, fd)
		x.cur = fd
	} else {
		x.cur = nil
	}
}

func unquoteGitPath(s string) string {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '"' && s[len(s)-1] == '"' {
		if u, err := strconv.Unquote(s); err == nil {
			return u
		}
		return s[1 : len(s)-1]
	}
	return s
}

// parseDiffGitPath extracts the new path from "a/old b/new" (quoted or not).
func parseDiffGitPath(rest string) string {
	rest = strings.TrimSpace(rest)
	if strings.HasPrefix(rest, `"`) {
		if i := strings.Index(rest, `" "`); i > 0 {
			b := strings.TrimSpace(rest[i+3:])
			b = unquoteGitPath(b)
			return strings.TrimPrefix(b, "b/")
		}
	}
	if i := strings.LastIndex(rest, " b/"); i >= 0 {
		return rest[i+3:]
	}
	if i := strings.Index(rest, " b/"); i >= 0 {
		return rest[i+3:]
	}
	f := strings.Fields(rest)
	if len(f) >= 2 {
		return strings.TrimPrefix(f[len(f)-1], "b/")
	}
	return strings.TrimPrefix(rest, "a/")
}

func parsePlusPath(line string) string {
	p := strings.TrimPrefix(line, "+++ ")
	p = unquoteGitPath(p)
	p = strings.TrimPrefix(p, "b/")
	return p
}

// diffFeed consumes diff-related lines. It returns true when the line was
// handled as part of a unified diff. It activates on "diff --git" and on plain
// unified diffs that start with "--- a/" or "--- /dev/null".
func (p *Pipeline) diffFeed(line string, no int) bool {
	x := &p.x

	if strings.HasPrefix(line, "diff --git ") {
		rest := strings.TrimPrefix(line, "diff --git ")
		x.startFile(parseDiffGitPath(rest))
		return true
	}
	if x.expectPlus {
		x.expectPlus = false
		if strings.HasPrefix(line, "+++ ") {
			if x.cur != nil && (x.cur.Path == "" || x.cur.Path == "/dev/null") {
				x.cur.Path = parsePlusPath(line)
			}
			x.active = true
			return true
		}
		// Previous "--- a/..." was not a diff header after all.
		return false
	}
	if !x.active {
		if strings.HasPrefix(line, "--- a/") || line == "--- /dev/null" {
			x.pendingOld = line
			x.expectPlus = true
			return true
		}
		return false
	}

	switch {
	case strings.HasPrefix(line, "+++ ") || strings.HasPrefix(line, "--- "):
		return true
	case strings.HasPrefix(line, "@@"):
		x.inHunks = true
		if x.cur != nil && len(x.cur.Hunks) < maxHunksStored {
			x.cur.Hunks = append(x.cur.Hunks, truncateRunes(line, maxHunkRunes))
		}
		return true
	case strings.HasPrefix(line, "+"):
		if x.cur != nil {
			x.cur.Added++
			x.totalAdded++
		}
		return true
	case strings.HasPrefix(line, "-"):
		if x.cur != nil {
			x.cur.Removed++
			x.totalRemoved++
		}
		return true
	case strings.HasPrefix(line, "Binary files ") && strings.HasSuffix(strings.TrimSpace(line), "differ"):
		if x.cur != nil {
			x.cur.Binary = true
		}
		return true
	case strings.HasPrefix(line, "new file mode"):
		if x.cur != nil {
			x.cur.NewFile = true
		}
		return true
	case strings.HasPrefix(line, "deleted file mode"):
		if x.cur != nil {
			x.cur.Deleted = true
		}
		return true
	case strings.HasPrefix(line, "index "), strings.HasPrefix(line, "old mode "), strings.HasPrefix(line, "new mode "),
		strings.HasPrefix(line, "similarity index "), strings.HasPrefix(line, "rename from "), strings.HasPrefix(line, "rename to "),
		strings.HasPrefix(line, "copy from "), strings.HasPrefix(line, "copy to "), strings.HasPrefix(line, `\ No newline`):
		return true
	case line == "":
		x.active = false
		x.inHunks = false
		return false
	case strings.HasPrefix(line, " "):
		if x.inHunks {
			return true
		}
		x.active = false
		return false
	default:
		x.active = false
		x.inHunks = false
		return false
	}
}

func (p *Pipeline) finishDiff() {
	x := &p.x
	if x.totalFiles == 0 || len(x.files) == 0 {
		return
	}
	files := make([]DiffFile, 0, len(x.files))
	for _, f := range x.files {
		files = append(files, *f)
	}
	p.f.Diffs = &DiffSection{
		Files:        files,
		TotalFiles:   x.totalFiles,
		TotalAdded:   x.totalAdded,
		TotalRemoved: x.totalRemoved,
		MoreFiles:    x.totalFiles - len(files),
	}
}
