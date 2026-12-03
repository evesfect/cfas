// Package github connects the hub to the game repository's GitHub issues and
// to the GitHub Projects added to the hub (PLAN.md §7): it reads, creates and
// edits issues, and moves each issue to the column its task state is mapped to
// in each Project (PLAN.md §4.1).
package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"

	gh "github.com/google/go-github/v93/github"

	"github.com/evesfect/unity-orchestration/hub/internal/api"
	"github.com/evesfect/unity-orchestration/hub/internal/workreg"
)

// BlockedLabel marks an issue whose task is blocked (PLAN.md §4.1).
const BlockedLabel = "blocked"

// ErrUnknownColumn is returned for a column that is not one of the Project's,
// or for a column given without a Project or a column field.
var ErrUnknownColumn = errors.New("not a column of the Project")

// ParseRemote reads the owner and name of a GitHub repository from a git remote URL.
func ParseRemote(remote string) (owner, repo string, err error) {
	path, ok := "", false
	for _, prefix := range []string{"https://github.com/", "http://github.com/", "ssh://git@github.com/", "git@github.com:"} {
		if path, ok = strings.CutPrefix(remote, prefix); ok {
			break
		}
	}
	parts := strings.Split(strings.TrimSuffix(strings.TrimSuffix(path, "/"), ".git"), "/")
	if !ok || len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", fmt.Errorf("the origin remote %q is not a GitHub repository", remote)
	}
	return parts[0], parts[1], nil
}

// Config says how to reach GitHub.
type Config struct {
	API   string                 // the REST API's base URL; api.github.com if empty
	Token func() (string, error) // GH_TOKEN, GITHUB_TOKEN or `gh auth token` if nil
}

// Connect returns a client for the GitHub repository of repoDir's origin remote.
func (c Config) Connect(ctx context.Context, repoDir string) (*Client, error) {
	out, err := exec.CommandContext(ctx, "git", "-C", repoDir, "remote", "get-url", "origin").Output()
	if err != nil {
		return nil, fmt.Errorf("read the game repository's origin remote: %w", err)
	}
	owner, repo, err := ParseRemote(strings.TrimSpace(string(out)))
	if err != nil {
		return nil, err
	}
	tokenFn := c.Token
	if tokenFn == nil {
		tokenFn = ghToken
	}
	token, err := tokenFn()
	if err != nil {
		return nil, err
	}
	opts := []gh.ClientOptionsFunc{gh.WithAuthToken(token)}
	if c.API != "" {
		base := strings.TrimSuffix(c.API, "/") + "/"
		opts = append(opts, gh.WithURLs(&base, &base))
	}
	client, err := gh.NewClient(opts...)
	if err != nil {
		return nil, err
	}
	return &Client{gh: client, owner: owner, repo: repo, boards: map[project]*board{}}, nil
}

func ghToken() (string, error) {
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if t := os.Getenv(name); t != "" {
			return t, nil
		}
	}
	out, err := exec.Command("gh", "auth", "token").Output()
	if t := strings.TrimSpace(string(out)); err == nil && t != "" {
		return t, nil
	}
	return "", errors.New("no GitHub token: sign in with `gh auth login` and add the project scope with `gh auth refresh -s project`")
}

// Client works on one repository's issues and their items in Projects. It reads
// each Project's fields and items once; make a new Client to see later changes
// made elsewhere.
type Client struct {
	gh          *gh.Client
	owner, repo string
	boards      map[project]*board
}

// project names a GitHub Project (v2).
type project struct {
	owner  string
	org    bool
	number int
}

func projectOf(p api.GitHubProject) project { return project{p.Owner, p.Org, p.Number} }

func (p project) url() string {
	kind := "users"
	if p.org {
		kind = "orgs"
	}
	return fmt.Sprintf("https://github.com/%s/%s/projects/%d", kind, p.owner, p.number)
}

// board is what the client has read of a Project.
type board struct {
	fields []*gh.ProjectV2Field // single-select only, in the Project's order
	items  map[int]*item        // this repository's issues, by number
}

type item struct {
	id     int64
	values map[int64]string // option ID by field ID
}

