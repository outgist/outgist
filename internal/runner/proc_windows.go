//go:build windows

package runner

import (
	"errors"
	"os"
	"os/exec"
)

// configureProc is a no-op on Windows; process-tree termination uses
// Process.Kill (v0.1 does not use Job Objects).
func configureProc(cmd *exec.Cmd) {}

func forwardSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}

func killTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}

func forwardSignal(cmd *exec.Cmd, sig os.Signal) {
	if cmd.Process == nil {
		return
	}
	// Windows has no SIGTERM equivalent for console children; terminate.
	_ = cmd.Process.Kill()
}

func decodeWait(err error) (code int, signaled bool, sig int) {
	if err == nil {
		return 0, false, 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode(), false, 0
	}
	return 1, false, 0
}
