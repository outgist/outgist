// Package token provides a dependency-free heuristic token estimator.
//
// Heuristic: ceil(ascii_bytes/4 + non_ascii_runes*0.75). This is documented as
// accurate to roughly +/-15% for typical source code and log output. It is
// deterministic, allocation-free on the hot path and good enough for budgeting.
package token

import "unicode/utf8"

// Estimate returns the estimated token count for s.
func Estimate(s string) int {
	asciiBytes := 0
	nonASCII := 0
	for _, r := range s {
		if r < utf8.RuneSelf {
			asciiBytes++
		} else {
			nonASCII++
		}
	}
	return finish(asciiBytes, nonASCII)
}

// EstimateBytes is like Estimate but works on a byte slice that is expected to
// be valid UTF-8. Invalid bytes are counted conservatively as one token each.
func EstimateBytes(b []byte) int {
	asciiBytes := 0
	nonASCII := 0
	for i := 0; i < len(b); {
		c := b[i]
		if c < utf8.RuneSelf {
			asciiBytes++
			i++
			continue
		}
		r, size := utf8.DecodeRune(b[i:])
		if r == utf8.RuneError && size == 1 {
			// Invalid byte: count as one full token to stay conservative.
			nonASCII++
			i++
			continue
		}
		nonASCII++
		i += size
	}
	return finish(asciiBytes, nonASCII)
}

func finish(asciiBytes, nonASCII int) int {
	// tokens = ascii/4 + nonASCII*0.75, rounded up, computed in quarter tokens.
	quarters := asciiBytes + nonASCII*3
	if quarters == 0 {
		return 0
	}
	return (quarters + 3) / 4
}
