// Command cfas is the CFAS entry point: `cfas up` starts and supervises the
// services, and `cfas register` lets an agent or a shell take part (PLAN.md §3.5).
//
// Exit codes: 0 ok, 1 error, 2 refused.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"

	"github.com/evesfect/cfas/cfas/internal/validator"
	"github.com/evesfect/cfas/cfas/internal/workreg"
)

const usage = `usage: cfas [<command> [arguments]]

With no command, start CFAS if needed and open the monitor.

commands:
  register [-n <name>] [--shell | --human <name>]   bind this session or shell
  agents                                show agents, activity and active tasks
  unregister                            end the caller's binding
  whoami                                print the caller's participant ID
  up [--repo <folder>]                  start workreg and validator for the nearest folder
                                        with cfas.yaml, starting from here (or --repo)
  down                                  stop them
  restart [--repo <folder>]             restart CFAS for the running repository
  status                                show the repository and each service's health
  tui [--view <view>]                   open the monitor; engine controls for humans
  init                                  set up CFAS in the current Git repository: cfas.yaml, agent
                                        instructions, skills, /approve and /reject, hooks
  hook claude|codex <event>             run by the hooks cfas init installs

engine controls and task decisions, as the user:
  priority agents|user                  agents: rounds start after the notice;
                                        user: no round runs until you run it
  approval manual|balanced|auto|custom  who decides that a passed task is committed
  testing strict|balanced|custom        whether every task gets an Editor test turn
  round run                             run the round whose barrier is met now
  round abort [--now]                   abort the round at the next safe boundary;
                                        --now is the emergency stop
  turn end [<reason>]                   end the current turn; its task fails
  approve <agent|task>...               commit a task awaiting approval
  reject <agent|task> <feedback>        send a task awaiting approval back to its agent
  answer <agent|task> <answer>          answer a blocked task's question
  review [--repo <folder>] <agent|task> show a task's summary, turn report and diff
These act as --as <id>, else CFAS_ID, else human:<owner> from the game
repository's cfas.yaml. An agent names its one task in the state the command needs.

CFAS keeps running after the terminal that ran cfas up is closed, until cfas down.
register prints the participant ID; with --shell or --human it prints
"export CFAS_ID=<id>", for eval "$(cfas register --shell)".
workreg is found at WORKREG_URL, by default http://127.0.0.1:7410; validator at
VALIDATOR_URL, by default http://127.0.0.1:7420.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv))
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	workregURL := or(getenv("WORKREG_URL"), "http://127.0.0.1:7410")
	validatorURL := or(getenv("VALIDATOR_URL"), "http://127.0.0.1:7420")
	if len(args) == 0 {
		return runDefault(func() bool { _, err := running(ctx); return err == nil },
			func() int { return up(ctx, nil, stdout, stderr, getenv) },
			func() int { return tui(ctx, nil, stdin, stdout, stderr, workregURL, validatorURL, getenv) })
	}
	c := cli{ctx: ctx, stdout: stdout, stderr: stderr, getenv: getenv}
	if args[0] == "hook" {
		return c.hook(args[1:], stdin, workregURL, validatorURL)
	}
	client, err := workreg.NewClientWithResponses(workregURL)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	v, err := validator.NewClientWithResponses(validatorURL)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	c.client, c.validator = client, v
	switch cmd, args := args[0], args[1:]; cmd {
	case "priority", "round", "turn":
		return c.engine(cmd, args)
	case "approval", "testing":
		return c.mode(cmd, args)
	case "approve", "reject", "answer":
		return c.decide(cmd, args)
	case "review":
		return c.review(args)
	case "register":
		return c.register(args)
	case "agents":
		return c.agents(args)
	case "unregister":
		if len(args) != 0 {
			fmt.Fprintln(stderr, "usage: cfas unregister")
			return 1
		}
		return c.unregister()
	case "whoami":
		return c.whoami()
	case "up":
		return up(ctx, args, stdout, stderr, getenv)
	case "down":
		return down(ctx, stdout, stderr)
	case "restart":
		return restart(args, stderr, func() (state, error) { return running(ctx) },
			func() int { return down(ctx, stdout, stderr) },
			func(repo string) int { return up(ctx, []string{"--repo", repo}, stdout, stderr, getenv) })
	case "status":
		return status(ctx, stdout, getenv)
	case "tui":
		return tui(ctx, args, stdin, stdout, stderr, workregURL, validatorURL, getenv)
	case "init":
		return c.initRepo(args)
	case "supervise": // started by up
		return supervise(ctx, args, stderr)
	default:
		fmt.Fprintf(stderr, "unknown command %q\n%s", cmd, usage)
		return 1
	}
}

func runDefault(running func() bool, start, monitor func() int) int {
	if !running() {
		if code := start(); code != 0 {
			return code
		}
	}
	return monitor()
}

type cli struct {
	ctx            context.Context
	client         *workreg.ClientWithResponses
	validator      *validator.ClientWithResponses
	stdout, stderr io.Writer
	getenv         func(string) string
}

var errNotRegistered = errors.New("not registered: run cfas register")

// session is the agent CLI session the command runs in, as <kind>/<id>.
func (c cli) session() (workreg.ParticipantKind, string) {
	if id := c.getenv("CLAUDE_CODE_SESSION_ID"); id != "" {
		return workreg.Claude, id
	}
	if id := c.getenv("CODEX_THREAD_ID"); id != "" {
		return workreg.Codex, id
	}
	return "", ""
}

func (c cli) register(args []string) int {
	fs := flag.NewFlagSet("register", flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	shell := fs.Bool("shell", false, "register a new agent:<n> for this shell")
	human := fs.String("human", "", "register human:<name>")
	name := fs.String("n", "", "agent display name")
	if fs.Parse(args) != nil || fs.NArg() > 0 || (*human != "" && (*shell || *name != "")) {
		fmt.Fprint(c.stderr, usage)
		return 1
	}
	var body workreg.RegisterParticipantJSONRequestBody
	if *name != "" {
		body.Name = name
	}
	switch kind, session := c.session(); {
	case *shell:
		body.Kind = workreg.Agent
	case *human != "":
		body.Kind, body.Name = workreg.Human, human
	case session != "":
		body.Kind, body.Session = kind, &session
	default:
		fmt.Fprintln(c.stderr, `no agent session (CLAUDE_CODE_SESSION_ID or CODEX_THREAD_ID): in a shell, run eval "$(cfas register --shell)"`)
		return 1
	}
	root, err := currentCheckout()
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	var enrollment string
	if body.Session != nil {
		enrollment = c.enrollmentPath(root, string(body.Kind), *body.Session)
		lock, err := lockEnrollment(enrollment)
		if err != nil {
			fmt.Fprintln(c.stderr, err)
			return 1
		}
		defer lock.Close()
	}
	if err := c.verifyWorkreg(root); err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	r, err := c.client.RegisterParticipantWithResponse(c.ctx, body)
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	p := r.JSON201
	if p == nil {
		p = r.JSON200
	}
	if p == nil {
		return c.failed(r.StatusCode(), r.Body)
	}
	if body.Kind == workreg.Agent || body.Kind == workreg.Human {
		fmt.Fprintf(c.stdout, "export CFAS_ID=%s\n", p.Id)
	} else {
		if err := saveEnrollment(enrollment, p.Id); err != nil {
			fmt.Fprintln(c.stderr, "workreg registered the session, but local hook enrollment failed; retry cfas register:", err)
			return 1
		}
		fmt.Fprintln(c.stdout, p.Id)
	}
	return 0
}

// identify finds the caller as the workreg CLI does: CFAS_ID, then the agent session.
func (c cli) identify() (string, error) {
	if id := c.getenv("CFAS_ID"); id != "" {
		return id, nil
	}
	kind, session := c.session()
	if session == "" {
		return "", errNotRegistered
	}
	r, err := c.client.ResolveParticipantWithResponse(c.ctx, &workreg.ResolveParticipantParams{AgentSession: string(kind) + "/" + session})
	switch {
	case err != nil:
		return "", err
	case r.StatusCode() == http.StatusNotFound:
		return "", errNotRegistered
	case r.JSON200 == nil:
		return "", fmt.Errorf("resolve: %s", strings.TrimSpace(string(r.Body)))
	}
	return r.JSON200.Id, nil
}

func (c cli) whoami() int {
	id, err := c.identify()
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	fmt.Fprintln(c.stdout, id)
	return 0
}

func (c cli) unregister() int {
	var path string
	kind, session := c.session()
	if id := c.getenv("CFAS_ID"); session != "" && (id == "" || strings.HasPrefix(id, "claude:") || strings.HasPrefix(id, "codex:")) {
		root, err := currentCheckout()
		if err != nil {
			fmt.Fprintln(c.stderr, err)
			return 1
		}
		path = c.enrollmentPath(root, string(kind), session)
		lock, err := lockEnrollment(path)
		if err != nil {
			fmt.Fprintln(c.stderr, err)
			return 1
		}
		defer lock.Close()
		if err := c.verifyWorkreg(root); err != nil {
			fmt.Fprintln(c.stderr, err)
			return 1
		}
	}
	clear := func(id string) int {
		if err := clearEnrollment(path, id); err != nil {
			fmt.Fprintln(c.stderr, "clearing local hook enrollment failed; retry cfas unregister:", err)
			return 1
		}
		return 0
	}
	id, err := c.identify()
	if err != nil {
		if path != "" && errors.Is(err, errNotRegistered) {
			return clear("")
		}
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	r, err := c.client.UnbindParticipantWithResponse(c.ctx, id)
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	if r.StatusCode() != http.StatusNoContent && !(path != "" && r.StatusCode() == http.StatusNotFound) {
		return c.failed(r.StatusCode(), r.Body)
	}
	return clear(id)
}

// failed reports workreg's error answer: exit 2 when it refused, 1 otherwise.
func (c cli) failed(status int, body []byte) int {
	fmt.Fprintln(c.stderr, strings.TrimSpace(string(body)))
	if status == http.StatusConflict || status == http.StatusForbidden {
		return 2
	}
	return 1
}

func hostOf(raw string) string {
	if u, err := url.Parse(raw); err == nil && u.Host != "" {
		return u.Host
	}
	return raw
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
