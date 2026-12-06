// Command workreg coordinates work between agents and humans in one shared
// working tree: claims, scopes, task state, waiting, approval and commits.
//
// `workreg serve` runs the service; every other command is a thin client of its
// REST API. Exit codes: 0 ok, 1 error, 2 conflict, denied or held (PLAN.md §3.5).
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
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/evesfect/cfas/workreg/internal/api"
	"github.com/evesfect/cfas/workreg/internal/config"
	"github.com/evesfect/cfas/workreg/internal/git"
	"github.com/evesfect/cfas/workreg/internal/notify"
	"github.com/evesfect/cfas/workreg/internal/server"
	"github.com/evesfect/cfas/workreg/internal/store"
)

const usage = `usage: workreg [--json] [--as participant] [--session kind/id] [--url address] <command> [arguments]

commands:
  serve [--repo dir] [--data dir] [--addr host:port]
  list [--active] [--mine]
  show <task>
  claim --issue N | --title words [--systems a,b] [--paths p,q] [--mode write|exclusive|read] [--force]
  conflicts [--systems a,b] [--paths p,q] [--mode write|exclusive|read]
  scope add <task> [--systems a,b] [--paths p,q] [--mode write|exclusive|read] [--force]
  scope remove <task> <glob>...
  status <task> <state> [--note text] [--ref text]
  describe <task> --message text
  wait <task>
  blocker <task> --reason text | --question text
  unblock <task> [--answer text]
  audit [<task>]
  owner <path>
  record-edit <path>
  activity <working|idle|needs-input|gone|unknown>
  hold-check <path>
  approve <task>...
  reject <task> --feedback text
  release <task> [--keep-files]
  recover <task> --to participant | --release [--keep-files]
  history [<task>]
`

var (
	// codexCommand runs `codex queue` to wake a Codex agent (§5.7).
	codexCommand = []string{"codex"}
	// wakePrefix starts every message that wakes a Codex agent, so that the
	// UserPromptSubmit hook can tell it from the user's own reply (§5.10).
	wakePrefix = "[cfas wake] "
	// retryDelay is the pause before wait reconnects after an error, e.g. while the service restarts.
	retryDelay = 2 * time.Second
	// sweepInterval is how often serve checks for stale tasks; staleness is measured in hours.
	sweepInterval = time.Minute
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv)) }

func run(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	global := flag.NewFlagSet("workreg", flag.ContinueOnError)
	global.SetOutput(stderr)
	global.Usage = func() { fmt.Fprint(stderr, usage) }
	asJSON := global.Bool("json", false, "print compact JSON")
	as := global.String("as", getenv("CFAS_ID"), "participant ID")
	session := global.String("session", "", "agent CLI session, <kind>/<id>, that identifies a registered participant")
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
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	c := cli{ctx: ctx, client: client, url: *url, json: *asJSON, stdout: stdout, stderr: stderr, getenv: getenv}
	if _, ok := c.commands()[cmd]; !ok {
		fmt.Fprintf(stderr, "unknown command %q\n%s", cmd, usage)
		return 1
	}
	if !anonymous[cmd] {
		p, err := identify(ctx, client, *as, *session, getenv)
		switch {
		// Hooks run in every agent session; one that never registered takes no part.
		case errors.Is(err, errNotRegistered) && (cmd == "hold-check" || cmd == "record-edit" || cmd == "activity"):
			return 0
		case errors.Is(err, errNotRegistered) && cmd == "list":
		case err != nil:
			fmt.Fprintln(stderr, err)
			return 1
		}
		c.as = p
	}
	return c.commands()[cmd](args)
}

// anonymous lists the commands that act as no participant.
var anonymous = map[string]bool{"show": true, "conflicts": true, "wait": true, "audit": true, "owner": true, "history": true}