// AvailableProjects returns the Projects of the signed-in user and of their organizations.
func (c *Client) AvailableProjects(ctx context.Context) ([]api.GitHubProjectRef, error) {
	user, _, err := c.gh.Users.Get(ctx, "")
	if err != nil {
		return nil, err
	}
	// shortcut: the first 100 Projects of the user and of each of their first 100 organizations; page through them if someone has more.
	opts := &gh.ListProjectsOptions{ListProjectsPaginationOptions: gh.ListProjectsPaginationOptions{PerPage: 100}}
	list := []api.GitHubProjectRef{}
	add := func(org bool, owner string, ps []*gh.ProjectV2) {
		for _, p := range ps {
			list = append(list, ref(project{owner, org, p.GetNumber()}, p))
		}
	}
	ps, _, err := c.gh.Projects.ListUserProjects(ctx, user.GetLogin(), opts)
	if err != nil {
		return nil, err
	}
	add(false, user.GetLogin(), ps)
	orgs, _, err := c.gh.Organizations.List(ctx, "", &gh.ListOptions{PerPage: 100})
	if err != nil {
		return nil, err
	}
	for _, o := range orgs {
		ps, _, err := c.gh.Projects.ListOrganizationProjects(ctx, o.GetLogin(), opts)
		if err != nil {
			return nil, err
		}
		add(true, o.GetLogin(), ps)
	}
	return list, nil
}

// Project reads a Project's title and URL.
func (c *Client) Project(ctx context.Context, a api.GitHubProjectAdd) (api.GitHubProjectRef, error) {
	p := project{a.Owner, a.Org, a.Number}
	var got *gh.ProjectV2
	var err error
	if p.org {
		got, _, err = c.gh.Projects.GetOrganizationProject(ctx, p.owner, p.number)
	} else {
		got, _, err = c.gh.Projects.GetUserProject(ctx, p.owner, p.number)
	}
	if err != nil {
		return api.GitHubProjectRef{}, fmt.Errorf("read %s's Project %d: %w", p.owner, p.number, err)
	}
	return ref(p, got), nil
}

func ref(p project, got *gh.ProjectV2) api.GitHubProjectRef {
	return api.GitHubProjectRef{Owner: p.owner, Org: p.org, Number: p.number, Title: got.GetTitle(), Url: p.url()}
}

// Fields returns a Project's single-select fields, any of which can hold its columns.
func (c *Client) Fields(ctx context.Context, p api.GitHubProject) ([]api.ProjectField, error) {
	b, err := c.load(ctx, projectOf(p))
	if err != nil {
		return nil, err
	}
	list := []api.ProjectField{}
	for _, f := range b.fields {
		field := api.ProjectField{Id: f.GetID(), Name: f.GetName(), Options: []api.ProjectOption{}}
		for _, o := range f.Options {
			field.Options = append(field.Options, api.ProjectOption{Id: o.GetID(), Name: o.GetName().GetRaw()})
		}
		list = append(list, field)
	}
	return list, nil
}

// Issues returns the repository's open issues, newest first. Given a Project,
// it returns only the Project's issues, with their column and the Project's columns.
func (c *Client) Issues(ctx context.Context, p *api.GitHubProject) (api.IssueList, error) {
	var b *board
	var field *gh.ProjectV2Field
	if p != nil {
		var err error
		if b, field, err = c.columns(ctx, *p); err != nil {
			return api.IssueList{}, err
		}
	}
	// shortcut: the newest 100 open issues only; page through them if a repository needs more.
	issues, _, err := c.gh.Issues.ListByRepo(ctx, c.owner, c.repo, &gh.IssueListByRepoOptions{State: "open", ListOptions: gh.ListOptions{PerPage: 100}})
	if err != nil {
		return api.IssueList{}, err
	}
	list := api.IssueList{Columns: []string{}, Issues: []api.Issue{}}
	if field != nil {
		for _, o := range field.Options {
			list.Columns = append(list.Columns, o.GetName().GetRaw())
		}
	}
	for _, is := range issues {
		if is.IsPullRequest() || b != nil && b.items[is.GetNumber()] == nil {
			continue
		}
		list.Issues = append(list.Issues, issue(is, b, field))
	}
	return list, nil
}

// CreateIssue creates an issue and, given a Project, adds it there in column if column is not empty.
func (c *Client) CreateIssue(ctx context.Context, title, body string, p *api.GitHubProject, column string) (api.Issue, error) {
	b, field, optionID, err := c.resolve(ctx, p, column)
	if err != nil {
		return api.Issue{}, err
	}
	is, _, err := c.gh.Issues.Create(ctx, c.owner, c.repo, gh.CreateIssueRequest{Title: title, Body: &body})
	if err != nil {
		return api.Issue{}, err
	}
	if p != nil {
		if err := c.setValue(ctx, projectOf(*p), b, is.GetNumber(), field, optionID); err != nil {
			return api.Issue{}, err
		}
	}
	return issue(is, b, field), nil
}

