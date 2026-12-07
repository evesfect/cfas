package monitor

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/evesfect/cfas/cfas/internal/agentview"
	"github.com/evesfect/cfas/cfas/internal/validator"
	"github.com/evesfect/cfas/cfas/internal/workreg"
)

// Watch follows both read-only service event feeds. It closes the channel and
// cancels the HTTP requests when ctx ends; it does not manage either service.
func Watch(ctx context.Context, workregURL, validatorURL, project string) (<-chan Snapshot, error) {
	w, err := workreg.NewClientWithResponses(workregURL)
	if err != nil {
		return nil, err
	}
	v, err := validator.NewClientWithResponses(validatorURL)
	if err != nil {
		return nil, err
	}
	out := make(chan Snapshot, 1)
	go watch(ctx, out, w, v, workregURL, validatorURL, project)
	return out, nil
}

type serviceView struct {
	connected, stale bool
	snapshot         Snapshot
	events           []event
	disconnectedAt   time.Time
}

func (v serviceView) health() string {
	if v.connected && !v.stale && !v.snapshot.Now.IsZero() {
		return "up"
	}
	if !v.snapshot.Now.IsZero() {
		return "stale"
	}
	if v.connected {
		return "connecting"
	}
	return "down"
}

func (v serviceView) timelineCutoff() time.Time {
	if v.connected && !v.stale {
		return time.Time{}
	}
	if !v.snapshot.Now.IsZero() {
		return v.snapshot.Now
	}
	return v.disconnectedAt
}

func capStaleTimeline(lanes []Lane, phases []Span, work, validator serviceView) {
	workUntil, validatorUntil := work.timelineCutoff(), validator.timelineCutoff()
	if n := len(phases); n > 0 && phases[n-1].End.IsZero() {
		phases[n-1].ObservedUntil = validatorUntil // phases come from validator
	}
	for _, lane := range lanes {
		if len(lane.Spans) == 0 {
			continue
		}
		span := &lane.Spans[len(lane.Spans)-1]
		if !span.End.IsZero() {
			continue
		}
		switch {
		case (span.Kind == "test" || span.Kind == "build") && (workUntil.IsZero() || !validatorUntil.IsZero() && validatorUntil.Before(workUntil)):
			span.ObservedUntil = validatorUntil
		default:
			span.ObservedUntil = workUntil
		}
	}
}

