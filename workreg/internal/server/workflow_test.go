package server_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/evesfect/cfas/workreg/internal/api"
)

var ctx = context.Background()

func claimPaths(e env, owner string, issue int, force bool, paths ...string) (*api.ClaimTaskResponse, error) {
	return e.client.ClaimTaskWithResponse(ctx, &api.ClaimTaskParams{XCfasParticipant: as(owner)},
		api.ClaimTaskJSONRequestBody{Issue: issue, Paths: &paths, Force: &force})
}

func describe(t *testing.T, e env, id, by string) *api.DescribeTaskResponse {
	t.Helper()
	r, err := e.client.DescribeTaskWithResponse(ctx, id, &api.DescribeTaskParams{XCfasParticipant: as(by)},
		api.DescribeTaskJSONRequestBody{Type: "feat", Summary: "Add menu", Notes: []string{"Menu opens on Esc", "- Closes on click"}})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// toAwaitingApproval describes a task and moves it through its test turn.
func toAwaitingApproval(t *testing.T, e env, id, by string) {
	t.Helper()
	describe(t, e, id, by)
	for _, s := range []api.TaskState{api.TaskStateAwaitingTest, api.TaskStateTesting} {
		if r := setState(t, e, id, "service:validator", s); r.JSON200 == nil {
			t.Fatalf("%s → %s: %s", id, s, r.Body)
		}
	}
	r, err := e.client.ChangeStateWithResponse(ctx, id, &api.ChangeStateParams{XCfasParticipant: as("service:validator")},
		api.ChangeStateJSONRequestBody{State: api.TaskStateAwaitingApproval, Ref: ptr("round 1, turn 1")})
	if err != nil || r.JSON200 == nil {
		t.Fatalf("→ awaiting-approval: %v %s", err, r.Body)
	}
}

func wait(t *testing.T, e env, id string) *api.WaitForTaskResponse {
	t.Helper()
	r, err := e.client.WaitForTaskWithResponse(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestClaimConflicts(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	claim(t, e, "claude:1", 1, "ui")

	r, err := e.client.ClaimTaskWithResponse(ctx, &api.ClaimTaskParams{XCfasParticipant: as("claude:2")},
		api.ClaimTaskJSONRequestBody{Issue: 2, Systems: &[]string{"ui"}})
	if err != nil || r.JSON409 == nil || r.JSON409.Error.Code != api.ConflictErrorErrorCodeConflict ||
		len(r.JSON409.Conflicts) == 0 || r.JSON409.Conflicts[0].Task.Id != "T1" {
		t.Fatalf("overlapping claim: %v %d %s", err, r.StatusCode(), r.Body)
	}
	dry, err := e.client.CheckConflictsWithResponse(ctx, api.CheckConflictsJSONRequestBody{Issue: 2, Paths: &[]string{"Assets/UI/Menu.cs"}})
	if err != nil || dry.JSON200 == nil || len(dry.JSON200.Conflicts) != 1 {
		t.Fatalf("dry run: %v %s", err, dry.Body)
	}
	if l, _ := e.client.ListTasksWithResponse(ctx, &api.ListTasksParams{}); len(*l.JSON200) != 1 {
		t.Errorf("the dry run or refused claim created a task: %d tasks", len(*l.JSON200))
	}
	if r, _ := claimPaths(e, "claude:2", 2, true, "Assets/UI/Menu.cs"); r.StatusCode() != 400 {
		t.Errorf("agent forcing a claim: %d %s", r.StatusCode(), r.Body)
	}
	if r, _ := claimPaths(e, "human:eve", 2, true, "Assets/UI/Menu.cs"); r.JSON201 == nil {
		t.Errorf("human forcing a claim: %d %s", r.StatusCode(), r.Body)
	}
}

func TestExclusivePatternMakesEntryExclusive(t *testing.T) {
	t.Parallel()
	r, err := claimPaths(newEnv(t), "claude:1", 1, false, "Assets/Scenes/Match.unity")
	if err != nil || r.JSON201 == nil || r.JSON201.Scope[0].Mode != api.Exclusive {
		t.Fatalf("got %v %s", err, r.Body)
	}
}

func TestChangeScope(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	claim(t, e, "claude:1", 1, "ui")
	claim(t, e, "claude:2", 2, "combat")
	params := &api.ChangeScopeParams{XCfasParticipant: as("claude:2")}

	r, err := e.client.ChangeScopeWithResponse(ctx, "T2", params,
		api.ChangeScopeJSONRequestBody{Add: &[]api.ScopeEntry{{Glob: "Assets/UI/Menu.cs", Mode: api.Write}}})
	if err != nil || r.JSON409 == nil {
		t.Fatalf("adding another task's path: %v %d %s", err, r.StatusCode(), r.Body)
	}
	r, err = e.client.ChangeScopeWithResponse(ctx, "T2", params, api.ChangeScopeJSONRequestBody{
		Add: &[]api.ScopeEntry{{Glob: "Assets/Tools/**", Mode: api.Write}}, Remove: &[]string{"Assets/Game/Combat/**"}})
	if err != nil || r.JSON200 == nil || len(r.JSON200.Scope) != 1 || r.JSON200.Scope[0].Glob != "Assets/Tools/**" {
		t.Fatalf("add and remove: %v %s", err, r.Body)
	}
	h, _ := e.client.TaskHistoryWithResponse(ctx, "T2")
	if last := (*h.JSON200)[len(*h.JSON200)-1]; last.Type != "task.scope_changed" {
		t.Errorf("last event = %s", last.Type)
	}
}

func TestWriteHolds(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	claim(t, e, "claude:1", 1, "ui")
	claim(t, e, "claude:2", 2, "combat")
	expired, err := e.client.PlaceHoldWithResponse(ctx, &api.PlaceHoldParams{XCfasParticipant: as("human:eve")},
		api.PlaceHoldJSONRequestBody{Paths: []string{"Assets/**"}, Reason: "too late", ExpiresAt: ptr(e.clock.Now())})
	if err != nil || expired.StatusCode() != 400 {
		t.Errorf("hold that has already expired: %v %d", err, expired.StatusCode())
	}
	expires := e.clock.Now().Add(time.Hour)
	placed, err := e.client.PlaceHoldWithResponse(ctx, &api.PlaceHoldParams{XCfasParticipant: as("service:validator")},
		api.PlaceHoldJSONRequestBody{Paths: []string{"Assets/**"}, Reason: "round 1 is compiling", ExpiresAt: &expires, ExemptTasks: &[]string{"T1"}})
	if err != nil || placed.JSON201 == nil {
		t.Fatalf("place hold: %v %s", err, placed.Body)
	}
	check := func(path string) api.HoldCheck {
		t.Helper()
		r, err := e.client.CheckHoldWithResponse(ctx, &api.CheckHoldParams{Path: path})
		if err != nil || r.JSON200 == nil {
			t.Fatalf("check %s: %v %s", path, err, r.Body)
		}
		return *r.JSON200
	}
	for _, tc := range []struct {
		path    string
		allowed bool
	}{
		{"Assets/UI/Menu.cs", true},                              // owner T1 is exempt
		{filepath.Join(e.repo, "Assets", "UI", "Menu.cs"), true}, // absolute path inside the repository
		{"Assets/Game/Combat/Hit.cs", false},                     // owner T2 is not exempt
		{"Assets/Other/File.cs", false},                          // no owner while held
		{"AgentScripts/2/Setup.cs", true},                        // outside the hold
	} {
		if got := check(tc.path); got.Allowed != tc.allowed {
			t.Errorf("%s: allowed = %v, want %v", tc.path, got.Allowed, tc.allowed)
		}
	}
	if c := check("Assets/Game/Combat/Hit.cs"); c.Hold == nil || c.Hold.Id != placed.JSON201.Id || c.Owner == nil || c.Owner.Id != "T2" {
		t.Errorf("refusal details: %+v", c)
	}
	if l, _ := e.client.ListHoldsWithResponse(ctx); len(*l.JSON200) != 1 {
		t.Errorf("holds listed: %d", len(*l.JSON200))
	}

	e.clock.Add(2 * time.Hour)
	if !check("Assets/Game/Combat/Hit.cs").Allowed {
		t.Error("an expired hold still refuses writes")
	}
	untimed, err := e.client.PlaceHoldWithResponse(ctx, &api.PlaceHoldParams{XCfasParticipant: as("service:validator")},
		api.PlaceHoldJSONRequestBody{Paths: []string{"Assets/**"}, Reason: "round 2 waits for its members"})
	if err != nil || untimed.JSON201 == nil {
		t.Fatalf("place a hold without expiry: %v %s", err, untimed.Body)
	}
	e.clock.Add(1000 * time.Hour)
	if check("Assets/Game/Combat/Hit.cs").Allowed {
		t.Error("a hold without expiry stopped refusing writes before it was lifted")
	}
	for _, id := range []string{placed.JSON201.Id, untimed.JSON201.Id} {
		if r, _ := e.client.LiftHoldWithResponse(ctx, id); r.StatusCode() != 204 {
			t.Errorf("lift %s: %d", id, r.StatusCode())
		}
	}
	if r, _ := e.client.LiftHoldWithResponse(ctx, placed.JSON201.Id); r.StatusCode() != 404 {
		t.Errorf("lift twice: %d", r.StatusCode())
	}
	if !check("Assets/Game/Combat/Hit.cs").Allowed {
		t.Error("a lifted hold still refuses writes")
	}
}

func TestOwner(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	claim(t, e, "claude:1", 1, "ui")
	for path, want := range map[string]string{"Assets/UI/Menu.cs": "T1", "Assets/UI/Menu.cs.meta": "T1", "Assets/Audio/a.wav": ""} {
		r, err := e.client.GetOwnerWithResponse(ctx, &api.GetOwnerParams{Path: path})
		if err != nil || r.JSON200 == nil {
			t.Fatal(err)
		}
		got := ""
		if r.JSON200.Owner != nil {
			got = r.JSON200.Owner.Id
		}
		if got != want {
			t.Errorf("owner of %s = %q, want %q", path, got, want)
		}
	}
}

func TestDescribeAudits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	claim(t, e, "claude:1", 1, "ui")
	claim(t, e, "claude:2", 2, "combat")
	writeFile(t, e.repo, "Assets/UI/Menu.cs", "menu")                // in T1's scope
	writeFile(t, e.repo, "Assets/Game/Combat/Hit.cs", "edited by 1") // T2's scope, edited by claude:1
	writeFile(t, e.repo, "Assets/Game/Combat/Own.cs", "T2's work")   // T2's own work
	writeFile(t, e.repo, "Notes.txt", "edited by 1")                 // no scope, edited by claude:1
	writeFile(t, e.repo, "Stray.txt", "nobody knows")                // no scope, no edit record
	// The second record is absolute and differently cased, as Claude Code's hooks may send it.
	for _, p := range []string{"Assets/Game/Combat/Hit.cs", filepath.Join(e.repo, "notes.TXT")} {
		if r, err := e.client.RecordEditWithResponse(ctx, &api.RecordEditParams{XCfasParticipant: as("claude:1")},
			api.RecordEditJSONRequestBody{Path: p}); err != nil || r.StatusCode() != 204 {
			t.Fatalf("record edit %s: %v", p, err)
		}
	}

	bad, err := e.client.DescribeTaskWithResponse(ctx, "T1", &api.DescribeTaskParams{XCfasParticipant: as("claude:1")},
		api.DescribeTaskJSONRequestBody{Type: "chore", Summary: "x", Notes: []string{"x"}})
	if err != nil || bad.StatusCode() != 400 {
		t.Errorf("unknown commit type: %v %d", err, bad.StatusCode())
	}
	r := describe(t, e, "T1", "claude:1")
	if r.JSON200 == nil {
		t.Fatalf("describe: %s", r.Body)
	}
	got := map[string]api.AuditFileStatus{}
	for _, f := range r.JSON200.Audit.Files {
		got[f.Path] = f.Status
	}
	want := map[string]api.AuditFileStatus{
		"Assets/UI/Menu.cs": api.Owned, "Assets/Game/Combat/Hit.cs": api.Foreign, "Notes.txt": api.Owned, "Stray.txt": api.Unattributed,
	}
	if len(got) != len(want) {
		t.Errorf("audit files = %v, want %v", got, want)
	}
	for path, status := range want {
		if got[path] != status {
			t.Errorf("%s: %q, want %q", path, got[path], status)
		}
	}
	if s := setState(t, e, "T1", "claude:1", api.TaskStateAwaitingTest); s.JSON200 == nil {
		t.Errorf("awaiting-test after describe: %s", s.Body)
	}
}

func TestQuestionAndAnswer(t *testing.T) {
	t.Parallel()
	e := newEnv(t, 100*time.Millisecond) // the last wait must answer "no change yet"
	claim(t, e, "claude:1", 1, "ui")
	b, err := e.client.BlockWithResponse(ctx, "T1", &api.BlockParams{XCfasParticipant: as("claude:1")},
		api.BlockJSONRequestBody{Question: ptr("How long is the cooldown?")})
	if err != nil || b.JSON200 == nil || b.JSON200.State != api.TaskStateBlocked {
		t.Fatalf("question: %v %s", err, b.Body)
	}
	h, _ := e.client.TaskHistoryWithResponse(ctx, "T1")
	if last := (*h.JSON200)[len(*h.JSON200)-1]; last.Type != "task.blocked" || !last.Attention {
		t.Errorf("question event: %s attention=%v", last.Type, last.Attention)
	}
	answer := api.UnblockJSONRequestBody{Answer: ptr("Use 0.5s")}
	if r, _ := e.client.UnblockWithResponse(ctx, "T1", &api.UnblockParams{XCfasParticipant: as("claude:1")}, answer); r.StatusCode() != 400 {
		t.Errorf("agent answering: %d", r.StatusCode())
	}
	if r, _ := e.client.UnblockWithResponse(ctx, "T1", &api.UnblockParams{XCfasParticipant: as("human:eve")}, answer); r.JSON200 == nil {
		t.Fatalf("human answering: %s", r.Body)
	}
	if w := wait(t, e, "T1"); w.JSON200 == nil || w.JSON200.Reason != api.WaitResultReasonAnswered || w.JSON200.Next != "Use 0.5s" {
		t.Fatalf("wait: %d %s", w.StatusCode(), w.Body)
	}
	if w := wait(t, e, "T1"); w.StatusCode() != 204 {
		t.Errorf("a second wait returned %d; the answer must wake the agent once", w.StatusCode())
	}
}

func TestWaitReturnsQuicklyAfterTransition(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	claim(t, e, "claude:1", 1, "ui")
	describe(t, e, "T1", "claude:1")
	for _, to := range []api.TaskState{api.TaskStateAwaitingTest, api.TaskStateImplementing, api.TaskStateAwaitingTest} {
		if r := setState(t, e, "T1", "claude:1", to); r.JSON200 == nil {
			t.Fatalf("plain transition to %s: %d %s", to, r.StatusCode(), r.Body)
		}
	}

	done := make(chan *api.WaitForTaskResponse)
	go func() {
		r, _ := e.client.WaitForTaskWithResponse(ctx, "T1")
		done <- r
	}()
	setState(t, e, "T1", "service:validator", api.TaskStateTesting)
	moved := time.Now()
	select {
	case r := <-done:
		if r == nil || r.JSON200 == nil || r.JSON200.Reason != api.WaitResultReasonTesting || !strings.Contains(r.JSON200.Next, "validator done T1") {
			t.Fatalf("wait result: %+v", r)
		}
		if d := time.Since(moved); d > time.Second {
			t.Errorf("wait returned %s after the transition, want within 1s", d)
		}
	case <-time.After(5 * time.Second): // fails a hung wait instead of blocking the test run
		t.Fatal("wait did not return")
	}
}

func TestWaitSurvivesRestart(t *testing.T) {
	t.Parallel()
	dir, repo := t.TempDir(), newRepo(t)
	first := start(t, filepath.Join(dir, "workreg.db"), repo, 2*time.Second)
	claim(t, first, "claude:1", 1, "ui")
	describe(t, first, "T1", "claude:1")
	setState(t, first, "T1", "claude:1", api.TaskStateAwaitingTest)
	setState(t, first, "T1", "service:validator", api.TaskStateFailed)

	second := start(t, filepath.Join(dir, "workreg.db"), repo, 2*time.Second)
	if w := wait(t, second, "T1"); w.JSON200 == nil || w.JSON200.Reason != api.WaitResultReasonFailed || !strings.Contains(w.JSON200.Next, "validator result T1") {
		t.Fatalf("wait after restart: %d %s", w.StatusCode(), w.Body)
	}
}

func TestApproveCommitsExactlyTaskFiles(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	claim(t, e, "claude:1", 12, "ui")
	claim(t, e, "claude:2", 13, "combat")
	writeFile(t, e.repo, "Assets/UI/Menu.cs", "menu")
	writeFile(t, e.repo, "Assets/UI/Menu.cs.meta", "guid")
	writeFile(t, e.repo, "Assets/Game/Combat/Hit.cs", "T2's work")
	writeFile(t, e.repo, "README.md", "unowned change")
	writeFile(t, e.repo, "Staged.txt", "a human's staged change")
	gitRun(t, e.repo, "add", "Staged.txt")
	toAwaitingApproval(t, e, "T1", "claude:1")

	for _, p := range []string{"claude:1", "service:validator"} {
		if r, _ := e.client.ApproveTaskWithResponse(ctx, "T1", &api.ApproveTaskParams{XCfasParticipant: as(p)}); r.StatusCode() != 400 {
			t.Errorf("%s approving: %d", p, r.StatusCode())
		}
	}
	r, err := e.client.ApproveTaskWithResponse(ctx, "T1", &api.ApproveTaskParams{XCfasParticipant: as("human:eve")})
	if err != nil || r.JSON200 == nil || r.JSON200.State != api.TaskStateDone || r.JSON200.Commit == nil {
		t.Fatalf("approve: %v %d %s", err, r.StatusCode(), r.Body)
	}
	hash := *r.JSON200.Commit
	files := strings.Fields(gitRun(t, e.repo, "show", "--name-only", "--format=", hash))
	if !slices.Equal(files, []string{"Assets/UI/Menu.cs", "Assets/UI/Menu.cs.meta"}) {
		t.Errorf("committed files = %v", files)
	}
	wantMsg := "feat(ui): Add menu (#12)\n\n- Menu opens on Esc\n- Closes on click\n\nIssue: #12\nTask: T1\nAgent: claude:1\nTested: round 1, turn 1\nApproved-by: human:eve\n"
	if msg := gitRun(t, e.repo, "log", "-1", "--format=%B"); strings.TrimRight(msg, "\n") != strings.TrimRight(wantMsg, "\n") {
		t.Errorf("message:\n%s\nwant:\n%s", msg, wantMsg)
	}
	if status := gitRun(t, e.repo, "status", "--porcelain", "--untracked-files=all"); !strings.Contains(status, "A  Staged.txt") ||
		!strings.Contains(status, " M README.md") || !strings.Contains(status, "?? Assets/Game/Combat/Hit.cs") {
		t.Errorf("other changes after approve:\n%s", status)
	}
	if w := wait(t, e, "T1"); w.JSON200 == nil || w.JSON200.Reason != api.WaitResultReasonDone {
		t.Errorf("wait after approve: %s", w.Body)
	}
	h, _ := e.client.TaskHistoryWithResponse(ctx, "T1")
	attention := map[string]bool{}
	for _, ev := range *h.JSON200 {
		if d, err := ev.Data.AsTaskStateChangedData(); err == nil && ev.Type == "task.state_changed" {
			attention[string(d.To)] = ev.Attention
		}
		if ev.Type == "task.approved" {
			attention["approved"] = ev.Attention
		}
	}
	if !attention["awaiting-approval"] || attention["approved"] || attention["testing"] {
		t.Errorf("attention flags: %v; only reaching awaiting-approval needs a human (§3.5)", attention)
	}
}

func TestRejectWakesWithFeedback(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	claim(t, e, "claude:1", 1, "ui")
	writeFile(t, e.repo, "Assets/UI/Menu.cs", "menu")
	toAwaitingApproval(t, e, "T1", "claude:1")
	feedback := api.RejectTaskJSONRequestBody{Feedback: "The menu must close on Esc too."}
	if r, _ := e.client.RejectTaskWithResponse(ctx, "T1", &api.RejectTaskParams{XCfasParticipant: as("claude:1")}, feedback); r.StatusCode() != 400 {
		t.Errorf("agent rejecting: %d", r.StatusCode())
	}
	if r, _ := e.client.RejectTaskWithResponse(ctx, "T1", &api.RejectTaskParams{XCfasParticipant: as("human:eve")}, feedback); r.JSON200 == nil || r.JSON200.State != api.TaskStateFailed {
		t.Fatalf("human rejecting: %s", r.Body)
	}
	if w := wait(t, e, "T1"); w.JSON200 == nil || w.JSON200.Reason != api.WaitResultReasonFailed || w.JSON200.Next != feedback.Feedback {
		t.Errorf("wait after reject: %s", w.Body)
	}
}

func TestReleaseRevertsTaskFiles(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	writeFile(t, e.repo, "Assets/UI/Old.cs", "committed")
	gitRun(t, e.repo, "add", "-A")
	gitRun(t, e.repo, "commit", "-q", "-m", "old")
	claim(t, e, "claude:1", 1, "ui")
	claim(t, e, "claude:2", 2, "audio")
	writeFile(t, e.repo, "Assets/UI/Old.cs", "changed by T1")
	writeFile(t, e.repo, "Assets/UI/New.cs", "new in T1")
	writeFile(t, e.repo, "Assets/Audio/Kept.cs", "T2 keeps this")
	writeFile(t, e.repo, "Assets/Game/Combat/Other.cs", "not a task's")

	r, err := e.client.ReleaseTaskWithResponse(ctx, "T1", &api.ReleaseTaskParams{XCfasParticipant: as("human:eve")}, api.ReleaseTaskJSONRequestBody{})
	if err != nil || r.JSON200 == nil {
		t.Fatalf("release T1: %v %s", err, r.Body)
	}
	keep := true
	if r, _ := e.client.ReleaseTaskWithResponse(ctx, "T2", &api.ReleaseTaskParams{XCfasParticipant: as("human:eve")}, api.ReleaseTaskJSONRequestBody{KeepFiles: &keep}); r.JSON200 == nil {
		t.Fatalf("release T2 keeping files: %s", r.Body)
	}
	status := strings.TrimSpace(gitRun(t, e.repo, "status", "--porcelain", "--untracked-files=all"))
	if want := "?? Assets/Audio/Kept.cs\n?? Assets/Game/Combat/Other.cs"; status != want {
		t.Errorf("status after releases:\n%s\nwant:\n%s", status, want)
	}
}

func TestRecover(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	claim(t, e, "claude:1", 1, "ui")
	to := api.RecoverTaskJSONRequestBody{To: ptr("codex:4")}
	if r, _ := e.client.RecoverTaskWithResponse(ctx, "T1", &api.RecoverTaskParams{XCfasParticipant: as("claude:2")}, to); r.StatusCode() != 400 {
		t.Errorf("agent recovering: %d", r.StatusCode())
	}
	r, err := e.client.RecoverTaskWithResponse(ctx, "T1", &api.RecoverTaskParams{XCfasParticipant: as("human:eve")}, to)
	if err != nil || r.JSON200 == nil || r.JSON200.Owner != "codex:4" {
		t.Fatalf("recover to codex:4: %v %s", err, r.Body)
	}
	h, _ := e.client.TaskHistoryWithResponse(ctx, "T1")
	last := (*h.JSON200)[len(*h.JSON200)-1]
	if d, err := last.Data.AsTaskRecoveredData(); err != nil || last.Type != "task.recovered" || d.From != "claude:1" || d.To != "codex:4" {
		t.Errorf("recover event: %s %+v %v", last.Type, d, err)
	}
	writeFile(t, e.repo, "Assets/UI/Menu.cs", "half done")
	r, err = e.client.RecoverTaskWithResponse(ctx, "T1", &api.RecoverTaskParams{XCfasParticipant: as("human:eve")}, api.RecoverTaskJSONRequestBody{Release: ptr(true)})
	if err != nil || r.JSON200 == nil || r.JSON200.State != api.TaskStateReleased {
		t.Fatalf("recover by release: %v %s", err, r.Body)
	}
	if _, err := os.Stat(filepath.Join(e.repo, "Assets", "UI", "Menu.cs")); !os.IsNotExist(err) {
		t.Errorf("released task's new file still exists: %v", err)
	}
}

func TestStaleSweep(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	claim(t, e, "claude:1", 1, "ui")
	e.clock.Add(7 * time.Hour) // past staleAfterHours (6)
	if err := e.srv.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if task, _ := e.client.GetTaskWithResponse(ctx, "T1"); !task.JSON200.Stale {
		t.Fatal("untouched task is not stale")
	}
	h, _ := e.client.TaskHistoryWithResponse(ctx, "T1")
	if last := (*h.JSON200)[len(*h.JSON200)-1]; last.Type != "task.stale" || !last.Attention {
		t.Errorf("stale event: %s", last.Type)
	}

	writeFile(t, e.repo, "Assets/UI/Menu.cs", "new work")
	now := e.clock.Now()
	if err := os.Chtimes(filepath.Join(e.repo, "Assets", "UI", "Menu.cs"), now, now); err != nil {
		t.Fatal(err)
	}
	if err := e.srv.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if task, _ := e.client.GetTaskWithResponse(ctx, "T1"); task.JSON200.Stale {
		t.Error("task is still stale after a file in its scope changed")
	}
}
