// Command validator decides when the one engine compiles and whose turn it is to
// use it: rounds, setup scripts and agent testing turns.
//
// `validator serve` runs the service; every other command is a thin client of its
// REST API. Exit codes: 0 ok, 1 error, 2 conflict or denied (PLAN.md §3.5).
package main

import (
	"cmp"
	"context"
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
	"slices"
	"strings"
	"time"

	"github.com/evesfect/cfas/validator/internal/api"
	"github.com/evesfect/cfas/validator/internal/config"
	"github.com/evesfect/cfas/validator/internal/engine"
	"github.com/evesfect/cfas/validator/internal/notify"
	"github.com/evesfect/cfas/validator/internal/scheduler"
	"github.com/evesfect/cfas/validator/internal/store"
	"github.com/evesfect/cfas/validator/internal/workreg"
)

const usage = `usage: validator [--json] [--as participant] [--session kind/id] [--url address] <command> [arguments]

commands:
  serve [--repo dir] [--data dir] [--addr host:port] [--engine unity|fake]
  ready <task> [--setup file:Type.Method] [--reason text] [--no-turn why [--skip-approval why]]
  cancel <task>
  done <task> --passed|--failed --report text [--evidence file,file] [--skip-approval why]
  result <task> [--full]
  status

engine controls, for a human (cfas priority, cfas round and cfas turn do the same):
  priority user|agents
  round show|run|abort [--now]
  turn end [reason]
`

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv)) }

func run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	global := flag.NewFlagSet("validator", flag.ContinueOnError)
	global.SetOutput(stderr)
	global.Usage = func() { fmt.Fprint(stderr, usage) }
	asJSON := global.Bool("json", false, "print compact JSON")
	as := global.String("as", getenv("CFAS_ID"), "participant ID")
	session := global.String("session", "", "agent CLI session, <kind>/<id>, that identifies a registered participant")
	url := global.String("url", cmp.Or(getenv("VALIDATOR_URL"), "http://127.0.0.1:7420"), "service address")
	if err := global.Parse(args); err != nil {
		return 1
	}
	if global.NArg() == 0 {
		fmt.Fprint(stderr, usage)
		return 1
	}
	cmd, args := global.Arg(0), global.Args()[1:]
	workregURL := cmp.Or(getenv("WORKREG_URL"), "http://127.0.0.1:7410")
	if cmd == "serve" {
		return serve(args, workregURL, stderr, getenv)
	}
	client, err := api.NewClientWithResponses(*url)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	c := cli{ctx: ctx, client: client, json: *asJSON, stdout: stdout, stderr: stderr}
	if slices.Contains([]string{"ready", "cancel", "done", "priority", "turn"}, cmd) || cmd == "round" && len(args) > 0 && args[0] != "show" {
		if c.as, err = identify(ctx, workregURL, *as, *session, getenv); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	// Built after identify sets c.as: method values copy c.
	commands := map[string]func([]string) int{"ready": c.ready, "cancel": c.cancel, "done": c.done, "result": c.result, "status": c.status,
		"priority": c.priority, "round": c.round, "turn": c.turn}
	command, ok := commands[cmd]
	if !ok {
		fmt.Fprintf(stderr, "unknown command %q\n%s", cmd, usage)
		return 1
	}
	return command(args)
}

