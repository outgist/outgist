// Command outgist is the single binary entry point.
package main

import (
	"os"
	"runtime/pprof"

	"github.com/outgist/outgist/internal/cli"
)

func main() {
	// Optional CPU profile for development: OUTGIST_CPUPROFILE=/path/to/cpu.pprof
	var stop func()
	if p := os.Getenv("OUTGIST_CPUPROFILE"); p != "" {
		if f, err := os.Create(p); err == nil {
			if err := pprof.StartCPUProfile(f); err == nil {
				stop = func() {
					pprof.StopCPUProfile()
					_ = f.Close()
				}
			} else {
				_ = f.Close()
			}
		}
	}
	code := cli.Execute()
	if stop != nil {
		stop()
	}
	os.Exit(code)
}