// UpdateIssue changes the title and body given and, given a Project, the issue's
// column there, adding the issue to the Project if it is not in it.
func (c *Client) UpdateIssue(ctx context.Context, number int, u api.IssueUpdate, p *api.GitHubProject) (api.Issue, error) {
	b, field, optionID, err := c.resolve(ctx, p, deref(u.Column))
	if err != nil {
		return api.Issue{}, err
	}
	is, _, err := c.gh.Issues.Update(ctx, c.owner, c.repo, number, gh.UpdateIssueRequest{Title: u.Title, Body: u.Body})
	if err != nil {
		return api.Issue{}, err
	}
	if optionID != "" {
		if err := c.setValue(ctx, projectOf(*p), b, number, field, optionID); err != nil {
			return api.Issue{}, err
		}
	}
	return issue(is, b, field), nil
}

// SetColumn moves an issue to the column its task's state is mapped to in p. It
// does nothing if the state is not mapped or the issue is not in the Project.
func (c *Client) SetColumn(ctx context.Context, p api.GitHubProject, number int, state workreg.TaskState) error {
	optionID := p.StatusMap[string(state)]
	if p.StatusField == nil || optionID == "" {
		return nil
	}
	b, field, err := c.columns(ctx, p)
	if err != nil {
		return err
	}
	if b.items[number] == nil {
		return nil
	}
	if !slices.ContainsFunc(field.Options, func(o *gh.ProjectV2FieldOption) bool { return o.GetID() == optionID }) {
		return fmt.Errorf("the column %s is mapped to in Project %q was deleted; map it again in the Project's settings", state, p.Title)
	}
	return c.setValue(ctx, projectOf(p), b, number, field, optionID)
}

// SetBlocked adds BlockedLabel to an issue, or removes it.
func (c *Client) SetBlocked(ctx context.Context, number int, blocked bool) error {
	if blocked {
		_, _, err := c.gh.Issues.AddLabelsToIssue(ctx, c.owner, c.repo, number, []string{BlockedLabel})
		return err
	}
	_, err := c.gh.Issues.RemoveLabelForIssue(ctx, c.owner, c.repo, number, BlockedLabel)
	if resp := (*gh.ErrorResponse)(nil); errors.As(err, &resp) && resp.Response.StatusCode == http.StatusNotFound {
		return nil // the issue did not have it
	}
	return err
}

// CommentOnce comments on an issue unless one of its newest 100 comments contains marker.
func (c *Client) CommentOnce(ctx context.Context, number int, marker, body string) error {
	comments, _, err := c.gh.Issues.ListComments(ctx, c.owner, c.repo, number, &gh.IssueListCommentsOptions{
		Sort: gh.Ptr("created"), Direction: gh.Ptr("desc"), ListOptions: gh.ListOptions{PerPage: 100},
	})
	if err != nil {
		return err
	}
	if slices.ContainsFunc(comments, func(cm *gh.IssueComment) bool { return strings.Contains(cm.GetBody(), marker) }) {
		return nil
	}
	_, _, err = c.gh.Issues.CreateComment(ctx, c.owner, c.repo, number, gh.IssueCommentRequest{Body: marker + "\n" + body})
	return err
}

// columns reads p and its column field, which is nil if none is chosen.
func (c *Client) columns(ctx context.Context, p api.GitHubProject) (*board, *gh.ProjectV2Field, error) {
	b, err := c.load(ctx, projectOf(p))
	if err != nil || p.StatusField == nil {
		return b, nil, err
	}
	i := slices.IndexFunc(b.fields, func(f *gh.ProjectV2Field) bool { return f.GetID() == *p.StatusField })
	if i < 0 {
		return nil, nil, fmt.Errorf("the field that holds the columns of Project %q was deleted; choose another in the Project's settings", p.Title)
	}
	return b, b.fields[i], nil
}

// resolve reads p, if given, and the option ID of column, if given.
func (c *Client) resolve(ctx context.Context, p *api.GitHubProject, column string) (*board, *gh.ProjectV2Field, string, error) {
	if p == nil {
		if column != "" {
			return nil, nil, "", fmt.Errorf("%w: a column needs a Project", ErrUnknownColumn)
		}
		return nil, nil, "", nil
	}
	b, field, err := c.columns(ctx, *p)
	if err != nil || column == "" {
		return b, field, "", err
	}
	if field == nil {
		return nil, nil, "", fmt.Errorf("%w: Project %q has no column field chosen", ErrUnknownColumn, p.Title)
	}
	for _, o := range field.Options {
		if o.GetName().GetRaw() == column {
			return b, field, o.GetID(), nil
		}
	}
	return nil, nil, "", fmt.Errorf("%w: %q", ErrUnknownColumn, column)
}

