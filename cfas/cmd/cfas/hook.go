package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/evesfect/cfas/cfas/internal/validator"
	"github.com/evesfect/cfas/cfas/internal/workreg"
)

// payload is the part of a Claude Code or Codex hook payload the hooks read
// (docs/findings/agents.md).
type payload struct {
	NotificationType string `json:"notification_type"`
	SessionID        string `json:"session_id"`
	Cwd              string `json:"cwd"`
	Prompt           string `json:"prompt"`
	ToolName         string `json:"tool_name"`
	ToolInput        struct {
		Command      string `json:"command"`
		FilePath     string `json:"file_path"`
		NotebookPath string `json:"notebook_path"`
	} `json:"tool_input"`
}

// wakePrefix starts the message workreg wait queues to wake a Codex agent
// (workreg's wakePrefix), and taskNotification the message Claude Code wakes an
// agent with when its background wait exits. Neither is the user's reply.
const (
	wakePrefix       = "[cfas wake] "
	taskNotification = "<task-notification>"
)

// hook handles one agent CLI hook event (PLAN.md §6.4) and prints the decision.
// The CLIs treat a failing hook as "allow", so every refusal is an explicit decision.
func (c cli) hook(args []string, stdin io.Reader, validatorURL string) int {
	if len(args) != 2 || (args[0] != string(workreg.Claude) && args[0] != string(workreg.Codex)) {
		fmt.Fprintln(c.stderr, "usage: cfas hook claude|codex prompt|pre-tool|post-tool|stop|permission-request|notification|session-end")
		return 1
	}
	var p payload
	if err := json.NewDecoder(stdin).Decode(&p); err != nil {
		fmt.Fprintln(c.stderr, "hook payload:", err)
		return 1
	}
	h := hookRun{cli: c, kind: args[0], p: p, validatorURL: validatorURL}
	switch args[1] {
	case "prompt":
		return h.prompt()
	case "pre-tool":
		return h.preTool()
	case "post-tool":
		return h.postTool()
	case "stop":
		h.sessionActivity(workreg.Idle)
		return 0
	case "notification":
		a := workreg.NeedsInput
		if h.p.NotificationType == "idle_prompt" {
			a = workreg.Idle
		}
		h.sessionActivity(a)
		return 0
	case "permission-request":
		h.sessionActivity(workreg.NeedsInput)
		return 0
	case "session-end":
		h.sessionActivity(workreg.Gone)
		return 0
	}
	fmt.Fprintf(c.stderr, "unknown hook event %q\n", args[1])
	return 1
}

type hookRun struct {
	cli
	kind, validatorURL string
	p                  payload
}

var errWorkregDown = errors.New("workreg is not running: start CFAS with cfas up")

func (h hookRun) sessionActivity(a workreg.ParticipantActivity) {
	ctx, cancel := context.WithTimeout(h.ctx, time.Second)
	defer cancel()
	h.ctx = ctx
	if who, err := h.participant(); err == nil && who != "" {
		h.reportActivity(who, a)
	}
}

func (h hookRun) reportActivity(who string, a workreg.ParticipantActivity) {
	// Activity is best-effort and must not affect the hook's decision.
	ctx, cancel := context.WithTimeout(h.ctx, time.Second)
	defer cancel()
	_, _ = h.client.SetParticipantActivityWithResponse(ctx, who,
		&workreg.SetParticipantActivityParams{XCfasParticipant: who}, workreg.ActivityReport{Activity: a})
}

// participant is the session's participant: "" for an unregistered session.
func (h hookRun) participant() (string, error) {
	if h.p.SessionID == "" {
		return "", nil
	}
	r, err := h.client.ResolveParticipantWithResponse(h.ctx, &workreg.ResolveParticipantParams{AgentSession: h.kind + "/" + h.p.SessionID})
	switch {
	case err != nil:
		return "", errWorkregDown
	case r.JSON200 != nil:
		return r.JSON200.Id, nil
	case r.StatusCode() == http.StatusNotFound:
		return "", nil
	}
	return "", fmt.Errorf("workreg: %s", r.Body)
}

