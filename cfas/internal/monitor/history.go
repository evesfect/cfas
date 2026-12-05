package monitor

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

func buildTimeline(events []event, agents []Agent) []Lane {
	ordered := slices.Clone(events)
	slices.SortStableFunc(ordered, func(a, b event) int { return a.TS.Compare(b.TS) })
	round := &Lane{Name: "Round"}
	editor := &Lane{Name: "Unity Editor"}
	lanes := map[string]*Lane{}
	active := map[string]string{}
	owner := map[string]string{}
	tasks := map[string]string{}
	activity := map[string]string{}
	names := map[string]Agent{}
	for _, a := range agents {
		names[a.ID] = a
	}
	change := func(l *Lane, at time.Time, label, kind, detail string) {
		if n := len(l.Spans); n > 0 {
			last := &l.Spans[n-1]
			if last.End.IsZero() {
				if last.Label == label && last.Kind == kind && last.Detail == detail {
					return
				}
				if last.Start.Equal(at) {
					l.Spans = l.Spans[:n-1]
				} else {
					last.End = at
				}
			}
		}
		if label != "" {
			l.Spans = append(l.Spans, Span{Start: at, Label: label, Kind: kind, Detail: detail})
		}
	}
	lane := func(id string) *Lane {
		if l := lanes[id]; l != nil {
			return l
		}
		a := names[id]
		if a.Name == "" {
			a.Name = id
		}
		if a.Kind == "" {
			a.Kind, _, _ = strings.Cut(id, ":")
		}
		l := &Lane{Name: a.Name, Kind: a.Kind}
		lanes[id] = l
		return l
	}
	labelForTask := func(id string) string {
		if a := names[owner[id]]; a.Name != "" {
			return a.Name + " / " + id
		}
		return id
	}
	agentState := func(id string, at time.Time, detail string) {
		if id == "" || strings.HasPrefix(id, "human:") {
			return
		}
		task := active[id]
		state := tasks[task]
		label, kind := "Unknown", "unknown"
		switch {
		case activity[id] == "gone":
			label, kind = "Session ended", "idle"
		case activity[id] == "needs-input":
			label, kind = "Needs input", "wait"
		case state == "question":
			label, kind = "Question", "wait"
		case state == "awaiting-approval":
			label, kind = "Awaiting approval", "wait"
		case state == "blocked":
			label, kind = "Blocked", "wait"
		case state == "awaiting-test":
			label, kind = "Ready / waiting", "wait"
		case state == "testing":
			label, kind = "Testing", "test"
		case state == "failed":
			label, kind = "Failed (task state)", "wait"
		case activity[id] == "idle":
			label, kind = "Idle", "idle"
		case activity[id] == "working":
			label, kind = "Working", "work"
		case state == "implementing":
			label, kind = "Implementing (task state)", "work"
		}
		if detail == "" {
			detail = task
		}
		change(lane(id), at, label, kind, detail)
	}
	var editorTask string
	barrier := func(at time.Time, waitFor []string) {
		waits := make([]string, 0, len(waitFor))
		for _, t := range waitFor {
			waits = append(waits, labelForTask(t))
		}
		if len(waits) > 0 {
			change(round, at, "Barrier wait", "wait", "Waiting for "+strings.Join(waits, ", "))
		}
	}
	for _, ev := range ordered {
		type link struct{ ID, Owner, State, Kind, Name, Activity string }
		var d struct {
			Task          json.RawMessage
			Participant   link
			ParticipantID string
			Activity      string
			From, To      string
			Round         json.RawMessage
			WaitingFor    []string
			Turn          struct{ Task string }
			Blocker       struct{ Kind, Text string }
			Note          string
		}
		if ev.TS.IsZero() || json.Unmarshal(ev.Data, &d) != nil {
			continue
		}
		id := ev.Task
		switch ev.Type {
		case "participant.registered", "participant.unregistered":
			p := d.Participant
			if p.ID == "" {
				continue
			}
			if names[p.ID].Name == "" {
				names[p.ID] = Agent{ID: p.ID, Name: p.Name, Kind: p.Kind}
			}
			if ev.Type == "participant.unregistered" {
				activity[p.ID] = "gone"
			} else {
				activity[p.ID] = p.Activity
			}
			agentState(p.ID, ev.TS, "")
		case "participant.activity", "participant.activity_changed":
			pid, state := d.ParticipantID, d.Activity
			if pid == "" {
				pid = d.Participant.ID
			}
			if state == "" {
				state = d.Participant.Activity
			}
			if state == "" {
				state = d.To
			}
			if pid == "" || state == "" {
				continue
			}
			activity[pid] = state
			agentState(pid, ev.TS, "")
		case "task.claimed":
			var task link
			if json.Unmarshal(d.Task, &task) != nil || task.ID == "" || task.Owner == "" {
				continue
			}
			owner[task.ID], active[task.Owner], tasks[task.ID] = task.Owner, task.ID, task.State
			agentState(task.Owner, ev.TS, "")
		case "task.state_changed":
			if d.To == "testing" {
				continue
			} // Only validator's turn event certifies ownership and test start.
			tasks[id] = d.To
			if active[owner[id]] == id {
				agentState(owner[id], ev.TS, d.Note)
			}
		case "task.blocked", "task.unblocked", "task.rejected", "task.approved", "task.released":
			switch ev.Type {
			case "task.blocked":
				tasks[id] = "blocked"
				if d.Blocker.Kind == "question" {
					tasks[id] = "question"
				}
			case "task.unblocked":
				tasks[id] = "implementing"
			case "task.rejected":
				tasks[id] = "failed"
			case "task.approved", "task.released":
				delete(tasks, id)
			}
			if who := owner[id]; who != "" && active[who] == id {
				if ev.Type == "task.approved" || ev.Type == "task.released" {
					delete(active, who)
				}
				agentState(who, ev.TS, d.Blocker.Text)
			}
		case "task.recovered":
			if active[d.From] == id {
				delete(active, d.From)
				agentState(d.From, ev.TS, "")
			}
			owner[id], active[d.To] = d.To, id
			agentState(d.To, ev.TS, "")
		case "round.opened":
			var r struct {
				ID         int
				WaitingFor []string
			}
			if json.Unmarshal(d.Round, &r) != nil {
				continue
			}
			change(round, ev.TS, "Open", "wait", fmt.Sprintf("Round %d", r.ID))
			barrier(ev.TS, r.WaitingFor)
		case "round.waiting", "round.barrier_changed":
			barrier(ev.TS, d.WaitingFor)
		case "round.notice":
			change(round, ev.TS, "Starting soon", "wait", "Barrier met; waiting for the compile notice period")
		case "round.state_changed":
			switch d.To {
			case "waiting-run":
				change(round, ev.TS, "Waiting to run", "wait", "User must start the round")
			case "compiling":
				change(round, ev.TS, "Compile", "build", "One shared compile")
				change(editor, ev.TS, "Compile", "build", "Shared compile")
			case "setup":
				change(round, ev.TS, "Setup", "build", "Round setup")
				change(editor, ev.TS, "", "", "")
			case "turns":
				change(round, ev.TS, "Test turns", "test", "Exclusive Editor turns")
				change(editor, ev.TS, "", "", "")
			case "closed", "aborted":
				change(round, ev.TS, "", "", "")
				change(editor, ev.TS, "", "", "")
				editorTask = ""
			}
		case "setup.started":
			if id == "" {
				_ = json.Unmarshal(d.Task, &id)
			}
			if id != "" {
				change(editor, ev.TS, "Setup "+id, "build", "Setup script for "+labelForTask(id))
			}
		case "setup.succeeded", "setup.failed":
			change(editor, ev.TS, "", "", "")
		case "turn.started":
			editorTask = d.Turn.Task
			if editorTask == "" {
				continue
			}
			change(editor, ev.TS, labelForTask(editorTask), "test", "Exclusive Editor turn")
			tasks[editorTask] = "testing"
			if who := owner[editorTask]; who != "" && active[who] == editorTask {
				agentState(who, ev.TS, "")
			}
		case "turn.ended", "turn.ownership_ended":
			if id == "" {
				_ = json.Unmarshal(d.Task, &id)
			}
			if id == "" {
				continue
			}
			if id == editorTask {
				change(editor, ev.TS, "", "", "")
				editorTask = ""
			}
			if tasks[id] == "testing" {
				tasks[id] = ""
				if who := owner[id]; who != "" && active[who] == id {
					agentState(who, ev.TS, "")
				}
			}
		}
	}
	out := []Lane{*round, *editor}
	ids := make([]string, 0, len(lanes))
	for id := range lanes {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		out = append(out, *lanes[id])
	}
	return out
}
