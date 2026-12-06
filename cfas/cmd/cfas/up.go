package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"go.yaml.in/yaml/v3"
)

// up starts the supervisor in the background for the game repository around the
// current folder, waits for the services to answer, and returns (PLAN.md §3.5).
func up(ctx context.Context, args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("up", flag.ContinueOnError)
	fs.SetOutput(stderr)
	from := fs.String("repo", ".", "a folder in the configured repository")
	if fs.Parse(args) != nil || fs.NArg() > 0 {
		fmt.Fprint(stderr, usage)
		return 1
	}
	repo, err := findRepo(*from)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if st, err := running(ctx); err == nil {
		if !sameDir(st.Repo, repo) {
			fmt.Fprintf(stderr, "CFAS is running for %s; run cfas down first\n", st.Repo)
			return 1
		}
		fmt.Fprintf(stdout, "CFAS is already running for %s\n", repo)
		return status(ctx, stdout, getenv)
	}
	name, err := project(repo)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	logs := filepath.Join(dataDir(getenv), name, "logs")
	if err := os.MkdirAll(logs, 0o755); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	out, err := os.OpenFile(filepath.Join(logs, "cfas.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer out.Close()
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	cmd, err := startDetached(out, exe, "supervise", "--repo", repo, "--logs", logs)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()

	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	timeout := time.After(10 * time.Second)
	for {
		select {
		case err := <-exited:
			fmt.Fprintf(stderr, "the supervisor stopped (%v); see %s\n", err, out.Name())
			return 1
		case <-timeout:
			fmt.Fprintf(stderr, "not every service answered within 10 s; see the logs in %s\n", logs)
			return status(ctx, stdout, getenv)
		case <-tick.C:
			st, err := running(ctx)
			if err == nil && allReachable(st.Services, getenv) {
				fmt.Fprintf(stdout, "CFAS is running for %s\nlogs: %s\nstop it with: cfas down\n", repo, logs)
				return 0
			}
		}
	}
}

func restart(args []string, stderr io.Writer, lookup func() (state, error), stop func() int, start func(string) int) int {
	fs := flag.NewFlagSet("restart", flag.ContinueOnError)
	fs.SetOutput(stderr)
	from := fs.String("repo", "", "a folder in the configured repository")
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil || fs.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: cfas restart [--repo <folder>]")
		return 1
	}
	st, err := lookup()
	active := err == nil
	repo := st.Repo
	if !active || *from != "" {
		repo, err = findRepo(or(*from, "."))
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	if active && !sameDir(st.Repo, repo) {
		fmt.Fprintf(stderr, "CFAS is running for %s; refusing to restart it for %s\n", st.Repo, repo)
		return 1
	}
	if _, err := project(repo); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if active {
		if code := stop(); code != 0 {
			return code
		}
	}
	return start(repo)
}

// down asks the supervisor to stop the services and exit, and waits until it has.
func down(ctx context.Context, stdout, stderr io.Writer) int {
	if _, err := running(ctx); err != nil {
		fmt.Fprintln(stdout, "CFAS is not running")
		return 0
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+controlAddr+"/down", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		fmt.Fprintf(stderr, "the supervisor answered %s\n", resp.Status)
		return 1
	}
	// The supervisor exits right after answering; wait for its port to close so
	// that an immediate cfas up can take it.
	for range 50 {
		if !reachable(controlAddr) && ctx.Err() == nil {
			fmt.Fprintln(stdout, "CFAS stopped")
			return 0
		}
		select {
		case <-ctx.Done():
			fmt.Fprintln(stderr, ctx.Err())
			return 1
		case <-time.After(100 * time.Millisecond):
		}
	}
	fmt.Fprintln(stderr, "the supervisor did not stop")
	return 1
}

// status shows the game repository CFAS runs for and whether each service accepts
// connections; exit 1 when CFAS or a service is down.
func status(ctx context.Context, stdout io.Writer, getenv func(string) string) int {
	code := 0
	if st, err := running(ctx); err == nil {
		fmt.Fprintf(stdout, "CFAS is running for %s (logs %s)\n", st.Repo, st.Logs)
	} else {
		fmt.Fprintln(stdout, "CFAS is not running")
		code = 1
	}
	for _, name := range []string{"workreg", "validator"} {
		addr := serviceAddr(name, getenv)
		state := "up"
		if !reachable(addr) {
			state, code = "down", 1
		}
		fmt.Fprintf(stdout, "%-9s  %-15s  %s\n", name, addr, state)
	}
	return code
}

// running returns the supervisor's state, or an error when it is not running.
func running(ctx context.Context) (state, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+controlAddr+"/", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return state{}, err
	}
	defer resp.Body.Close()
	var st state
	if err := json.NewDecoder(resp.Body).Decode(&st); err != nil {
		return state{}, fmt.Errorf("%s does not answer as the cfas supervisor: %w", controlAddr, err)
	}
	return st, nil
}

func serviceAddr(name string, getenv func(string) string) string {
	if name == "workreg" {
		return hostOf(or(getenv("WORKREG_URL"), "http://127.0.0.1:7410"))
	}
	return hostOf(or(getenv("VALIDATOR_URL"), "http://127.0.0.1:7420"))
}

func allReachable(services []string, getenv func(string) string) bool {
	for _, name := range services {
		if !reachable(serviceAddr(name, getenv)) {
			return false
		}
	}
	return true
}

func reachable(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	if err == nil {
		conn.Close()
	}
	return err == nil
}

// sameDir reports whether two paths name the same folder, whatever their spelling.
func sameDir(a, b string) bool {
	sa, errA := os.Stat(a)
	sb, errB := os.Stat(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	return os.SameFile(sa, sb)
}

// findRepo returns the nearest folder, from dir upwards, that holds cfas.yaml.
func findRepo(dir string) (string, error) {
	start, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	for dir := start; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(filepath.Join(dir, "cfas.yaml")); err == nil {
			return dir, nil
		}
		if filepath.Dir(dir) == dir {
			return "", fmt.Errorf("No cfas.yaml found in %s or its parent folders.\n"+
				"Open your repository and run cfas init to set up CFAS.", start)
		}
	}
}

// projectName is the form of a project name, which names the services' data folder.
var projectName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)

// project reads the project name from the game repository's cfas.yaml.
func project(repo string) (string, error) {
	data, err := os.ReadFile(filepath.Join(repo, "cfas.yaml"))
	if err != nil {
		return "", err
	}
	var c struct{ Project string }
	if err := yaml.Unmarshal(data, &c); err != nil {
		return "", fmt.Errorf("cfas.yaml: %w", err)
	}
	if !projectName.MatchString(c.Project) {
		return "", errors.New("cfas.yaml: project must be letters, digits, '.', '_' or '-', not starting with '.'")
	}
	return c.Project, nil
}

// dataDir is the per-user application data folder; each project's data is in a
// folder named after it (PLAN.md §3.5).
func dataDir(getenv func(string) string) string {
	base := or(getenv("LOCALAPPDATA"), getenv("XDG_DATA_HOME"))
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "cfas")
}
