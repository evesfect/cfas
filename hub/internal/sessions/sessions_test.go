package sessions

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/term"
)

// TestMain lets the test binary act as the terminal's process when HUB_TEST_HELPER is set.
func TestMain(m *testing.M) {
	switch mode := os.Getenv("HUB_TEST_HELPER"); {
	case mode == "":
		os.Exit(m.Run())
	case mode == "lines":
		// Answers each input line with the line, its environment and its terminal size.
		in := bufio.NewScanner(os.Stdin)
		fmt.Println("ready")
		for in.Scan() {
			cols, rows, _ := term.GetSize(int(os.Stdout.Fd()))
			fmt.Printf("got:%s env:%s size:%dx%d\n", strings.TrimSpace(in.Text()), os.Getenv("HUB_TEST_VALUE"), cols, rows)
		}
	case strings.HasPrefix(mode, "exit:"):
		code, _ := strconv.Atoi(strings.TrimPrefix(mode, "exit:"))
		os.Exit(code)
	case strings.HasPrefix(mode, "spawn:"):
		// Starts a grandchild that holds a connection to the test, then waits.
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), "HUB_TEST_HELPER=hold:"+strings.TrimPrefix(mode, "spawn:"))
		if err := child.Start(); err != nil {
			fmt.Println("spawn failed:", err)
			os.Exit(1)
		}
		child.Wait()
	case strings.HasPrefix(mode, "hold:"):
		conn, err := net.Dial("tcp", strings.TrimPrefix(mode, "hold:"))
		if err != nil {
			os.Exit(1)
		}
		io.Copy(io.Discard, conn)
	}
	os.Exit(0)
}

// guard bounds a wait that should end at once, so a regression fails instead of hanging.
const guard = 10 * time.Second

func start(t *testing.T, helper string, scrollback int) *Session {
	t.Helper()
	s, err := Start(Spec{
		Command: []string{os.Args[0]},
		Dir:     t.TempDir(),
		Env:     []string{"HUB_TEST_HELPER=" + helper, "HUB_TEST_VALUE=from-spec"},
		Cols:    80,
		Rows:    24,
	}, scrollback)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		s.Kill()
		<-s.Done()
	})
	return s
}

// collector gathers a listener's output and reports when it contains a text.
type collector struct {
	chunks chan chunk
	all    bytes.Buffer
	next   int64
}

type chunk struct {
	offset int64
	data   []byte
}

func attach(s *Session, since int64) (*collector, func()) {
	c := &collector{chunks: make(chan chunk, 4096)}
	detach := s.Attach(since, func(offset int64, data []byte) { c.chunks <- chunk{offset, data} })
	return c, detach
}

// waitFor reads chunks until the output holds text, checking that offsets are contiguous.
func (c *collector) waitFor(t *testing.T, text string) {
	t.Helper()
	timeout := time.After(guard)
	for !strings.Contains(c.all.String(), text) {
		select {
		case ch := <-c.chunks:
			if c.all.Len() > 0 && ch.offset != c.next {
				t.Fatalf("chunk at offset %d, want %d", ch.offset, c.next)
			}
			c.all.Write(ch.data)
			c.next = ch.offset + int64(len(ch.data))
		case <-timeout:
			t.Fatalf("output never contained %q; got %q", text, c.all.String())
		}
	}
}

func TestInputReachesProcessAndOutputReachesEveryListener(t *testing.T) {
	t.Parallel()
	s := start(t, "lines", 1<<20)
	a, _ := attach(s, 0)
	b, _ := attach(s, 0)
	a.waitFor(t, "ready")
	if err := s.Write([]byte("hello\r")); err != nil {
		t.Fatal(err)
	}
	a.waitFor(t, "got:hello env:from-spec")
	b.waitFor(t, "got:hello env:from-spec")
}

