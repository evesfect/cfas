package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"slices"
	"strings"

	"github.com/evesfect/cfas/cfas/internal/agentview"
	"github.com/evesfect/cfas/cfas/internal/validator"
	"github.com/evesfect/cfas/cfas/internal/workreg"
)

// refusal is a service's answer that refused the call; the CLI exits 2 for a
// conflict or a refused caller and 1 otherwise (PLAN.md §3.5).
type refusal struct {
	status int
	body   []byte
}

func (r refusal) Error() string {
	var e struct{ Error struct{ Message string } }
	if json.Unmarshal(r.body, &e) == nil && e.Error.Message != "" {
		return e.Error.Message
	}
	return strings.TrimSpace(string(r.body))
}

// exitFor is the exit code for a command's error.
func exitFor(err error) int {
	var r refusal
	if errors.As(err, &r) && (r.status == http.StatusConflict || r.status == http.StatusForbidden) {
		return 2
	}
	return 1
}

// engineControl runs one engine control, shared by the CLI and the monitor, through
// validator as the human as, and says what it did (§5.4). The actions are
// priority-user, priority-agents, run, abort, stop (the emergency stop) and end-turn,
// which takes reason.
func engineControl(ctx context.Context, v *validator.ClientWithResponses, as, action, reason string) (string, error) {
	roundNews := func(r *validator.Round) string {
		switch {
		case r == nil:
			return ""
		case r.State == validator.Aborted:
			return fmt.Sprintf("Round %d aborted.", r.Id)
		case r.Stopping != nil && *r.Stopping:
			return fmt.Sprintf("Round %d stops at the next safe boundary.", r.Id)
		}
		return fmt.Sprintf("Round %d runs now.", r.Id)
	}
	switch action {
	case "priority-user", "priority-agents":
		p := validator.Priority(strings.TrimPrefix(action, "priority-"))
		r, err := v.SetPriorityWithResponse(ctx, &validator.SetPriorityParams{XCfasParticipant: as}, validator.SetPriorityJSONRequestBody{Priority: p})
		if err != nil {
			return "", err
		}
		if r.JSON200 == nil {
			return "", refusal{r.StatusCode(), r.Body}
		}
		msg := "Priority: agents. A round starts after the notice once its barrier is met."
		if p == validator.User {
			msg = "Priority: user. No round runs until you run it."
			if rd := r.JSON200.Round; rd != nil && rd.Stopping != nil && *rd.Stopping {
				msg += " " + roundNews(rd)
			}
		}
		return msg, nil
	case "run":
		r, err := v.RunRoundWithResponse(ctx, &validator.RunRoundParams{XCfasParticipant: as})
		if err != nil {
			return "", err
		}
		if r.JSON200 == nil {
			return "", refusal{r.StatusCode(), r.Body}
		}
		return roundNews(r.JSON200), nil
	case "abort", "stop":
		now := action == "stop"
		r, err := v.AbortRoundWithResponse(ctx, &validator.AbortRoundParams{XCfasParticipant: as}, validator.AbortRoundJSONRequestBody{Now: &now})
		if err != nil {
			return "", err
		}
		if r.JSON200 == nil {
			return "", refusal{r.StatusCode(), r.Body}
		}
		const waits = " Its unfinished work waits until you run a round."
		if now && r.JSON200.State != validator.Aborted {
			return fmt.Sprintf("Emergency stop: round %d stops now.", r.JSON200.Id) + waits, nil
		}
		return roundNews(r.JSON200) + waits, nil
	case "end-turn":
		r, err := v.EndTurnByHumanWithResponse(ctx, &validator.EndTurnByHumanParams{XCfasParticipant: as}, validator.EndTurnByHumanJSONRequestBody{Reason: &reason})
		if err != nil {
			return "", err
		}
		if r.StatusCode() != http.StatusNoContent {
			return "", refusal{r.StatusCode(), r.Body}
		}
		return "The turn ended; the task failed.", nil
	}
	return "", fmt.Errorf("unknown engine control %q", action)
}

// user is who a human command acts as (§6.6): --as, then CFAS_ID, then the owner in
// the cfas.yaml of the game repository CFAS runs for, or of the nearest one.
func (c cli) user(as string) (string, error) {
	if as != "" {
		return as, nil
	}
	if id := c.getenv("CFAS_ID"); id != "" {
		return id, nil
	}
	repo, err := c.repo("")
	if err != nil {
		return "", err
	}
	return ownerOf(repo)
}

