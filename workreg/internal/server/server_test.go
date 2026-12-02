package server_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/evesfect/unity-orchestration/workreg/internal/api"
	"github.com/evesfect/unity-orchestration/workreg/internal/config"
	"github.com/evesfect/unity-orchestration/workreg/internal/server"
	"github.com/evesfect/unity-orchestration/workreg/internal/store"
)

var cfg = config.Config{
	Project: "game",
	Workreg: config.Workreg{Systems: map[string][]string{
		"combat": {"Assets/Game/Combat/**"},
		"ui":     {"Assets/Game/UI/**", "Assets/UI/**"},
	}},
}

var clock = func() time.Time { return time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC) }

type env struct {
	client *api.ClientWithResponses
	url    string
}

// start serves a store at dbPath and returns a client for it; the server and store close with the test.
func start(t *testing.T, dbPath string) env {
	t.Helper()
	s, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.Handler(s, cfg, clock))
	t.Cleanup(func() { srv.Close(); s.Close() })
	c, err := api.NewClientWithResponses(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return env{client: c, url: srv.URL}
}

func newEnv(t *testing.T) env {
	t.Helper()
	return start(t, filepath.Join(t.TempDir(), "workreg.db"))
}

func as(p string) api.Participant { return api.Participant(p) }

func claim(t *testing.T, e env, owner string, issue int, systems ...string) api.Task {
	t.Helper()
	r, err := e.client.ClaimTaskWithResponse(context.Background(), &api.ClaimTaskParams{XOrchParticipant: as(owner)},
		api.ClaimTaskJSONRequestBody{Issue: issue, Systems: &systems})
	if err != nil || r.JSON201 == nil {
		t.Fatalf("claim: %v %s", err, body(r))
	}
	return *r.JSON201
}

func setState(t *testing.T, e env, id string, to api.TaskState) *api.ChangeStateResponse {
	t.Helper()
	r, err := e.client.ChangeStateWithResponse(context.Background(), id, &api.ChangeStateParams{XOrchParticipant: as("human:eve")},
		api.ChangeStateJSONRequestBody{State: to})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func body(r interface{ StatusCode() int }) string {
	if r == nil {
		return "<nil>"
	}
	return http.StatusText(r.StatusCode())
}

func errorCode(t *testing.T, raw []byte) api.ErrorErrorCode {
	t.Helper()
	var e api.Error
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatalf("not an Error body: %s", raw)
	}
	return e.Error.Code
}

func TestListProjects(t *testing.T) {
	t.Parallel()
	r, err := newEnv(t).client.ListProjectsWithResponse(context.Background())
	if err != nil || r.JSON200 == nil || len(*r.JSON200) != 1 || (*r.JSON200)[0].Name != "game" {
		t.Fatalf("got %v %s", err, r.Body)
	}
}

func TestClaimExpandsSystems(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	task := claim(t, e, "claude:1", 12, "ui")
	if task.Id != "T1" || task.State != api.TaskStateImplementing || task.Owner != "claude:1" || task.Project != "game" || task.Issue != 12 {
		t.Fatalf("task = %+v", task)
	}
	var globs []string
	for _, s := range task.Scope {
		if s.Mode != api.Write || s.System == nil || *s.System != "ui" {
			t.Errorf("scope entry %+v: want mode write, system ui", s)
		}
		globs = append(globs, s.Glob)
	}
	if !slices.Equal(globs, []string{"Assets/Game/UI/**", "Assets/UI/**"}) {
		t.Errorf("globs = %v", globs)
	}
	h, err := e.client.TaskHistoryWithResponse(context.Background(), "T1")
	if err != nil || h.JSON200 == nil || len(*h.JSON200) != 1 || (*h.JSON200)[0].Type != "task.claimed" {
		t.Fatalf("history after claim: %v %s", err, h.Body)
	}
}

