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

var (
	ctx      = context.Background()
	statuses = []string{"Backlog", "Ready", "Implementing", "Awaiting test", "Testing", "Awaiting human review", "Done"}
)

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
	c, err := fakeConfig(g).Connect(ctx, gameRepo(t), "https://github.com/users/eve/projects/1")
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestStatus(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		state       workreg.TaskState
		wantStatus  string
		wantBlocked bool
	}{
		{workreg.TaskStateImplementing, "Implementing", false},
		{workreg.TaskStateBlocked, "Implementing", true},
		{workreg.TaskStateAwaitingTest, "Awaiting test", false},
		{workreg.TaskStateTesting, "Testing", false},
		{workreg.TaskStateFailed, "Implementing", false},
		{workreg.TaskStateAwaitingApproval, "Awaiting human review", false},
		{workreg.TaskStateDone, "Done", false},
		{workreg.TaskStateReleased, "Ready", false},
	} {
		if status, blocked := Status(tc.state); status != tc.wantStatus || blocked != tc.wantBlocked {
			t.Errorf("%s: got %q blocked=%v, want %q blocked=%v", tc.state, status, blocked, tc.wantStatus, tc.wantBlocked)
		}
	}
}

func TestParseProject(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		url  string
		want Project
		ok   bool
	}{
		{"https://github.com/users/eve/projects/3", Project{Owner: "eve", Number: 3}, true},
		{"https://github.com/orgs/acme/projects/7", Project{Owner: "acme", Org: true, Number: 7}, true},
		{"https://github.com/orgs/acme/projects/7/views/2?layout=board", Project{Owner: "acme", Org: true, Number: 7}, true},
		{"https://github.com/eve/game", Project{}, false},
		{"https://github.com/users/eve/projects/x", Project{}, false},
		{"https://example.com/users/eve/projects/3", Project{}, false},
		{"", Project{}, false},
	} {
		got, err := ParseProject(tc.url)
		if (err == nil) != tc.ok || got != tc.want {
			t.Errorf("%q: got %+v, %v; want %+v ok=%v", tc.url, got, err, tc.want, tc.ok)
		}
	}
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

func TestConnectNeedsProjectRemoteAndToken(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game", statuses...)
	noToken := Config{API: g.URL, Token: func() (string, error) { return "", errors.New("no token") }}
	noRemote := t.TempDir()
	exec.Command("git", "-C", noRemote, "init", "-q").Run()
	for _, tc := range []struct {
		rule    string
		config  Config
		repo    string
		project string
	}{
		{"no Project is set", fakeConfig(g), gameRepo(t), ""},
		{"the Project is not a Project URL", fakeConfig(g), gameRepo(t), "https://github.com/eve/game"},
		{"the game repository has no origin", fakeConfig(g), noRemote, "https://github.com/users/eve/projects/1"},
		{"there is no token", noToken, gameRepo(t), "https://github.com/users/eve/projects/1"},
	} {
		if _, err := tc.config.Connect(ctx, tc.repo, tc.project); err == nil {
			t.Errorf("%s: connected", tc.rule)
		}
	}
}

func TestIssues(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game", statuses...)
	g.PageSize(1) // the Project's items take several pages
	g.Add(1, githubtest.Issue{Title: "Dash", Body: "b", Labels: []string{"sys:player"}, InProject: true, Status: "Ready"})
	g.Add(2, githubtest.Issue{Title: "Not in the Project"})
	g.Add(3, githubtest.Issue{Title: "A pull request", PullRequest: true, InProject: true, Status: "Done"})
	g.Add(4, githubtest.Issue{Title: "In the Project without a Status", InProject: true})
	g.Add(5, githubtest.Issue{Title: "Combat", InProject: true, Status: "Implementing"})

	got, err := connect(t, g).Issues(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Statuses, statuses) {
		t.Errorf("statuses: got %v, want the Project's options in order", got.Statuses)
	}
	for _, tc := range []struct {
		rule   string
		number int
		want   *string // nil: no Status; absent issues are checked below
	}{
		{"an issue shows its Project Status", 1, ptr("Ready")},
		{"an issue on a later page of items shows its Status", 5, ptr("Implementing")},
		{"an issue outside the Project has no Status", 2, nil},
		{"an item without a Status has none", 4, nil},
	} {
		i := slices.IndexFunc(got.Issues, func(is api.Issue) bool { return is.Number == tc.number })
		if i < 0 {
			t.Errorf("%s: issue #%d missing", tc.rule, tc.number)
			continue
		}
		if !reflect.DeepEqual(got.Issues[i].Status, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.rule, deref(got.Issues[i].Status), deref(tc.want))
		}
	}
	if slices.ContainsFunc(got.Issues, func(is api.Issue) bool { return is.Number == 3 }) {
		t.Error("pull requests are not issues")
	}
	want := api.Issue{Number: 1, Title: "Dash", Body: "b", Url: "https://github.com/eve/game/issues/1", Labels: []string{"sys:player"}, Status: ptr("Ready")}
	if got.Issues[len(got.Issues)-1].Number != 1 || !reflect.DeepEqual(got.Issues[len(got.Issues)-1], want) {
		t.Errorf("issues come newest first with their fields: last is %+v, want %+v", got.Issues[len(got.Issues)-1], want)
	}
}

