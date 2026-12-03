package store

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/evesfect/cfas/hub/internal/api"
)

var ctx = context.Background()

func open(t *testing.T, path string) *Store {
	t.Helper()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func tempDB(t *testing.T) string { return filepath.Join(t.TempDir(), "hub.db") }

func TestSettings(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		rule    string
		update  api.SettingsUpdate
		want    api.Settings
		invalid bool
	}{
		{"nothing set gives no owner", api.SettingsUpdate{}, api.Settings{}, false},
		{"the owner is a human participant", api.SettingsUpdate{Owner: ptr("human:eve")}, api.Settings{Owner: "human:eve"}, false},
		{"an agent cannot be the owner", api.SettingsUpdate{Owner: ptr("claude:1")}, api.Settings{}, true},
		{"the owner needs a name", api.SettingsUpdate{Owner: ptr("human:")}, api.Settings{}, true},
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

func TestUpgradeFromV3DropsSessions(t *testing.T) {
	t.Parallel()
	path := tempDB(t)
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range migrations[:3] {
		if _, err := db.Exec(m); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{
		`PRAGMA user_version = 3`,
		`INSERT INTO sessions (kind, agent, name, participant, state, terminal, created_at) VALUES ('agent', 'claude', 'claude:1', 'claude:1', 'running', 'conpty', '')`,
		`INSERT INTO assignments (session_id, issue, assigned_at) VALUES (1, 12, '')`,
		`INSERT INTO settings (key, value) VALUES ('owner', 'human:eve'), ('scrollbackBytes', '4096'), ('shell', '["sh"]')`,
		`INSERT INTO github_projects (owner, org, number, title, url) VALUES ('eve', 0, 1, 'Game', 'u')`,
		`INSERT INTO sync_cursor (service, seq) VALUES ('workreg', 9)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	s := open(t, path)
	for _, tc := range []struct {
		rule  string
		query string
		want  string
	}{
		{"the sessions table is dropped", `SELECT count(*) FROM sqlite_master WHERE name = 'sessions'`, "0"},
		{"the assignments table is dropped", `SELECT count(*) FROM sqlite_master WHERE name = 'assignments'`, "0"},
		{"the terminal settings are dropped", `SELECT group_concat(key) FROM settings`, "owner"},
		{"the owner is kept", `SELECT value FROM settings WHERE key = 'owner'`, "human:eve"},
		{"added Projects are kept", `SELECT count(*) FROM github_projects`, "1"},
		{"the sync cursor is kept", `SELECT seq FROM sync_cursor WHERE service = 'workreg'`, "9"},
	} {
		var got string
		if err := s.db.QueryRow(tc.query).Scan(&got); err != nil || got != tc.want {
			t.Errorf("%s: got %q, %v; want %q", tc.rule, got, err, tc.want)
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

func ref(owner string, org bool, number int) api.GitHubProjectRef {
	return api.GitHubProjectRef{Owner: owner, Org: org, Number: number, Title: "Game", Url: "https://github.com/users/eve/projects/1"}
}

func TestProjectsSurviveRestart(t *testing.T) {
	t.Parallel()
	path := tempDB(t)
	s := open(t, path)
	if list, err := s.Projects(ctx); len(list) != 0 || err != nil {
		t.Errorf("no Project is added at first: %+v, %v", list, err)
	}
	a, err := s.AddProject(ctx, ref("eve", false, 1))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := s.AddProject(ctx, ref("eve", true, 1))
	for _, tc := range []struct {
		rule string
		ref  api.GitHubProjectRef
		want error
	}{
		{"a Project is added once", ref("eve", false, 1), ErrConflict},
		{"an organization's Project is not the user's of the same name", ref("eve", true, 2), nil},
	} {
		if _, err := s.AddProject(ctx, tc.ref); !errors.Is(err, tc.want) {
			t.Errorf("%s: err = %v, want %v", tc.rule, err, tc.want)
		}
	}
	field := int64(7)
	if _, err := s.UpdateProject(ctx, a.Id, api.GitHubProjectUpdate{StatusField: &field, StatusMap: &api.StatusMap{"done": "opt-done"}}); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveProject(ctx, b.Id); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoveProject(ctx, b.Id); !errors.Is(err, ErrNotFound) {
		t.Errorf("removing a removed Project: err = %v, want ErrNotFound", err)
	}
	s.Close()
	s = open(t, path)
	list, err := s.Projects(ctx)
	if err != nil || len(list) != 2 || list[0].Id != a.Id || deref(list[0].StatusField) != 7 || list[0].StatusMap["done"] != "opt-done" || list[0].Title != "Game" {
		t.Errorf("after restart: %+v, %v", list, err)
	}
	if _, err := s.Project(ctx, b.Id); !errors.Is(err, ErrNotFound) {
		t.Errorf("a removed Project: err = %v, want ErrNotFound", err)
	}
}

func TestUpdateProject(t *testing.T) {
	t.Parallel()
	f7, f8 := int64(7), int64(8)
	mapped := api.StatusMap{"done": "opt-done", "testing": "opt-test"}
	for _, tc := range []struct {
		rule      string
		update    api.GitHubProjectUpdate
		wantField *int64
		wantMap   api.StatusMap
		invalid   bool
	}{
		{"nothing changes", api.GitHubProjectUpdate{}, &f7, mapped, false},
		{"the mapping is replaced whole", api.GitHubProjectUpdate{StatusMap: &api.StatusMap{"released": "opt-ready"}}, &f7, api.StatusMap{"released": "opt-ready"}, false},
		{"the mapping can be emptied", api.GitHubProjectUpdate{StatusMap: &api.StatusMap{}}, &f7, api.StatusMap{}, false},
		{"choosing another field clears the mapping", api.GitHubProjectUpdate{StatusField: &f8}, &f8, api.StatusMap{}, false},
		{"choosing the same field keeps the mapping", api.GitHubProjectUpdate{StatusField: &f7}, &f7, mapped, false},
		{"another field with a mapping takes both", api.GitHubProjectUpdate{StatusField: &f8, StatusMap: &api.StatusMap{"done": "opt-x"}}, &f8, api.StatusMap{"done": "opt-x"}, false},
		{"a mapping key is a task state", api.GitHubProjectUpdate{StatusMap: &api.StatusMap{"shipped": "opt-done"}}, nil, nil, true},
		{"a mapped column is an option ID", api.GitHubProjectUpdate{StatusMap: &api.StatusMap{"done": ""}}, nil, nil, true},
	} {
		s := open(t, tempDB(t))
		p, _ := s.AddProject(ctx, ref("eve", false, 1))
		if _, err := s.UpdateProject(ctx, p.Id, api.GitHubProjectUpdate{StatusField: &f7, StatusMap: &mapped}); err != nil {
			t.Fatal(err)
		}
		got, err := s.UpdateProject(ctx, p.Id, tc.update)
		if tc.invalid {
			if !errors.Is(err, ErrInvalid) {
				t.Errorf("%s: err = %v, want ErrInvalid", tc.rule, err)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got.StatusField, tc.wantField) || !reflect.DeepEqual(got.StatusMap, tc.wantMap) {
			t.Errorf("%s: got field %v map %v, %v; want %v %v", tc.rule, deref(got.StatusField), got.StatusMap, err, deref(tc.wantField), tc.wantMap)
		}
	}
	s := open(t, tempDB(t))
	if _, err := s.UpdateProject(ctx, 99, api.GitHubProjectUpdate{}); !errors.Is(err, ErrNotFound) {
		t.Errorf("an unknown Project: err = %v, want ErrNotFound", err)
	}
	p, _ := s.AddProject(ctx, ref("eve", false, 1))
	if _, err := s.UpdateProject(ctx, p.Id, api.GitHubProjectUpdate{StatusMap: &api.StatusMap{"done": "opt-done"}}); !errors.Is(err, ErrInvalid) {
		t.Errorf("a mapping needs a field: err = %v, want ErrInvalid", err)
	}
}

func deref[T any](p *T) (v T) {
	if p != nil {
		v = *p
	}
	return v
}