func TestClaimRejectsBadRequests(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	unknown := []string{"audio"}
	r, err := e.client.ClaimTaskWithResponse(context.Background(), &api.ClaimTaskParams{XOrchParticipant: as("claude:1")},
		api.ClaimTaskJSONRequestBody{Issue: 1, Systems: &unknown})
	if err != nil || r.StatusCode() != 400 || errorCode(t, r.Body) != api.ErrorErrorCodeBadRequest {
		t.Errorf("unknown system: %v %d %s", err, r.StatusCode(), r.Body)
	}
	bad, err := e.client.ClaimTaskWithResponse(context.Background(), &api.ClaimTaskParams{XOrchParticipant: as("bot:1")},
		api.ClaimTaskJSONRequestBody{Issue: 1, Systems: &[]string{"ui"}})
	if err != nil || bad.StatusCode() != 400 || errorCode(t, bad.Body) != api.ErrorErrorCodeBadRequest {
		t.Errorf("malformed participant: %v %d %s", err, bad.StatusCode(), bad.Body)
	}
	resp, err := http.Post(e.url+"/tasks", "application/json", strings.NewReader(`{"issue":1,"systems":["ui"]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var missing api.Error
	if resp.StatusCode != 400 || json.NewDecoder(resp.Body).Decode(&missing) != nil || missing.Error.Code != api.ErrorErrorCodeBadRequest {
		t.Errorf("missing participant header: status %d, code %q", resp.StatusCode, missing.Error.Code)
	}
}

func TestGetTask(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	claim(t, e, "claude:1", 12, "ui")
	if r, err := e.client.GetTaskWithResponse(context.Background(), "T1"); err != nil || r.JSON200 == nil || r.JSON200.Id != "T1" {
		t.Errorf("T1: %v %s", err, r.Body)
	}
	if r, err := e.client.GetTaskWithResponse(context.Background(), "T9"); err != nil || r.StatusCode() != 404 || errorCode(t, r.Body) != api.ErrorErrorCodeNotFound {
		t.Errorf("T9: %v %d %s", err, r.StatusCode(), r.Body)
	}
}

func TestListTasksFilters(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	claim(t, e, "claude:1", 1, "ui")
	claim(t, e, "codex:1", 2, "combat")
	claim(t, e, "claude:1", 3, "combat")
	r, err := e.client.ReleaseTaskWithResponse(context.Background(), "T3", &api.ReleaseTaskParams{XOrchParticipant: as("human:eve")}, api.ReleaseTaskJSONRequestBody{})
	if err != nil || r.JSON200 == nil {
		t.Fatalf("release T3: %v %s", err, r.Body)
	}
	for name, tc := range map[string]struct {
		params api.ListTasksParams
		want   []string
	}{
		"all":         {api.ListTasksParams{}, []string{"T1", "T2", "T3"}},
		"active":      {api.ListTasksParams{Active: ptr(true)}, []string{"T1", "T2"}},
		"mine":        {api.ListTasksParams{Mine: ptr(true), XOrchParticipant: ptr(api.ParticipantOptional("claude:1"))}, []string{"T1", "T3"}},
		"mine+active": {api.ListTasksParams{Active: ptr(true), Mine: ptr(true), XOrchParticipant: ptr(api.ParticipantOptional("claude:1"))}, []string{"T1"}},
	} {
		r, err := e.client.ListTasksWithResponse(context.Background(), &tc.params)
		if err != nil || r.JSON200 == nil {
			t.Fatalf("%s: %v %s", name, err, r.Body)
		}
		var ids []string
		for _, task := range *r.JSON200 {
			ids = append(ids, task.Id)
		}
		if !slices.Equal(ids, tc.want) {
			t.Errorf("%s: got %v, want %v", name, ids, tc.want)
		}
	}
	if r, err := e.client.ListTasksWithResponse(context.Background(), &api.ListTasksParams{Mine: ptr(true)}); err != nil || r.StatusCode() != 400 {
		t.Errorf("mine without participant: %v %d", err, r.StatusCode())
	}
}

func TestChangeState(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	claim(t, e, "claude:1", 12, "ui")

	if r := setState(t, e, "T1", api.TaskStateBlocked); r.JSON200 == nil || r.JSON200.State != api.TaskStateBlocked {
		t.Fatalf("implementing → blocked: %d %s", r.StatusCode(), r.Body)
	}
	if r := setState(t, e, "T1", api.TaskStateDone); r.StatusCode() != 409 || errorCode(t, r.Body) != api.ErrorErrorCodeInvalidTransition {
		t.Errorf("blocked → done: %d %s", r.StatusCode(), r.Body)
	}
	setState(t, e, "T1", api.TaskStateImplementing)
	if r := setState(t, e, "T1", api.TaskStateAwaitingTest); r.StatusCode() != 409 || errorCode(t, r.Body) != api.ErrorErrorCodeCommitInfoRequired {
		t.Errorf("awaiting-test without commit info: %d %s", r.StatusCode(), r.Body)
	}
	if r := setState(t, e, "T9", api.TaskStateBlocked); r.StatusCode() != 404 {
		t.Errorf("unknown task: %d", r.StatusCode())
	}

	h, err := e.client.TaskHistoryWithResponse(context.Background(), "T1")
	if err != nil || h.JSON200 == nil || len(*h.JSON200) != 3 {
		t.Fatalf("history: %v %s", err, h.Body)
	}
	changed, err := (*h.JSON200)[1].Data.AsTaskStateChangedData()
	if err != nil || (*h.JSON200)[1].Type != "task.state_changed" || changed.From != api.TaskStateImplementing || changed.To != api.TaskStateBlocked {
		t.Errorf("first state change event: %+v %v", changed, err)
	}
}

func TestRelease(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	claim(t, e, "claude:1", 12, "ui")
	bad, err := e.client.ReleaseTaskWithResponse(context.Background(), "T1", &api.ReleaseTaskParams{XOrchParticipant: as("bot:1")}, api.ReleaseTaskJSONRequestBody{})
	if err != nil || bad.StatusCode() != 400 || errorCode(t, bad.Body) != api.ErrorErrorCodeBadRequest {
		t.Fatalf("malformed participant: %v %d %s", err, bad.StatusCode(), bad.Body)
	}
	r, err := e.client.ReleaseTaskWithResponse(context.Background(), "T1", &api.ReleaseTaskParams{XOrchParticipant: as("human:eve")}, api.ReleaseTaskJSONRequestBody{})
	if err != nil || r.JSON200 == nil || r.JSON200.State != api.TaskStateReleased {
		t.Fatalf("release: %v %s", err, r.Body)
	}
	h, _ := e.client.TaskHistoryWithResponse(context.Background(), "T1")
	last := (*h.JSON200)[len(*h.JSON200)-1]
	if released, err := last.Data.AsTaskReleasedData(); err != nil || last.Type != "task.released" || released.Reverted {
		t.Errorf("last event: %s %+v %v", last.Type, released, err)
	}
	again, err := e.client.ReleaseTaskWithResponse(context.Background(), "T1", &api.ReleaseTaskParams{XOrchParticipant: as("human:eve")}, api.ReleaseTaskJSONRequestBody{})
	if err != nil || again.StatusCode() != 409 {
		t.Errorf("releasing a released task: %v %d", err, again.StatusCode())
	}
}

func TestTaskHistoryUnknownTask(t *testing.T) {
	t.Parallel()
	if r, err := newEnv(t).client.TaskHistoryWithResponse(context.Background(), "T1"); err != nil || r.StatusCode() != 404 {
		t.Errorf("got %v %d", err, r.StatusCode())
	}
}

func TestEventsReplayThenLive(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	claim(t, e, "claude:1", 1, "ui")
	claim(t, e, "claude:2", 2, "combat")

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second) // fails a hung stream instead of blocking forever
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", e.url+"/events?since=1", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	lines := bufio.NewScanner(resp.Body)
	next := func() api.Event {
		t.Helper()
		for lines.Scan() {
			if data, ok := strings.CutPrefix(lines.Text(), "data: "); ok {
				var ev api.Event
				if err := json.Unmarshal([]byte(data), &ev); err != nil {
					t.Fatal(err)
				}
				return ev
			}
		}
		t.Fatalf("stream ended: %v", lines.Err())
		return api.Event{}
	}

	if ev := next(); ev.Seq != 2 || *ev.Task != "T2" {
		t.Fatalf("replayed event: seq %d task %v", ev.Seq, ev.Task)
	}
	claim(t, e, "claude:3", 3, "ui")
	if ev := next(); ev.Seq != 3 || *ev.Task != "T3" || ev.Type != "task.claimed" {
		t.Fatalf("live event: seq %d task %v type %s", ev.Seq, ev.Task, ev.Type)
	}
}

func TestStateSurvivesRestart(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "workreg.db")
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(server.Handler(s, cfg, clock))
	first, _ := api.NewClientWithResponses(srv.URL)
	if r, err := first.ClaimTaskWithResponse(context.Background(), &api.ClaimTaskParams{XOrchParticipant: as("claude:1")},
		api.ClaimTaskJSONRequestBody{Issue: 1, Systems: &[]string{"ui"}}); err != nil || r.JSON201 == nil {
		t.Fatalf("claim: %v", err)
	}
	srv.Close()
	s.Close()

	e := start(t, path)
	setState(t, e, "T1", api.TaskStateBlocked)
	task := claim(t, e, "claude:2", 2, "combat")
	if task.Id != "T2" {
		t.Errorf("new task after restart: %s, want T2", task.Id)
	}
	h, err := e.client.TaskHistoryWithResponse(context.Background(), "T1")
	if err != nil || h.JSON200 == nil || len(*h.JSON200) != 2 || (*h.JSON200)[1].Seq != 2 {
		t.Fatalf("history after restart: %v %s", err, h.Body)
	}
}

func ptr[T any](v T) *T { return &v }
