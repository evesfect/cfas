package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

const (
	// controlAddr is where the supervisor answers cfas up, down and status (PLAN.md §3.6).
	controlAddr = "127.0.0.1:7401"
	firstDelay  = time.Second
	maxDelay    = 30 * time.Second
	// grace is how long a service that was interrupted has to stop before it is killed.
	grace = 5 * time.Second
)

// state is the supervisor's answer to GET /.
type state struct {
	Repo     string   `json:"repo"`
	Logs     string   `json:"logs"`
	Services []string `json:"services"`
}

// supervise is the background process that cfas up starts. It runs the services
// found next to cfas.exe, each writing to its log file, until POST /down.
func supervise(ctx context.Context, args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("supervise", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repo := fs.String("repo", "", "the game repository")
	logs := fs.String("logs", "", "folder for the services' logs")
	if fs.Parse(args) != nil || *repo == "" || *logs == "" {
		fmt.Fprint(stderr, usage)
		return 1
	}
	ln, err := net.Listen("tcp", controlAddr)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if err := killWithMe(); err != nil {
		fmt.Fprintf(stderr, "cfas: cannot tie the services to the supervisor: %v\n", err)
		return 1
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	services := find(filepath.Dir(exe), *repo, stderr)
	st := state{Repo: *repo, Logs: *logs}
	for i, svc := range services {
		// shortcut: logs grow without limit; rotate them once that matters.
		f, err := os.OpenFile(filepath.Join(*logs, svc.name+".log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		defer f.Close()
		services[i].log = f
		st.Services = append(st.Services, svc.name)
	}
	s := &supervisor{now: time.Now, after: time.After, grace: grace}
	serveControl(ctx, ln, st, s, services)
	return 0
}

// serveControl runs services until ctx ends or POST /down, which answers once
// they have stopped. GET / answers with st.
func serveControl(ctx context.Context, ln net.Listener, st state, s *supervisor, services []service) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	stopped := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(st)
	})
	mux.HandleFunc("POST /down", func(w http.ResponseWriter, _ *http.Request) {
		stop()
		<-stopped
		w.WriteHeader(http.StatusNoContent)
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	s.run(ctx, services)
	close(stopped)
	srv.Shutdown(context.Background()) // waits for /down's answer
}

type service struct {
	name string
	path string
	args []string
	log  io.Writer
}

// find returns the services whose executables are in dir, and reports the missing ones.
func find(dir, repo string, stderr io.Writer) []service {
	var found []service
	for _, name := range []string{"workreg", "validator", "hub"} {
		path := filepath.Join(dir, name)
		if runtime.GOOS == "windows" {
			path += ".exe"
		}
		if _, err := os.Stat(path); err != nil {
			fmt.Fprintf(stderr, "cfas: %s not found; %s is not started\n", path, name)
			continue
		}
		found = append(found, service{name: name, path: path, args: []string{"serve", "--repo", repo}})
	}
	return found
}

// supervisor runs services until its context ends, restarting each one that exits.
type supervisor struct {
	now   func() time.Time
	after func(time.Duration) <-chan time.Time
	grace time.Duration
}

func (s *supervisor) run(ctx context.Context, services []service) {
	var wg sync.WaitGroup
	for _, svc := range services {
		wg.Go(func() { s.keep(ctx, svc) })
	}
	wg.Wait()
}

func (s *supervisor) keep(ctx context.Context, svc service) {
	delay := firstDelay
	for {
		started := s.now()
		err := s.start(ctx, svc)
		if ctx.Err() != nil {
			return
		}
		var wait time.Duration
		wait, delay = nextDelay(delay, s.now().Sub(started))
		fmt.Fprintf(svc.log, "%s cfas: %s exited (%v); restarting in %v\n", s.now().Format(time.RFC3339), svc.name, err, wait)
		select {
		case <-ctx.Done():
			return
		case <-s.after(wait):
		}
	}
}

// start runs svc until it exits. When ctx ends, svc is interrupted, and killed
// after the grace period; where it cannot be interrupted, as on Windows, it is
// killed at once.
func (s *supervisor) start(ctx context.Context, svc service) error {
	cmd := exec.CommandContext(ctx, svc.path, svc.args...)
	cmd.Stdout, cmd.Stderr = svc.log, svc.log
	hideWindow(cmd)
	cmd.Cancel = func() error {
		if cmd.Process.Signal(os.Interrupt) != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = s.grace
	return cmd.Run()
}

// nextDelay returns the pause before restarting a service that ran for ran, and
// the pause after the next exit. The pause doubles up to maxDelay, and starts
// again from firstDelay once a run outlasts maxDelay.
func nextDelay(delay, ran time.Duration) (wait, next time.Duration) {
	if ran >= maxDelay {
		delay = firstDelay
	}
	return delay, min(2*delay, maxDelay)
}
