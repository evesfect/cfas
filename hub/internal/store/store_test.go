package store

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/evesfect/unity-orchestration/hub/internal/api"
)

var (
	defaults = api.Settings{ScrollbackBytes: 1 << 20, Shell: api.Command{"sh"}}
	t0       = time.Unix(1000, 0).UTC()
	ctx      = context.Background()
)

func open(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path, defaults)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func tempDB(t *testing.T) string { return filepath.Join(t.TempDir(), "hub.db") }

func agent(a api.AgentName) *api.AgentName { return &a }

func TestCreateSession(t *testing.T) {
	t.Parallel()
	s := open(t, tempDB(t))
	if _, err := s.UpdateSettings(ctx, api.SettingsUpdate{Owner: ptr("human:eve")}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		rule            string
		kind            api.SessionKind
		agent           *api.AgentName
		name            string
		wantParticipant string
		wantName        string
	}{
		{"a Claude session is claude:<id>", api.Agent, agent(api.Claude), "", "claude:1", "claude:1"},
		{"a Codex session is codex:<id>", api.Agent, agent(api.Codex), "", "codex:2", "codex:2"},
		{"a shell session runs as the owner", api.Shell, nil, "", "human:eve", "human:eve"},
		{"a given name is kept", api.Agent, agent(api.Claude), "ui work", "claude:4", "ui work"},
	} {
		got, err := s.CreateSession(ctx, tc.kind, tc.agent, tc.name, api.Conpty, t0)
		if err != nil {
			t.Fatalf("%s: %v", tc.rule, err)
		}
		if got.Participant != tc.wantParticipant || got.Name != tc.wantName || got.State != api.Running || got.Terminal != api.Conpty {
			t.Errorf("%s: got participant %q name %q state %q terminal %q", tc.rule, got.Participant, got.Name, got.State, got.Terminal)
		}
	}
}

func TestCreateSessionRejects(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		rule  string
		kind  api.SessionKind
		agent *api.AgentName
	}{
		{"a shell session needs the owner set", api.Shell, nil},
		{"an agent session needs an agent", api.Agent, nil},
		{"a shell session has no agent", api.Shell, agent(api.Claude)},
	} {
		s := open(t, tempDB(t))
		if _, err := s.CreateSession(ctx, tc.kind, tc.agent, "", api.Unix, t0); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err = %v, want ErrInvalid", tc.rule, err)
		}
	}
}

func TestSessionIDsAreNeverReused(t *testing.T) {
	t.Parallel()
	path := tempDB(t)
	s := open(t, path)
	first, _ := s.CreateSession(ctx, api.Agent, agent(api.Claude), "", api.Unix, t0)
	s.Close()
	s = open(t, path)
	second, err := s.CreateSession(ctx, api.Agent, agent(api.Claude), "", api.Unix, t0)
	if err != nil {
		t.Fatal(err)
	}
	if second.Id <= first.Id || second.Participant == first.Participant {
		t.Errorf("second session %d (%s) after %d (%s)", second.Id, second.Participant, first.Id, first.Participant)
	}
}

