package reducer

import "github.com/outgist/outgist/internal/encoding"

// R1 — normalisation. Strip ANSI control sequences, resolve carriage-return
// overwrite animations to their final state, unify line endings, drop control
// characters and cap very long lines. The boolean result reports truncation.
//
// NormalizeLine is idempotent: NormalizeLine(NormalizeLine(x)) == NormalizeLine(x)
// for all inputs (the truncation marker is stable and below the cap).
func NormalizeLine(raw string) (string, bool) {
	return encoding.Normalize(raw)
}