// identify resolves the caller: --as or CFAS_ID, else the registered agent session
// it runs in. It mirrors workreg's resolution (PLAN.md §3.5).
func identify(ctx context.Context, workregURL, as, session string, getenv func(string) string) (string, error) {
	if as != "" {
		return as, nil
	}
	switch {
	case session != "":
	case getenv("CLAUDE_CODE_SESSION_ID") != "":
		session = "claude/" + getenv("CLAUDE_CODE_SESSION_ID")
	case getenv("CODEX_THREAD_ID") != "":
		session = "codex/" + getenv("CODEX_THREAD_ID")
	default:
		return "", errors.New("not registered: run cfas register, or pass --as")
	}
	wr, err := workreg.NewClientWithResponses(workregURL)
	if err != nil {
		return "", err
	}
	r, err := wr.ResolveParticipantWithResponse(ctx, &workreg.ResolveParticipantParams{AgentSession: session})
	switch {
	case err != nil:
		return "", err
	case r.StatusCode() == http.StatusNotFound:
		return "", errors.New("not registered: run cfas register")
	case r.JSON200 == nil:
		return "", fmt.Errorf("resolve %s: %s", session, strings.TrimSpace(string(r.Body)))
	}
	return r.JSON200.Id, nil
}

type cli struct {
	ctx            context.Context
	client         *api.ClientWithResponses
	as             string
	json           bool
	stdout, stderr io.Writer
}

// exitCode maps an HTTP status to the CLI exit code (§3.5).
func exitCode(status int) int {
	switch {
	case status >= 200 && status < 300:
		return 0
	case status == http.StatusConflict, status == http.StatusForbidden:
		return 2
	}
	return 1
}

// show prints a response: compact JSON with --json, otherwise human using print.
func (c cli) show(err error, status int, body []byte, print func()) int {
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	if code := exitCode(status); code != 0 {
		fmt.Fprintln(c.stderr, strings.TrimSpace(string(body)))
		return code
	}
	if c.json {
		fmt.Fprintln(c.stdout, strings.TrimSpace(string(body)))
	} else if print != nil {
		print()
	}
	return 0
}

func (c cli) usageError() int {
	fmt.Fprint(c.stderr, usage)
	return 1
}

// parse parses a command's flags around its one task argument.
func parse(fs *flag.FlagSet, args []string) (string, bool) {
	fs.SetOutput(io.Discard)
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return "", false
	}
	if fs.Parse(args[1:]) != nil || fs.NArg() > 0 {
		return "", false
	}
	return args[0], true
}

func (c cli) ready(args []string) int {
	fs := flag.NewFlagSet("ready", flag.ContinueOnError)
	setup := fs.String("setup", "", "setup script, file:Type.Method")
	reason := fs.String("reason", "", "why it passes now; required once the retry budget is used up")
	noTurn := fs.String("no-turn", "", "pass after compile and setup without an Editor turn, and why (testing mode permitting)")
	skip := fs.String("skip-approval", "", "with --no-turn: why the commit needs no approval (approval mode permitting)")
	task, ok := parse(fs, args)
	if !ok {
		return c.usageError()
	}
	body := api.ReadyRequest{}
	if *reason != "" {
		body.Reason = reason
	}
	if set(fs, "no-turn") {
		body.NoTurn = noTurn
	}
	if *skip != "" {
		body.SkipApproval = skip
	}
	if *setup != "" {
		file, entry, ok := strings.Cut(*setup, ":")
		if !ok {
			return c.usageError()
		}
		body.Setup = &api.SetupScript{File: file, Entry: entry}
	}
	r, err := c.client.DeclareReadyWithResponse(c.ctx, task, &api.DeclareReadyParams{XCfasParticipant: c.as}, body)
	if err != nil {
		return c.show(err, 0, nil, nil)
	}
	return c.show(nil, r.StatusCode(), r.Body, func() {
		round := r.JSON200
		if slices.ContainsFunc(round.Members, func(m api.Member) bool { return m.Task == task }) {
			fmt.Fprintf(c.stdout, "%s is awaiting-test in round %d.\n", task, round.Id)
		} else {
			fmt.Fprintf(c.stdout, "%s is awaiting-test; it joins the round after round %d.\n", task, round.Id)
		}
		fmt.Fprintf(c.stdout, "Now run: workreg wait %s\n", task)
	})
}

// set reports whether the flag was given, even with an empty value.
func set(fs *flag.FlagSet, name string) bool {
	given := false
	fs.Visit(func(f *flag.Flag) { given = given || f.Name == name })
	return given
}

