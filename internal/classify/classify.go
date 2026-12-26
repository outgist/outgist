// Package classify detects what kind of output a command produced. The result
// selects which reducers are emphasised, but all reducers are line-feature
// based, so a misclassification never breaks correctness.
package classify

import (
	"regexp"
	"strings"
)

// Kinds, in detection priority order.
const (
	KindPytest = "pytest"
	KindJest   = "jest"
	KindGotest = "gotest"
	KindCargo  = "cargo"
	KindStack  = "stack"
	KindDiff   = "diff"
	KindJSON   = "json"
	KindLog    = "log"
	KindText   = "text"
)

var (
	rePytest = []*regexp.Regexp{
		regexp.MustCompile(`(?m)^=+.*\b(test session starts|short test summary info|FAILURES)\b.*=+\s*$`),
		regexp.MustCompile(`(?m)^_{3,}\s+\S.*\s+_{3,}\s*$`),
		regexp.MustCompile(`(?m)^(FAILED|PASSED|ERROR|XFAIL|XPASS)\s+\S+`),
		regexp.MustCompile(`(?m)^\S+\.py::\S+\s+(PASSED|FAILED|SKIPPED|ERROR|XFAIL|XPASS)\b`),
	}
	rePytestSummary = regexp.MustCompile(`(?m)^=+.*\b\d+ (passed|failed|errors?|skipped)\b.*=+\s*$`)

	reJest = []*regexp.Regexp{
		regexp.MustCompile(`(?m)^Tests:\s+\d`),
		regexp.MustCompile(`(?m)^Test Suites:\s+\d`),
		regexp.MustCompile(`(?m)^\s*[✓✕✗×]\s+\S.*(\(\d+\s*m?s\))?\s*$`),
		regexp.MustCompile(`(?m)^\s*●\s+\S`),
		regexp.MustCompile(`(?m)^(PASS|FAIL)\s+\S+\.(test|spec)\.[cm]?[jt]sx?\s*$`),
	}
	reJestStrong = regexp.MustCompile(`(?m)^(Tests:\s+\d|Test Suites:\s+\d)`)

	reGotest = []*regexp.Regexp{
		regexp.MustCompile(`(?m)^--- FAIL:`),
		regexp.MustCompile(`(?m)^--- (PASS|SKIP):`),
		regexp.MustCompile(`(?m)^=== RUN\s+\S`),
		regexp.MustCompile(`(?m)^(ok|FAIL)\s+\S+\s+[\d.]+s\s*$`),
	}
	reCargo = []*regexp.Regexp{
		regexp.MustCompile(`error\[E\d+\]`),
		regexp.MustCompile(`(?m)^test result:\s+(ok|FAILED)\.`),
		regexp.MustCompile(`(?m)^thread '[^']+' panicked at `),
	}
	reStack = []*regexp.Regexp{
		regexp.MustCompile(`Traceback \(most recent call last\)`),
		regexp.MustCompile(`(?m)^goroutine \d+ \[`),
		regexp.MustCompile(`(?m)^\s+at [\w.$/<>]+\(.*:\d+\)\s*$`),
		regexp.MustCompile(`(?m)^\s+at .+:\d+:\d+\)?\s*$`),
		regexp.MustCompile(`Exception in thread "`),
		regexp.MustCompile(`(?m)^Caused by:\s`),
		regexp.MustCompile(`(?m)^stack backtrace:\s*$`),
	}
	reLogLine = regexp.MustCompile(`^(\d{4}[-/]\d{2}[-/]\d{2}[ T]\d{2}:\d{2}(:\d{2})?|\[\d{4}-\d{2}-\d{2}|[A-Z][a-z]{2}\s+\d{1,2}\s+\d{2}:\d{2}:\d{2}|\d{2}:\d{2}:\d{2}[.,]\d{3}\b)`)
	reLevel   = regexp.MustCompile(`(?i)(\blevel=(debug|info|warn|warning|error|fatal)\b|\b(ERROR|WARN|WARNING|INFO|DEBUG|FATAL)\b)`)
)

// Detect returns the kind of output for a sample (typically head + tail).
func Detect(sample string) string {
	s := strings.TrimSpace(sample)
	if s == "" {
		return KindText
	}

	// 1. pytest
	for _, re := range rePytest {
		if re.MatchString(sample) {
			return KindPytest
		}
	}
	if rePytestSummary.MatchString(sample) {
		return KindPytest
	}

	// 2. jest
	if reJestStrong.MatchString(sample) {
		return KindJest
	}
	jestHits := 0
	for _, re := range reJest {
		if re.MatchString(sample) {
			jestHits++
		}
	}
	if jestHits >= 2 {
		return KindJest
	}

	// 3. go test
	for _, re := range reGotest {
		if re.MatchString(sample) {
			return KindGotest
		}
	}

	// 4. cargo
	for _, re := range reCargo {
		if re.MatchString(sample) {
			return KindCargo
		}
	}

	// 5. stack traces
	for _, re := range reStack {
		if re.MatchString(sample) {
			return KindStack
		}
	}

	// 6. diff
	if strings.HasPrefix(s, "diff --git ") || strings.HasPrefix(s, "--- a/") || strings.Contains(s, "\ndiff --git ") {
		return KindDiff
	}

	// 7. JSON
	if isJSONLike(s) {
		return KindJSON
	}

	// 8. log: timestamped lines or level tokens in a significant share of lines
	if looksLikeLog(sample) {
		return KindLog
	}
	return KindText
}

func isJSONLike(s string) bool {
	if strings.HasPrefix(s, "{") {
		return true
	}
	if !strings.HasPrefix(s, "[") {
		return false
	}
	rest := strings.TrimLeft(s[1:], " \t\r\n")
	if rest == "" {
		return true
	}
	switch rest[0] {
	case '{', '[', '"', ']':
		return true
	case 't', 'f', 'n':
		return strings.HasPrefix(rest, "true") || strings.HasPrefix(rest, "false") || strings.HasPrefix(rest, "null")
	}
	if rest[0] == '-' || (rest[0] >= '0' && rest[0] <= '9') {
		// Require a JSON array separator or closing bracket right after the
		// first number-ish token; rejects log prefixes like "[2026-12-26 ...]".
		i := 1
		for i < len(rest) && (rest[i] >= '0' && rest[i] <= '9' || rest[i] == '.' || rest[i] == '-' || rest[i] == '+' || rest[i] == 'e' || rest[i] == 'E') {
			i++
		}
		j := i
		for j < len(rest) && (rest[j] == ' ' || rest[j] == '\t') {
			j++
		}
		return j < len(rest) && (rest[j] == ',' || rest[j] == ']')
	}
	return false
}

func looksLikeLog(sample string) bool {
	lines := strings.Split(sample, "\n")
	total, meta := 0, 0
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		total++
		if reLogLine.MatchString(t) || reLevel.MatchString(t) {
			meta++
		}
	}
	if total == 0 {
		return false
	}
	if meta >= 2 && float64(meta)/float64(total) >= 0.30 {
		return true
	}
	return false
}
