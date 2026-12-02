// Package sessions runs processes in pseudo-terminals and fans their output out to
// listeners, keeping the newest output to replay to a listener that attaches later.
package sessions

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"

	pty "github.com/aymanbagabas/go-pty"
)

// Spec describes a process to start.
type Spec struct {
	Command    []string
	Dir        string
	Env        []string // added to the hub's environment, replacing variables of the same name
	Cols, Rows int
}

// Session is a running or ended process in a pseudo-terminal.
type Session struct {
	pty      pty.Pty
	cmd      *pty.Cmd
	closePty func() error // closing a ConPTY twice corrupts the heap

	mu        sync.Mutex
	out       buffer
	listeners map[int]func(offset int64, data []byte)
	nextID    int
	killed    bool
	exitCode  int

	done chan struct{}
}

// Start starts spec's command, keeping up to scrollback bytes of its newest output.
func Start(spec Spec, scrollback int) (*Session, error) {
	p, err := pty.New()
	if err != nil {
		return nil, err
	}
	if err := p.Resize(spec.Cols, spec.Rows); err != nil {
		p.Close()
		return nil, err
	}
	// go-pty resolves a bare name against Dir on Windows, so find it on PATH first.
	path, err := exec.LookPath(spec.Command[0])
	if err != nil {
		p.Close()
		return nil, err
	}
	cmd := p.Command(path, spec.Command[1:]...)
	cmd.Dir = spec.Dir
	cmd.Env = environ(os.Environ(), append([]string{"TERM=xterm-256color"}, spec.Env...))
	if err := cmd.Start(); err != nil {
		p.Close()
		return nil, err
	}
	s := &Session{pty: p, cmd: cmd, closePty: sync.OnceValue(p.Close), out: buffer{limit: scrollback}, listeners: map[int]func(int64, []byte){}, done: make(chan struct{})}
	read := make(chan struct{})
	go func() {
		defer close(read)
		s.read()
	}()
	go func() {
		cmd.Wait()
		// On Windows the output pipe stays open after the process exits until the pseudo-terminal closes.
		s.closePty()
		<-read
		s.mu.Lock()
		s.exitCode = cmd.ProcessState.ExitCode()
		s.mu.Unlock()
		close(s.done)
	}()
	return s, nil
}

func (s *Session) read() {
	buf := make([]byte, 32<<10)
	for {
		n, err := s.pty.Read(buf)
		if n > 0 {
			data := append([]byte(nil), buf[:n]...)
			s.mu.Lock()
			offset := s.out.write(data)
			for _, fn := range s.listeners {
				fn(offset, data)
			}
			s.mu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

// Attach calls fn with the kept output from offset since (or from the oldest kept
// byte if since is older), then with all new output, until detach is called.
// fn runs while the session is locked and must not call the session.
func (s *Session) Attach(since int64, fn func(offset int64, data []byte)) (detach func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if offset, data := s.out.since(since); len(data) > 0 {
		fn(offset, data)
	}
	id := s.nextID
	s.nextID++
	s.listeners[id] = fn
	return func() {
		s.mu.Lock()
		delete(s.listeners, id)
		s.mu.Unlock()
	}
}

// Write sends input to the terminal.
func (s *Session) Write(p []byte) error {
	_, err := s.pty.Write(p)
	return err
}

// Resize sets the terminal size.
func (s *Session) Resize(cols, rows int) error { return s.pty.Resize(cols, rows) }

// Kill ends the process and every process attached to its terminal.
func (s *Session) Kill() {
	s.mu.Lock()
	s.killed = true
	s.mu.Unlock()
	// Closing the pseudo-terminal ends the processes attached to it (ConPTY closes
	// their console; on Unix they get SIGHUP), not only the one we started.
	s.closePty()
	if s.cmd.Process != nil {
		s.cmd.Process.Kill()
	}
}

// Done is closed once the process has ended and its output has been read.
func (s *Session) Done() <-chan struct{} { return s.done }

// Result reports, once Done is closed, whether Kill ended the session and the process's exit code.
func (s *Session) Result() (killed bool, exitCode int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.killed, s.exitCode
}

// buffer keeps the newest limit bytes of a stream and the stream's total length.
type buffer struct {
	limit   int
	data    []byte
	written int64
}

// write appends p and returns the offset of its first byte in the stream.
func (b *buffer) write(p []byte) int64 {
	offset := b.written
	b.written += int64(len(p))
	b.data = append(b.data, p...)
	if over := len(b.data) - b.limit; over > 0 {
		b.data = append(b.data[:0], b.data[over:]...)
	}
	return offset
}

// since returns the kept bytes from offset on, starting at the oldest kept byte if offset is older.
func (b *buffer) since(offset int64) (int64, []byte) {
	oldest := b.written - int64(len(b.data))
	offset = max(offset, oldest)
	if offset >= b.written {
		return b.written, nil
	}
	return offset, append([]byte(nil), b.data[offset-oldest:]...)
}

// environ returns base with the variables in add, which replace any of the same name.
func environ(base, add []string) []string {
	key := func(kv string) string {
		k, _, _ := strings.Cut(kv, "=")
		if runtime.GOOS == "windows" {
			return strings.ToUpper(k)
		}
		return k
	}
	replaced := map[string]bool{}
	for _, kv := range add {
		replaced[key(kv)] = true
	}
	var env []string
	for _, kv := range base {
		if !replaced[key(kv)] {
			env = append(env, kv)
		}
	}
	return append(env, add...)
}