func (c cli) cancel(args []string) int {
	task, ok := parse(flag.NewFlagSet("cancel", flag.ContinueOnError), args)
	if !ok {
		return c.usageError()
	}
	r, err := c.client.WithdrawReadyWithResponse(c.ctx, task, &api.WithdrawReadyParams{XCfasParticipant: c.as})
	if err != nil {
		return c.show(err, 0, nil, nil)
	}
	return c.show(nil, r.StatusCode(), r.Body, func() { fmt.Fprintf(c.stdout, "%s is implementing again.\n", task) })
}

func (c cli) done(args []string) int {
	fs := flag.NewFlagSet("done", flag.ContinueOnError)
	passed := fs.Bool("passed", false, "the test passed")
	failed := fs.Bool("failed", false, "the test failed")
	report := fs.String("report", "", "what was tested and what happened")
	evidence := fs.String("evidence", "", "files to keep, comma-separated")
	skip := fs.String("skip-approval", "", "on a pass: why the commit needs no approval (approval mode permitting)")
	task, ok := parse(fs, args)
	if !ok || *passed == *failed || *report == "" {
		return c.usageError()
	}
	body := api.TurnDone{Task: task, Passed: *passed, Report: *report}
	if *skip != "" {
		body.SkipApproval = skip
	}
	if *evidence != "" {
		files := strings.Split(*evidence, ",")
		for i, f := range files {
			if abs, err := filepath.Abs(f); err == nil {
				files[i] = abs
			}
		}
		body.Evidence = &files
	}
	r, err := c.client.EndTurnWithResponse(c.ctx, &api.EndTurnParams{XCfasParticipant: c.as}, body)
	if err != nil {
		return c.show(err, 0, nil, nil)
	}
	return c.show(nil, r.StatusCode(), r.Body, func() {
		if *passed {
			fmt.Fprintf(c.stdout, "%s passed its test. Now run: workreg wait %s (it says whether the user's approval is needed)\n", task, task)
		} else {
			fmt.Fprintf(c.stdout, "%s failed its test. Fix it, then declare ready again.\n", task)
		}
	})
}

func (c cli) result(args []string) int {
	fs := flag.NewFlagSet("result", flag.ContinueOnError)
	full := fs.Bool("full", false, "include the full compiler output")
	task, ok := parse(fs, args)
	if !ok {
		return c.usageError()
	}
	r, err := c.client.GetResultWithResponse(c.ctx, task, &api.GetResultParams{Full: full})
	if err != nil {
		return c.show(err, 0, nil, nil)
	}
	return c.show(nil, r.StatusCode(), r.Body, func() {
		res := r.JSON200
		for _, e := range res.CompileErrors {
			fmt.Fprintf(c.stdout, "%s(%d,%d): %s %s\n", e.Path, e.Line, e.Column, cmp.Or(deref(e.Code), "error"), e.Message)
		}
		if res.Truncated {
			fmt.Fprintln(c.stdout, "(more errors: validator result --full)")
		}
		if res.SetupError != nil {
			fmt.Fprintf(c.stdout, "setup script failed: %s\n", *res.SetupError)
		}
		if t := res.Turn; t != nil {
			fmt.Fprintf(c.stdout, "turn (%s, passed: %v): %s\n", t.EndedBy, t.Passed, t.Report)
		}
		if res.Full != nil {
			fmt.Fprintln(c.stdout, *res.Full)
		}
	})
}