func (h hookRun) emit(v any) int {
	enc := json.NewEncoder(h.stdout)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return 1
	}
	return 0
}

// block stops a prompt from reaching the model and shows the user why.
func (h hookRun) block(format string, a ...any) int {
	return h.emit(map[string]string{"decision": "block", "reason": fmt.Sprintf(format, a...)})
}

// deny refuses a tool call; the agent sees the reason.
func (h hookRun) deny(format string, a ...any) int {
	return h.emit(map[string]any{"hookSpecificOutput": map[string]string{
		"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": fmt.Sprintf(format, a...)}})
}

// prompt handles UserPromptSubmit: /approve and /reject (Codex: $approve, $reject)
// decide the session's task as the human owner and never reach the model (§5.8);
// any other user reply unblocks the session's blocked tasks (§5.10).
func (h hookRun) prompt() int {
	text := strings.TrimSpace(h.p.Prompt)
	var word, rest string // the first word, split at any whitespace, newlines too
	if f := strings.Fields(text); len(f) > 0 {
		word, rest = f[0], strings.TrimPrefix(text, f[0])
	}
	command := strings.TrimPrefix(strings.TrimPrefix(word, "/"), "$")
	isCommand := command != word && (command == "approve" || command == "reject")
	who, err := h.participant()
	if !isCommand {
		if err != nil || who == "" {
			return 0
		}
		h.reportActivity(who, workreg.Working)
		if strings.HasPrefix(text, wakePrefix) || strings.HasPrefix(text, taskNotification) {
			return 0
		}
		return h.answer(who, h.p.Prompt)
	}
	if err != nil {
		return h.block("%v", err)
	}
	if who == "" {
		return h.block("This session is not registered with CFAS, so it has no task to %s.", command)
	}
	owner, err := ownerOf(h.p.Cwd)
	if err != nil {
		return h.block("%v", err)
	}
	tasks, err := h.tasks(who, workreg.TaskStateAwaitingApproval)
	if err != nil {
		return h.block("%v", err)
	}
	switch len(tasks) {
	case 0:
		return h.block("%s has no task awaiting approval.", who)
	case 1:
	default:
		var ids []string
		for _, t := range tasks {
			ids = append(ids, t.Id)
		}
		return h.block("%s has several tasks awaiting approval (%s): use cfas %s <task>.", who, strings.Join(ids, ", "), command)
	}
	id, as := tasks[0].Id, workreg.Participant(owner)
	if command == "approve" {
		r, err := h.client.ApproveTaskWithResponse(h.ctx, id, &workreg.ApproveTaskParams{XCfasParticipant: as})
		if err != nil {
			return h.block("%v", errWorkregDown)
		}
		if r.JSON200 == nil {
			return h.block("Approving %s failed: %s", id, r.Body)
		}
		return h.block("Approved %s as %s: committed %s.", id, owner, deref(r.JSON200.Commit))
	}
	feedback := strings.TrimSpace(rest)
	if feedback == "" {
		return h.block("Say what to fix: %sreject <feedback>.", word[:1])
	}
	r, err := h.client.RejectTaskWithResponse(h.ctx, id, &workreg.RejectTaskParams{XCfasParticipant: as}, workreg.RejectTaskJSONRequestBody{Feedback: feedback})
	if err != nil {
		return h.block("%v", errWorkregDown)
	}
	if r.JSON200 == nil {
		return h.block("Rejecting %s failed: %s", id, r.Body)
	}
	return h.block("Rejected %s as %s; the agent picks up your feedback.", id, owner)
}

