// Package scheduler decides when the engine compiles and whose turn it is
// (PLAN.md §5.3–§5.6). Its loop is level-triggered: every pass reads the open round
// from the store and the tasks' states from workreg, and takes the next step, so a
// restart or a missed signal never loses progress.
package scheduler

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/evesfect/cfas/validator/internal/api"
	"github.com/evesfect/cfas/validator/internal/engine"
	"github.com/evesfect/cfas/validator/internal/store"
	"github.com/evesfect/cfas/validator/internal/workreg"
)

// self is how validator calls workreg.
const self = "service:validator"

// retryDelay is the pause before the loop retries after workreg or the engine failed,
// and before the workreg event stream reconnects.
const retryDelay = 2 * time.Second

// Clock supplies the time and timers, so tests control them.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

// RealClock is the system clock.
type RealClock struct{}

func (RealClock) Now() time.Time                         { return time.Now() }
func (RealClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// Settings are the validator section of cfas.yaml, as the scheduler uses them.
type Settings struct {
	Roots          []string
	Notice         time.Duration
	Attention      time.Duration
	TurnMax        time.Duration
	MaxDiagnostics int
	Priority       api.Priority
}

// Round is a round as the store keeps it.
type Round struct {
	ID       int            `json:"id"`
	State    api.RoundState `json:"state"`
	OpenedAt time.Time      `json:"openedAt"`
	StartsAt *time.Time     `json:"startsAt,omitempty"`
	ClosedAt *time.Time     `json:"closedAt,omitempty"`
	Members  []Member       `json:"members"`
	// Queue lists the members still to get a turn, in ready order.
	Queue []string `json:"queue"`
	Turn  *Turn    `json:"turn,omitempty"`
	// BarrierWaitingFor is the blocker list last published for this open round.
	BarrierWaitingFor []string `json:"barrierWaitingFor"`
	// HoldID is the write-hold on the roots, from opening until setup is done.
	HoldID        string `json:"holdId,omitempty"`
	AttentionSent bool   `json:"attentionSent,omitempty"`
	// Output is the full compiler output of the round's compile.
	Output string `json:"output,omitempty"`
}

// Member is a task in a round. ReadyAt and Setup are fixed when the round compiles.
type Member struct {
	Task         string             `json:"task"`
	Issue        int                `json:"issue"`
	Owner        string             `json:"owner"`
	ReadyAt      *time.Time         `json:"readyAt,omitempty"`
	Setup        *api.SetupScript   `json:"setup,omitempty"`
	SetupStarted bool               `json:"setupStarted,omitempty"`
	SetupDone    bool               `json:"setupDone,omitempty"`
	Outcome      *api.MemberOutcome `json:"outcome,omitempty"`
}

// Turn is the current turn. EndedBy is empty while it runs; Applied records that
// workreg has the task's new state.
type Turn struct {
	Task      string                `json:"task"`
	StartedAt time.Time             `json:"startedAt"`
	Deadline  time.Time             `json:"deadline"`
	EndedBy   api.TurnReportEndedBy `json:"endedBy,omitempty"`
	Passed    bool                  `json:"passed,omitempty"`
	Report    string                `json:"report,omitempty"`
	Evidence  []string              `json:"evidence,omitempty"`
	Applied   bool                  `json:"applied,omitempty"`
	// EngineState is what the engine restores after the turn (engine.BeginTurn).
	EngineState string `json:"engineState,omitempty"`
}

// Readiness is a task that declared ready and has not been compiled in a round since.
type Readiness struct {
	Task  string           `json:"task"`
	At    time.Time        `json:"at"`
	Setup *api.SetupScript `json:"setup,omitempty"`
}

// Scheduler runs rounds and serves the validator API.
type Scheduler struct {
	store    *store.Store
	repo     string
	wr       *workreg.ClientWithResponses
	workreg  string
	engine   engine.Engine
	clock    Clock
	set      Settings
	evidence string
	log      *slog.Logger

	// mu guards everything below. It is held across workreg calls, which are local
	// and quick, so that a decision and the state it acts on cannot change in
	// between; it is never held across an engine call.
	mu       sync.Mutex
	round    *Round // the round that is not closed, if any
	lastID   int
	ready    map[string]Readiness
	priority api.Priority
	health   api.EditorHealth
	// states is each active task's state from the loop's last read, for the API's views.
	states map[string]workreg.TaskState
	// strayHoldsLifted is set once the loop has lifted holds left by an earlier run.
	strayHoldsLifted bool

	kick chan struct{}
}

// New returns a scheduler that loads its state from s. repo is the absolute
// checkout path, workregURL is workreg's address, and evidence is the folder
// turn evidence is copied into.
func New(ctx context.Context, s *store.Store, repo, workregURL string, eng engine.Engine, clock Clock, set Settings, evidence string, log *slog.Logger) (*Scheduler, error) {
	wr, err := workreg.NewClientWithResponses(workregURL)
	if err != nil {
		return nil, err
	}
	sc := &Scheduler{store: s, repo: repo, wr: wr, workreg: workregURL, engine: eng, clock: clock, set: set, evidence: evidence, log: log,
		ready: map[string]Readiness{}, priority: set.Priority, states: map[string]workreg.TaskState{}, kick: make(chan struct{}, 1)}
	err = s.All(ctx, store.Rounds, func(raw []byte) error {
		var r Round
		if err := json.Unmarshal(raw, &r); err != nil {
			return err
		}
		sc.lastID = max(sc.lastID, r.ID)
		if sc.round == nil && r.State != api.Closed && r.State != api.Aborted {
			sc.round = &r
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = s.All(ctx, store.Readiness, func(raw []byte) error {
		var rd Readiness
		if err := json.Unmarshal(raw, &rd); err != nil {
			return err
		}
		sc.ready[rd.Task] = rd
		return nil
	})
	if err != nil {
		return nil, err
	}
	if p, err := s.Setting(ctx, "priority"); err != nil {
		return nil, err
	} else if p != "" {
		sc.priority = api.Priority(p)
	}
	return sc, nil
}

// Kick makes the loop look at the state again.
func (s *Scheduler) Kick() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// Run runs rounds until ctx ends.
func (s *Scheduler) Run(ctx context.Context) {
	h, err := s.engine.Check(ctx)
	if err != nil {
		h = api.EditorHealth{}
	}
	if err := s.publishEditorHealth(ctx, h); err != nil && ctx.Err() == nil {
		s.log.Error("record Editor health", "err", err)
	}
	go s.follow(ctx)
	for {
		progressed, wait, err := s.advance(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.log.Error("round step", "err", err)
			wait = s.clock.After(retryDelay)
		}
		if progressed && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-s.kick:
		case <-wait:
		}
	}
}

// publishEditorHealth compares against the last published status, including across restart.
func (s *Scheduler) publishEditorHealth(ctx context.Context, h api.EditorHealth) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.health = h
	const key = "editor_health"
	previous, err := s.store.Setting(ctx, key)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(h)
	if err != nil {
		return err
	}
	if previous == string(raw) || previous == "" && h == (api.EditorHealth{}) {
		return nil
	}
	return s.store.Update(ctx, func(tx *store.Tx) error {
		if err := tx.Set(key, string(raw)); err != nil {
			return err
		}
		return tx.Event(s.clock.Now(), api.EventTypeEditorHealthChanged, "", false, api.EditorHealthChangedData{Editor: h})
	})
}

// follow kicks the loop on every workreg event, so that a member released or
// unblocked in workreg is seen at once. It resumes after the last event it saw.
func (s *Scheduler) follow(ctx context.Context) {
	for {
		err := s.followOnce(ctx)
		if ctx.Err() != nil {
			return
		}
		s.log.Warn("workreg event stream ended; reconnecting", "err", err)
		s.Kick()
		select {
		case <-ctx.Done():
			return
		case <-s.clock.After(retryDelay):
		}
	}
}

func (s *Scheduler) followOnce(ctx context.Context) error {
	since, err := s.store.Setting(ctx, "workreg_seq")
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(s.workreg, "/")+"/events?since="+cmp.Or(since, "0"), nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("workreg answered %s", resp.Status)
	}
	s.Kick() // anything may have changed while the stream was down
	lines := bufio.NewScanner(resp.Body)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		seq, ok := strings.CutPrefix(lines.Text(), "id: ")
		if !ok {
			continue
		}
		if _, err := strconv.ParseInt(seq, 10, 64); err != nil {
			return fmt.Errorf("workreg event id %q: %w", seq, err)
		}
		if err := s.store.Update(ctx, func(tx *store.Tx) error { return tx.Set("workreg_seq", seq) }); err != nil {
			return err
		}
		s.Kick()
	}
	return cmp.Or(lines.Err(), errors.New("stream closed"))
}