// repo is the game repository: the one named, the one CFAS runs for, or the nearest
// one from the current folder.
func (c cli) repo(named string) (string, error) {
	if named != "" {
		return findRepo(named)
	}
	if st, err := running(c.ctx); err == nil {
		return st.Repo, nil
	}
	return findRepo(".")
}

// humanFlags parses a human command's --as (and any flags added to fs) and returns
// the caller and the remaining arguments.
func (c cli) humanFlags(fs *flag.FlagSet, args []string) (string, []string, bool) {
	fs.SetOutput(io.Discard)
	as := fs.String("as", "", "act as this human")
	if fs.Parse(args) != nil {
		return "", nil, false
	}
	who, err := c.user(*as)
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return "", nil, false
	}
	return who, fs.Args(), true
}

// engine runs the engine control commands: priority, round and turn.
func (c cli) engine(cmd string, args []string) int {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	now := fs.Bool("now", false, "emergency stop")
	var sub []string // round and turn take their subcommand before the flags: round abort --now
	if cmd != "priority" && len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		sub, args = args[:1], args[1:]
	}
	who, rest, ok := c.humanFlags(fs, args)
	if !ok {
		fmt.Fprint(c.stderr, usage)
		return 1
	}
	rest = append(sub, rest...)
	action, reason := "", ""
	switch {
	case cmd == "priority" && len(rest) == 1 && (rest[0] == "user" || rest[0] == "agents"):
		action = "priority-" + rest[0]
	case cmd == "round" && slices.Equal(rest, []string{"run"}) && !*now:
		action = "run"
	case cmd == "round" && slices.Equal(rest, []string{"abort"}):
		action = map[bool]string{false: "abort", true: "stop"}[*now]
	case cmd == "turn" && len(rest) > 0 && rest[0] == "end":
		action, reason = "end-turn", strings.Join(rest[1:], " ")
	default:
		fmt.Fprint(c.stderr, usage)
		return 1
	}
	msg, err := engineControl(c.ctx, c.validator, who, action, reason)
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return exitFor(err)
	}
	fmt.Fprintln(c.stdout, msg)
	return 0
}

// mode runs approval <mode> and testing <mode>, the policies a human switches at runtime.
func (c cli) mode(cmd string, args []string) int {
	who, rest, ok := c.humanFlags(flag.NewFlagSet(cmd, flag.ContinueOnError), args)
	if !ok || len(rest) != 1 || !slices.Contains(modes[cmd], rest[0]) {
		fmt.Fprint(c.stderr, usage)
		return 1
	}
	msg, err := modeControl(c.ctx, c.client, c.validator, who, cmd+"-"+rest[0])
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return exitFor(err)
	}
	fmt.Fprintln(c.stdout, msg)
	return 0
}

// modes are the modes of each policy a human switches at runtime (§5.6, §5.8).
var modes = map[string][]string{
	"approval": {"manual", "balanced", "auto", "custom"},
	"testing":  {"strict", "balanced", "custom"},
}

// modeControl runs approval-<mode> through workreg or testing-<mode> through
// validator, as the human as, shared by the CLI and the monitor.
func modeControl(ctx context.Context, w *workreg.ClientWithResponses, v *validator.ClientWithResponses, as, action string) (string, error) {
	policy, mode, _ := strings.Cut(action, "-")
	if policy == "approval" {
		r, err := w.SetApprovalWithResponse(ctx, &workreg.SetApprovalParams{XCfasParticipant: workreg.Participant(as)}, workreg.SetApprovalJSONRequestBody{Mode: workreg.ApprovalMode(mode)})
		if err != nil {
			return "", err
		}
		if r.JSON200 == nil {
			return "", refusal{r.StatusCode(), r.Body}
		}
		return "Approval: " + mode + ".", nil
	}
	r, err := v.SetTestingWithResponse(ctx, &validator.SetTestingParams{XCfasParticipant: as}, validator.SetTestingJSONRequestBody{Mode: validator.TestingMode(mode)})
	if err != nil {
		return "", err
	}
	if r.JSON200 == nil {
		return "", refusal{r.StatusCode(), r.Body}
	}
	return "Testing: " + mode + ".", nil
}

var taskID = regexp.MustCompile(`^T[0-9]+$`)