func (c cli) commands() map[string]func([]string) int {
	return map[string]func([]string) int{
		"list": c.list, "show": c.show, "claim": c.claim, "conflicts": c.conflicts, "scope": c.scope,
		"status": c.status, "describe": c.describe, "wait": c.wait, "blocker": c.blocker, "unblock": c.unblock,
		"audit": c.audit, "owner": c.owner, "record-edit": c.recordEdit, "hold-check": c.holdCheck,
		"activity": c.activity,
		"approve":  c.approve, "reject": c.reject, "release": c.release, "recover": c.recover, "history": c.history,
	}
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

var errNotRegistered = errors.New("not registered: run cfas register")

// identify finds the caller's participant ID, in order: --as, CFAS_ID, --session,
// then the session of the Claude Code or Codex CLI the command runs in (§3.5).
// A session identifies only a participant registered and bound to it.
func identify(ctx context.Context, client *api.ClientWithResponses, as, session string, getenv func(string) string) (api.Participant, error) {
	if as != "" {
		return api.Participant(as), nil
	}
	switch {
	case session != "":
	case getenv("CLAUDE_CODE_SESSION_ID") != "":
		session = "claude/" + getenv("CLAUDE_CODE_SESSION_ID")
	case getenv("CODEX_THREAD_ID") != "":
		session = "codex/" + getenv("CODEX_THREAD_ID")
	default:
		return "", errNotRegistered
	}
	r, err := client.ResolveParticipantWithResponse(ctx, &api.ResolveParticipantParams{AgentSession: session})
	switch {
	case err != nil:
		return "", err
	case r.StatusCode() == http.StatusNotFound:
		return "", errNotRegistered
	case r.JSON200 == nil:
		return "", fmt.Errorf("resolve %s: %s", session, strings.TrimSpace(string(r.Body)))
	}
	return api.Participant(r.JSON200.Id), nil
}

type cli struct {
	ctx            context.Context
	client         *api.ClientWithResponses
	as             api.Participant
	url            string
	json           bool
	stdout, stderr io.Writer
	getenv         func(string) string
}

// fail reports a request that got no response.
func (c cli) fail(err error) int {
	fmt.Fprintln(c.stderr, err)
	return 1
}

// usageError reports wrong arguments.
func (c cli) usageError() int {
	fmt.Fprint(c.stderr, usage)
	return 1
}

// result prints a response: compact JSON with --json, otherwise human using print.
func (c cli) result(status int, body []byte, print func()) int {
	if code := exitCode(status); code != 0 {
		fmt.Fprintln(c.stderr, strings.TrimSpace(string(body)))
		return code
	}
	if c.json {
		c.printJSON(body)
		return 0
	}
	print()
	return 0
}

func (c cli) printJSON(body []byte) {
	var buf bytes.Buffer
	if json.Compact(&buf, body) == nil {
		fmt.Fprintln(c.stdout, buf.String())
	}
}

func (c cli) printTask(t api.Task) {
	fmt.Fprintf(c.stdout, "%s  %s  %s  %s\n", t.Id, label(t.Issue, t.Title), t.State, t.Owner)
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

func (c cli) printAudit(r api.AuditReport) {
	for _, f := range r.Files {
		task := "-"
		if f.Task != nil {
			task = f.Task.Id
		}
		fmt.Fprintf(c.stdout, "    %-12s %-4s %s\n", f.Status, task, f.Path)
	}
}

func (c cli) printConflicts(conflicts []api.Conflict) {
	for _, x := range conflicts {
		fmt.Fprintf(c.stdout, "%s overlaps %s of %s (%s, %s)\n", x.Glob, x.OtherGlob, x.Task.Id, label(x.Task.Issue, x.Task.Title), x.Task.Owner)
	}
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
		params.XCfasParticipant = &p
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
		return c.usageError()
	}
	r, err := c.client.GetTaskWithResponse(c.ctx, args[0])
	if err != nil {
		return c.fail(err)
	}
	return c.result(r.StatusCode(), r.Body, func() { c.printTask(*r.JSON200) })
}

// scopeFlags are the flags that describe scope entries, shared by claim, conflicts and scope add.
type scopeFlags struct {
	systems, paths, mode string
	force                bool
}

func (f *scopeFlags) define(fs *flag.FlagSet, force bool) {
	fs.StringVar(&f.systems, "systems", "", "comma-separated systems")
	fs.StringVar(&f.paths, "paths", "", "comma-separated path globs")
	fs.StringVar(&f.mode, "mode", "write", "write, exclusive or read")
	if force {
		fs.BoolVar(&f.force, "force", false, "override conflicts (humans only)")
	}
}

func (c cli) claim(args []string) int {
	var (
		issue int
		title string
		f     scopeFlags
	)
	if !c.flags("claim", args, func(fs *flag.FlagSet) {
		fs.IntVar(&issue, "issue", 0, "issue number")
		fs.StringVar(&title, "title", "", "a short name for a task without an issue")
		f.define(fs, true)
	}) {
		return 1
	}
	m := api.ScopeMode(f.mode)
	r, err := c.client.ClaimTaskWithResponse(c.ctx, &api.ClaimTaskParams{XCfasParticipant: c.as},
		api.ClaimTaskJSONRequestBody{Issue: positive(issue), Title: &title, Systems: split(f.systems), Paths: split(f.paths), Mode: &m, Force: &f.force})
	if err != nil {
		return c.fail(err)
	}
	if r.JSON409 != nil && !c.json {
		c.printConflicts(r.JSON409.Conflicts)
		return 2
	}
	return c.result(r.StatusCode(), r.Body, func() {
		c.printTask(*r.JSON201)
		c.printApproval()
	})
}

// printApproval tells the agent the project's approval mode, read from workreg, so
// it follows the cfas.yaml the services run with (§5.1 step 2).
func (c cli) printApproval() {
	r, err := c.client.ListProjectsWithResponse(c.ctx)
	if err != nil || r.JSON200 == nil || len(*r.JSON200) == 0 || (*r.JSON200)[0].Approval == nil {
		return
	}
	a := (*r.JSON200)[0].Approval
	fmt.Fprintf(c.stdout, "approval: %s", a.Mode)
	if a.Rule != nil {
		fmt.Fprintf(c.stdout, ": %s", *a.Rule)
	}
	fmt.Fprintln(c.stdout, "\n`validator status` shows the testing mode.")
}

func positive(n int) *int {
	if n < 1 {
		return nil
	}
	return &n
}

// label names a task by its issue, or by its title when it has none.
func label(issue *int, title *string) string {
	if issue != nil {
		return fmt.Sprintf("#%d", *issue)
	}
	return deref(title)
}

// conflicts is a dry run of a claim: exit 2 when the scope would conflict.
func (c cli) conflicts(args []string) int {
	var f scopeFlags
	if !c.flags("conflicts", args, func(fs *flag.FlagSet) { f.define(fs, false) }) {
		return 1
	}
	m := api.ScopeMode(f.mode)
	r, err := c.client.CheckConflictsWithResponse(c.ctx, api.CheckConflictsJSONRequestBody{
		Systems: split(f.systems), Paths: split(f.paths), Mode: &m})
	if err != nil {
		return c.fail(err)
	}
	if code := c.result(r.StatusCode(), r.Body, func() { c.printConflicts(r.JSON200.Conflicts) }); code != 0 {
		return code
	}
	if len(r.JSON200.Conflicts) > 0 {
		return 2
	}
	return 0
}

func (c cli) scope(args []string) int {
	if len(args) < 2 || (args[0] != "add" && args[0] != "remove") {
		return c.usageError()
	}
	id, body := args[1], api.ChangeScopeJSONRequestBody{}
	if args[0] == "remove" {
		if len(args) < 3 {
			return c.usageError()
		}
		globs := args[2:]
		body.Remove = &globs
	} else {
		var f scopeFlags
		if !c.flags("scope add", args[2:], func(fs *flag.FlagSet) { f.define(fs, true) }) {
			return 1
		}
		body.AddSystems, body.Force = split(f.systems), &f.force
		var add []api.ScopeEntry
		for _, p := range deref(split(f.paths)) {
			add = append(add, api.ScopeEntry{Glob: p, Mode: api.ScopeMode(f.mode)})
		}
		body.Add = &add
	}
	r, err := c.client.ChangeScopeWithResponse(c.ctx, id, &api.ChangeScopeParams{XCfasParticipant: c.as}, body)
	if err != nil {
		return c.fail(err)
	}
	if r.JSON409 != nil && !c.json {
		c.printConflicts(r.JSON409.Conflicts)
		return 2
	}
	return c.result(r.StatusCode(), r.Body, func() { c.printTask(*r.JSON200) })
}

func (c cli) status(args []string) int {
	if len(args) < 2 {
		return c.usageError()
	}
	var note, ref string
	if !c.flags("status", args[2:], func(fs *flag.FlagSet) {
		fs.StringVar(&note, "note", "", "note recorded with the change")
		fs.StringVar(&ref, "ref", "", "opaque reference, e.g. a test reference")
	}) {
		return 1
	}
	r, err := c.client.ChangeStateWithResponse(c.ctx, args[0], &api.ChangeStateParams{XCfasParticipant: c.as},
		api.ChangeStateJSONRequestBody{State: api.TaskState(args[1]), Note: optional(note), Ref: optional(ref)})
	if err != nil {
		return c.fail(err)
	}
	return c.result(r.StatusCode(), r.Body, func() { c.printTask(*r.JSON200) })
}

func (c cli) describe(args []string) int {
	if len(args) < 1 {
		return c.usageError()
	}
	var message string
	if !c.flags("describe", args[1:], func(fs *flag.FlagSet) {
		fs.StringVar(&message, "message", "", "the commit message, committed exactly as written")
	}) {
		return 1
	}
	r, err := c.client.DescribeTaskWithResponse(c.ctx, args[0], &api.DescribeTaskParams{XCfasParticipant: c.as},
		api.DescribeTaskJSONRequestBody{Message: message})
	if err != nil {
		return c.fail(err)
	}
	return c.result(r.StatusCode(), r.Body, func() {
		c.printTask(r.JSON200.Task)
		c.printAudit(r.JSON200.Audit)
	})
}

// wait long-polls until the task needs its agent, reconnecting after errors, and prints
// the result as compact JSON. With CODEX_THREAD_ID set it also wakes the Codex agent
// through `codex queue`, because Codex does not wake on a command's exit (§5.7).
func (c cli) wait(args []string) int {
	if len(args) != 1 {
		return c.usageError()
	}
	for {
		r, err := c.client.WaitForTaskWithResponse(c.ctx, args[0])
		if c.ctx.Err() != nil {
			return 1
		}
		if err != nil || r.StatusCode() >= http.StatusInternalServerError {
			select {
			case <-c.ctx.Done():
				return 1
			case <-time.After(retryDelay):
			}
			continue
		}
		if r.StatusCode() == http.StatusNoContent {
			continue
		}
		if r.JSON200 == nil {
			return c.result(r.StatusCode(), r.Body, nil)
		}
		var result bytes.Buffer
		if err := json.Compact(&result, r.Body); err != nil {
			return c.fail(err)
		}
		fmt.Fprintln(c.stdout, result.String())
		thread := c.getenv("CODEX_THREAD_ID")
		if thread == "" {
			return 0
		}
		message := wakePrefix + result.String()
		args := append(append([]string{}, codexCommand[1:]...), "queue", "--thread", thread, "--message", message)
		cmd := exec.CommandContext(c.ctx, codexCommand[0], args...)
		cmd.Stdout, cmd.Stderr = c.stderr, c.stderr
		if err := cmd.Run(); err != nil {
			fmt.Fprintf(c.stderr, "codex queue: %v\n", err)
			return 1
		}
		return 0
	}
}

func (c cli) blocker(args []string) int {
	if len(args) < 1 {
		return c.usageError()
	}
	var reason, question string
	if !c.flags("blocker", args[1:], func(fs *flag.FlagSet) {
		fs.StringVar(&reason, "reason", "", "why the task is blocked")
		fs.StringVar(&question, "question", "", "a question for a human")
	}) {
		return 1
	}
	r, err := c.client.BlockWithResponse(c.ctx, args[0], &api.BlockParams{XCfasParticipant: c.as},
		api.BlockJSONRequestBody{Reason: optional(reason), Question: optional(question)})
	if err != nil {
		return c.fail(err)
	}
	return c.result(r.StatusCode(), r.Body, func() { c.printTask(*r.JSON200) })
}

func (c cli) unblock(args []string) int {
	if len(args) < 1 {
		return c.usageError()
	}
	var answer string
	if !c.flags("unblock", args[1:], func(fs *flag.FlagSet) {
		fs.StringVar(&answer, "answer", "", "the answer to the task's question (humans only)")
	}) {
		return 1
	}
	body := api.UnblockJSONRequestBody{Answer: optional(answer)}
	if answer == "retry" {
		t, err := c.client.GetTaskWithResponse(c.ctx, args[0])
		if err != nil {
			return c.fail(err)
		}
		if t.JSON200 == nil {
			return c.result(t.StatusCode(), t.Body, func() {})
		}
		if t.JSON200.Blocker != nil {
			body.RetryBudget = t.JSON200.Blocker.RetryBudget
		}
	}
	r, err := c.client.UnblockWithResponse(c.ctx, args[0], &api.UnblockParams{XCfasParticipant: c.as}, body)
	if err != nil {
		return c.fail(err)
	}
	return c.result(r.StatusCode(), r.Body, func() { c.printTask(*r.JSON200) })
}

func (c cli) audit(args []string) int {
	params := api.AuditParams{}
	if len(args) == 1 {
		params.Task = &args[0]
	}
	r, err := c.client.AuditWithResponse(c.ctx, &params)
	if err != nil {
		return c.fail(err)
	}
	return c.result(r.StatusCode(), r.Body, func() { c.printAudit(*r.JSON200) })
}

func (c cli) owner(args []string) int {
	if len(args) != 1 {
		return c.usageError()
	}
	r, err := c.client.GetOwnerWithResponse(c.ctx, &api.GetOwnerParams{Path: args[0]})
	if err != nil {
		return c.fail(err)
	}
	return c.result(r.StatusCode(), r.Body, func() {
		if o := r.JSON200.Owner; o != nil {
			fmt.Fprintf(c.stdout, "%s  %s  %s\n", o.Id, label(o.Issue, o.Title), o.Owner)
		} else {
			fmt.Fprintln(c.stdout, "-")
		}
	})
}

// recordEdit is called by the PostToolUse hook for every file an agent edits.
func (c cli) recordEdit(args []string) int {
	if len(args) != 1 {
		return c.usageError()
	}
	r, err := c.client.RecordEditWithResponse(c.ctx, &api.RecordEditParams{XCfasParticipant: c.as}, api.RecordEditJSONRequestBody{Path: args[0]})
	if err != nil {
		return c.fail(err)
	}
	return c.result(r.StatusCode(), r.Body, func() {})
}

func (c cli) activity(args []string) int {
	if len(args) != 1 {
		return c.usageError()
	}
	r, err := c.client.SetParticipantActivityWithResponse(c.ctx, c.as, &api.SetParticipantActivityParams{XCfasParticipant: c.as}, api.ActivityReport{Activity: api.ParticipantActivity(args[0])})
	if err != nil {
		return c.fail(err)
	}
	return c.result(r.StatusCode(), r.Body, func() {})
}

// holdCheck is called by the PreToolUse hook: exit 2 with the hold's reason on stdout
// when a write to the path is refused.
func (c cli) holdCheck(args []string) int {
	if len(args) != 1 {
		return c.usageError()
	}
	r, err := c.client.CheckHoldWithResponse(c.ctx, &api.CheckHoldParams{Path: args[0]})
	if err != nil {
		return c.fail(err)
	}
	if r.JSON200 == nil {
		return c.result(r.StatusCode(), r.Body, nil)
	}
	if c.json {
		c.printJSON(r.Body)
	}
	if r.JSON200.Allowed {
		return 0
	}
	if !c.json && r.JSON200.Hold != nil {
		fmt.Fprintln(c.stdout, r.JSON200.Hold.Reason)
	}
	return 2
}

// approve approves each task in turn and stops at the first failure.
func (c cli) approve(args []string) int {
	if len(args) == 0 {
		return c.usageError()
	}
	for _, id := range args {
		r, err := c.client.ApproveTaskWithResponse(c.ctx, id, &api.ApproveTaskParams{XCfasParticipant: c.as})
		if err != nil {
			return c.fail(err)
		}
		if code := c.result(r.StatusCode(), r.Body, func() { c.printTask(*r.JSON200) }); code != 0 {
			return code
		}
	}
	return 0
}

func (c cli) reject(args []string) int {
	if len(args) < 1 {
		return c.usageError()
	}
	var feedback string
	if !c.flags("reject", args[1:], func(fs *flag.FlagSet) {
		fs.StringVar(&feedback, "feedback", "", "what the agent must fix")
	}) {
		return 1
	}
	r, err := c.client.RejectTaskWithResponse(c.ctx, args[0], &api.RejectTaskParams{XCfasParticipant: c.as},
		api.RejectTaskJSONRequestBody{Feedback: feedback})
	if err != nil {
		return c.fail(err)
	}
	return c.result(r.StatusCode(), r.Body, func() { c.printTask(*r.JSON200) })
}

func (c cli) release(args []string) int {
	if len(args) < 1 {
		return c.usageError()
	}
	var keep bool
	if !c.flags("release", args[1:], func(fs *flag.FlagSet) {
		fs.BoolVar(&keep, "keep-files", false, "keep the task's changed files instead of reverting them")
	}) {
		return 1
	}
	r, err := c.client.ReleaseTaskWithResponse(c.ctx, args[0], &api.ReleaseTaskParams{XCfasParticipant: c.as},
		api.ReleaseTaskJSONRequestBody{KeepFiles: &keep})
	if err != nil {
		return c.fail(err)
	}
	return c.result(r.StatusCode(), r.Body, func() { c.printTask(*r.JSON200) })
}

func (c cli) recover(args []string) int {
	if len(args) < 1 {
		return c.usageError()
	}
	var (
		to            string
		release, keep bool
	)
	if !c.flags("recover", args[1:], func(fs *flag.FlagSet) {
		fs.StringVar(&to, "to", "", "participant that takes over the task")
		fs.BoolVar(&release, "release", false, "release the task instead")
		fs.BoolVar(&keep, "keep-files", false, "with --release, keep the task's changed files")
	}) {
		return 1
	}
	r, err := c.client.RecoverTaskWithResponse(c.ctx, args[0], &api.RecoverTaskParams{XCfasParticipant: c.as},
		api.RecoverTaskJSONRequestBody{To: optional(to), Release: &release, KeepFiles: &keep})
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
	req, err := http.NewRequestWithContext(c.ctx, http.MethodGet, c.url+"/events", nil)
	if err != nil {
		return c.fail(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return c.fail(err)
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
	if c.ctx.Err() != nil {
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
	repo := fs.String("repo", ".", "game repository holding cfas.yaml")
	data := fs.String("data", "", "folder for workreg.db (default: the project's data folder)")
	addr := fs.String("addr", "127.0.0.1:7410", "listen address")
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
	if *data == "" {
		*data = filepath.Join(dataDir(getenv), cfg.Project)
	}
	s, err := store.Open(filepath.Join(*data, "workreg.db"))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer s.Close()

	log := slog.New(slog.NewTextHandler(stderr, nil))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if cmd := cfg.Workreg.NotifyCommand; cmd != "" {
		run := func(ctx context.Context, event []byte) error { return notify.Command(ctx, cmd, event) }
		if err := notify.Start(ctx, s, run, log); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	svc := server.New(s, cfg, git.New(root), time.Now)
	svc.SaveApproval = func(mode string) error { return config.SetMode(cfgPath, "workreg", "approval", mode) }
	go func() {
		tick := time.NewTicker(sweepInterval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if err := svc.Sweep(ctx); err != nil {
					log.Error("stale sweep", "err", err)
				}
			}
		}
	}()
	// Request contexts derive from ctx, so open event streams and waits end on interrupt.
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	srv := &http.Server{Handler: svc.Handler(), BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() {
		<-ctx.Done()
		srv.Shutdown(context.Background())
	}()
	// The bound address, not *addr, so that a caller passing port 0 learns the port.
	log.Info("workreg serving", "project", cfg.Project, "addr", ln.Addr().String(), "data", *data)
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

// dataDir is the per-user application data folder; each project's databases are
// in a folder named after it (§3.5).
func dataDir(getenv func(string) string) string {
	base := or(getenv("LOCALAPPDATA"), getenv("XDG_DATA_HOME"))
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "cfas")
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

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}
