//go:build !windows

package runner

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
)

// configureProc puts the child in its own process group so signals and kills
// can be delivered to the whole tree.
func configureProc(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func forwardSignals() []os.Signal {
	return []os.Signal{os.Interrupt, syscall.SIGTERM}
}

// killTree kills the child's process group.
func killTree(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	if pid := cmd.Process.Pid; pid > 0 {
		if err := syscall.Kill(-pid, syscall.SIGKILL); err == nil {
			return nil
		}
	}
	return cmd.Process.Kill()
}

// forwardSignal forwards sig to the child's process group.
func forwardSignal(cmd *exec.Cmd, sig os.Signal) {
	if cmd.Process == nil {
		return
	}
	s, ok := sig.(syscall.Signal)
	if !ok {
		s = syscall.SIGTERM
	}
	if pid := cmd.Process.Pid; pid > 0 {
		if err := syscall.Kill(-pid, s); err == nil {
			return
		}
	}
	_ = cmd.Process.Signal(s)
}

func decodeWait(err error) (code int, signaled bool, sig int) {
	if err == nil {
		return 0, false, 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		if ws, ok := ee.Sys().(syscall.WaitStatus); ok {
			if ws.Signaled() {
				return -int(ws.Signal()), true, int(ws.Signal())
			}
			return ws.ExitStatus(), false, 0
		}
		return ee.ExitCode(), false, 0
	}
	return 1, false, 0
}