func watch(ctx context.Context, out chan Snapshot, w *workreg.ClientWithResponses, v *validator.ClientWithResponses, workregURL, validatorURL, project string) {
	defer close(out)
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = 5 * time.Second
	feedClient := &http.Client{Transport: transport}
	defer feedClient.CloseIdleConnections()
	we, ve := make(chan update, 256), make(chan update, 256)
	go follow(ctx, feedClient, workregURL, we)
	go follow(ctx, feedClient, validatorURL, ve)
	wr, vr := make(chan bool, 1), make(chan bool, 1)
	ws, vs := make(chan Snapshot), make(chan Snapshot)
	go loadViews(ctx, wr, ws, func(ctx context.Context) Snapshot { return loadRegistry(ctx, w) })
	go loadViews(ctx, vr, vs, func(ctx context.Context) Snapshot { return loadValidator(ctx, v) })
	var work, engine serviceView
	var timer *time.Timer
	var tick <-chan time.Time
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	dirtyW, dirtyV := false, false
	schedule := func() {
		if tick == nil {
			if timer == nil {
				timer = time.NewTimer(120 * time.Millisecond)
			} else {
				timer.Reset(120 * time.Millisecond)
			}
			tick = timer.C
		}
	}
	request := func(ch chan bool) {
		select {
		case ch <- true:
		default:
		}
	}
	publish := func() {
		a, b := work.snapshot, engine.snapshot
		s := Snapshot{Project: project, Workreg: work.health(), Validator: engine.health(), Engine: b.Engine, Priority: b.Priority, Approval: a.Approval, Testing: b.Testing, Agents: a.Agents, Holds: a.Holds, Audit: a.Audit, Round: b.Round, Now: time.Now()}
		if a.Project != "" {
			s.Project = a.Project
		}
		if s.Engine == "" {
			s.Engine = "unknown"
		} else if s.Validator == "stale" {
			s.Engine = "stale"
		}
		events := append(slices.Clone(work.events), engine.events...)
		for _, ev := range events {
			if ev.Project != "" {
				s.Project = ev.Project
				break
			}
		}
		s.Timeline, s.Phases = buildTimeline(events, s.Agents)
		skipped := skippedApprovals(work.events)
		for i, a := range s.Agents {
			if note, ok := skipped[a.ID]; ok && a.Task == "" {
				s.Agents[i].Detail = strings.TrimPrefix(a.Detail+" | "+note, " | ")
			}
		}
		capStaleTimeline(s.Timeline, s.Phases, work, engine)
		results, attention := roundResults(engine.events)
		s.Round = append(slices.Clone(s.Round), results...)
		s.Attention = append(slices.Clone(b.Attention), attention...)
		slices.SortStableFunc(events, func(x, y event) int { return y.TS.Compare(x.TS) })
		for _, ev := range events[:min(100, len(events))] {
			entry := fmt.Sprintf("%s  %s", ev.TS.Local().Format("15:04:05"), ev.Type)
			if ev.Task != "" {
				entry += "  " + ev.Task
			}
			if ev.Type == "task.approved" {
				entry += approvalNote(work.events, ev)
			}
			if ev.Attention {
				entry += "  · needs you"
			}
			s.Events = append(s.Events, entry)
		}
		select {
		case <-out:
		default:
		}
		select {
		case out <- s:
		case <-ctx.Done():
		}
	}
	accept := func(view *serviceView, u update) bool {
		changed := view.connected != u.connected
		view.connected = u.connected
		if changed && !u.connected {
			view.stale = true
			view.disconnectedAt = time.Now()
		}
		if u.event.Seq > 0 {
			view.events = append(view.events, u.event)
		}
		return changed
	}
	loaded := func(view *serviceView, x Snapshot) {
		if !x.Now.IsZero() {
			view.snapshot = x
			view.stale = !view.connected
		} else {
			view.stale = true
		}
	}
	publish()
	for {
		select {
		case <-ctx.Done():
			return
		case u := <-we:
			changed := accept(&work, u)
			if changed && !u.connected {
				publish()
			}
			if u.connected && (changed || u.event.Seq > 0) {
				dirtyW = true
				schedule()
			}
		case u := <-ve:
			changed := accept(&engine, u)
			if changed && !u.connected {
				publish()
			}
			if u.connected && (changed || u.event.Seq > 0) {
				dirtyV = true
				schedule()
			}
		case <-tick:
			tick = nil
			if dirtyW && work.connected {
				request(wr)
			}
			if dirtyV && engine.connected {
				request(vr)
			}
			dirtyW, dirtyV = false, false
			publish()
		case s := <-ws:
			loaded(&work, s)
			publish()
		case s := <-vs:
			loaded(&engine, s)
			publish()
		}
	}
}

func loadViews(ctx context.Context, requests <-chan bool, out chan<- Snapshot, load func(context.Context) Snapshot) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-requests:
			bounded, cancel := context.WithTimeout(ctx, 4*time.Second)
			s := load(bounded)
			cancel()
			select {
			case out <- s:
			case <-ctx.Done():
				return
			}
		}
	}
}

func loadRegistry(ctx context.Context, c *workreg.ClientWithResponses) Snapshot {
	p, err := c.ListParticipantsWithResponse(ctx)
	if err != nil || p.JSON200 == nil {
		return Snapshot{}
	}
	active := true
	t, err := c.ListTasksWithResponse(ctx, &workreg.ListTasksParams{Active: &active})
	if err != nil || t.JSON200 == nil {
		return Snapshot{}
	}
	h, err := c.ListHoldsWithResponse(ctx)
	if err != nil || h.JSON200 == nil {
		return Snapshot{}
	}
	s := Snapshot{Now: time.Now(), Agents: registryAgents(*p.JSON200, *t.JSON200)}
	if projects, err := c.ListProjectsWithResponse(ctx); err == nil && projects.JSON200 != nil && len(*projects.JSON200) == 1 {
		s.Project = (*projects.JSON200)[0].Name
		if a := (*projects.JSON200)[0].Approval; a != nil {
			s.Approval = string(a.Mode)
		}
	}
	for _, hold := range *h.JSON200 {
		restriction := Hold{Detail: hold.Id + "  " + hold.Reason + "  ·  " + strings.Join(hold.Paths, ", ")}
		if hold.ExpiresAt != nil {
			restriction.ExpiresAt = *hold.ExpiresAt
			restriction.Detail += "  ·  expires " + hold.ExpiresAt.Local().Format(time.TimeOnly)
		}
		s.Holds = append(s.Holds, restriction)
	}
	if audit, err := c.AuditWithResponse(ctx, &workreg.AuditParams{}); err == nil && audit.JSON200 != nil {
		for _, f := range audit.JSON200.Files {
			switch {
			case f.Status == workreg.Unattributed:
				s.Audit = append(s.Audit, "Unattributed  "+f.Path)
			case f.Status == workreg.Foreign || f.Task != nil && f.EditedBy != nil && f.Task.Owner != *f.EditedBy:
				s.Audit = append(s.Audit, "Foreign  "+f.Path)
			}
		}
	} else {
		s.Audit = []string{"Audit unavailable"}
	}
	return s
}

