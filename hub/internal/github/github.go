// Package github connects the hub to the game repository's GitHub issues and
// Project (PLAN.md §7): it reads, creates and edits issues, and keeps each
// issue's Project Status in step with its workreg task (PLAN.md §4.1).
package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"

	gh "github.com/google/go-github/v93/github"

	"github.com/evesfect/unity-orchestration/hub/internal/api"
	"github.com/evesfect/unity-orchestration/hub/internal/workreg"
)

// BlockedLabel marks an issue whose task is blocked (PLAN.md §4.1).
const BlockedLabel = "blocked"

// ErrUnknownStatus is returned for a Status that is not one of the Project's options.
var ErrUnknownStatus = errors.New("not a Status of the Project")

// Status is the Project Status for a task state, and whether the issue carries
// BlockedLabel (PLAN.md §4.1).
func Status(state workreg.TaskState) (status string, blocked bool) {
	switch state {
	case workreg.TaskStateBlocked:
		return "Implementing", true
	case workreg.TaskStateAwaitingTest:
		return "Awaiting test", false
	case workreg.TaskStateTesting:
		return "Testing", false
	case workreg.TaskStateAwaitingApproval:
		return "Awaiting human review", false
	case workreg.TaskStateDone:
		return "Done", false
	case workreg.TaskStateReleased:
		return "Ready", false
	}
	return "Implementing", false // implementing, failed
}

// Project is a GitHub Project (v2), owned by a user or an organization.
type Project struct {
	Owner  string
	Org    bool
	Number int
}

// ParseProject reads a Project URL such as https://github.com/users/eve/projects/3
// or https://github.com/orgs/acme/projects/7/views/1.
func ParseProject(s string) (Project, error) {
	u, err := url.Parse(s)
	if err == nil && strings.EqualFold(u.Host, "github.com") {
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 4 && (parts[0] == "users" || parts[0] == "orgs") && parts[1] != "" && parts[2] == "projects" {
			if n, err := strconv.Atoi(parts[3]); err == nil && n > 0 {
				return Project{Owner: parts[1], Org: parts[0] == "orgs", Number: n}, nil
			}
		}
	}
	return Project{}, fmt.Errorf("%q is not a GitHub Project URL (https://github.com/users/<name>/projects/<n> or https://github.com/orgs/<name>/projects/<n>)", s)
}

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