func TestSync(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		rule        string
		before      githubtest.Issue
		status      string
		blocked     bool
		wantStatus  string
		wantLabels  []string
		wantFailure bool
	}{
		{"an issue in the Project gets the Status", githubtest.Issue{InProject: true, Status: "Ready"}, "Implementing", false, "Implementing", nil, false},
		{"an issue outside the Project is added to it", githubtest.Issue{}, "Implementing", false, "Implementing", nil, false},
		{"a blocked task labels its issue", githubtest.Issue{InProject: true}, "Implementing", true, "Implementing", []string{"blocked"}, false},
		{"an unblocked task removes the label", githubtest.Issue{InProject: true, Labels: []string{"sys:ui", "blocked"}}, "Implementing", false, "Implementing", []string{"sys:ui"}, false},
		{"a label already gone is fine", githubtest.Issue{InProject: true, Labels: []string{"sys:ui"}}, "Done", false, "Done", []string{"sys:ui"}, false},
		{"a Status the Project lacks fails", githubtest.Issue{InProject: true, Status: "Ready"}, "Shipped", false, "Ready", nil, true},
	} {
		g := githubtest.New(t, "eve", "game", statuses...)
		g.Add(12, tc.before)
		err := connect(t, g).Sync(ctx, 12, tc.status, tc.blocked)
		if (err != nil) != tc.wantFailure {
			t.Errorf("%s: err = %v", tc.rule, err)
		}
		got, _ := g.Issue(12)
		if got.Status != tc.wantStatus || !slices.Equal(got.Labels, tc.wantLabels) {
			t.Errorf("%s: got Status %q labels %v, want %q %v", tc.rule, got.Status, got.Labels, tc.wantStatus, tc.wantLabels)
		}
	}
}

func TestSyncOrganizationProject(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game", statuses...)
	g.Add(12, githubtest.Issue{InProject: true, Status: "Ready"})
	c, err := fakeConfig(g).Connect(ctx, gameRepo(t), "https://github.com/orgs/eve/projects/1")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Sync(ctx, 12, "Testing", false); err != nil {
		t.Fatal(err)
	}
	if got, _ := g.Issue(12); got.Status != "Testing" {
		t.Errorf("got Status %q, want Testing", got.Status)
	}
	if !slices.ContainsFunc(g.Requests(), func(r string) bool { return strings.HasPrefix(r, "PATCH /orgs/eve/projectsV2/1/items/") }) {
		t.Errorf("an organization Project is updated through /orgs: %v", g.Requests())
	}
}

func TestCreateAndUpdateIssue(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game", statuses...)
	g.Add(1, githubtest.Issue{Title: "Old", Body: "old body", InProject: true, Status: "Backlog"})
	c := connect(t, g)

	created, err := c.CreateIssue(ctx, "Dash", "Objective", "Ready")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := g.Issue(created.Number); created.Number != 2 || got.Title != "Dash" || got.Body != "Objective" || !got.InProject || got.Status != "Ready" || deref(created.Status) != "Ready" {
		t.Errorf("a created issue is added to the Project with its Status: got %+v, returned %+v", got, created)
	}
	if created, err := c.CreateIssue(ctx, "No status", "", ""); err != nil || created.Status != nil {
		t.Errorf("an issue created without a Status: %+v, %v", created, err)
	} else if got, _ := g.Issue(created.Number); !got.InProject {
		t.Error("an issue created without a Status is still added to the Project")
	}
	if _, err := c.CreateIssue(ctx, "Bad", "", "Shipped"); !errors.Is(err, ErrUnknownStatus) {
		t.Errorf("creating with an unknown Status: err = %v", err)
	}
	if got, _ := g.Issue(4); got.Title != "" {
		t.Error("an issue with an unknown Status is not created")
	}

	for _, tc := range []struct {
		rule   string
		update api.IssueUpdate
		want   githubtest.Issue
	}{
		{"the title changes alone", api.IssueUpdate{Title: ptr("New")}, githubtest.Issue{Title: "New", Body: "old body", InProject: true, Status: "Backlog"}},
		{"the body changes alone", api.IssueUpdate{Body: ptr("new body")}, githubtest.Issue{Title: "New", Body: "new body", InProject: true, Status: "Backlog"}},
		{"the Status changes alone", api.IssueUpdate{Status: ptr("Ready")}, githubtest.Issue{Title: "New", Body: "new body", InProject: true, Status: "Ready"}},
	} {
		if _, err := c.UpdateIssue(ctx, 1, tc.update); err != nil {
			t.Fatalf("%s: %v", tc.rule, err)
		}
		if got, _ := g.Issue(1); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %+v, want %+v", tc.rule, got, tc.want)
		}
	}
	if _, err := c.UpdateIssue(ctx, 1, api.IssueUpdate{Title: ptr("Ignored"), Status: ptr("Shipped")}); !errors.Is(err, ErrUnknownStatus) {
		t.Errorf("updating with an unknown Status: err = %v", err)
	}
	if got, _ := g.Issue(1); got.Title != "New" {
		t.Error("an update with an unknown Status changes nothing")
	}
}

func TestCommentOnce(t *testing.T) {
	t.Parallel()
	g := githubtest.New(t, "eve", "game", statuses...)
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

func deref(p *string) string {
	if p == nil {
		return "<none>"
	}
	return *p
}
