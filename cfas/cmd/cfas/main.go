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

	"github.com/evesfect/cfas/cfas/internal/workreg"
)

const usage = `usage: cfas [<command> [arguments]]

With no command, start CFAS if needed and open the read-only monitor.

commands:
  register [-n <name>] [--shell | --human <name>]   bind this session or shell
  agents                                show agents, activity and active tasks
  unregister                            end the caller's binding
  whoami                                print the caller's participant ID
  up [--repo <folder>]                  start workreg and validator in the background for   
                                        the game repository: the nearest folder holding
                                        cfas.yaml, from the current folder (or --repo) upwards
  down                                  stop them
  restart [--repo <folder>]             restart CFAS for the running game repository
  status                                show the game repository and each service's health
  tui [--view <view>] [--no-color]      open the read-only terminal monitor
  init --owner <name> <game repo>       onboard a game repository: cfas.yaml, agent
                                        instructions, skills, /approve and /reject, hooks
  hook claude|codex <event>             run by the hooks cfas init installs

CFAS keeps running after the terminal that ran cfas up is closed, until cfas down.
register prints the participant ID; with --shell or --human it prints
"export CFAS_ID=<id>", for eval "$(cfas register --shell)".
workreg is found at WORKREG_URL, by default http://127.0.0.1:7410.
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
			func() int { return tui(ctx, nil, stdin, stdout, stderr, workregURL, validatorURL) })
	}
	client, err := workreg.NewClientWithResponses(workregURL)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	c := cli{ctx: ctx, client: client, stdout: stdout, stderr: stderr, getenv: getenv}
	switch cmd, args := args[0], args[1:]; cmd {
	case "register":
		return c.register(args)
	case "agents":
		return c.agents(args)
	case "unregister":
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
		return tui(ctx, args, stdin, stdout, stderr, workregURL, validatorURL)
	case "init":
		return c.initRepo(args)
	case "hook": // run by the agent CLIs' hooks that cfas init installs
		return c.hook(args, stdin, validatorURL)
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
	id, err := c.identify()
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	r, err := c.client.UnbindParticipantWithResponse(c.ctx, id)
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	if r.StatusCode() != http.StatusNoContent {
		return c.failed(r.StatusCode(), r.Body)
	}
	return 0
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
