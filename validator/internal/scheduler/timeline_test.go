package scheduler

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/evesfect/cfas/validator/internal/api"
	"github.com/evesfect/cfas/validator/internal/engine"
	"github.com/evesfect/cfas/validator/internal/workreg"
)

func TestTimelineRecordsBarrierChanges(t *testing.T) {
	t.Parallel()
	e := newEnv(t, &engine.Fake{})
	e.until("initial Editor health", func(st api.Status) bool { return st.Editor.Reachable })
	o1, t1 := e.agent(1, "combat")
	o2, t2 := e.agent(2, "ui")
	o3, t3 := e.agent(3, "audio")
	if r := e.ready(o1, t1, nil); r.JSON200 == nil {
		t.Fatalf("ready: %s", r.Body)
	}
	events := e.events()
	i := slices.IndexFunc(events, func(ev api.Event) bool { return ev.Type == api.EventTypeRoundOpened })
	if i < 0 {
		t.Fatal("no round.opened event")
	}
	opened := events[i]
	var snapshot api.RoundOpenedData
	if err := json.Unmarshal(eventBody(t, opened), &snapshot); err != nil || !reflect.DeepEqual(snapshot.Round.WaitingFor, []string{t2, t3}) {
		t.Fatalf("round.opened: %s, %v", eventBody(t, opened), err)
	}

	for _, tc := range []struct {
		name string
		act  func()
		kind string
		wait []string
	}{
		{"one blocker becomes ready", func() { e.ready(o2, t2, nil) }, "round.barrier_changed", []string{t3}},
		{"last blocker becomes ready", func() { e.ready(o3, t3, nil) }, "round.notice", []string{}},
		{"withdrawal cancels notice", func() {
			r, err := e.client.WithdrawReadyWithResponse(ctx, t3, &api.WithdrawReadyParams{XCfasParticipant: o3})
			if err != nil || r.StatusCode() != http.StatusNoContent {
				t.Fatalf("withdraw: %v, %v", r, err)
			}
		}, "round.barrier_changed", []string{t3}},
		{"release unblocks the barrier", func() {
			r, err := e.wr.ReleaseTaskWithResponse(ctx, t3, &workreg.ReleaseTaskParams{XCfasParticipant: "human:eve"}, workreg.ReleaseTaskJSONRequestBody{})
			if err != nil || r.JSON200 == nil {
				t.Fatalf("release: %v, %v", r, err)
			}
		}, "round.notice", []string{}},
	} {
		t.Log(tc.name)
		before := e.events()
		tc.act()
		e.until(tc.name, func(st api.Status) bool {
			return st.Round != nil && reflect.DeepEqual(st.Round.WaitingFor, tc.wait) && (st.Round.StartsAt == nil) == (len(tc.wait) > 0) && len(e.events()) > len(before)
		})
		events := e.events()[len(before):]
		if len(events) != 1 || string(events[0].Type) != tc.kind {
			t.Fatalf("%s: wanted exactly %s, got %v", tc.name, tc.kind, events)
		}
		if tc.kind == "round.barrier_changed" {
			assertTimelineEvent(t, events[0], tc.kind, "", fmt.Sprintf(`{"round":1,"waitingFor":[%q]}`, tc.wait[0]))
		}
	}

	e.restart()
	want := e.events()[i+1:]
	if got := e.replay(opened.Seq, len(want)); !reflect.DeepEqual(got, want) {
		t.Fatalf("replayed events differ: got %v, wanted %v", got, want)
	}
}

func (e *env) events() []api.Event {
	e.t.Helper()
	events, err := e.store.Events(ctx, 0)
	if err != nil {
		e.t.Fatal(err)
	}
	return events
}

func (e *env) replay(since int64, count int) []api.Event {
	e.t.Helper()
	rctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	resp, err := e.client.StreamEvents(rctx, &api.StreamEventsParams{Since: &since})
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		e.t.Fatalf("event stream: %s, headers %v", resp.Status, resp.Header)
	}
	var events []api.Event
	lines := bufio.NewScanner(resp.Body)
	for len(events) < count && lines.Scan() {
		var seq int64
		if _, err := fmt.Sscanf(lines.Text(), "id: %d", &seq); err != nil || seq <= since || !lines.Scan() {
			e.t.Fatalf("invalid SSE event ID %q after %d: %v", lines.Text(), since, err)
		}
		var ev api.Event
		data, ok := strings.CutPrefix(lines.Text(), "data: ")
		if err := json.Unmarshal([]byte(data), &ev); !ok || err != nil || ev.Seq != seq || !lines.Scan() || lines.Text() != "" {
			e.t.Fatalf("invalid SSE frame for %d: %v", seq, err)
		}
		events = append(events, ev)
		since = seq
	}
	if len(events) != count {
		e.t.Fatalf("replayed %d of %d events: %v", len(events), count, lines.Err())
	}
	return events
}

func eventBody(t *testing.T, ev api.Event) []byte {
	t.Helper()
	body, err := ev.Data.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func assertTimelineEvent(t *testing.T, ev api.Event, kind, task, body string) {
	t.Helper()
	gotTask := ""
	if ev.Task != nil {
		gotTask = *ev.Task
	}
	var got, want any
	if err := json.Unmarshal(eventBody(t, ev), &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(body), &want); err != nil {
		t.Fatal(err)
	}
	if string(ev.Type) != kind || gotTask != task || ev.Attention || !reflect.DeepEqual(got, want) {
		t.Errorf("event: %s task=%q attention=%v data=%s; want %s task=%q attention=false data=%s", ev.Type, gotTask, ev.Attention, eventBody(t, ev), kind, task, body)
	}
}
