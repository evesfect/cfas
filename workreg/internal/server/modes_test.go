package server_test

import (
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/evesfect/cfas/workreg/internal/api"
	"github.com/evesfect/cfas/workreg/internal/config"
)

// newEnvWith starts a server with cfg's workreg section changed by change.
func newEnvWith(t *testing.T, change func(*config.Workreg)) env {
	t.Helper()
	c := cfg
	c.Workreg.Approval = config.Policy{Mode: "manual"}
	change(&c.Workreg)
	return startWith(t, c, filepath.Join(t.TempDir(), "workreg.db"), newRepo(t), 2*time.Second)
}

func TestClaimIssueOrTitle(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		issues string
		issue  *int
		title  string
		status int
		label  string // the issue or title the task carries
	}{
		{"required: an issue", "required", ptr(7), "", 201, "#7"},
		{"required: a title is not enough", "required", nil, "jump", 400, ""},
		{"optional: an issue", "optional", ptr(7), "", 201, "#7"},
		{"optional: a title", "optional", nil, " jump buffer ", 201, "jump buffer"},
		{"optional: neither", "optional", nil, "", 400, ""},
		{"optional: not a positive issue", "optional", ptr(0), "jump", 400, ""},
	} {
		e := newEnvWith(t, func(w *config.Workreg) { w.Issues = tc.issues })
		r, err := e.client.ClaimTaskWithResponse(ctx, &api.ClaimTaskParams{XCfasParticipant: as("claude:1")},
			api.ClaimTaskJSONRequestBody{Issue: tc.issue, Title: &tc.title, Systems: &[]string{"ui"}})
		if err != nil || r.StatusCode() != tc.status {
			t.Errorf("%s: %v %d %s", tc.name, err, r.StatusCode(), r.Body)
			continue
		}
		if r.JSON201 == nil {
			continue
		}
		label := deref(r.JSON201.Title)
		if r.JSON201.Issue != nil {
			label = "#" + strconv.Itoa(*r.JSON201.Issue)
		}
		if label != tc.label {
			t.Errorf("%s: task named %q, want %q", tc.name, label, tc.label)
		}
	}
}

func TestApprovalModes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		mode       string
		skip       *string
		state      api.TaskState // after the pass is published
		approvedBy string        // "" while it waits
	}{
		{"manual waits", "manual", nil, api.TaskStateAwaitingApproval, ""},
		{"manual waits whatever the agent says", "manual", ptr("tiny fix"), api.TaskStateAwaitingApproval, ""},
		{"auto commits", "auto", nil, api.TaskStateDone, "service:workreg"},
		{"balanced waits when the agent asks", "balanced", nil, api.TaskStateAwaitingApproval, ""},
		{"balanced commits when the agent skips", "balanced", ptr("renames a private field"), api.TaskStateDone, "service:workreg"},
		{"balanced: a blank reason is no skip", "balanced", ptr("  "), api.TaskStateAwaitingApproval, ""},
		{"custom commits when the agent skips", "custom", ptr("the rule allows it"), api.TaskStateDone, "service:workreg"},
	} {
		e := newEnvWith(t, func(w *config.Workreg) { w.Approval = config.Policy{Mode: tc.mode, Rule: "x"} })
		claim(t, e, "claude:1", 1, "ui")
		writeFile(t, e.repo, "Assets/UI/Menu.cs", "menu")
		if got := passTurn(t, e, "T1", "claude:1", tc.skip); got.State != tc.state {
			t.Errorf("%s: state %s, want %s", tc.name, got.State, tc.state)
			continue
		}
		wantWake := api.WaitResultReasonApproval
		if tc.state == api.TaskStateDone {
			wantWake = api.WaitResultReasonDone
		}
		if w := wait(t, e, "T1"); w.JSON200 == nil || w.JSON200.Reason != wantWake {
			t.Errorf("%s: wait %s, want %s", tc.name, w.Body, wantWake)
		}
		h, _ := e.client.TaskHistoryWithResponse(ctx, "T1")
		var attention bool
		var approvedBy, skip string
		for _, ev := range *h.JSON200 {
			attention = attention || ev.Attention
			if d, err := ev.Data.AsTaskApprovedData(); err == nil && ev.Type == "task.approved" {
				approvedBy = string(d.ApprovedBy)
			}
			if d, err := ev.Data.AsTaskStateChangedData(); err == nil && ev.Type == "task.state_changed" && d.To == api.TaskStateAwaitingApproval {
				skip = deref(d.SkipApproval)
			}
		}
		if approvedBy != tc.approvedBy || attention != (tc.approvedBy == "") || skip != deref(tc.skip) {
			t.Errorf("%s: approved by %q, attention %v, recorded skip %q", tc.name, approvedBy, attention, skip)
		}
	}
}

func TestApprovalWakeIsReturnedOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 50*time.Millisecond)
	claim(t, e, "claude:1", 1, "ui")
	writeFile(t, e.repo, "Assets/UI/Menu.cs", "menu")
	toAwaitingApproval(t, e, "T1", "claude:1")
	if w := wait(t, e, "T1"); w.JSON200 == nil || w.JSON200.Reason != api.WaitResultReasonApproval || !strings.Contains(w.JSON200.Next, "workreg wait T1") {
		t.Fatalf("first wait: %s", w.Body)
	}
	if w := wait(t, e, "T1"); w.StatusCode() != 204 {
		t.Errorf("second wait: %d %s, want no change until the user decides", w.StatusCode(), w.Body)
	}
}

func TestFailedCommitWithoutUserWaitsForApproval(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, func(w *config.Workreg) { w.Approval = config.Policy{Mode: "auto"} })
	claim(t, e, "claude:1", 1, "ui") // no changed files: nothing to commit
	if got := passTurn(t, e, "T1", "claude:1", nil); got.State != api.TaskStateAwaitingApproval {
		t.Fatalf("state %s, want awaiting-approval", got.State)
	}
	if w := wait(t, e, "T1"); w.JSON200 == nil || w.JSON200.Reason != api.WaitResultReasonApproval {
		t.Errorf("wait: %s", w.Body)
	}
	h, _ := e.client.TaskHistoryWithResponse(ctx, "T1")
	last := (*h.JSON200)[len(*h.JSON200)-1]
	if d, err := last.Data.AsTaskCommitFailedData(); err != nil || last.Type != "task.commit_failed" || !last.Attention || !strings.Contains(d.Error, "no changed files") {
		t.Errorf("last event: %s %v %+v", last.Type, last.Attention, d)
	}
}

func TestOnlyValidatorPassesOnAnApprovalChoice(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	claim(t, e, "claude:1", 1, "ui")
	r, err := e.client.ChangeStateWithResponse(ctx, "T1", &api.ChangeStateParams{XCfasParticipant: as("claude:1")},
		api.ChangeStateJSONRequestBody{State: api.TaskStateBlocked, SkipApproval: ptr("trust me")})
	if err != nil || r.StatusCode() != 403 {
		t.Errorf("agent sending skipApproval: %v %d", err, r.StatusCode())
	}
}

func TestPassWithoutTurn(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	claim(t, e, "claude:1", 1, "ui")
	describe(t, e, "T1", "claude:1")
	setState(t, e, "T1", "claude:1", api.TaskStateAwaitingTest)
	pass := api.ChangeStateJSONRequestBody{State: api.TaskStateAwaitingApproval, Ref: ptr("validator round 1"), TurnPublication: ptr("1:T1")}
	if r, _ := e.client.ChangeStateWithResponse(ctx, "T1", &api.ChangeStateParams{XCfasParticipant: as("claude:1")}, pass); r.StatusCode() != 403 {
		t.Errorf("agent passing its own task: %d", r.StatusCode())
	}
	for i := range 2 { // a retried publication is idempotent
		r, err := e.client.ChangeStateWithResponse(ctx, "T1", &api.ChangeStateParams{XCfasParticipant: as("service:validator")}, pass)
		if err != nil || r.JSON200 == nil || r.JSON200.State != api.TaskStateAwaitingApproval || deref(r.JSON200.TestRef) != "validator round 1" {
			t.Errorf("publication %d: %v %s", i, err, r.Body)
		}
	}
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}
	return *p
}