func registryAgents(participants []workreg.ParticipantRecord, tasks []workreg.Task) []Agent {
	var agents []Agent
	for _, p := range participants {
		if p.Kind == workreg.Human {
			continue
		}
		name := agentview.Name(p)
		a := Agent{ID: p.Id, Name: name, Kind: string(p.Kind), Status: strings.TrimPrefix(agentview.Status(p, tasks), name+" ")}
		var detail []string
		var questions, approvals, stale []string
		if p.Activity != nil && *p.Activity == workreg.NeedsInput {
			a.Reasons = append(a.Reasons, "Needs input")
		}
		for _, t := range agentview.ActiveTasks(p, tasks) {
			if a.Task == "" {
				a.Task = t.Id
				a.TaskTitle = agentview.TaskLabel(t.Issue, t.Title)
				if t.Title != nil && *t.Title != "" {
					a.TaskTitle = *t.Title
				}
			}
			entry := fmt.Sprintf("%s · %s", t.Id, agentview.TaskLabel(t.Issue, t.Title))
			var systems []string
			for _, scope := range t.Scope {
				if scope.System != nil && !slices.Contains(systems, *scope.System) {
					systems = append(systems, *scope.System)
				}
			}
			if len(systems) > 0 {
				entry += " · " + strings.Join(systems, ", ")
			}
			if t.Blocker != nil && t.Blocker.Kind == workreg.Question {
				questions = append(questions, "Question: "+t.Id)
				entry += " · Question: " + t.Blocker.Text
			}
			if t.State == workreg.TaskStateAwaitingApproval {
				approvals = append(approvals, "Awaiting approval: "+t.Id)
			}
			if t.Stale {
				stale = append(stale, "Stale claim: "+t.Id)
			}
			detail = append(detail, entry)
		}
		a.Reasons = append(a.Reasons, questions...)
		a.Reasons = append(a.Reasons, approvals...)
		a.Reasons = append(a.Reasons, stale...)
		a.Detail = strings.Join(detail, " | ")
		agents = append(agents, a)
	}
	return agents
}

func loadValidator(ctx context.Context, c *validator.ClientWithResponses) Snapshot {
	r, err := c.GetStatusWithResponse(ctx)
	if err != nil || r.JSON200 == nil {
		return Snapshot{}
	}
	st := r.JSON200
	s := Snapshot{Priority: string(st.Priority), Testing: string(st.Testing.Mode), Now: time.Now(), Engine: "up"}
	if !st.Editor.Reachable {
		s.Engine = "down"
	}
	if dialog := st.Editor.Dialog; dialog != nil {
		s.Engine = "dialog"
		s.Attention = append(s.Attention, "Editor dialog: "+dialog.Title+" — "+dialog.Message)
	}
	if a := st.Editor.AutoRefresh; a != nil && *a != "" && *a != "disabled" {
		s.Attention = append(s.Attention, "Editor Auto Refresh: "+*a)
	}
	s.Round = []string{"No active round  ·  Editor lock: " + st.Lock}
	if round := st.Round; round != nil {
		s.Round = []string{fmt.Sprintf("Round %d · %s  ·  Editor lock: %s", round.Id, round.State, st.Lock)}
		if round.Stopping != nil && *round.Stopping {
			s.Round = append(s.Round, "Stops at the next safe boundary")
		}
		if round.EditorSafetyPending != nil && *round.EditorSafetyPending {
			s.Attention = append(s.Attention, "Editor lock held pending safe confirmation")
		}
		if len(round.WaitingFor) > 0 {
			s.Round = append(s.Round, "Waiting for: "+strings.Join(round.WaitingFor, ", "))
		}
		if t := round.CurrentTurn; t != nil {
			s.Round = append(s.Round, fmt.Sprintf("Turn: %s · deadline %s", t.Task, t.Deadline.Local().Format(time.TimeOnly)))
		}
		if len(round.Queue) > 0 {
			s.Round = append(s.Round, "Queue: "+strings.Join(round.Queue, ", "))
		}
		if round.State == validator.WaitingRun {
			s.Attention = append(s.Attention, fmt.Sprintf("Round %d is waiting to run", round.Id))
		}
		for _, m := range round.Members {
			label := "not ready"
			if m.Ready {
				label = "ready"
			}
			if m.NoTurn != nil && m.Outcome == nil {
				label = "compile only"
			}
			if m.Outcome != nil {
				label = string(*m.Outcome)
			}
			s.Round = append(s.Round, fmt.Sprintf("%s · %s · %s · %s", m.Task, agentview.TaskLabel(m.Issue, m.Title), m.Owner, label))
		}
	}
	return s
}