// advance takes the next step. progressed means it changed something and should
// run again at once; otherwise it waits for a kick or for wait to fire.
func (s *Scheduler) advance(ctx context.Context) (progressed bool, wait <-chan time.Time, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.strayHoldsLifted {
		if err := s.liftStrayHolds(ctx); err != nil {
			return false, nil, err
		}
		s.strayHoldsLifted = true
	}
	tasks, err := s.tasks(ctx)
	if err != nil {
		return false, nil, err
	}
	r := s.round
	if r == nil {
		if !slices.ContainsFunc(slices.Collect(maps.Values(tasks)), func(t workreg.Task) bool { return t.State == workreg.TaskStateAwaitingTest }) {
			return false, nil, nil
		}
		return true, nil, s.open(ctx, tasks)
	}
	if r.HoldID == "" && (r.State == api.Open || r.State == api.Compiling || r.State == api.Setup) {
		if err := s.placeHold(ctx, r); err != nil {
			return false, nil, err
		}
	}
	switch r.State {
	case api.Open:
		return s.barrier(ctx, r, tasks)
	case api.Compiling:
		return true, nil, s.compile(ctx, r)
	case api.Setup:
		return true, nil, s.setup(ctx, r)
	case api.Turns:
		return s.turns(ctx, r, tasks)
	}
	return false, nil, fmt.Errorf("round %d is in state %s, which this build does not run", r.ID, r.State)
}

