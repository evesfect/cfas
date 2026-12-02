// Command workreg coordinates work between agents and humans in one shared
// working tree: claims, scopes, task state, waiting, approval and commits.
//
// `workreg serve` runs the service; every other command is a thin client of its
// REST API. Exit codes: 0 ok, 1 error, 2 conflict, denied or held (PLAN.md §3.6).
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/evesfect/unity-orchestration/workreg/internal/api"
	"github.com/evesfect/unity-orchestration/workreg/internal/config"
	"github.com/evesfect/unity-orchestration/workreg/internal/server"
	"github.com/evesfect/unity-orchestration/workreg/internal/store"
)

const usage = `usage: workreg [--json] [--as participant] [--url address] <command> [arguments]

commands:
  serve [--repo dir] [--data dir] [--addr host:port]
  list [--active] [--mine]
  show <task>
  claim --issue N [--systems a,b] [--paths p,q] [--mode write|exclusive|read]
  status <task> <state> [--note text] [--ref text]
  release <task> [--keep-files]
  history [<task>]
`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv)) }

func run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	global := flag.NewFlagSet("workreg", flag.ContinueOnError)
	global.SetOutput(stderr)
	global.Usage = func() { fmt.Fprint(stderr, usage) }
	asJSON := global.Bool("json", false, "print compact JSON")
	as := global.String("as", getenv("ORCH_ID"), "participant ID")
	url := global.String("url", or(getenv("WORKREG_URL"), "http://127.0.0.1:7410"), "service address")
	if err := global.Parse(args); err != nil {
		return 1
	}
	if global.NArg() == 0 {
		fmt.Fprint(stderr, usage)
		return 1
	}
	cmd, args := global.Arg(0), global.Args()[1:]
	if cmd == "serve" {
		return serve(args, stderr, getenv)
	}
	client, err := api.NewClientWithResponses(*url)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	c := cli{ctx: context.Background(), client: client, as: api.Participant(*as), url: *url, json: *asJSON, stdout: stdout, stderr: stderr}
	switch cmd {
	case "list":
		return c.list(args)
	case "show":
		return c.show(args)
	case "claim":
		return c.claim(args)
	case "status":
		return c.status(args)
	case "release":
		return c.release(args)
	case "history":
		return c.history(args)
	}
	fmt.Fprintf(stderr, "unknown command %q\n%s", cmd, usage)
	return 1
}

// exitCode maps an HTTP status to the CLI exit code (§3.6).
func exitCode(status int) int {
	switch {
	case status >= 200 && status < 300:
		return 0
	case status == http.StatusConflict:
		return 2
	}
	return 1
}

type cli struct {
	ctx            context.Context
	client         *api.ClientWithResponses
	as             api.Participant
	url            string
	json           bool
	stdout, stderr io.Writer
}

// fail reports a request that got no response.
func (c cli) fail(err error) int {
	fmt.Fprintln(c.stderr, err)
	return 1
}

// result prints a response: compact JSON with --json, otherwise human using print.
func (c cli) result(status int, body []byte, print func()) int {
	if code := exitCode(status); code != 0 {
		fmt.Fprintln(c.stderr, strings.TrimSpace(string(body)))
		return code
	}
	if c.json {
		var buf bytes.Buffer
		if json.Compact(&buf, body) == nil {
			fmt.Fprintln(c.stdout, buf.String())
		}
		return 0
	}
	print()
	return 0
}

func (c cli) printTask(t api.Task) {
	fmt.Fprintf(c.stdout, "%s  #%d  %s  %s\n", t.Id, t.Issue, t.State, t.Owner)
	for _, s := range t.Scope {
		fmt.Fprintf(c.stdout, "    %-9s %s\n", s.Mode, s.Glob)
	}
}

func (c cli) printEvent(e api.Event) {
	task := ""
	if e.Task != nil {
		task = *e.Task
	}
	fmt.Fprintf(c.stdout, "%d  %s  %s  %s\n", e.Seq, e.Ts.Format(time.RFC3339), e.Type, task)
}

func (c cli) flags(name string, args []string, define func(*flag.FlagSet)) bool {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	define(fs)
	return fs.Parse(args) == nil
}

func (c cli) list(args []string) int {
	var active, mine bool
	if !c.flags("list", args, func(fs *flag.FlagSet) {
		fs.BoolVar(&active, "active", false, "only tasks that are not done or released")
		fs.BoolVar(&mine, "mine", false, "only tasks owned by --as")
	}) {
		return 1
	}
	params := api.ListTasksParams{Active: &active, Mine: &mine}
	if c.as != "" {
		p := api.ParticipantOptional(c.as)
		params.XOrchParticipant = &p
	}
	r, err := c.client.ListTasksWithResponse(c.ctx, &params)
	if err != nil {
		return c.fail(err)
	}
	return c.result(r.StatusCode(), r.Body, func() {
		for _, t := range *r.JSON200 {
			c.printTask(t)
		}
	})
}

func (c cli) show(args []string) int {
	if len(args) != 1 {
		fmt.Fprint(c.stderr, usage)
		return 1
	}
	r, err := c.client.GetTaskWithResponse(c.ctx, args[0])
	if err != nil {
		return c.fail(err)
	}
	return c.result(r.StatusCode(), r.Body, func() { c.printTask(*r.JSON200) })
}

