// Package ingest receives child output lines in arrival order, writes them to
// a spool file (UTF-8, stderr lines tagged), keeps a bounded head/tail for
// fallback and tracks ingestion statistics. Memory use is O(1) with respect to
// output size (512KB of rings + small reader buffers).
package ingest

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/outgist/outgist/internal/encoding"
	"github.com/outgist/outgist/internal/runner"
	"github.com/outgist/outgist/internal/token"
)

const (
	// RingBytes is the size of the head and tail fallback buffers.
	RingBytes = 256 * 1024
	// MaxLineBytes caps a single stored line to protect memory against a
	// gigantic newline-free output. Excess is split into continuation lines.
	MaxLineBytes = 4 * 1024 * 1024

	stderrPrefix = "[stderr] "
)

// Sink writes merged, decoded output to a spool file.
type Sink struct {
	spoolPath string
	f         *os.File
	bw        *bufio.Writer
	writeErr  error

	RawBytes     int64 // original bytes received from the child (both pipes)
	RawLines     int64 // merged line count
	StoredBytes  int64 // bytes written to the spool after decode/tagging
	EstRawTokens int

	Binary bool

	Head []byte // first RingBytes of the spool
	tail []byte // ring holding the last RingBytes of the spool
}

// NewSink creates a spool file in the OS temp directory.
func NewSink() (*Sink, error) {
	f, err := os.CreateTemp("", "outgist-spool-*.log")
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(f.Name(), 0o600)
	return &Sink{
		spoolPath: f.Name(),
		f:         f,
		bw:        bufio.NewWriterSize(f, 64*1024),
	}, nil
}

// Add implements runner.Handler.
func (s *Sink) Add(stream runner.Stream, line []byte, rawLen int, hadNL bool) {
	if s == nil {
		return
	}
	s.RawBytes += int64(rawLen)
	s.RawLines++

	if !s.Binary && bytes.IndexByte(line, 0) >= 0 {
		s.Binary = true
	}
	if s.Binary {
		// Binary-safe pass-through: bytes are written untouched, including the
		// original line terminator, so the spool equals the child's bytes.
		if s.writeErr == nil {
			if _, err := s.bw.Write(line); err != nil {
				s.writeErr = err
			} else if hadNL {
				if err := s.bw.WriteByte('\n'); err != nil {
					s.writeErr = err
				}
			}
		}
		s.StoredBytes += int64(len(line))
		if hadNL {
			s.StoredBytes++
		}
		return
	}
	var data []byte
	if true {
		text := encoding.DecodeLine(line)
		prefix := ""
		if stream == runner.Stderr {
			prefix = stderrPrefix
		}
		// Guard against a giant newline-free stream.
		if len(prefix)+len(text) > MaxLineBytes {
			for len(text) > 0 {
				n := MaxLineBytes - len(prefix)
				if n > len(text) {
					n = len(text)
				}
				for n > 0 && !isRuneBoundary(text, n) {
					n--
				}
				if n == 0 {
					n = len(text)
				}
				s.writeLine([]byte(prefix+text[:n]), []byte(text[:n]))
				text = text[n:]
			}
			return
		}
		data = []byte(prefix + text)
	}
	s.writeLine(data, data)
}

func isRuneBoundary(s string, n int) bool {
	if n <= 0 || n >= len(s) {
		return true
	}
	return !(s[n]&0xC0 == 0x80)
}