func (c cli) status(args []string) int {
	if len(args) > 0 {
		return c.usageError()
	}
	r, err := c.client.GetStatusWithResponse(c.ctx)
	if err != nil {
		return c.show(err, 0, nil, nil)
	}
	return c.show(nil, r.StatusCode(), r.Body, func() {
		st := r.JSON200
		fmt.Fprintf(c.stdout, "priority %s, lock %s, engine reachable: %v\n", st.Priority, st.Lock, st.Editor.Reachable)
		fmt.Fprintf(c.stdout, "testing: %s", st.Testing.Mode)
		if st.Testing.Rule != nil {
			fmt.Fprintf(c.stdout, ": %s", *st.Testing.Rule)
		}
		fmt.Fprintln(c.stdout)
		if st.Round == nil {
			fmt.Fprintln(c.stdout, "no round is open")
			return
		}
		rd := st.Round
		fmt.Fprintf(c.stdout, "round %d: %s\n", rd.Id, rd.State)
		for _, m := range rd.Members {
			fmt.Fprintf(c.stdout, "  %s  %s  %s  ready: %v  %s\n", m.Task, label(m.Issue, m.Title), m.Owner, m.Ready, deref(m.Outcome))
		}
		if len(rd.WaitingFor) > 0 {
			fmt.Fprintf(c.stdout, "waiting for: %s\n", strings.Join(rd.WaitingFor, ", "))
		}
		if t := rd.CurrentTurn; t != nil {
			fmt.Fprintf(c.stdout, "turn: %s until %s\n", t.Task, t.Deadline.Local().Format(time.TimeOnly))
		}
		if len(rd.Queue) > 0 {
			fmt.Fprintf(c.stdout, "queue: %s\n", strings.Join(rd.Queue, ", "))
		}
	})
}

func (c cli) priority(args []string) int {
	if len(args) != 1 || args[0] != string(api.User) && args[0] != string(api.Agents) {
		return c.usageError()
	}
	r, err := c.client.SetPriorityWithResponse(c.ctx, &api.SetPriorityParams{XCfasParticipant: c.as}, api.SetPriorityJSONRequestBody{Priority: api.Priority(args[0])})
	if err != nil {
		return c.show(err, 0, nil, nil)
	}
	return c.show(nil, r.StatusCode(), r.Body, func() { fmt.Fprintf(c.stdout, "priority %s\n", r.JSON200.Priority) })
}

