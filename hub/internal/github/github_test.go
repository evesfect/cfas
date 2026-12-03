package github

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/evesfect/unity-orchestration/hub/internal/api"
	"github.com/evesfect/unity-orchestration/hub/internal/github/githubtest"
	"github.com/evesfect/unity-orchestration/hub/internal/workreg"
)

var ctx = context.Background()

const status, priority = int64(7), int64(8)

// game is a Project whose Status field holds the team's own columns, beside a Priority field.
var game = githubtest.Project{Owner: "eve", Number: 1, Title: "Game", Fields: []githubtest.Field{
	{ID: status, Name: "Status", Options: []string{"Backlog", "Ready", "In Progress", "Done"}},
	{ID: priority, Name: "Priority", Options: []string{"P0", "P1"}},
}}

var workflow = api.StatusMap{
	"implementing": githubtest.OptionID("In Progress"),
	"done":         githubtest.OptionID("Done"),
	"released":     githubtest.OptionID("Ready"),
}

// added is p as added to the hub, with field holding its columns and m as its mapping.
func added(p githubtest.Project, field int64, m api.StatusMap) api.GitHubProject {
	return api.GitHubProject{Id: 1, Owner: p.Owner, Org: p.Org, Number: p.Number, Title: p.Title, StatusField: &field, StatusMap: m}
}

// gameRepo is a git repository whose origin is the GitHub repository eve/game.
func gameRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/eve/game.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	return dir
}

func fakeConfig(g *githubtest.GitHub) Config {
	return Config{API: g.URL, Token: func() (string, error) { return "test-token", nil }}
}

func connect(t *testing.T, g *githubtest.GitHub) *Client {
	t.Helper()
	c, err := fakeConfig(g).Connect(ctx, gameRepo(t))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestParseRemote(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		remote, owner, repo string
		ok                  bool
	}{
		{"https://github.com/eve/game.git", "eve", "game", true},
		{"https://github.com/eve/game", "eve", "game", true},
		{"git@github.com:eve/game.git", "eve", "game", true},
		{"ssh://git@github.com/eve/game.git", "eve", "game", true},
		{"https://gitlab.com/eve/game.git", "", "", false},
		{"https://github.com/eve", "", "", false},
		{"C:/repos/game", "", "", false},
	} {
		owner, repo, err := ParseRemote(tc.remote)
		if (err == nil) != tc.ok || owner != tc.owner || repo != tc.repo {
			t.Errorf("%q: got %q %q, %v; want %q %q ok=%v", tc.remote, owner, repo, err, tc.owner, tc.repo, tc.ok)
		}
	}
}

func TestConnectNeedsRemoteAndToken(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game")
	noToken := Config{API: g.URL, Token: func() (string, error) { return "", errors.New("no token") }}
	noRemote := t.TempDir()
	exec.Command("git", "-C", noRemote, "init", "-q").Run()
	for _, tc := range []struct {
		rule   string
		config Config
		repo   string
	}{
		{"the game repository has no origin", fakeConfig(g), noRemote},
		{"there is no token", noToken, gameRepo(t)},
	} {
		if _, err := tc.config.Connect(ctx, tc.repo); err == nil {
			t.Errorf("%s: connected", tc.rule)
		}
	}
}

func TestAvailableProjects(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game")
	g.AddProject(game)
	g.AddProject(githubtest.Project{Owner: "acme", Org: true, Number: 4, Title: "Studio"})
	got, err := connect(t, g).AvailableProjects(ctx)
	want := []api.GitHubProjectRef{
		{Owner: "eve", Number: 1, Title: "Game", Url: "https://github.com/users/eve/projects/1"},
		{Owner: "acme", Org: true, Number: 4, Title: "Studio", Url: "https://github.com/orgs/acme/projects/4"},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("the user's and their organizations' Projects: got %+v, %v; want %+v", got, err, want)
	}
}