// answer unblocks the participant's blocked tasks with the user's reply as the answer.
// The prompt goes on to the model either way.
func (h hookRun) answer(who, text string) int {
	tasks, err := h.tasks(who, workreg.TaskStateBlocked)
	if err != nil {
		fmt.Fprintln(h.stderr, err)
		return 0
	}
	owner, err := ownerOf(h.p.Cwd)
	if err != nil && len(tasks) > 0 {
		fmt.Fprintln(h.stderr, err)
		return 0
	}
	if text == "retry" && len(tasks) > 1 {
		for _, t := range tasks {
			if t.Blocker != nil && t.Blocker.RetryBudget != nil {
				return h.block("This session has several blocked tasks. Use cfas answer <task> retry to select one.")
			}
		}
	}
	for _, t := range tasks {
		r, err := h.client.UnblockWithResponse(h.ctx, t.Id, &workreg.UnblockParams{XCfasParticipant: workreg.Participant(owner)}, answerBody(t, text))
		if err != nil || r.JSON200 == nil {
			fmt.Fprintf(h.stderr, "unblocking %s: %v %s\n", t.Id, err, bodyOf(r))
		}
	}
	return 0
}

func bodyOf(r *workreg.UnblockResponse) []byte {
	if r == nil {
		return nil
	}
	return r.Body
}

// tasks lists the participant's tasks in a state.
func (h hookRun) tasks(who string, state workreg.TaskState) ([]workreg.Task, error) {
	mine, active := true, true
	r, err := h.client.ListTasksWithResponse(h.ctx, &workreg.ListTasksParams{Mine: &mine, Active: &active, XCfasParticipant: &who})
	if err != nil {
		return nil, errWorkregDown
	}
	if r.JSON200 == nil {
		return nil, fmt.Errorf("workreg: %s", r.Body)
	}
	var out []workreg.Task
	for _, t := range *r.JSON200 {
		if t.State == state {
			out = append(out, t)
		}
	}
	return out, nil
}

// ownerOf reads the human who approves, answers and rejects, from the owner in the
// game repo's cfas.yaml (written by cfas init --owner), as human:<owner>.
func ownerOf(dir string) (string, error) {
	repo, err := findRepo(dir)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(filepath.Join(repo, "cfas.yaml"))
	if err != nil {
		return "", err
	}
	var c struct{ Owner string }
	if err := yaml.Unmarshal(data, &c); err != nil {
		return "", fmt.Errorf("cfas.yaml: %w", err)
	}
	if !humanName.MatchString(c.Owner) {
		return "", errors.New("cfas.yaml: owner must name the human who approves (letters, digits, '.', '_' or '-'); cfas init --owner sets it")
	}
	return "human:" + c.Owner, nil
}

// humanName is workreg's form of a human's name.
var humanName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// forbidden are shell commands an agent must not run (§5.1): git commands that
// change the branch or history, and anything that acts as a human or as CFAS itself.
//
// shortcut: this matches the command text, so a command built in a script or a
// variable gets through; the hook guards well-meaning agents, not a sandbox.
// Upgrade only if agents are seen getting around it.
var forbidden = []struct {
	re  *regexp.Regexp
	why string
}{
	{subcommand("git", "switch|checkout|rebase|stash|reset|commit|push"),
		"never switch, check out, rebase, stash, reset, commit or push: the user commits through /approve"},
	{subcommand("workreg", "approve|reject|release|recover"),
		"only the user approves, rejects, releases or recovers a task"},
	{subcommand("cfas", "approve|reject|answer|priority|round|turn"),
		"only the user approves, rejects or answers, and only the user sets the priority, runs or aborts a round or ends a turn"},
	{regexp.MustCompile(`(?i)(--as[\s=]+|CFAS_ID['"]?\s*=\s*|X-Cfas-Participant:\s*)['"]?human:|\bregister\s+.*--human\b`),
		"agents never act as a human"},
	{regexp.MustCompile(`(?i)\bcfas(\.exe)?\s+hook\b|\bcodex(\.exe)?\s+queue\b`),
		"CFAS's own hooks and wake-ups are not for agents"},
}