// tasks reads the active tasks from workreg, by ID.
func (s *Scheduler) tasks(ctx context.Context) (map[string]workreg.Task, error) {
	active := true
	r, err := s.wr.ListTasksWithResponse(ctx, &workreg.ListTasksParams{Active: &active})
	if err != nil {
		return nil, err
	}
	if r.JSON200 == nil {
		return nil, fmt.Errorf("workreg list tasks: %s", r.Status())
	}
	tasks := map[string]workreg.Task{}
	clear(s.states)
	for _, t := range *r.JSON200 {
		tasks[t.Id] = t
		s.states[t.Id] = t.State
	}
	return tasks, nil
}

// open opens a round. Its members are fixed now: every task that is implementing,
// blocked, failed or awaiting-test and has a write scope touching the roots, and
// every task awaiting-test, which asked to be tested (§5.3).
func (s *Scheduler) open(ctx context.Context, tasks map[string]workreg.Task) error {
	touching, err := s.touchingRoots(ctx)
	if err != nil {
		return err
	}
	r := &Round{ID: s.lastID + 1, State: api.Open, OpenedAt: s.clock.Now(), Members: []Member{}, Queue: []string{}}
	for _, t := range tasks {
		eligible := t.State == workreg.TaskStateImplementing || t.State == workreg.TaskStateBlocked || t.State == workreg.TaskStateFailed
		if t.State == workreg.TaskStateAwaitingTest || eligible && touching[t.Id] {
			r.Members = append(r.Members, Member{Task: t.Id, Issue: t.Issue, Owner: t.Owner})
		}
	}
	slices.SortFunc(r.Members, func(a, b Member) int { return cmp.Compare(taskNumber(a.Task), taskNumber(b.Task)) })
	r.BarrierWaitingFor = waitingFor(r, s.states)
	if err := s.save(ctx, r, func(tx *store.Tx) error {
		return tx.Event(r.OpenedAt, api.EventTypeRoundOpened, "", false, api.RoundOpenedData{Round: s.view(r)})
	}); err != nil {
		return err
	}
	s.lastID, s.round = r.ID, r
	return s.placeHold(ctx, r)
}