func roundResults(events []event) (result, attention []string) {
	compileFailed := false
	var barrier string
	for _, ev := range events {
		switch ev.Type {
		case "round.opened":
			result = nil
			attention = nil
			barrier = ""
			compileFailed = false
		case "round.waiting", "round.barrier_changed":
			var d struct{ WaitingFor []string }
			if (barrier != "" || ev.Attention) && json.Unmarshal(ev.Data, &d) == nil && len(d.WaitingFor) > 0 {
				barrier = "Barrier needs attention: " + strings.Join(d.WaitingFor, ", ")
			}
		case "round.notice":
			barrier = ""
		case "round.compile_failed":
			var d struct {
				Tasks        []string
				Unattributed int
			}
			if json.Unmarshal(ev.Data, &d) == nil {
				compileFailed = true
				message := "Compile errors"
				if len(d.Tasks) > 0 {
					message += ": " + strings.Join(d.Tasks, ", ")
				}
				if d.Unattributed > 0 {
					message += fmt.Sprintf(" (%d unattributed)", d.Unattributed)
					attention = append(attention, message)
				}
				result = append(result, message)
			}
		case "round.state_changed":
			var d struct{ From, To string }
			if json.Unmarshal(ev.Data, &d) == nil {
				if d.To != "open" {
					barrier = ""
				}
				if d.From == "compiling" && d.To == "setup" && !compileFailed {
					result = append(result, "Shared compile passed")
				}
			}
		case "setup.failed", "setup.succeeded":
			var d struct{ Task, Error string }
			if json.Unmarshal(ev.Data, &d) == nil {
				message := "Setup passed: " + d.Task
				if ev.Type == "setup.failed" {
					message = "Setup failed: " + d.Task + " · " + d.Error
				}
				result = append(result, message)
			}
		}
	}
	if barrier != "" {
		attention = append(attention, barrier)
	}
	return result, attention
}

// approvalNote describes a commit: with its hash, and the agent's reason when it
// was made without the user (approved by service:workreg).
func approvalNote(events []event, approved event) string {
	var d struct{ Commit, ApprovedBy string }
	if json.Unmarshal(approved.Data, &d) != nil {
		return ""
	}
	note := "  committed " + d.Commit[:min(7, len(d.Commit))]
	if d.ApprovedBy != "service:workreg" {
		return note
	}
	reason := ""
	for _, ev := range events {
		var c struct{ To, SkipApproval string }
		if ev.Task == approved.Task && ev.Type == "task.state_changed" && json.Unmarshal(ev.Data, &c) == nil && c.To == "awaiting-approval" {
			reason = c.SkipApproval
		}
	}
	if reason == "" {
		return note + " · approval skipped (auto)"
	}
	return note + fmt.Sprintf(" · approval skipped: %q", reason)
}

// skippedApprovals is each agent's last commit, when it was made without the user.
func skippedApprovals(events []event) map[string]string {
	notes := map[string]string{}
	for _, ev := range events {
		var d struct{ Owner, ApprovedBy string }
		if ev.Type != "task.approved" || json.Unmarshal(ev.Data, &d) != nil || d.Owner == "" {
			continue
		}
		delete(notes, d.Owner)
		if d.ApprovedBy == "service:workreg" {
			notes[d.Owner] = ev.Task + " ·" + strings.TrimPrefix(approvalNote(events, ev), " ")
		}
	}
	return notes
}