func TestSetApproval(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		by     string
		rule   string // the custom rule in cfas.yaml
		mode   api.ApprovalMode
		status int
	}{
		{"a human switches to auto", "human:eve", "", api.Auto, 200},
		{"a human switches to custom with a rule", "human:eve", "ask for scenes", api.Custom, 200},
		{"custom without a rule is refused", "human:eve", "", api.Custom, 400},
		{"an agent is refused", "claude:1", "", api.Auto, 400},
	} {
		db, repo := filepath.Join(t.TempDir(), "workreg.db"), newRepo(t)
		c := cfg
		c.Workreg.Approval = config.Policy{Mode: "manual", Rule: tc.rule}
		e := startWith(t, c, db, repo, time.Second)
		var saved []string
		e.srv.SaveApproval = func(mode string) error { saved = append(saved, mode); return nil }
		r, err := e.client.SetApprovalWithResponse(ctx, &api.SetApprovalParams{XCfasParticipant: as(tc.by)}, api.SetApprovalJSONRequestBody{Mode: tc.mode})
		if err != nil || r.StatusCode() != tc.status {
			t.Errorf("%s: %v %d %s", tc.name, err, r.StatusCode(), r.Body)
			continue
		}
		want, wantSaved := api.Manual, ""
		if tc.status == 200 {
			want, wantSaved = tc.mode, string(tc.mode)
		}
		// The switch is written to cfas.yaml, so it outlives a restart.
		if got := strings.Join(saved, ","); got != wantSaved {
			t.Errorf("%s: saved %q, want %q", tc.name, got, wantSaved)
		}
		p, err := e.client.ListProjectsWithResponse(ctx)
		if err != nil || p.JSON200 == nil || (*p.JSON200)[0].Approval.Mode != want {
			t.Errorf("%s: %v %s, want %s", tc.name, err, p.Body, want)
		}
	}
	t.Run("a failed write keeps the mode", func(t *testing.T) {
		t.Parallel()
		e := newEnv(t)
		e.srv.SaveApproval = func(string) error { return errors.New("read-only") }
		if r, _ := e.client.SetApprovalWithResponse(ctx, &api.SetApprovalParams{XCfasParticipant: as("human:eve")}, api.SetApprovalJSONRequestBody{Mode: api.Auto}); r.StatusCode() != 500 {
			t.Errorf("status %d", r.StatusCode())
		}
		if p, _ := e.client.ListProjectsWithResponse(ctx); (*p.JSON200)[0].Approval.Mode == api.Auto {
			t.Error("mode switched without being saved")
		}
	})
}

func TestSwitchedApprovalAppliesToTheNextPass(t *testing.T) {
	t.Parallel()
	e := newEnvWith(t, func(w *config.Workreg) {})
	if r, err := e.client.SetApprovalWithResponse(ctx, &api.SetApprovalParams{XCfasParticipant: as("human:eve")}, api.SetApprovalJSONRequestBody{Mode: api.Auto}); err != nil || r.StatusCode() != 200 {
		t.Fatalf("set approval: %v %s", err, r.Body)
	}
	claim(t, e, "claude:1", 1, "ui")
	writeFile(t, e.repo, "Assets/UI/Menu.cs", "menu")
	if got := passTurn(t, e, "T1", "claude:1", nil); got.State != api.TaskStateDone {
		t.Errorf("state %s, want done under auto", got.State)
	}
}
