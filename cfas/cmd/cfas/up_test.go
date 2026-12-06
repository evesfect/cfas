package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestHelperProcess is the process the supervisor tests run. After "--",
// "exit" exits at once, "block" runs until it is stopped, and "supervisor"
// ties itself to its services as supervise does, starts a "block" service
// and prints the service's process ID.
func TestHelperProcess(t *testing.T) {
	i := slices.Index(os.Args, "--")
	if i < 0 {
		return
	}
	switch os.Args[i+1] {
	case "supervisor":
		if err := killWithMe(); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		svc := helper("workreg", "block", io.Discard)
		cmd := exec.Command(svc.path, svc.args...)
		if err := cmd.Start(); err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		fmt.Println(cmd.Process.Pid)
	case "exit":
		fmt.Println("started")
		os.Exit(1)
	default:
		fmt.Println("started")
	}
	time.Sleep(time.Hour)
}

func helper(name, behaviour string, log io.Writer) service {
	return service{name: name, path: os.Args[0], args: []string{"-test.run=^TestHelperProcess$", "--", behaviour}, log: log}
}

// lines sends each line written to it.
type lines chan string

func (l lines) Write(p []byte) (int, error) {
	for _, s := range strings.SplitAfter(string(p), "\n") {
		if s != "" {
			l <- s
		}
	}
	return len(p), nil
}

func TestNextDelay(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		name       string
		delay, ran time.Duration
		wait, next time.Duration
	}{
		{"the first restart waits a second", time.Second, 0, time.Second, 2 * time.Second},
		{"the pause doubles", 4 * time.Second, 0, 4 * time.Second, 8 * time.Second},
		{"the pause stops at 30 s", 16 * time.Second, 0, 16 * time.Second, 30 * time.Second},
		{"the pause stays at 30 s", 30 * time.Second, 0, 30 * time.Second, 30 * time.Second},
		{"a long run starts again from a second", 30 * time.Second, time.Minute, time.Second, 2 * time.Second},
	} {
		if wait, next := nextDelay(tt.delay, tt.ran); wait != tt.wait || next != tt.next {
			t.Errorf("%s: got %v, %v; want %v, %v", tt.name, wait, next, tt.wait, tt.next)
		}
	}
}

func TestFindReportsMissingServices(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for _, name := range []string{"workreg"} {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	var stderr bytes.Buffer
	var names []string
	for _, s := range find(dir, "game", &stderr) {
		names = append(names, s.name)
	}
	if !slices.Equal(names, []string{"workreg"}) || !strings.Contains(stderr.String(), "validator is not started") {
		t.Errorf("found %v, reported %q", names, stderr.String())
	}
}

func TestSupervisorRestartsWithAGrowingDelay(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	waits := make(chan time.Duration)
	s := &supervisor{
		now: func() time.Time { return time.Time{} },
		after: func(d time.Duration) <-chan time.Time {
			select {
			case waits <- d:
			case <-ctx.Done():
			}
			return time.After(0)
		},
		grace: time.Millisecond,
	}
	done := make(chan struct{})
	go func() {
		s.run(ctx, []service{helper("workreg", "exit", io.Discard)})
		close(done)
	}()
	for _, want := range []time.Duration{time.Second, 2 * time.Second, 4 * time.Second} {
		if got := <-waits; got != want {
			t.Fatalf("restart after %v, want %v", got, want)
		}
	}
	cancel()
	<-done
}

func TestDownStopsTheServicesBeforeAnswering(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + ln.Addr().String()
	out := make(lines, 10)
	st := state{Repo: "C:/game", Logs: "C:/logs", Services: []string{"workreg"}}
	s := &supervisor{now: time.Now, after: time.After, grace: time.Millisecond}
	stopped := make(chan struct{})
	go func() {
		serveControl(context.Background(), ln, st, s, []service{helper("workreg", "block", out)})
		close(stopped)
	}()
	if line := <-out; strings.TrimSpace(line) != "started" {
		t.Fatalf("service wrote %q", line)
	}

	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	var got state
	json.NewDecoder(resp.Body).Decode(&got)
	resp.Body.Close()
	if !reflect.DeepEqual(got, st) {
		t.Errorf("state %+v, want %+v", got, st)
	}

	resp, err = http.Post(url+"/down", "", nil)
	if err != nil || resp.StatusCode != http.StatusNoContent {
		t.Fatalf("down: %v %v", err, resp)
	}
	resp.Body.Close()
	<-stopped
}

func TestFindRepo(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	repo := filepath.Join(root, "game")
	sub := filepath.Join(repo, "Assets", "UI")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "cfas.yaml"), []byte("project: game\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, from, want, wantErr string
	}{
		{"the repository itself", repo, repo, ""},
		{"a folder inside it", sub, repo, ""},
		{"a folder with no cfas.yaml above it", root, "", "No cfas.yaml found in " + root + " or its parent folders.\n" +
			"Open your repository and run cfas init to set up CFAS."},
	} {
		got, err := findRepo(tt.from)
		var message string
		if err != nil {
			message = err.Error()
		}
		if got != tt.want || message != tt.wantErr {
			t.Errorf("%s: got %q, %q; want %q, %q", tt.name, got, message, tt.want, tt.wantErr)
		}
	}
}

func TestSameDir(t *testing.T) {
	t.Parallel()
	dir, other := t.TempDir(), t.TempDir()
	for _, tt := range []struct {
		a, b string
		want bool
	}{
		{dir, dir, true},
		{dir, filepath.Join(dir, "sub", ".."), true},
		{dir, other, false},
	} {
		if got := sameDir(tt.a, tt.b); got != tt.want {
			t.Errorf("sameDir(%q, %q) = %v", tt.a, tt.b, got)
		}
	}
}

func TestProjectNamesTheDataFolder(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		yaml, want string
		ok         bool
	}{
		{"project: game\n", "game", true},
		{"workreg: {}\n", "", false},
		{"project: a/b\n", "", false},
		{"project: ..\n", "", false},
	} {
		repo := t.TempDir()
		if err := os.WriteFile(filepath.Join(repo, "cfas.yaml"), []byte(tc.yaml), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := project(repo)
		if got != tc.want || (err == nil) != tc.ok {
			t.Errorf("%q: got %q, %v", tc.yaml, got, err)
		}
	}
}