func (c cli) round(args []string) int {
	fs := flag.NewFlagSet("round", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	now := fs.Bool("now", false, "the emergency stop")
	if len(args) == 0 || fs.Parse(args[1:]) != nil || fs.NArg() > 0 || *now && args[0] != "abort" {
		return c.usageError()
	}
	show := func(err error, status int, body []byte, rd func() *api.Round) int {
		return c.show(err, status, body, func() {
			state := string(rd().State)
			if deref(rd().Stopping) {
				state += ", stopping at the next safe boundary"
			}
			fmt.Fprintf(c.stdout, "round %d: %s\n", rd().Id, state)
		})
	}
	switch args[0] {
	case "show":
		r, err := c.client.GetCurrentRoundWithResponse(c.ctx)
		if err != nil {
			return c.show(err, 0, nil, nil)
		}
		return show(nil, r.StatusCode(), r.Body, func() *api.Round { return r.JSON200 })
	case "run":
		r, err := c.client.RunRoundWithResponse(c.ctx, &api.RunRoundParams{XCfasParticipant: c.as})
		if err != nil {
			return c.show(err, 0, nil, nil)
		}
		return show(nil, r.StatusCode(), r.Body, func() *api.Round { return r.JSON200 })
	case "abort":
		r, err := c.client.AbortRoundWithResponse(c.ctx, &api.AbortRoundParams{XCfasParticipant: c.as}, api.AbortRoundJSONRequestBody{Now: now})
		if err != nil {
			return c.show(err, 0, nil, nil)
		}
		return show(nil, r.StatusCode(), r.Body, func() *api.Round { return r.JSON200 })
	}
	return c.usageError()
}

func (c cli) turn(args []string) int {
	if len(args) == 0 || len(args) > 2 || args[0] != "end" {
		return c.usageError()
	}
	body := api.EndTurnByHumanJSONRequestBody{}
	if len(args) == 2 {
		body.Reason = &args[1]
	}
	r, err := c.client.EndTurnByHumanWithResponse(c.ctx, &api.EndTurnByHumanParams{XCfasParticipant: c.as}, body)
	if err != nil {
		return c.show(err, 0, nil, nil)
	}
	return c.show(nil, r.StatusCode(), r.Body, func() { fmt.Fprintln(c.stdout, "The turn ended; its task failed.") })
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func serve(args []string, workregURL string, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repo := fs.String("repo", ".", "game repository holding cfas.yaml")
	data := fs.String("data", "", "folder for validator.db and evidence (default: the project's data folder)")
	addr := fs.String("addr", "127.0.0.1:7420", "listen address")
	engineName := fs.String("engine", "", "unity or fake (default: validator.engine in cfas.yaml)")
	if fs.Parse(args) != nil {
		return 1
	}
	root, err := filepath.Abs(*repo)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	cfgPath := filepath.Join(root, "cfas.yaml")
	cfg, err := config.Load(cfgPath)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	v := cfg.Validator
	var eng engine.Engine
	switch cmp.Or(*engineName, v.Engine) {
	case "fake":
		eng = &engine.Fake{}
	case "unity":
		if !filepath.IsLocal(v.Unity.ProjectPath) || v.Unity.CompileTimeoutMinutes <= 0 {
			fmt.Fprintln(stderr, "cfas.yaml: --engine unity needs validator.unity")
			return 1
		}
		eng = &engine.Unity{Repo: root, Project: v.Unity.ProjectPath, CompileTimeout: time.Duration(v.Unity.CompileTimeoutMinutes) * time.Minute}
	default:
		fmt.Fprintln(stderr, "--engine must be unity or fake")
		return 1
	}
	if *data == "" {
		*data = filepath.Join(dataDir(getenv), cfg.Project)
	}
	s, err := store.Open(filepath.Join(*data, "validator.db"), cfg.Project)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer s.Close()

	log := slog.New(slog.NewTextHandler(stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if v.NotifyCommand != "" {
		run := func(ctx context.Context, event []byte) error { return notify.Command(ctx, v.NotifyCommand, event) }
		if err := notify.Start(ctx, s, run, log); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	set := scheduler.Settings{
		Roots:          v.Roots,
		Notice:         time.Duration(v.NoticeSeconds) * time.Second,
		Attention:      time.Duration(v.Round.AttentionAfterMinutes) * time.Minute,
		TurnMax:        time.Duration(v.Turn.MaxMinutes) * time.Minute,
		MaxDiagnostics: v.Results.MaxDiagnosticLinesPerTask,
		MaxFailures:    v.Budget.MaxFailedRoundsPerTask,
		Priority:       api.Priority(v.Priority),
		Testing:        api.TestingPolicy{Mode: api.TestingMode(v.Testing.Mode), Rule: optional(v.Testing.Rule)},
		Save:           func(key, mode string) error { return config.SetMode(cfgPath, "validator", key, mode) },
	}
	sc, err := scheduler.New(ctx, s, root, workregURL, eng, scheduler.RealClock{}, set, filepath.Join(*data, "evidence"), log)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	srv := &http.Server{Handler: sc.Handler(), BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() {
		<-ctx.Done()
		srv.Shutdown(context.Background())
	}()
	go sc.Run(ctx)
	log.Info("validator serving", "project", cfg.Project, "addr", ln.Addr().String(), "data", *data, "workreg", workregURL)
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

// dataDir is the per-user application data folder; each project's databases are
// in a folder named after it (§3.5).
func dataDir(getenv func(string) string) string {
	base := cmp.Or(getenv("LOCALAPPDATA"), getenv("XDG_DATA_HOME"))
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "cfas")
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// label names a task by its issue, or by its title when it has none.
func label(issue *int, title *string) string {
	if issue != nil {
		return fmt.Sprintf("#%d", *issue)
	}
	return deref(title)
}