func TestRenameSurvivesRestart(t *testing.T) {
	t.Parallel()
	path := tempDB(t)
	s := open(t, path)
	created, _ := s.CreateSession(ctx, api.Agent, agent(api.Claude), "", api.Unix, t0)
	if _, err := s.Rename(ctx, created.Id, "combat"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Rename(ctx, 99, "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("rename of an unknown session: err = %v", err)
	}
	s.Close()
	got, err := open(t, path).Session(ctx, created.Id)
	if err != nil || got.Name != "combat" {
		t.Errorf("after restart: %+v, %v", got, err)
	}
}

func TestEndAndCrashRunning(t *testing.T) {
	t.Parallel()
	s := open(t, tempDB(t))
	killed, _ := s.CreateSession(ctx, api.Agent, agent(api.Claude), "", api.Unix, t0)
	running, _ := s.CreateSession(ctx, api.Agent, agent(api.Codex), "", api.Unix, t0)
	t1 := t0.Add(time.Minute)
	if err := s.End(ctx, killed.Id, api.Exited, nil, t1); err != nil {
		t.Fatal(err)
	}
	if err := s.CrashRunning(ctx, t1.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		rule  string
		id    int64
		state api.SessionState
		ended time.Time
	}{
		{"an ended session keeps its state", killed.Id, api.Exited, t1},
		{"a session still running at start is crashed", running.Id, api.Crashed, t1.Add(time.Minute)},
	} {
		got, _ := s.Session(ctx, tc.id)
		if got.State != tc.state || got.EndedAt == nil || !got.EndedAt.Equal(tc.ended) {
			t.Errorf("%s: state %q ended %v", tc.rule, got.State, got.EndedAt)
		}
	}
}

func TestSettings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		rule    string
		update  api.SettingsUpdate
		want    api.Settings
		invalid bool
	}{
		{"nothing set gives the defaults", api.SettingsUpdate{}, defaults, false},
		{"the owner is a human participant", api.SettingsUpdate{Owner: ptr("human:eve")}, api.Settings{Owner: "human:eve", ScrollbackBytes: 1 << 20, Shell: api.Command{"sh"}}, false},
		{"an agent cannot be the owner", api.SettingsUpdate{Owner: ptr("claude:1")}, api.Settings{}, true},
		{"the owner needs a name", api.SettingsUpdate{Owner: ptr("human:")}, api.Settings{}, true},
		{"scrollback is changed alone", api.SettingsUpdate{ScrollbackBytes: ptr(4096)}, api.Settings{ScrollbackBytes: 4096, Shell: api.Command{"sh"}}, false},
		{"scrollback must be positive", api.SettingsUpdate{ScrollbackBytes: ptr(0)}, api.Settings{}, true},
		{"the shell is a program and its arguments", api.SettingsUpdate{Shell: ptr(api.Command{"bash", "--login", "-i"})}, api.Settings{ScrollbackBytes: 1 << 20, Shell: api.Command{"bash", "--login", "-i"}}, false},
		{"the shell needs a program", api.SettingsUpdate{Shell: ptr(api.Command{})}, api.Settings{}, true},
		{"the shell has no empty arguments", api.SettingsUpdate{Shell: ptr(api.Command{"bash", ""})}, api.Settings{}, true},
		{"the GitHub Project is a Project URL", api.SettingsUpdate{GithubProject: ptr("https://github.com/users/eve/projects/3")}, api.Settings{ScrollbackBytes: 1 << 20, Shell: api.Command{"sh"}, GithubProject: "https://github.com/users/eve/projects/3"}, false},
		{"the GitHub Project can be cleared", api.SettingsUpdate{GithubProject: ptr("")}, defaults, false},
		{"the GitHub Project must be a Project URL", api.SettingsUpdate{GithubProject: ptr("https://github.com/eve/game")}, api.Settings{}, true},
	} {
		path := tempDB(t)
		s := open(t, path)
		_, err := s.UpdateSettings(ctx, tc.update)
		if tc.invalid {
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("%s: err = %v, want ErrInvalid", tc.rule, err)
			}
			continue
		}
		s.Close()
		got, err := open(t, path).Settings(ctx)
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: after restart got %+v, %v; want %+v", tc.rule, got, err, tc.want)
		}
	}
}

func TestAssignmentsSurviveRestart(t *testing.T) {
	t.Parallel()
	path := tempDB(t)
	s := open(t, path)
	a, _ := s.CreateSession(ctx, api.Agent, agent(api.Claude), "", api.Unix, t0)
	b, _ := s.CreateSession(ctx, api.Agent, agent(api.Codex), "", api.Unix, t0)
	for _, issue := range []int{12, 14} {
		if err := s.Assign(ctx, a.Id, issue, t0); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Assign(ctx, 99, 1, t0); !errors.Is(err, ErrNotFound) {
		t.Errorf("assigning an unknown session: err = %v, want ErrNotFound", err)
	}
	s.Close()
	s = open(t, path)
	for _, tc := range []struct {
		rule string
		id   int64
		want *int
	}{
		{"a session shows the issue it was assigned last", a.Id, ptr(14)},
		{"a session never assigned shows no issue", b.Id, nil},
	} {
		got, err := s.Session(ctx, tc.id)
		if err != nil || !reflect.DeepEqual(got.Issue, tc.want) {
			t.Errorf("%s: got %v, %v; want %v", tc.rule, got.Issue, err, tc.want)
		}
	}
}

func TestCursorSurvivesRestart(t *testing.T) {
	t.Parallel()
	path := tempDB(t)
	s := open(t, path)
	if got, err := s.Cursor(ctx, "workreg"); got != 0 || err != nil {
		t.Errorf("a new cursor: got %d, %v; want 0", got, err)
	}
	for _, seq := range []int64{5, 9} {
		if err := s.SetCursor(ctx, "workreg", seq); err != nil {
			t.Fatal(err)
		}
	}
	s.Close()
	if got, err := open(t, path).Cursor(ctx, "workreg"); got != 9 || err != nil {
		t.Errorf("after restart: got %d, %v; want 9", got, err)
	}
}