func TestProject(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game")
	g.AddProject(githubtest.Project{Owner: "acme", Org: true, Number: 4, Title: "Studio"})
	c := connect(t, g)
	got, err := c.Project(ctx, api.GitHubProjectAdd{Owner: "acme", Org: true, Number: 4})
	if want := (api.GitHubProjectRef{Owner: "acme", Org: true, Number: 4, Title: "Studio", Url: "https://github.com/orgs/acme/projects/4"}); err != nil || got != want {
		t.Errorf("got %+v, %v; want %+v", got, err, want)
	}
	if _, err := c.Project(ctx, api.GitHubProjectAdd{Owner: "acme", Number: 4}); err == nil {
		t.Error("a user Project of an organization's name is another Project")
	}
}

func TestFields(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game")
	g.AddProject(game)
	got, err := connect(t, g).Fields(ctx, api.GitHubProject{Owner: "eve", Number: 1})
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, f := range got {
		names = append(names, f.Name)
	}
	if !slices.Equal(names, []string{"Status", "Priority"}) {
		t.Errorf("only single-select fields are listed, in order: %v", names)
	}
	if want := (api.ProjectOption{Id: githubtest.OptionID("In Progress"), Name: "In Progress"}); got[0].Id != status || got[0].Options[2] != want {
		t.Errorf("a field has its ID and options: %+v", got[0])
	}
}

func TestIssues(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game")
	g.AddProject(game)
	g.PageSize(1) // the Project's items take several pages
	g.Add(1, githubtest.Issue{Title: "Dash", Body: "b", Labels: []string{"sys:player"}})
	g.Add(2, githubtest.Issue{Title: "Not in the Project"})
	g.Add(3, githubtest.Issue{Title: "A pull request", PullRequest: true})
	g.Add(4, githubtest.Issue{Title: "In the Project without a column"})
	g.Add(5, githubtest.Issue{Title: "Combat"})
	g.Put(game, 1, map[int64]string{status: "Ready", priority: "P0"})
	g.Put(game, 3, map[int64]string{status: "Done"})
	g.Put(game, 4, map[int64]string{priority: "P1"})
	g.Put(game, 5, map[int64]string{status: "In Progress"})
	type listed map[int]string // issue → column; "" for none
	columns := func(l api.IssueList) listed {
		out := listed{}
		for _, is := range l.Issues {
			out[is.Number] = deref(is.Column)
		}
		return out
	}
	byPriority := added(game, priority, nil)
	noField := added(game, 0, nil)
	noField.StatusField = nil
	for _, tc := range []struct {
		rule        string
		project     *api.GitHubProject
		wantColumns []string
		want        listed
	}{
		{"without a Project every open issue is listed, without a column", nil, []string{}, listed{1: "", 2: "", 4: "", 5: ""}},
		{"a Project lists its issues in their columns", ptr(added(game, status, nil)), game.Fields[0].Options, listed{1: "Ready", 4: "", 5: "In Progress"}},
		{"the column field is the one chosen", &byPriority, game.Fields[1].Options, listed{1: "P0", 4: "P1", 5: ""}},
		{"a Project without a column field lists its issues without columns", &noField, []string{}, listed{1: "", 4: "", 5: ""}},
	} {
		got, err := connect(t, g).Issues(ctx, tc.project)
		if err != nil || !slices.Equal(got.Columns, tc.wantColumns) || !reflect.DeepEqual(columns(got), tc.want) {
			t.Errorf("%s: got columns %v issues %v, %v; want %v %v", tc.rule, got.Columns, columns(got), err, tc.wantColumns, tc.want)
		}
	}
	got, _ := connect(t, g).Issues(ctx, nil)
	want := api.Issue{Number: 1, Title: "Dash", Body: "b", Url: "https://github.com/eve/game/issues/1", Labels: []string{"sys:player"}}
	if last := got.Issues[len(got.Issues)-1]; !reflect.DeepEqual(last, want) {
		t.Errorf("issues come newest first with their fields: last is %+v, want %+v", last, want)
	}
	if _, err := connect(t, g).Issues(ctx, ptr(added(game, 99, nil))); err == nil || !strings.Contains(err.Error(), `"Game"`) {
		t.Errorf("a deleted column field is an error naming the Project: %v", err)
	}
}