// touchingRoots returns the active tasks whose write scope overlaps a root, by
// asking workreg which tasks a write claim on the roots would conflict with.
func (s *Scheduler) touchingRoots(ctx context.Context) (map[string]bool, error) {
	paths := make([]string, len(s.set.Roots))
	for i, root := range s.set.Roots {
		paths[i] = strings.TrimSuffix(root, "/") + "/**"
	}
	mode := workreg.Write
	r, err := s.wr.CheckConflictsWithResponse(ctx, workreg.ClaimRequest{Issue: 1, Paths: &paths, Mode: &mode})
	if err != nil {
		return nil, err
	}
	if r.JSON200 == nil {
		return nil, fmt.Errorf("workreg conflicts check: %s %s", r.Status(), r.Body)
	}
	touching := map[string]bool{}
	for _, c := range r.JSON200.Conflicts {
		touching[c.Task.Id] = true
	}
	return touching, nil
}

// placeHold holds the roots, exempting the members, until setup is done (§5.3).
func (s *Scheduler) placeHold(ctx context.Context, r *Round) error {
	paths := make([]string, len(s.set.Roots))
	for i, root := range s.set.Roots {
		paths[i] = strings.TrimSuffix(root, "/") + "/**"
	}
	exempt := make([]string, len(r.Members))
	for i, m := range r.Members {
		exempt[i] = m.Task
	}
	resp, err := s.wr.PlaceHoldWithResponse(ctx, &workreg.PlaceHoldParams{XCfasParticipant: self}, workreg.HoldRequest{
		Paths: paths, Reason: fmt.Sprintf("round %d compiles; tasks claimed now join the next round", r.ID), ExemptTasks: &exempt})
	if err != nil {
		return err
	}
	if resp.JSON201 == nil {
		return fmt.Errorf("workreg place hold: %s %s", resp.Status(), resp.Body)
	}
	r.HoldID = resp.JSON201.Id
	return s.save(ctx, r, nil)
}

// liftHold lifts the round's write-hold, if it has one.
func (s *Scheduler) liftHold(ctx context.Context, r *Round) error {
	if r.HoldID == "" {
		return nil
	}
	resp, err := s.wr.LiftHoldWithResponse(ctx, r.HoldID)
	if err != nil {
		return err
	}
	if resp.StatusCode() != http.StatusNoContent && resp.StatusCode() != http.StatusNotFound {
		return fmt.Errorf("workreg lift hold %s: %s", r.HoldID, resp.Status())
	}
	r.HoldID = ""
	return nil
}

// liftStrayHolds lifts validator's holds that belong to no round, left by a crash
// between placing a hold and storing its ID.
func (s *Scheduler) liftStrayHolds(ctx context.Context) error {
	resp, err := s.wr.ListHoldsWithResponse(ctx)
	if err != nil {
		return err
	}
	if resp.JSON200 == nil {
		return fmt.Errorf("workreg list holds: %s", resp.Status())
	}
	for _, h := range *resp.JSON200 {
		if h.PlacedBy != self || s.round != nil && s.round.HoldID == h.Id {
			continue
		}
		if _, err := s.wr.LiftHoldWithResponse(ctx, h.Id); err != nil {
			return err
		}
	}
	return nil
}