// setValue adds an issue to a Project if it is not in it, and sets its value in field to optionID if not empty.
func (c *Client) setValue(ctx context.Context, p project, b *board, number int, field *gh.ProjectV2Field, optionID string) error {
	it := b.items[number]
	if it == nil {
		body := gh.AddProjectItemRequest{Type: gh.ProjectV2ItemContentTypeIssue, Owner: &c.owner, Repo: &c.repo, Number: &number}
		var added *gh.ProjectV2Item
		var err error
		if p.org {
			added, _, err = c.gh.Projects.AddOrganizationProjectItem(ctx, p.owner, p.number, body)
		} else {
			added, _, err = c.gh.Projects.AddUserProjectItem(ctx, p.owner, p.number, body)
		}
		if err != nil {
			return fmt.Errorf("add issue #%d to the Project: %w", number, err)
		}
		it = &item{id: added.GetID(), values: map[int64]string{}}
		b.items[number] = it
	}
	if optionID == "" || it.values[field.GetID()] == optionID {
		return nil
	}
	body := gh.UpdateProjectItemRequest{Fields: []*gh.UpdateProjectV2Field{{ID: field.GetID(), Value: optionID}}}
	var err error
	if p.org {
		_, _, err = c.gh.Projects.UpdateOrganizationProjectItem(ctx, p.owner, p.number, it.id, body)
	} else {
		_, _, err = c.gh.Projects.UpdateUserProjectItem(ctx, p.owner, p.number, it.id, body)
	}
	if err != nil {
		return fmt.Errorf("set the column of issue #%d: %w", number, err)
	}
	it.values[field.GetID()] = optionID
	return nil
}

// load reads a Project's single-select fields and this repository's items in it, once per Client.
func (c *Client) load(ctx context.Context, p project) (*board, error) {
	if b := c.boards[p]; b != nil {
		return b, nil
	}
	var fields []*gh.ProjectV2Field
	var err error
	if p.org {
		fields, _, err = c.gh.Projects.ListOrganizationProjectFields(ctx, p.owner, p.number, nil)
	} else {
		fields, _, err = c.gh.Projects.ListUserProjectFields(ctx, p.owner, p.number, nil)
	}
	if err != nil {
		return nil, fmt.Errorf("read the fields of %s's Project %d: %w", p.owner, p.number, err)
	}
	b := &board{items: map[int]*item{}}
	opts := &gh.ListProjectItemsOptions{}
	for _, f := range fields {
		if f.GetDataType() == "single_select" {
			b.fields = append(b.fields, f)
			opts.Fields = append(opts.Fields, f.GetID())
		}
	}
	opts.PerPage = 100
	for {
		var page []*gh.ProjectV2Item
		var resp *gh.Response
		if p.org {
			page, resp, err = c.gh.Projects.ListOrganizationProjectItems(ctx, p.owner, p.number, opts)
		} else {
			page, resp, err = c.gh.Projects.ListUserProjectItems(ctx, p.owner, p.number, opts)
		}
		if err != nil {
			return nil, fmt.Errorf("read the items of %s's Project %d: %w", p.owner, p.number, err)
		}
		for _, it := range page {
			is := it.GetContent().Issue
			if is == nil || !c.sameRepo(is.GetRepositoryURL()) {
				continue
			}
			b.items[is.GetNumber()] = &item{id: it.GetID(), values: values(it)}
		}
		if resp.After == "" {
			break
		}
		opts.After = resp.After
	}
	c.boards[p] = b
	return b, nil
}

// sameRepo reports whether an issue's repository_url names this client's repository.
func (c *Client) sameRepo(repositoryURL string) bool {
	return strings.HasSuffix(strings.ToLower(repositoryURL), strings.ToLower("/repos/"+c.owner+"/"+c.repo))
}

// values are an item's single-select option IDs by field ID.
func values(it *gh.ProjectV2Item) map[int64]string {
	out := map[int64]string{}
	for _, v := range it.Fields {
		if m, ok := v.Value.(map[string]any); ok {
			if id, ok := m["id"].(string); ok {
				out[v.GetID()] = id
			}
		}
	}
	return out
}

// issue is is with its column in field, if b has it as an item.
func issue(is *gh.Issue, b *board, field *gh.ProjectV2Field) api.Issue {
	out := api.Issue{Number: is.GetNumber(), Title: is.GetTitle(), Body: is.GetBody(), Url: is.GetHTMLURL(), Labels: []string{}}
	for _, l := range is.Labels {
		out.Labels = append(out.Labels, l.GetName())
	}
	if b == nil || field == nil || b.items[is.GetNumber()] == nil {
		return out
	}
	id := b.items[is.GetNumber()].values[field.GetID()]
	for _, o := range field.Options {
		if o.GetID() == id {
			out.Column = gh.Ptr(o.GetName().GetRaw())
		}
	}
	return out
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}
