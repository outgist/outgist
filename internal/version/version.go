// Package version holds build-time version metadata for outgist.
package version

import "fmt"

// These values are overridden at build time via -ldflags.
var (
	Version = "0.1.0"
	Commit  = "none"
	Date    = "unknown"
)

// String returns a human readable version string.
func String() string {
	if Commit == "none" || Commit == "" {
		return Version
	}
	short := Commit
	if len(short) > 7 {
		short = short[:7]
	}
	return fmt.Sprintf("%s (%s, %s)", Version, short, Date)
}