// barrier waits until every member is awaiting-test, then, after the notice, starts
// the compile. Members whose task was released leave the round.
func (s *Scheduler) barrier(ctx context.Context, r *Round, tasks map[string]workreg.Task) (bool, <-chan time.Time, error) {
	members := slices.DeleteFunc(slices.Clone(r.Members), func(m Member) bool { _, active := tasks[m.Task]; return !active })
	updated := *r
	updated.Members = members
	waiting := waitingFor(&updated, s.states)
	changed := len(waiting) > 0 && (r.StartsAt != nil || !slices.Equal(waiting, r.BarrierWaitingFor))
	now := s.clock.Now()
	if changed {
		updated.StartsAt = nil
		updated.BarrierWaitingFor = waiting
	}
	if changed || len(members) != len(r.Members) {
		if err := s.save(ctx, &updated, func(tx *store.Tx) error {
			if !changed {
				return nil
			}
			return tx.Event(now, api.EventTypeRoundBarrierChanged, "", false, api.RoundWaitingData{Round: r.ID, WaitingFor: waiting})
		}); err != nil {
			return false, nil, err
		}
		*r = updated
	}
	if len(r.Members) == 0 {
		return true, nil, s.close(ctx, r)
	}
	if len(waiting) > 0 {
		if r.AttentionSent {
			return false, nil, nil
		}
		if at := r.OpenedAt.Add(s.set.Attention); now.Before(at) {
			return false, s.clock.After(at.Sub(now)), nil
		}
		r.AttentionSent = true
		return false, nil, s.save(ctx, r, func(tx *store.Tx) error {
			return tx.Event(now, api.EventTypeRoundWaiting, "", true, api.RoundWaitingData{Round: r.ID, WaitingFor: waiting})
		})
	}
	if r.StartsAt == nil {
		starts := now.Add(s.set.Notice)
		updated = *r
		updated.StartsAt, updated.BarrierWaitingFor = &starts, waiting
		if err := s.save(ctx, &updated, func(tx *store.Tx) error {
			return tx.Event(now, api.EventTypeRoundNotice, "", false, api.RoundNoticeData{Round: r.ID, StartsAt: starts})
		}); err != nil {
			return false, nil, err
		}
		*r = updated
	}
	if now.Before(*r.StartsAt) {
		return false, s.clock.After(r.StartsAt.Sub(now)), nil
	}
	for i := range r.Members {
		if rd, ok := s.ready[r.Members[i].Task]; ok {
			r.Members[i].ReadyAt, r.Members[i].Setup = &rd.At, rd.Setup
		}
	}
	if err := s.moveTo(ctx, r, api.Compiling, func(tx *store.Tx) error {
		for _, m := range r.Members {
			if err := tx.Delete(store.Readiness, m.Task); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return false, nil, err
	}
	for _, m := range r.Members {
		delete(s.ready, m.Task)
	}
	return true, nil, nil
}

// compile compiles once for every member and gives each owner only its own errors (§5.5).
func (s *Scheduler) compile(ctx context.Context, r *Round) error {
	s.mu.Unlock()
	res, err := s.prepareAndCompile(ctx)
	s.mu.Lock()
	if err != nil {
		return err
	}
	r.Output = res.Output
	if !res.Failed {
		return s.moveTo(ctx, r, api.Setup, nil)
	}
	errs, unattributed, err := s.attribute(ctx, r, res.Errors)
	if err != nil {
		return err
	}
	now := s.clock.Now()
	var failed []string
	for i, m := range r.Members {
		if len(errs[m.Task]) == 0 {
			continue
		}
		failed = append(failed, m.Task)
		r.Members[i].Outcome = ptr(api.MemberOutcomeCompileFailed)
	}
	if err := s.save(ctx, r, func(tx *store.Tx) error {
		for _, task := range failed {
			shown, truncated := capErrors(errs[task], s.set.MaxDiagnostics)
			if err := tx.Put(store.Results, task, api.TaskResult{Task: task, Round: &r.ID, CompileErrors: shown, Truncated: truncated}); err != nil {
				return err
			}
		}
		return tx.Event(now, api.EventTypeRoundCompileFailed, "", unattributed > 0,
			api.RoundCompileFailedData{Round: r.ID, Tasks: failed, Unattributed: &unattributed})
	}); err != nil {
		return err
	}
	if err := s.applyFailures(ctx, r); err != nil {
		return err
	}
	return s.close(ctx, r)
}

func (s *Scheduler) prepareAndCompile(ctx context.Context) (engine.CompileResult, error) {
	if err := s.engine.Prepare(ctx); err != nil {
		return engine.CompileResult{}, err
	}
	return s.engine.Compile(ctx)
}

// attribute gives each error to the member that owns its path. Errors no member
// owns, and a failed compile with no error to attribute, go to every member (§5.5).
func (s *Scheduler) attribute(ctx context.Context, r *Round, errs []api.CompileError) (map[string][]api.CompileError, int, error) {
	byTask := map[string][]api.CompileError{}
	var unowned []api.CompileError
	for _, e := range errs {
		resp, err := s.wr.GetOwnerWithResponse(ctx, &workreg.GetOwnerParams{Path: e.Path})
		if err != nil {
			return nil, 0, err
		}
		if resp.JSON200 == nil {
			return nil, 0, fmt.Errorf("workreg owner of %s: %s", e.Path, resp.Status())
		}
		if o := resp.JSON200.Owner; o != nil && slices.ContainsFunc(r.Members, func(m Member) bool { return m.Task == o.Id }) {
			byTask[o.Id] = append(byTask[o.Id], e)
		} else {
			unowned = append(unowned, e)
		}
	}
	if len(unowned) > 0 || len(byTask) == 0 {
		for _, m := range r.Members {
			byTask[m.Task] = append(byTask[m.Task], unowned...)
			if len(byTask[m.Task]) == 0 {
				byTask[m.Task] = []api.CompileError{{Path: "", Message: "the compile failed without a parsed error; run validator result --full"}}
			}
		}
	}
	return byTask, len(unowned), nil
}

// setup runs the members' setup scripts one at a time in ready order, then lifts the
// write-hold and queues the turns (§5.6).
func (s *Scheduler) setup(ctx context.Context, r *Round) error {
	if err := s.applyFailures(ctx, r); err != nil {
		return err
	}
	order := readyOrder(r.Members)
	for _, i := range order {
		m := &r.Members[i]
		if m.Outcome != nil || m.Setup == nil || m.SetupDone {
			continue
		}
		task := m.Task
		data := api.SetupTaskData{Round: r.ID, Task: task}
		if !m.SetupStarted {
			m.SetupStarted = true
			if err := s.save(ctx, r, func(tx *store.Tx) error {
				return tx.Event(s.clock.Now(), api.EventTypeSetupStarted, task, false, data)
			}); err != nil {
				m.SetupStarted = false
				return err
			}
		}
		file, entry := m.Setup.File, m.Setup.Entry
		s.mu.Unlock()
		failure, err := s.engine.RunSetup(ctx, file, entry)
		s.mu.Lock()
		if err != nil {
			return err
		}
		m.SetupDone = true
		if failure == "" {
			if err := s.save(ctx, r, func(tx *store.Tx) error {
				return tx.Event(s.clock.Now(), api.EventTypeSetupSucceeded, task, false, data)
			}); err != nil {
				m.SetupDone = false
				return err
			}
			continue
		}
		m.Outcome = ptr(api.MemberOutcomeSetupFailed)
		if err := s.save(ctx, r, func(tx *store.Tx) error {
			if err := tx.Put(store.Results, task, api.TaskResult{Task: task, Round: &r.ID, CompileErrors: []api.CompileError{}, SetupError: &failure}); err != nil {
				return err
			}
			return tx.Event(s.clock.Now(), api.EventTypeSetupFailed, task, false, api.SetupFailedData{Round: r.ID, Task: task, Error: failure})
		}); err != nil {
			m.SetupDone, m.Outcome = false, nil
			return err
		}
		if err := s.applyFailures(ctx, r); err != nil {
			return err
		}
	}
	if err := s.liftHold(ctx, r); err != nil {
		return err
	}
	r.Queue = []string{}
	for _, i := range order {
		if r.Members[i].Outcome == nil {
			r.Queue = append(r.Queue, r.Members[i].Task)
		}
	}
	return s.moveTo(ctx, r, api.Turns, nil)
}

// applyFailures moves members that failed their compile or setup to failed in
// workreg, unless workreg already has it.
func (s *Scheduler) applyFailures(ctx context.Context, r *Round) error {
	for _, m := range r.Members {
		if m.Outcome == nil || s.states[m.Task] != workreg.TaskStateAwaitingTest {
			continue
		}
		note := fmt.Sprintf("Round %d: compile errors in your files. Run `validator result %s`.", r.ID, m.Task)
		if *m.Outcome == api.MemberOutcomeSetupFailed {
			note = fmt.Sprintf("Round %d: your setup script failed. Run `validator result %s`.", r.ID, m.Task)
		}
		if err := s.changeState(ctx, m.Task, workreg.TaskStateFailed, note, ""); err != nil {
			return err
		}
		s.states[m.Task] = workreg.TaskStateFailed
	}
	return nil
}

// turns gives each queued member its turn, one at a time (§5.6).
func (s *Scheduler) turns(ctx context.Context, r *Round, tasks map[string]workreg.Task) (bool, <-chan time.Time, error) {
	t := r.Turn
	if t == nil {
		for len(r.Queue) > 0 {
			next := r.Queue[0]
			// testing too: validator may have moved it, then stopped before saving the turn.
			if task, ok := tasks[next]; !ok || task.State != workreg.TaskStateAwaitingTest && task.State != workreg.TaskStateTesting {
				r.Queue = r.Queue[1:] // released, or moved on outside validator
				if err := s.save(ctx, r, nil); err != nil {
					return false, nil, err
				}
				continue
			}
			s.mu.Unlock()
			scene, err := s.engine.BeginTurn(ctx)
			s.mu.Lock()
			if err != nil {
				return false, nil, err
			}
			if err := s.changeState(ctx, next, workreg.TaskStateTesting, "", ""); err != nil {
				return false, nil, err
			}
			now := s.clock.Now()
			r.Queue = r.Queue[1:]
			r.Turn = &Turn{Task: next, StartedAt: now, Deadline: now.Add(s.set.TurnMax), EngineState: scene}
			if err := s.save(ctx, r, func(tx *store.Tx) error {
				return tx.Event(now, api.EventTypeTurnStarted, next, false, api.TurnStartedData{Round: r.ID, Turn: *s.view(r).CurrentTurn})
			}); err != nil {
				return false, nil, err
			}
			return false, s.clock.After(s.set.TurnMax), nil
		}
		return true, nil, s.close(ctx, r)
	}
	_, active := tasks[t.Task]
	if t.EndedBy == "" && active {
		if now := s.clock.Now(); now.Before(t.Deadline) {
			return false, s.clock.After(t.Deadline.Sub(now)), nil
		}
		ended := *t
		ended.EndedBy, ended.Passed, ended.Report = api.TurnReportEndedByTimeout, false, fmt.Sprintf("The turn ran out of time (%v).", s.set.TurnMax)
		if err := s.recordTurnEnd(ctx, r, ended); err != nil {
			return false, nil, err
		}
	}
	if active {
		if err := s.applyTurn(ctx, r); err != nil {
			return false, nil, err
		}
	}
	state := t.EngineState
	s.mu.Unlock()
	err := s.engine.CleanupTurn(ctx, state)
	s.mu.Lock()
	if err != nil {
		return false, nil, err
	}
	return true, nil, s.finishTurn(ctx, r, active)
}

// recordTurnEnd saves when the task can no longer drive the Editor, before cleanup.
func (s *Scheduler) recordTurnEnd(ctx context.Context, r *Round, ended Turn) error {
	updated := *r
	updated.Turn = &ended
	if err := s.save(ctx, &updated, func(tx *store.Tx) error {
		return tx.Event(s.clock.Now(), api.EventTypeTurnOwnershipEnded, ended.Task, false,
			api.TurnOwnershipEndedData{Round: r.ID, Task: ended.Task, EndedBy: api.TurnOwnershipEndedDataEndedBy(ended.EndedBy)})
	}); err != nil {
		return err
	}
	*r.Turn = ended
	return nil
}

// applyTurn gives workreg the task's state after its turn: awaiting-approval with the
// test reference, or failed with the report. It runs once per turn.
func (s *Scheduler) applyTurn(ctx context.Context, r *Round) error {
	t := r.Turn
	if t.Applied {
		return nil
	}
	var err error
	if t.Passed {
		err = s.changeState(ctx, t.Task, workreg.TaskStateAwaitingApproval, "", testRef(r.ID))
	} else {
		err = s.changeState(ctx, t.Task, workreg.TaskStateFailed, "Your test turn failed: "+t.Report+" Run `validator result "+t.Task+"`.", "")
	}
	if err != nil {
		return err
	}
	t.Applied = true
	return s.save(ctx, r, nil)
}

// finishTurn records the turn's result and clears it; a turn whose task was
// released meanwhile leaves no result.
func (s *Scheduler) finishTurn(ctx context.Context, r *Round, active bool) error {
	t := *r.Turn
	r.Turn = nil
	now := s.clock.Now()
	endedBy := api.TurnEndedDataEndedByReleased
	if active {
		endedBy = api.TurnEndedDataEndedBy(t.EndedBy)
		outcome := api.MemberOutcomeFailed
		switch {
		case t.EndedBy == api.TurnReportEndedByTimeout:
			outcome = api.MemberOutcomeTimedOut
		case t.Passed:
			outcome = api.MemberOutcomePassed
		}
		for i := range r.Members {
			if r.Members[i].Task == t.Task {
				r.Members[i].Outcome = &outcome
			}
		}
	}
	return s.save(ctx, r, func(tx *store.Tx) error {
		if active {
			result := api.TaskResult{Task: t.Task, Round: &r.ID, CompileErrors: []api.CompileError{},
				Turn: &api.TurnReport{Passed: t.Passed, Report: t.Report, Evidence: append([]string{}, t.Evidence...), EndedBy: t.EndedBy}}
			if t.Passed {
				result.TestRef = ptr(testRef(r.ID))
			}
			if err := tx.Put(store.Results, t.Task, result); err != nil {
				return err
			}
		}
		return tx.Event(now, api.EventTypeTurnEnded, t.Task, false, api.TurnEndedData{Round: r.ID, Task: t.Task, Passed: t.Passed, EndedBy: endedBy})
	})
}

// close closes the round; the loop opens the next if a task is awaiting-test.
func (s *Scheduler) close(ctx context.Context, r *Round) error {
	if err := s.liftHold(ctx, r); err != nil {
		return err
	}
	now := s.clock.Now()
	r.ClosedAt = &now
	if err := s.moveTo(ctx, r, api.Closed, nil); err != nil {
		return err
	}
	s.round = nil
	return nil
}

// moveTo changes the round's state and records it, with more changes in the same transaction.
func (s *Scheduler) moveTo(ctx context.Context, r *Round, to api.RoundState, more func(*store.Tx) error) error {
	from := r.State
	r.State = to
	return s.save(ctx, r, func(tx *store.Tx) error {
		if more != nil {
			if err := more(tx); err != nil {
				return err
			}
		}
		return tx.Event(s.clock.Now(), api.EventTypeRoundStateChanged, "", false, api.RoundStateChangedData{Round: r.ID, From: from, To: to})
	})
}

// save stores the round, with more changes in the same transaction.
func (s *Scheduler) save(ctx context.Context, r *Round, more func(*store.Tx) error) error {
	return s.store.Update(ctx, func(tx *store.Tx) error {
		if err := tx.Put(store.Rounds, r.ID, r); err != nil {
			return err
		}
		if more != nil {
			return more(tx)
		}
		return nil
	})
}

// changeState moves a task in workreg as validator. A refused transition means the
// task is already there or has moved on (released, say), so it is not an error.
func (s *Scheduler) changeState(ctx context.Context, task string, to workreg.TaskState, note, ref string) error {
	resp, err := s.wr.ChangeStateWithResponse(ctx, task, &workreg.ChangeStateParams{XCfasParticipant: self},
		workreg.StateChange{State: to, Note: optional(note), Ref: optional(ref)})
	if err != nil {
		return err
	}
	if resp.StatusCode() != http.StatusOK && resp.StatusCode() != http.StatusConflict {
		return fmt.Errorf("workreg %s → %s: %s %s", task, to, resp.Status(), resp.Body)
	}
	return nil
}

// waitingFor lists the members the barrier waits for: those not awaiting-test.
func waitingFor(r *Round, states map[string]workreg.TaskState) []string {
	waiting := []string{}
	for _, m := range r.Members {
		if states[m.Task] != workreg.TaskStateAwaitingTest {
			waiting = append(waiting, m.Task)
		}
	}
	return waiting
}

// readyOrder returns the members' indexes in the order they declared ready.
func readyOrder(members []Member) []int {
	order := make([]int, len(members))
	for i := range order {
		order[i] = i
	}
	slices.SortStableFunc(order, func(a, b int) int {
		// A member moved to awaiting-test outside validator has no ready time; it goes last.
		ta, tb := members[a].ReadyAt, members[b].ReadyAt
		switch {
		case ta == nil && tb == nil:
			return 0
		case ta == nil:
			return 1
		case tb == nil:
			return -1
		}
		return ta.Compare(*tb)
	})
	return order
}

// capErrors keeps at most max errors; truncated reports that some were cut.
func capErrors(errs []api.CompileError, max int) ([]api.CompileError, bool) {
	if len(errs) <= max {
		return errs, false
	}
	return errs[:max], true
}

// testRef is the reference to a passed turn that workreg puts in the commit (§5.8).
func testRef(round int) string { return fmt.Sprintf("validator round %d", round) }

func taskNumber(id string) int {
	n, _ := strconv.Atoi(strings.TrimPrefix(id, "T"))
	return n
}

func ptr[T any](v T) *T { return &v }

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