// Connect returns a client for the GitHub repository of repoDir's origin remote
// and the Project at projectURL.
func (c Config) Connect(ctx context.Context, repoDir, projectURL string) (*Client, error) {
	if projectURL == "" {
		return nil, errors.New("no GitHub Project is set; set it on the Settings page")
	}
	project, err := ParseProject(projectURL)
	if err != nil {
		return nil, err
	}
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
	return &Client{gh: client, owner: owner, repo: repo, project: project}, nil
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

// Client works on one repository's issues and one Project. It reads the Project's
// Status field and items once; make a new Client to see later changes made elsewhere.
type Client struct {
	gh          *gh.Client
	owner, repo string
	project     Project

	field *statusField
	items map[int]item // by issue number
}

type statusField struct {
	id      int64
	options []option // in the Project's order
}

type option struct{ id, name string }

type item struct {
	id     int64
	status string // option ID; empty for none
}

// Issues returns the Project's Status options and the repository's open issues, newest first.
func (c *Client) Issues(ctx context.Context) (api.IssueList, error) {
	field, items, err := c.load(ctx)
	if err != nil {
		return api.IssueList{}, err
	}
	// shortcut: the newest 100 open issues only; page through them if a repository needs more.
	issues, _, err := c.gh.Issues.ListByRepo(ctx, c.owner, c.repo, &gh.IssueListByRepoOptions{State: "open", ListOptions: gh.ListOptions{PerPage: 100}})
	if err != nil {
		return api.IssueList{}, err
	}
	list := api.IssueList{Statuses: []string{}, Issues: []api.Issue{}}
	for _, o := range field.options {
		list.Statuses = append(list.Statuses, o.name)
	}
	for _, is := range issues {
		if is.IsPullRequest() {
			continue
		}
		list.Issues = append(list.Issues, c.issue(is, field, items))
	}
	return list, nil
}

// CreateIssue creates an issue and adds it to the Project, with status if given.
func (c *Client) CreateIssue(ctx context.Context, title, body, status string) (api.Issue, error) {
	field, _, err := c.load(ctx)
	if err != nil {
		return api.Issue{}, err
	}
	if _, err := field.option(status); status != "" && err != nil {
		return api.Issue{}, err
	}
	is, _, err := c.gh.Issues.Create(ctx, c.owner, c.repo, gh.CreateIssueRequest{Title: title, Body: &body})
	if err != nil {
		return api.Issue{}, err
	}
	if err := c.setStatus(ctx, is.GetNumber(), status); err != nil {
		return api.Issue{}, err
	}
	return c.issue(is, field, c.items), nil
}

// UpdateIssue changes the fields given.
func (c *Client) UpdateIssue(ctx context.Context, number int, u api.IssueUpdate) (api.Issue, error) {
	field, _, err := c.load(ctx)
	if err != nil {
		return api.Issue{}, err
	}
	if u.Status != nil {
		if _, err := field.option(*u.Status); err != nil {
			return api.Issue{}, err
		}
	}
	is, _, err := c.gh.Issues.Update(ctx, c.owner, c.repo, number, gh.UpdateIssueRequest{Title: u.Title, Body: u.Body})
	if err != nil {
		return api.Issue{}, err
	}
	if u.Status != nil {
		if err := c.setStatus(ctx, number, *u.Status); err != nil {
			return api.Issue{}, err
		}
	}
	return c.issue(is, field, c.items), nil
}

// Sync sets an issue's Status and adds or removes BlockedLabel.
func (c *Client) Sync(ctx context.Context, number int, status string, blocked bool) error {
	if err := c.setStatus(ctx, number, status); err != nil {
		return err
	}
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

// setStatus adds the issue to the Project if needed and sets its Status, or leaves it unset if status is empty.
func (c *Client) setStatus(ctx context.Context, number int, status string) error {
	field, items, err := c.load(ctx)
	if err != nil {
		return err
	}
	optionID := ""
	if status != "" {
		if optionID, err = field.option(status); err != nil {
			return err
		}
	}
	it, ok := items[number]
	if !ok {
		added, _, err := c.addItem(ctx, number)
		if err != nil {
			return fmt.Errorf("add issue #%d to the Project: %w", number, err)
		}
		it = item{id: added.GetID()}
	}
	if optionID != "" && it.status != optionID {
		body := gh.UpdateProjectItemRequest{Fields: []*gh.UpdateProjectV2Field{{ID: field.id, Value: optionID}}}
		if c.project.Org {
			_, _, err = c.gh.Projects.UpdateOrganizationProjectItem(ctx, c.project.Owner, c.project.Number, it.id, body)
		} else {
			_, _, err = c.gh.Projects.UpdateUserProjectItem(ctx, c.project.Owner, c.project.Number, it.id, body)
		}
		if err != nil {
			return fmt.Errorf("set the Status of issue #%d: %w", number, err)
		}
		it.status = optionID
	}
	items[number] = it
	return nil
}

func (c *Client) addItem(ctx context.Context, number int) (*gh.ProjectV2Item, *gh.Response, error) {
	body := gh.AddProjectItemRequest{Type: gh.ProjectV2ItemContentTypeIssue, Owner: &c.owner, Repo: &c.repo, Number: &number}
	if c.project.Org {
		return c.gh.Projects.AddOrganizationProjectItem(ctx, c.project.Owner, c.project.Number, body)
	}
	return c.gh.Projects.AddUserProjectItem(ctx, c.project.Owner, c.project.Number, body)
}

// project_ reads the Project's Status field and this repository's items in it, once per Client.
func (c *Client) load(ctx context.Context) (*statusField, map[int]item, error) {
	if c.field != nil {
		return c.field, c.items, nil
	}
	p := c.project
	var fields []*gh.ProjectV2Field
	var err error
	if p.Org {
		fields, _, err = c.gh.Projects.ListOrganizationProjectFields(ctx, p.Owner, p.Number, nil)
	} else {
		fields, _, err = c.gh.Projects.ListUserProjectFields(ctx, p.Owner, p.Number, nil)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read the Project's fields: %w", err)
	}
	i := slices.IndexFunc(fields, func(f *gh.ProjectV2Field) bool { return f.GetName() == "Status" })
	if i < 0 {
		return nil, nil, errors.New("the Project has no Status field")
	}
	field := &statusField{id: fields[i].GetID()}
	for _, o := range fields[i].Options {
		field.options = append(field.options, option{id: o.GetID(), name: o.GetName().GetRaw()})
	}

	items := map[int]item{}
	opts := &gh.ListProjectItemsOptions{Fields: []int64{field.id}}
	opts.PerPage = 100
	for {
		var page []*gh.ProjectV2Item
		var resp *gh.Response
		if p.Org {
			page, resp, err = c.gh.Projects.ListOrganizationProjectItems(ctx, p.Owner, p.Number, opts)
		} else {
			page, resp, err = c.gh.Projects.ListUserProjectItems(ctx, p.Owner, p.Number, opts)
		}
		if err != nil {
			return nil, nil, fmt.Errorf("read the Project's items: %w", err)
		}
		for _, it := range page {
			is := it.GetContent().Issue
			if is == nil || !c.sameRepo(is.GetRepositoryURL()) {
				continue
			}
			items[is.GetNumber()] = item{id: it.GetID(), status: field.valueOf(it)}
		}
		if resp.After == "" {
			break
		}
		opts.After = resp.After
	}
	c.field, c.items = field, items
	return field, items, nil
}

// sameRepo reports whether an issue's repository_url names this client's repository.
func (c *Client) sameRepo(repositoryURL string) bool {
	return strings.HasSuffix(strings.ToLower(repositoryURL), strings.ToLower("/repos/"+c.owner+"/"+c.repo))
}

func (f *statusField) option(name string) (string, error) {
	for _, o := range f.options {
		if o.name == name {
			return o.id, nil
		}
	}
	return "", fmt.Errorf("%w: %q", ErrUnknownStatus, name)
}

func (f *statusField) name(id string) string {
	for _, o := range f.options {
		if o.id == id {
			return o.name
		}
	}
	return ""
}

// valueOf is the option ID of an item's Status, or empty.
func (f *statusField) valueOf(it *gh.ProjectV2Item) string {
	for _, v := range it.Fields {
		if v.GetID() != f.id {
			continue
		}
		if m, ok := v.Value.(map[string]any); ok {
			id, _ := m["id"].(string)
			return id
		}
	}
	return ""
}

func (c *Client) issue(is *gh.Issue, field *statusField, items map[int]item) api.Issue {
	out := api.Issue{Number: is.GetNumber(), Title: is.GetTitle(), Body: is.GetBody(), Url: is.GetHTMLURL(), Labels: []string{}}
	for _, l := range is.Labels {
		out.Labels = append(out.Labels, l.GetName())
	}
	if name := field.name(items[is.GetNumber()].status); name != "" {
		out.Status = &name
	}
	return out
}