// subcommand matches a tool run with one of the subcommands, after any options
// (`git -C dir commit`), and not the same word later in an argument.
func subcommand(tool, names string) *regexp.Regexp {
	return regexp.MustCompile(`(?i)\b` + tool + `(\.exe)?(\s+-\S+(\s+[^-\s]\S*)?)*\s+(` + names + `)\b`)
}

var mentionsUnity = regexp.MustCompile(`(?i)\bunity(\.exe)?\b`)

// preTool handles PreToolUse: forbidden shell commands, the turn check for engine
// commands (§5.6) and the write-hold for file writes (§5.3).
func (h hookRun) preTool() int {
	who, err := h.participant()
	if err != nil || who == "" {
		return 0 // CFAS is not running, or the session takes no part
	}
	h.reportActivity(who, workreg.Working)
	if h.p.ToolName == "Bash" {
		cmd := h.p.ToolInput.Command
		for _, f := range forbidden {
			if f.re.MatchString(cmd) {
				return h.deny("CFAS: %s.", f.why)
			}
		}
		if !mentionsUnity.MatchString(cmd) {
			return 0
		}
		v, err := validator.NewClientWithResponses(h.validatorURL)
		if err != nil {
			return h.deny("CFAS: %v", err)
		}
		r, err := v.CheckTurnWithResponse(h.ctx, &validator.CheckTurnParams{Participant: who, Command: cmd})
		if err != nil || r.JSON200 == nil {
			return h.deny("CFAS: validator cannot check this engine command (%v %s); is validator running?", err, bodyOfAny(r))
		}
		if !r.JSON200.Allowed {
			return h.deny("CFAS: %s.", r.JSON200.Reason)
		}
		return 0
	}
	for _, path := range h.writes() {
		r, err := h.client.CheckHoldWithResponse(h.ctx, &workreg.CheckHoldParams{Path: path})
		if err != nil || r.JSON200 == nil {
			return h.deny("CFAS: workreg cannot check the write-hold on %s.", path)
		}
		if !r.JSON200.Allowed {
			reason := "a write-hold"
			if r.JSON200.Hold != nil {
				reason = r.JSON200.Hold.Reason
			}
			return h.deny("CFAS: %s is held (%s); write it after the hold is lifted.", path, reason)
		}
	}
	return 0
}

func bodyOfAny(r *validator.CheckTurnResponse) []byte {
	if r == nil {
		return nil
	}
	return r.Body
}

// postTool records which files the session wrote, for the audit (§5.2).
func (h hookRun) postTool() int {
	who, err := h.participant()
	if err != nil || who == "" {
		return 0
	}
	h.reportActivity(who, workreg.Working)
	for _, path := range h.writes() {
		r, err := h.client.RecordEditWithResponse(h.ctx, &workreg.RecordEditParams{XCfasParticipant: who}, workreg.RecordEditJSONRequestBody{Path: path})
		if err != nil || r.StatusCode() != http.StatusNoContent {
			fmt.Fprintf(h.stderr, "recording the edit of %s failed\n", path)
		}
	}
	return 0
}

// patchFile is a file line in a Codex apply_patch patch.
var patchFile = regexp.MustCompile(`(?m)^\*\*\* (?:Add File|Update File|Delete File|Move to): (.+?)\s*$`)

// writes are the absolute paths a file tool call writes.
func (h hookRun) writes() []string {
	in := h.p.ToolInput
	var paths []string
	switch h.p.ToolName {
	case "Write", "Edit", "MultiEdit":
		paths = []string{in.FilePath}
	case "NotebookEdit":
		paths = []string{in.NotebookPath}
	case "apply_patch":
		for _, m := range patchFile.FindAllStringSubmatch(in.Command, -1) {
			paths = append(paths, m[1])
		}
	}
	var out []string
	for _, p := range paths {
		if p == "" {
			continue
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(h.p.Cwd, p)
		}
		out = append(out, p)
	}
	return out
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