func (c cli) claim(args []string) int {
	var (
		issue                int
		systems, paths, mode string
	)
	if !c.flags("claim", args, func(fs *flag.FlagSet) {
		fs.IntVar(&issue, "issue", 0, "GitHub issue number")
		fs.StringVar(&systems, "systems", "", "comma-separated systems")
		fs.StringVar(&paths, "paths", "", "comma-separated path globs")
		fs.StringVar(&mode, "mode", "write", "write, exclusive or read")
	}) {
		return 1
	}
	m := api.ScopeMode(mode)
	r, err := c.client.ClaimTaskWithResponse(c.ctx, &api.ClaimTaskParams{XOrchParticipant: c.as},
		api.ClaimTaskJSONRequestBody{Issue: issue, Systems: split(systems), Paths: split(paths), Mode: &m})
	if err != nil {
		return c.fail(err)
	}
	return c.result(r.StatusCode(), r.Body, func() { c.printTask(*r.JSON201) })
}

func (c cli) status(args []string) int {
	if len(args) < 2 {
		fmt.Fprint(c.stderr, usage)
		return 1
	}
	var note, ref string
	if !c.flags("status", args[2:], func(fs *flag.FlagSet) {
		fs.StringVar(&note, "note", "", "note recorded with the change")
		fs.StringVar(&ref, "ref", "", "opaque reference, e.g. a test reference")
	}) {
		return 1
	}
	r, err := c.client.ChangeStateWithResponse(c.ctx, args[0], &api.ChangeStateParams{XOrchParticipant: c.as},
		api.ChangeStateJSONRequestBody{State: api.TaskState(args[1]), Note: optional(note), Ref: optional(ref)})
	if err != nil {
		return c.fail(err)
	}
	return c.result(r.StatusCode(), r.Body, func() { c.printTask(*r.JSON200) })
}

func (c cli) release(args []string) int {
	if len(args) < 1 {
		fmt.Fprint(c.stderr, usage)
		return 1
	}
	var keep bool
	if !c.flags("release", args[1:], func(fs *flag.FlagSet) {
		fs.BoolVar(&keep, "keep-files", false, "keep the task's changed files instead of reverting them")
	}) {
		return 1
	}
	r, err := c.client.ReleaseTaskWithResponse(c.ctx, args[0], &api.ReleaseTaskParams{XOrchParticipant: c.as},
		api.ReleaseTaskJSONRequestBody{KeepFiles: &keep})
	if err != nil {
		return c.fail(err)
	}
	return c.result(r.StatusCode(), r.Body, func() { c.printTask(*r.JSON200) })
}

// history prints one task's events, or with no task follows the event stream until interrupted.
func (c cli) history(args []string) int {
	if len(args) == 1 {
		r, err := c.client.TaskHistoryWithResponse(c.ctx, args[0])
		if err != nil {
			return c.fail(err)
		}
		return c.result(r.StatusCode(), r.Body, func() {
			for _, e := range *r.JSON200 {
				c.printEvent(e)
			}
		})
	}
	ctx, stop := signal.NotifyContext(c.ctx, os.Interrupt)
	defer stop()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url+"/events", nil)
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	defer resp.Body.Close()
	lines := bufio.NewScanner(resp.Body)
	lines.Buffer(nil, 1<<20) // events can be larger than the default 64 KB line limit
	for lines.Scan() {
		data, ok := strings.CutPrefix(lines.Text(), "data: ")
		if !ok {
			continue
		}
		var e api.Event
		if c.json || json.Unmarshal([]byte(data), &e) != nil {
			fmt.Fprintln(c.stdout, data)
			continue
		}
		c.printEvent(e)
	}
	if ctx.Err() != nil {
		return 0
	}
	if err := lines.Err(); err != nil {
		fmt.Fprintln(c.stderr, err)
	}
	return 1
}

func serve(args []string, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repo := fs.String("repo", ".", "game repository holding orchestration.yaml")
	data := fs.String("data", dataDir(getenv), "folder for workreg.db")
	addr := fs.String("addr", "127.0.0.1:7410", "listen address")
	if fs.Parse(args) != nil {
		return 1
	}
	cfg, err := config.Load(filepath.Join(*repo, "orchestration.yaml"))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	s, err := store.Open(filepath.Join(*data, "workreg.db"))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer s.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	// Request contexts derive from ctx, so open event streams end on interrupt.
	srv := &http.Server{Addr: *addr, Handler: server.Handler(s, cfg, time.Now), BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() {
		<-ctx.Done()
		srv.Shutdown(context.Background())
	}()
	slog.New(slog.NewTextHandler(stderr, nil)).Info("workreg serving", "project", cfg.Project, "addr", *addr, "data", *data)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

// dataDir is the per-user application data folder for the services' databases (§3.6).
func dataDir(getenv func(string) string) string {
	base := or(getenv("LOCALAPPDATA"), getenv("XDG_DATA_HOME"))
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "unity-orchestration")
}

func split(list string) *[]string {
	if list == "" {
		return nil
	}
	parts := strings.Split(list, ",")
	return &parts
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
