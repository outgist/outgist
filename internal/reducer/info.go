package reducer

import (
	"regexp"
	"strings"
)

// infoLineRe decides which lines are worth indexing in FTS5. Only "information
// lines" are indexed: errors/warnings, file:line references, test names,
// exception classes, URLs, diff headers and similar landmarks. Non-matching
// lines remain searchable through the full streaming scan fallback.
var infoLineRe = regexp.MustCompile(
	`(?i)(\b(error|errors|exception|failed|failure|fatal|panic|critical|denied|refused|timeout|timed out|killed|oomkilled|crashloopbackoff|unhealthy|backoff|warn|warning|traceback)\b|` +
		`[A-Za-z]:\\|\S+\.(go|py|js|jsx|ts|tsx|java|kt|rs|rb|c|cc|cpp|h|hpp|cs|php|vue|sql|rb|sh|yaml|yml|json|toml):\d+|` +
		`(^|\s)(FAILED|PASSED|FAIL|PASS|ok|ERROR|ERRORS)\b|` +
		`^\s*[✕✓×✗●]|^--- (FAIL|PASS|SKIP)|^=== RUN|^diff --git|^@@ |^\+{3} |^-{3} |^E\s{2,}\S|AssertionError|` +
		`http://|https://|^goroutine \d+|^thread '.+' panicked)`,
)

// infoHints cheaply pre-filter lines before running infoLineRe. A regex with
// this many alternatives costs microseconds per call, which matters when a run
// has close to a million lines. All hints are lowercase and matched against
// strings.ToLower(line). Missing a hint would only mean a line is not indexed
// (recall still falls back to the full scan), so the list errs on generous.
var infoHints = []string{
	"error", "exception", "fail", "fatal", "panic", "critical", "denied", "refused",
	"timeout", "timed out", "killed", "oom", "crashloop", "unhealthy", "backoff", "warn",
	"traceback", "pass", "diff --git", "@@", "+++ ", "--- ", "=== run",
	"http://", "https://", "goroutine", "panicked", "thread '", "assertionerror",
	"✕", "✓", "●", "×", "✗",
	"错误", "异常", "失败", "超时", "警告", "出错",
	`:\\`, ".go:", ".py:", ".js:", ".jsx:", ".ts:", ".tsx:", ".java:", ".kt:", ".rs:",
	".rb:", ".c:", ".h:", ".cc:", ".cpp:", ".cs:", ".php:", ".vue:", ".sql:", ".sh:",
	".yaml:", ".yml:", ".json:", ".toml:",
}

func containsAny(s string, subs []string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// IsInfoLine reports whether a cleaned line should be inserted into the FTS
// index. The predicate is deliberately generous: false positives only add
// index size, while false negatives would hide lines from the fast recall path.
func IsInfoLine(clean string) bool {
	if clean == "" {
		return false
	}
	return isInfoLineLow(clean, strings.ToLower(clean))
}

func isInfoLineLow(clean, low string) bool {
	if clean == "" {
		return false
	}
	trimmed := strings.TrimSpace(clean)
	if strings.HasPrefix(trimmed, "//") || strings.HasPrefix(trimmed, "/*") {
		return false
	}
	if !strings.HasPrefix(low, "ok ") && !strings.HasPrefix(low, "ok\t") && !containsAny(low, infoHints) {
		return false
	}
	return infoLineRe.MatchString(clean)
}