// task finds the task a human command names: a task ID, or the one active task of an
// agent (by name or ID) in one of states, which are tried in order.
func (c cli) task(target string, states ...workreg.TaskState) (workreg.Task, error) {
	if taskID.MatchString(target) {
		r, err := c.client.GetTaskWithResponse(c.ctx, target)
		if err != nil {
			return workreg.Task{}, err
		}
		if r.JSON200 == nil {
			return workreg.Task{}, refusal{r.StatusCode(), r.Body}
		}
		return *r.JSON200, nil
	}
	people, err := c.client.ListParticipantsWithResponse(c.ctx)
	if err != nil {
		return workreg.Task{}, err
	}
	if people.JSON200 == nil {
		return workreg.Task{}, refusal{people.StatusCode(), people.Body}
	}
	i := slices.IndexFunc(*people.JSON200, func(p workreg.ParticipantRecord) bool {
		return string(p.Id) == target || p.Bound && deref(p.Name) == target
	})
	if i < 0 {
		return workreg.Task{}, fmt.Errorf("no task %s and no agent named %s", target, target)
	}
	owner := (*people.JSON200)[i].Id
	active := true
	tasks, err := c.client.ListTasksWithResponse(c.ctx, &workreg.ListTasksParams{Active: &active})
	if err != nil {
		return workreg.Task{}, err
	}
	if tasks.JSON200 == nil {
		return workreg.Task{}, refusal{tasks.StatusCode(), tasks.Body}
	}
	for _, state := range states {
		var found []workreg.Task
		for _, t := range *tasks.JSON200 {
			if t.Owner == owner && (state == "" || t.State == state) {
				found = append(found, t)
			}
		}
		switch len(found) {
		case 0:
			continue
		case 1:
			return found[0], nil
		}
		var ids []string
		for _, t := range found {
			ids = append(ids, t.Id)
		}
		return workreg.Task{}, fmt.Errorf("%s has several tasks (%s): name the task", target, strings.Join(ids, ", "))
	}
	return workreg.Task{}, fmt.Errorf("%s has no %s task", target, states[0])
}

// decide runs approve, reject and answer, the task decisions made as the user
// (§5.8, §5.10). approve takes several targets; the others take one and the text.
func (c cli) decide(cmd string, args []string) int {
	who, rest, ok := c.humanFlags(flag.NewFlagSet(cmd, flag.ContinueOnError), args)
	if !ok || len(rest) == 0 || cmd != "approve" && len(rest) < 2 {
		fmt.Fprint(c.stderr, usage)
		return 1
	}
	targets, text := rest, ""
	if cmd != "approve" {
		targets, text = rest[:1], strings.Join(rest[1:], " ")
	}
	code := 0
	for _, target := range targets {
		msg, err := c.decideOne(cmd, target, workreg.Participant(who), text)
		if err != nil {
			fmt.Fprintln(c.stderr, err)
			code = max(code, exitFor(err))
			continue
		}
		fmt.Fprintln(c.stdout, msg)
	}
	return code
}

func (c cli) decideOne(cmd, target string, as workreg.Participant, text string) (string, error) {
	state := workreg.TaskStateAwaitingApproval
	if cmd == "answer" {
		state = workreg.TaskStateBlocked
	}
	t, err := c.task(target, state)
	if err != nil {
		return "", err
	}
	switch cmd {
	case "approve":
		r, err := c.client.ApproveTaskWithResponse(c.ctx, t.Id, &workreg.ApproveTaskParams{XCfasParticipant: as})
		if err != nil {
			return "", err
		}
		if r.JSON200 == nil {
			return "", refusal{r.StatusCode(), r.Body}
		}
		return fmt.Sprintf("Approved %s: committed %s.", t.Id, deref(r.JSON200.Commit)), nil
	case "reject":
		r, err := c.client.RejectTaskWithResponse(c.ctx, t.Id, &workreg.RejectTaskParams{XCfasParticipant: as}, workreg.RejectTaskJSONRequestBody{Feedback: text})
		if err != nil {
			return "", err
		}
		if r.JSON200 == nil {
			return "", refusal{r.StatusCode(), r.Body}
		}
		return fmt.Sprintf("Rejected %s; its agent picks up your feedback.", t.Id), nil
	}
	r, err := c.client.UnblockWithResponse(c.ctx, t.Id, &workreg.UnblockParams{XCfasParticipant: as}, answerBody(t, text))
	if err != nil {
		return "", err
	}
	if r.JSON200 == nil {
		return "", refusal{r.StatusCode(), r.Body}
	}
	return fmt.Sprintf("Answered %s; its agent continues.", t.Id), nil
}

