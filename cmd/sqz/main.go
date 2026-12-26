// Command sqz is the single binary entry point.
package main

import (
	"os"
	"runtime/pprof"

	"github.com/sqz-dev/sqz/internal/cli"
)

func main() {
	// Optional CPU profile for development: SQZ_CPUPROFILE=/path/to/cpu.pprof
	var stop func()
	if p := os.Getenv("SQZ_CPUPROFILE"); p != "" {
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