func TestSetColumn(t *testing.T) {
	t.Parallel()
	studio := game
	studio.Owner, studio.Org = "acme", true
	gone := api.StatusMap{"done": "opt-Shipped"}
	for _, tc := range []struct {
		rule     string
		game     githubtest.Project
		project  api.GitHubProject
		inBoard  bool
		state    workreg.TaskState
		want     string
		inAfter  bool
		wantFail bool
	}{
		{"a mapped state moves the issue to its column", game, added(game, status, workflow), true, workreg.TaskStateImplementing, "In Progress", true, false},
		{"an organization's Project works the same", studio, added(studio, status, workflow), true, workreg.TaskStateDone, "Done", true, false},
		{"a state not mapped leaves the column", game, added(game, status, workflow), true, workreg.TaskStateTesting, "Backlog", true, false},
		{"an issue outside the Project is not added", game, added(game, status, workflow), false, workreg.TaskStateImplementing, "", false, false},
		{"a Project without a column field is left alone", game, api.GitHubProject{Owner: "eve", Number: 1, StatusMap: api.StatusMap{}}, true, workreg.TaskStateDone, "Backlog", true, false},
		{"a mapped column that was deleted fails", game, added(game, status, gone), true, workreg.TaskStateDone, "Backlog", true, true},
		{"a column field that was deleted fails", game, added(game, 99, workflow), true, workreg.TaskStateDone, "Backlog", true, true},
	} {
		g := githubtest.New(t, "eve", "game")
		g.AddProject(tc.game)
		g.Add(12, githubtest.Issue{})
		if tc.inBoard {
			g.Put(tc.game, 12, map[int64]string{status: "Backlog"})
		}
		err := connect(t, g).SetColumn(ctx, tc.project, 12, tc.state)
		if (err != nil) != tc.wantFail || tc.wantFail && !strings.Contains(err.Error(), `"Game"`) {
			t.Errorf("%s: err = %v", tc.rule, err)
		}
		if got, in := g.Value(tc.game, 12, status); got != tc.want || in != tc.inAfter {
			t.Errorf("%s: got %q in Project %v; want %q %v", tc.rule, got, in, tc.want, tc.inAfter)
		}
	}
}

func TestSetBlocked(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		rule    string
		before  []string
		blocked bool
		want    []string
	}{
		{"a blocked task labels its issue", nil, true, []string{"blocked"}},
		{"an unblocked task removes the label", []string{"sys:ui", "blocked"}, false, []string{"sys:ui"}},
		{"a label already gone is fine", []string{"sys:ui"}, false, []string{"sys:ui"}},
	} {
		g := githubtest.New(t, "eve", "game")
		g.Add(12, githubtest.Issue{Labels: tc.before})
		if err := connect(t, g).SetBlocked(ctx, 12, tc.blocked); err != nil {
			t.Errorf("%s: %v", tc.rule, err)
		}
		if got, _ := g.Issue(12); !slices.Equal(got.Labels, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.rule, got.Labels, tc.want)
		}
	}
}