func TestLateListenerGetsKeptOutputThenLiveWithoutRepeats(t *testing.T) {
	t.Parallel()
	s := start(t, "lines", 1<<20)
	early, _ := attach(s, 0)
	early.waitFor(t, "ready")
	s.Write([]byte("one\r"))
	early.waitFor(t, "got:one")

	late, _ := attach(s, 0)
	late.waitFor(t, "got:one") // replayed
	resumed, _ := attach(s, early.next)
	s.Write([]byte("two\r"))
	late.waitFor(t, "got:two") // live, and waitFor checks offsets never repeat or skip
	resumed.waitFor(t, "got:two")
	if strings.Contains(resumed.all.String(), "got:one") {
		t.Errorf("attaching since %d repeated earlier output: %q", early.next, resumed.all.String())
	}
}

func TestDetachedListenerGetsNothing(t *testing.T) {
	t.Parallel()
	s := start(t, "lines", 1<<20)
	gone, detach := attach(s, 0)
	stays, _ := attach(s, 0)
	stays.waitFor(t, "ready")
	detach()
	n := len(gone.chunks)
	s.Write([]byte("after\r"))
	stays.waitFor(t, "got:after")
	if len(gone.chunks) != n {
		t.Error("a detached listener still received output")
	}
}

func TestResizeChangesTheProcessTerminalSize(t *testing.T) {
	t.Parallel()
	s := start(t, "lines", 1<<20)
	c, _ := attach(s, 0)
	c.waitFor(t, "ready")
	s.Write([]byte("a\r"))
	c.waitFor(t, "size:80x24")
	if err := s.Resize(120, 40); err != nil {
		t.Fatal(err)
	}
	s.Write([]byte("b\r"))
	c.waitFor(t, "size:120x40")
}

func TestEnd(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		rule       string
		helper     string
		kill       bool
		wantKilled bool
		wantCode   int
	}{
		{"a clean exit reports code 0", "exit:0", false, false, 0},
		{"a failing exit reports its code", "exit:3", false, false, 3},
		{"a kill is reported as killed", "lines", true, true, 0},
	} {
		s := start(t, tc.helper, 1<<20)
		if tc.kill {
			s.Kill()
		}
		select {
		case <-s.Done():
		case <-time.After(guard):
			t.Fatalf("%s: session never ended", tc.rule)
		}
		killed, code := s.Result()
		if killed != tc.wantKilled || (!killed && code != tc.wantCode) {
			t.Errorf("%s: killed=%v code=%d", tc.rule, killed, code)
		}
	}
}

func TestKillEndsEverythingTheSessionStarted(t *testing.T) {
	t.Parallel()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	s := start(t, "spawn:"+l.Addr().String(), 1<<20)
	l.(*net.TCPListener).SetDeadline(time.Now().Add(guard))
	conn, err := l.Accept()
	if err != nil {
		t.Fatal("the grandchild never connected:", err)
	}
	defer conn.Close()

	s.Kill()
	conn.SetReadDeadline(time.Now().Add(guard))
	if _, err := conn.Read(make([]byte, 1)); err == nil || isTimeout(err) {
		t.Fatalf("the grandchild survived the kill: %v", err)
	}
}

func isTimeout(err error) bool {
	ne, ok := err.(net.Error)
	return ok && ne.Timeout()
}

func TestScrollbackKeepsTheNewestBytes(t *testing.T) {
	t.Parallel()
	var b buffer
	b.limit = 10
	b.write([]byte("abcdef"))
	b.write([]byte("ghijkl"))
	for _, tc := range []struct {
		rule       string
		since      int64
		wantOffset int64
		want       string
	}{
		{"older than kept starts at the oldest kept byte", 0, 2, "cdefghijkl"},
		{"within the kept output starts there", 8, 8, "ijkl"},
		{"at the end gives nothing", 12, 12, ""},
		{"past the end gives nothing", 20, 12, ""},
	} {
		offset, data := b.since(tc.since)
		if offset != tc.wantOffset || string(data) != tc.want {
			t.Errorf("%s: got %d %q", tc.rule, offset, data)
		}
	}
}

func TestBareCommandIsFoundOnPath(t *testing.T) {
	t.Parallel()
	// go is on PATH wherever these tests run; the working directory has no go binary.
	s, err := Start(Spec{Command: []string{"go", "version"}, Dir: t.TempDir(), Cols: 80, Rows: 24}, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	c, _ := attach(s, 0)
	c.waitFor(t, "go version")
	<-s.Done()
}
