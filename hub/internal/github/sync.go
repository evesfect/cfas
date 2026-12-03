package github

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/evesfect/unity-orchestration/hub/internal/api"
	"github.com/evesfect/unity-orchestration/hub/internal/workreg"
)

// cursorName is the service whose events the sync follows.
const cursorName = "workreg"

// Store persists how far the sync has applied workreg's events, and holds the added Projects.
type Store interface {
	Cursor(ctx context.Context, service string) (int64, error)
	SetCursor(ctx context.Context, service string, seq int64) error
	Projects(ctx context.Context) ([]api.GitHubProject, error)
}

// Syncer keeps each issue in step with its workreg task: it labels the issue
// while the task is blocked, moves it to the column the task's state is mapped
// to in every added Project that holds it, and comments once the task is done.
// It follows workreg's events from its saved cursor, so after a restart it
// catches up on what it missed.
type Syncer struct {
	workreg string
	store   Store
	connect func(context.Context) (*Client, error)
	synced  func(error)
	kick    chan struct{}

	// RetryDelay is how long the sync waits after a failure before trying again.
	RetryDelay time.Duration
}

// NewSyncer returns a sync of workreg's events at workregURL. connect returns a
// GitHub client, or why GitHub is not set up; synced, if not nil, is called after
// every attempt to apply events, with its error.
func NewSyncer(workregURL string, store Store, connect func(context.Context) (*Client, error), synced func(error)) *Syncer {
	if synced == nil {
		synced = func(error) {}
	}
	return &Syncer{workreg: workregURL, store: store, connect: connect, synced: synced, kick: make(chan struct{}, 1), RetryDelay: 30 * time.Second}
}

// Retry makes a sync that is waiting after a failure try again now, for example
// once GitHub has been set up or a Project's mapping fixed.
func (s *Syncer) Retry() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

type event struct {
	Seq  int64  `json:"seq"`
	Task string `json:"task"`
}

// Run syncs until ctx ends.
func (s *Syncer) Run(ctx context.Context) error {
	saved, err := s.store.Cursor(ctx, cursorName)
	if err != nil {
		return err
	}
	events := make(chan event, 1024)
	go s.follow(ctx, saved, events)
	last := saved
	pending := map[string]int64{} // task → seq of its newest event
	for {
		if last == saved {
			select {
			case <-ctx.Done():
				return nil
			case ev := <-events:
				last = add(pending, ev)
			}
		}
	drain:
		for {
			select {
			case ev := <-events:
				last = add(pending, ev)
			default:
				break drain
			}
		}
		err := s.apply(ctx, pending)
		if err == nil {
			err = s.store.SetCursor(ctx, cursorName, last)
		}
		if ctx.Err() != nil {
			return nil
		}
		s.synced(err)
		if err == nil {
			saved = last
			clear(pending)
			continue
		}
		select {
		case <-ctx.Done():
			return nil
		case <-s.kick:
		case <-time.After(s.RetryDelay):
		}
	}
}

func add(pending map[string]int64, ev event) int64 {
	if ev.Task != "" {
		pending[ev.Task] = ev.Seq
	}
	return ev.Seq
}

// apply syncs each task's issue to the task's current state, oldest event first,
// so of two tasks on one issue the one changed last decides its column.
func (s *Syncer) apply(ctx context.Context, pending map[string]int64) error {
	if len(pending) == 0 {
		return nil
	}
	gh, err := s.connect(ctx)
	if err != nil {
		return err
	}
	projects, err := s.store.Projects(ctx)
	if err != nil {
		return err
	}
	wr, err := workreg.NewClientWithResponses(s.workreg)
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(pending))
	for id := range pending {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b string) int { return int(pending[a] - pending[b]) })
	for _, id := range ids {
		resp, err := wr.GetTaskWithResponse(ctx, id)
		if err != nil {
			return fmt.Errorf("read task %s from workreg: %w", id, err)
		}
		if resp.JSON200 == nil {
			return fmt.Errorf("read task %s from workreg: %s", id, resp.Status())
		}
		task := *resp.JSON200
		if err := gh.SetBlocked(ctx, task.Issue, task.State == workreg.TaskStateBlocked); err != nil {
			return fmt.Errorf("sync issue #%d with task %s: %w", task.Issue, id, err)
		}
		for _, p := range projects {
			if err := gh.SetColumn(ctx, p, task.Issue, task.State); err != nil {
				return fmt.Errorf("sync issue #%d with task %s: %w", task.Issue, id, err)
			}
		}
		if task.State == workreg.TaskStateDone {
			if err := gh.CommentOnce(ctx, task.Issue, "<!-- hub:done "+id+" -->", completion(task)); err != nil {
				return fmt.Errorf("comment on issue #%d: %w", task.Issue, err)
			}
		}
	}
	return nil
}

// completion is the comment on an issue whose task is done.
func completion(t workreg.Task) string {
	text := fmt.Sprintf("Done by %s (task %s)", t.Owner, t.Id)
	if t.Commit != nil {
		text += " in commit " + (*t.Commit)[:min(7, len(*t.Commit))]
	}
	if t.CommitInfo != nil {
		text += ": " + t.CommitInfo.Summary
	}
	return text + "."
}

// follow sends workreg's events after since to out until ctx ends, reconnecting after errors.
func (s *Syncer) follow(ctx context.Context, since int64, out chan<- event) {
	for ctx.Err() == nil {
		err := s.stream(ctx, &since, out)
		if ctx.Err() != nil {
			return
		}
		s.synced(fmt.Errorf("follow workreg's events: %w", err))
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.RetryDelay):
		}
	}
}

func (s *Syncer) stream(ctx context.Context, since *int64, out chan<- event) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/events?since=%d", s.workreg, *since), nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("event stream answered %s", resp.Status)
	}
	lines := bufio.NewScanner(resp.Body)
	lines.Buffer(nil, 1<<20) // events can be larger than the default 64 KB line limit
	for lines.Scan() {
		data, ok := strings.CutPrefix(lines.Text(), "data: ")
		if !ok {
			continue
		}
		var ev event
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			return fmt.Errorf("unreadable event: %w", err)
		}
		if ev.Seq <= *since {
			continue
		}
		*since = ev.Seq
		select {
		case out <- ev:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if err := lines.Err(); err != nil {
		return err
	}
	return errors.New("event stream ended")
}