func TestCreateIssue(t *testing.T) {
	t.Parallel()
	mapped := added(game, status, workflow)
	for _, tc := range []struct {
		rule       string
		project    *api.GitHubProject
		column     string
		wantIn     bool
		wantColumn string
		wantErr    error
	}{
		{"an issue without a Project is in none", nil, "", false, "", nil},
		{"an issue with a Project is added there", &mapped, "", true, "", nil},
		{"an issue with a column is added in that column", &mapped, "Ready", true, "Ready", nil},
		{"a column must be one of the Project's", &mapped, "Shipped", false, "", ErrUnknownColumn},
		{"a column needs a Project", nil, "Ready", false, "", ErrUnknownColumn},
	} {
		g := githubtest.New(t, "eve", "game")
		g.AddProject(game)
		created, err := connect(t, g).CreateIssue(ctx, "Dash", "Objective", tc.project, tc.column)
		if !errors.Is(err, tc.wantErr) {
			t.Errorf("%s: err = %v, want %v", tc.rule, err, tc.wantErr)
			continue
		}
		got, ok := g.Issue(1)
		if tc.wantErr != nil {
			if ok {
				t.Errorf("%s: the issue was created", tc.rule)
			}
			continue
		}
		column, in := g.Value(game, 1, status)
		if got.Title != "Dash" || got.Body != "Objective" || in != tc.wantIn || column != tc.wantColumn || deref(created.Column) != tc.wantColumn {
			t.Errorf("%s: got %+v in Project %v column %q, returned %+v", tc.rule, got, in, column, created)
		}
	}
}

func TestUpdateIssue(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game")
	g.AddProject(game)
	g.Add(1, githubtest.Issue{Title: "Old", Body: "old body"})
	g.Add(2, githubtest.Issue{Title: "Outside"})
	g.Put(game, 1, map[int64]string{status: "Backlog"})
	mapped := added(game, status, workflow)
	c := connect(t, g)
	for _, tc := range []struct {
		rule       string
		number     int
		update     api.IssueUpdate
		project    *api.GitHubProject
		wantTitle  string
		wantBody   string
		wantColumn string
	}{
		{"the title changes alone", 1, api.IssueUpdate{Title: ptr("New")}, nil, "New", "old body", "Backlog"},
		{"the body changes alone", 1, api.IssueUpdate{Body: ptr("new body")}, nil, "New", "new body", "Backlog"},
		{"the column changes alone", 1, api.IssueUpdate{Column: ptr("Ready")}, &mapped, "New", "new body", "Ready"},
		{"an issue given a column joins the Project", 2, api.IssueUpdate{Column: ptr("Done")}, &mapped, "Outside", "", "Done"},
	} {
		if _, err := c.UpdateIssue(ctx, tc.number, tc.update, tc.project); err != nil {
			t.Fatalf("%s: %v", tc.rule, err)
		}
		got, _ := g.Issue(tc.number)
		if column, _ := g.Value(game, tc.number, status); got.Title != tc.wantTitle || got.Body != tc.wantBody || column != tc.wantColumn {
			t.Errorf("%s: got %+v column %q", tc.rule, got, column)
		}
	}
	if _, err := c.UpdateIssue(ctx, 1, api.IssueUpdate{Title: ptr("Ignored"), Column: ptr("Shipped")}, &mapped); !errors.Is(err, ErrUnknownColumn) {
		t.Errorf("updating with an unknown column: err = %v", err)
	}
	if got, _ := g.Issue(1); got.Title != "New" {
		t.Error("an update with an unknown column changes nothing")
	}
}

func TestCommentOnce(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game")
	g.Add(12, githubtest.Issue{Comments: []string{"a human comment"}})
	c := connect(t, g)
	for range 2 {
		if err := c.CommentOnce(ctx, 12, "<!-- hub:done T3 -->", "Done."); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.CommentOnce(ctx, 12, "<!-- hub:done T4 -->", "Done again."); err != nil {
		t.Fatal(err)
	}
	got, _ := g.Issue(12)
	want := []string{"a human comment", "<!-- hub:done T3 -->\nDone.", "<!-- hub:done T4 -->\nDone again."}
	if !slices.Equal(got.Comments, want) {
		t.Errorf("a marker is commented once: got %q, want %q", got.Comments, want)
	}
}

func ptr[T any](v T) *T { return &v }