func answerBody(t workreg.Task, text string) workreg.UnblockJSONRequestBody {
	body := workreg.UnblockJSONRequestBody{Answer: &text}
	if text == "retry" && t.Blocker != nil {
		body.RetryBudget = t.Blocker.RetryBudget
	}
	return body
}

// review shows what approving a task commits: its summary, its turn report and the
// diff of exactly the files approve stages (§5.8).
func (c cli) review(args []string) int {
	fs := flag.NewFlagSet("review", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	repoFlag := fs.String("repo", "", "game repository")
	if fs.Parse(args) != nil || fs.NArg() != 1 {
		fmt.Fprint(c.stderr, usage)
		return 1
	}
	fail := func(err error) int {
		fmt.Fprintln(c.stderr, err)
		return exitFor(err)
	}
	repo, err := c.repo(*repoFlag)
	if err != nil {
		return fail(err)
	}
	t, err := c.task(fs.Arg(0), workreg.TaskStateAwaitingApproval, "")
	if err != nil {
		return fail(err)
	}
	fmt.Fprintf(c.stdout, "%s · %s · %s · %s\n", t.Id, agentview.TaskLabel(t.Issue, t.Title), t.Owner, t.State)
	if ci := t.CommitInfo; ci != nil {
		fmt.Fprintf(c.stdout, "\n%s\n", strings.TrimRight(ci.Message, "\n"))
	}
	if res, err := c.validator.GetResultWithResponse(c.ctx, t.Id, &validator.GetResultParams{}); err == nil && res.JSON200 != nil && res.JSON200.Turn != nil {
		turn := res.JSON200.Turn
		verdict := "failed"
		if turn.Passed {
			verdict = "passed"
		}
		fmt.Fprintf(c.stdout, "\nTurn report (%s, %s): %s\n", verdict, deref(res.JSON200.TestRef), turn.Report)
		for _, e := range turn.Evidence {
			fmt.Fprintf(c.stdout, "  evidence: %s/evidence/%s\n", strings.TrimSuffix(or(c.getenv("VALIDATOR_URL"), "http://127.0.0.1:7420"), "/"), e)
		}
	}
	audit, err := c.client.AuditWithResponse(c.ctx, &workreg.AuditParams{Task: &t.Id})
	if err != nil {
		return fail(err)
	}
	if audit.JSON200 == nil {
		return fail(refusal{audit.StatusCode(), audit.Body})
	}
	var own []string
	for _, f := range audit.JSON200.Files {
		if f.Status == workreg.Owned && f.Task != nil && f.Task.Id == t.Id {
			own = append(own, f.Path)
		} else {
			fmt.Fprintf(c.stdout, "not committed with it (%s): %s\n", f.Status, f.Path)
		}
	}
	if len(own) == 0 {
		fmt.Fprintln(c.stdout, "\nNo changed files.")
		return 0
	}
	fmt.Fprintln(c.stdout)
	diff, err := diffFiles(c.ctx, repo, own)
	if err != nil {
		return fail(err)
	}
	c.stdout.Write(diff)
	return 0
}

// diffFiles is the diff of files against HEAD, new untracked files included, without
// touching the index.
func diffFiles(ctx context.Context, repo string, files []string) ([]byte, error) {
	git := func(ok func(int) bool, args ...string) ([]byte, error) {
		out, err := exec.CommandContext(ctx, "git", append([]string{"-C", repo}, args...)...).Output()
		var exit *exec.ExitError
		if errors.As(err, &exit) && ok(exit.ExitCode()) {
			err = nil
		}
		return out, err
	}
	zero := func(int) bool { return false }
	tracked, err := git(zero, append([]string{"diff", "HEAD", "--"}, files...)...)
	if err != nil {
		return nil, fmt.Errorf("git diff: %w", err)
	}
	untracked, err := git(zero, append([]string{"ls-files", "--others", "--exclude-standard", "-z", "--"}, files...)...)
	if err != nil {
		return nil, fmt.Errorf("git ls-files: %w", err)
	}
	for _, f := range strings.Split(strings.TrimSuffix(string(untracked), "\x00"), "\x00") {
		if f == "" {
			continue
		}
		// --no-index exits 1 when the files differ, which a new file always does.
		added, err := git(func(code int) bool { return code == 1 }, "diff", "--no-index", "--", "/dev/null", f)
		if err != nil {
			return nil, fmt.Errorf("git diff %s: %w", f, err)
		}
		tracked = append(tracked, added...)
	}
	return bytes.TrimLeft(tracked, "\n"), nil
}