// writeLine writes data to the spool and updates rings; ringData is the part
// appended to rings (without the stderr prefix for binary, identical otherwise).
func (s *Sink) writeLine(data, ringData []byte) {
	if s.writeErr == nil {
		if _, err := s.bw.Write(data); err != nil {
			s.writeErr = err
		} else if err := s.bw.WriteByte('\n'); err != nil {
			s.writeErr = err
		}
	}
	s.StoredBytes += int64(len(data)) + 1
	s.EstRawTokens += token.EstimateBytes(ringData)

	// Head: first RingBytes of the spool stream.
	if len(s.Head) < RingBytes {
		room := RingBytes - len(s.Head)
		add := ringData
		if len(add) > room {
			add = add[:room]
		}
		s.Head = append(s.Head, add...)
		if len(s.Head) < RingBytes {
			s.Head = append(s.Head, '\n')
		}
	}
	// Tail ring: keep the last RingBytes; compact lazily to amortise copies.
	s.tail = append(s.tail, ringData...)
	s.tail = append(s.tail, '\n')
	if len(s.tail) > RingBytes*2 {
		copy(s.tail[:RingBytes], s.tail[len(s.tail)-RingBytes:])
		s.tail = s.tail[:RingBytes]
	}
}

// Close flushes the spool and returns its path. The caller must call Cleanup.
func (s *Sink) Close() (string, error) {
	if s == nil {
		return "", fmt.Errorf("nil sink")
	}
	if s.writeErr == nil {
		s.writeErr = s.bw.Flush()
	}
	if s.f != nil {
		if err := s.f.Close(); err != nil && s.writeErr == nil {
			s.writeErr = err
		}
		s.f = nil
	}
	if len(s.tail) > RingBytes {
		s.tail = append([]byte(nil), s.tail[len(s.tail)-RingBytes:]...)
	}
	return s.spoolPath, s.writeErr
}

// Cleanup removes the spool file.
func (s *Sink) Cleanup() {
	if s == nil || s.spoolPath == "" {
		return
	}
	_ = os.Remove(s.spoolPath)
}

// SpoolPath returns the spool file path.
func (s *Sink) SpoolPath() string { return s.spoolPath }

// Err reports a spool write failure, if any.
func (s *Sink) Err() error { return s.writeErr }

// FallbackOutput returns the first+last ring bytes used when digest generation
// fails or exceeds its time limit. It never returns an error.
func (s *Sink) FallbackOutput() []byte {
	if s == nil {
		return nil
	}
	total := s.StoredBytes
	if total <= int64(len(s.Head)) {
		out := make([]byte, len(s.Head))
		copy(out, s.Head)
		return out
	}
	tail := s.tail
	if i := bytes.IndexByte(tail, '\n'); i >= 0 && i < len(tail)-1 {
		tail = tail[i+1:]
	}
	marker := fmt.Sprintf("\n... [outgist] digest unavailable; showing first and last output (%d bytes total) ...\n", total)
	out := make([]byte, 0, len(s.Head)+len(tail)+len(marker)+2)
	out = append(out, s.Head...)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	out = append(out, marker...)
	out = append(out, tail...)
	return out
}

// EachLine streams a spool file line by line (without trailing '\n'; any '\r'
// is left for the sanitiser). Lines may be arbitrarily long.
func EachLine(path string, fn func(line string) error) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	br := bufio.NewReaderSize(f, 256*1024)
	for {
		line, rerr := br.ReadString('\n')
		if len(line) > 0 {
			line = strings.TrimSuffix(line, "\n")
			if err := fn(line); err != nil {
				return err
			}
		}
		if rerr != nil {
			if rerr == io.EOF {
				return nil
			}
			return rerr
		}
	}
}

// SampleSpool returns the head (128KB) and tail (32KB) of a spool file for the
// classifier. Small files are returned whole.
func SampleSpool(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return ""
	}
	size := st.Size()
	if size <= 256*1024 {
		b, _ := io.ReadAll(io.LimitReader(f, 256*1024))
		return string(b)
	}
	head := make([]byte, 128*1024)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	tail := make([]byte, 32*1024)
	if _, err := f.Seek(size-32*1024, io.SeekStart); err == nil {
		m, _ := io.ReadFull(f, tail)
		tail = tail[:m]
	}
	return string(head) + "\n" + string(tail)
}

// ReadSpool returns the whole spool file as bytes.
func ReadSpool(path string) ([]byte, error) {
	return os.ReadFile(path)
}
