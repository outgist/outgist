// Package runner supervises child processes: stream capture on two pipes,
// arrival-order merging of stdout/stderr, signal forwarding, timeouts and
// faithful exit-code propagation.
package runner

import (
	"bufio"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"sync"
	"sync/atomic"
	"time"
)

// Stream identifies which pipe a line came from.
type Stream uint8

const (
	Stdout Stream = iota
	Stderr
)

// Handler receives each output line in arrival order. line excludes the
// trailing '\n'; rawLen includes everything read from the pipe for this line;
// hadNL reports whether the line was newline-terminated.
type Handler func(stream Stream, line []byte, rawLen int, hadNL bool)

// Spec describes a child process to run.
type Spec struct {
	Args    []string
	Dir     string
	Env     []string
	Stdin   io.Reader
	Timeout time.Duration
	Handler Handler // capture mode: called for each line in order

	// Inherit connects stdio directly to the child (used by --raw and MCP raw
	// style pass-through). Handler is ignored in this mode.
	Inherit  bool
	Stdout   io.Writer
	Stderr   io.Writer
	RawStdin io.Reader
}

// Result is the outcome of a supervised run.
type Result struct {
	ExitCode int // negative -signal when terminated by a signal; 124 on timeout
	Signaled bool
	Signal   int
	TimedOut bool
	StartErr error
	Duration time.Duration
}

type lineMsg struct {
	stream Stream
	line   []byte
	rawLen int
	hadNL  bool
}

// Run executes the child according to spec. It never panics on child failure;
// startup errors are reported via Result.StartErr with ExitCode 127.
func Run(ctx context.Context, spec Spec) Result {
	if len(spec.Args) == 0 {
		return Result{ExitCode: 127, StartErr: errors.New("empty command")}
	}
	cmd := exec.Command(spec.Args[0], spec.Args[1:]...)
	cmd.Dir = spec.Dir
	if len(spec.Env) > 0 {
		cmd.Env = spec.Env
	}
	configureProc(cmd)

	start := time.Now()
	if spec.Inherit {
		if spec.RawStdin != nil {
			cmd.Stdin = spec.RawStdin
		}
		cmd.Stdout = spec.Stdout
		cmd.Stderr = spec.Stderr
		if err := cmd.Start(); err != nil {
			return Result{ExitCode: 127, StartErr: err}
		}
		return waitInherit(ctx, cmd, spec, start)
	}
	return runCapture(ctx, cmd, spec, start)
}

func runCapture(ctx context.Context, cmd *exec.Cmd, spec Spec, start time.Time) Result {
	cmd.Stdin = spec.Stdin

	outR, outW, err := os.Pipe()
	if err != nil {
		return Result{ExitCode: 127, StartErr: err}
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		return Result{ExitCode: 127, StartErr: err}
	}
	cmd.Stdout = outW
	cmd.Stderr = errW

	if err := cmd.Start(); err != nil {
		outR.Close()
		outW.Close()
		errR.Close()
		errW.Close()
		return Result{ExitCode: 127, StartErr: err}
	}
	// The child owns the write ends now; close the parent's copies so EOF is
	// delivered when the child (and its descendants) exit.
	outW.Close()
	errW.Close()

	msgs := make(chan lineMsg, 512)
	var wg sync.WaitGroup
	wg.Add(2)
	go pump(outR, Stdout, msgs, &wg)
	go pump(errR, Stderr, msgs, &wg)
	go func() {
		wg.Wait()
		close(msgs)
	}()

	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, forwardSignals()...)
	defer signal.Stop(sigCh)

	var timedOut atomic.Bool
	var timer *time.Timer
	var timerC <-chan time.Time
	if spec.Timeout > 0 {
		timer = time.NewTimer(spec.Timeout)
		timerC = timer.C
		defer timer.Stop()
	}
	var grace *time.Timer
	var graceC <-chan time.Time
	startGrace := func() {
		if grace != nil {
			grace.Stop()
		}
		grace = time.NewTimer(500 * time.Millisecond)
		graceC = grace.C
	}
	defer func() {
		if grace != nil {
			grace.Stop()
		}
	}()

	var waitErr error
	waitDone := false
	sigCount := 0
	for {
		select {
		case m, ok := <-msgs:
			if !ok {
				msgs = nil
				continue
			}
			if spec.Handler != nil {
				spec.Handler(m.stream, m.line, m.rawLen, m.hadNL)
			}
		case <-timerC:
			timedOut.Store(true)
			timerC = nil
			killTree(cmd)
		case sig := <-sigCh:
			sigCount++
			if sigCount == 1 {
				forwardSignal(cmd, sig)
			} else {
				killTree(cmd)
			}
		case <-ctx.Done():
			killTree(cmd)
		case werr := <-waitCh:
			waitErr = werr
			waitDone = true
			waitCh = nil
			timerC = nil
			startGrace()
		case <-graceC:
			// Child exited but a descendant kept the pipe open; stop reading.
			graceC = nil
			outR.Close()
			errR.Close()
		}
		if waitDone && msgs == nil {
			break
		}
	}

	res := Result{Duration: time.Since(start)}
	if timedOut.Load() {
		res.TimedOut = true
		res.ExitCode = 124
		return res
	}
	res.ExitCode, res.Signaled, res.Signal = decodeWait(waitErr)
	if res.Signaled {
		res.ExitCode = -res.Signal
	}
	return res
}

func waitInherit(ctx context.Context, cmd *exec.Cmd, spec Spec, start time.Time) Result {
	waitCh := make(chan error, 1)
	go func() { waitCh <- cmd.Wait() }()

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, forwardSignals()...)
	defer signal.Stop(sigCh)

	var timer *time.Timer
	var timerC <-chan time.Time
	if spec.Timeout > 0 {
		timer = time.NewTimer(spec.Timeout)
		timerC = timer.C
		defer timer.Stop()
	}
	var timedOut atomic.Bool
	sigCount := 0
	for {
		select {
		case werr := <-waitCh:
			res := Result{Duration: time.Since(start)}
			if timedOut.Load() {
				res.TimedOut = true
				res.ExitCode = 124
				return res
			}
			res.ExitCode, res.Signaled, res.Signal = decodeWait(werr)
			if res.Signaled {
				res.ExitCode = -res.Signal
			}
			return res
		case <-timerC:
			timedOut.Store(true)
			timerC = nil
			killTree(cmd)
		case sig := <-sigCh:
			sigCount++
			if sigCount == 1 {
				forwardSignal(cmd, sig)
			} else {
				killTree(cmd)
			}
		case <-ctx.Done():
			killTree(cmd)
		}
	}
}

func pump(r *os.File, stream Stream, msgs chan<- lineMsg, wg *sync.WaitGroup) {
	defer wg.Done()
	defer r.Close()
	br := bufio.NewReaderSize(r, 64*1024)
	for {
		data, err := br.ReadBytes('\n')
		if len(data) > 0 {
			hadNL := data[len(data)-1] == '\n'
			line := data
			if hadNL {
				line = data[:len(data)-1]
			}
			msgs <- lineMsg{stream: stream, line: line, rawLen: len(data), hadNL: hadNL}
		}
		if err != nil {
			return
		}
	}
}
