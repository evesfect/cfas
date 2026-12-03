package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"slices"

	"github.com/evesfect/unity-orchestration/hub/internal/api"
	"github.com/evesfect/unity-orchestration/hub/internal/sessions"
	"github.com/evesfect/unity-orchestration/hub/internal/shells"
	"github.com/evesfect/unity-orchestration/hub/internal/store"
)

// DefaultAgents is the command each agent's sessions run.
var DefaultAgents = map[api.AgentName][]string{
	api.Claude: {"claude"},
	// Inside its sandbox, neither unity nor codex queue works without an approval prompt (PLAN.md §6.4).
	api.Codex: {"codex", "--sandbox", "danger-full-access"},
}

// go-pty runs sessions in ConPTY on Windows.
var terminalKind = map[bool]api.TerminalKind{true: api.Conpty, false: api.Unix}[runtime.GOOS == "windows"]

// A new terminal starts at this size until a window showing it sends its own.
const initialCols, initialRows = 80, 24

// running is a session started by this hub process.
type running struct {
	sess  *sessions.Session
	ended chan struct{} // closed once the end is recorded
}

func commandFor(agents map[api.AgentName][]string, s api.NewSession, settings api.Settings) []string {
	switch {
	case s.Kind == api.Agent:
		return agents[*s.Agent]
	case s.Shell != nil:
		return *s.Shell
	}
	return settings.Shell
}

// ListSessions returns every session.
func (h *Hub) ListSessions(w http.ResponseWriter, r *http.Request) {
	list, err := h.store.Sessions(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// CreateSession starts a session in the game repository.
func (h *Hub) CreateSession(w http.ResponseWriter, r *http.Request) {
	var body api.NewSession
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	if body.Shell != nil && (body.Kind != api.Shell || !store.ValidCommand(*body.Shell)) {
		writeError(w, http.StatusBadRequest, errors.New("a shell is a program and its arguments, given only for a shell session"))
		return
	}
	sess, err := h.startSession(r.Context(), body, nil, nil)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, sess)
}

// startSession starts a session, adding args to its command and recording the
// issue assigned to it, if any, before clients see it.
func (h *Hub) startSession(ctx context.Context, body api.NewSession, args []string, issue *int) (api.Session, error) {
	settings, err := h.store.Settings(ctx)
	if err != nil {
		return api.Session{}, err
	}
	sess, err := h.store.CreateSession(ctx, body.Kind, body.Agent, deref(body.Name), terminalKind, h.now())
	if err != nil {
		return api.Session{}, err
	}
	if issue != nil {
		if err := h.store.Assign(ctx, sess.Id, *issue, h.now()); err != nil {
			return api.Session{}, err
		}
		sess.Issue = issue
	}
	proc, err := sessions.Start(sessions.Spec{
		Command: append(slices.Clone(commandFor(h.agents, body, settings)), args...),
		Dir:     h.repo,
		Env:     append([]string{"ORCH_ID=" + sess.Participant, fmt.Sprintf("ORCH_SESSION=%d", sess.Id)}, h.env...),
		Cols:    initialCols,
		Rows:    initialRows,
	}, settings.ScrollbackBytes)
	if err != nil {
		h.store.End(context.Background(), sess.Id, api.Crashed, nil, h.now())
		h.broadcastSessions()
		return api.Session{}, fmt.Errorf("start %s session: %w", body.Kind, err)
	}
	run := &running{sess: proc, ended: make(chan struct{})}
	h.smu.Lock()
	h.running[sess.Id] = run
	h.smu.Unlock()
	go h.recordEnd(sess.Id, run)
	h.broadcastSessions()
	return sess, nil
}

// recordEnd waits for a session's process to end and records how it ended. The
// session stays in h.running so its output can still be replayed.
func (h *Hub) recordEnd(id int64, run *running) {
	<-run.sess.Done()
	killed, code := run.sess.Result()
	h.smu.Lock()
	closing := h.closing
	h.smu.Unlock()
	state, exitCode := api.Exited, &code
	switch {
	case closing:
		state, exitCode = api.Crashed, nil
	case killed:
		exitCode = nil
	case code != 0:
		state = api.Crashed
	}
	h.store.End(context.Background(), id, state, exitCode, h.now())
	close(run.ended)
	h.broadcastSessions()
}

// RenameSession renames a session.
func (h *Hub) RenameSession(w http.ResponseWriter, r *http.Request, id int64) {
	var body api.SessionRename
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	sess, err := h.store.Rename(r.Context(), id, body.Name)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	h.broadcastSessions()
	writeJSON(w, http.StatusOK, sess)
}

// KillSession ends a session's process tree and returns once the end is recorded.
func (h *Hub) KillSession(w http.ResponseWriter, r *http.Request, id int64) {
	if _, err := h.store.Session(r.Context(), id); err != nil {
		writeStoreError(w, err)
		return
	}
	if run := h.runningSession(id); run != nil {
		run.sess.Kill()
		<-run.ended
	}
	w.WriteHeader(http.StatusNoContent)
}

// ListShells returns the shells found on the hub's machine.
func (h *Hub) ListShells(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, shells.Detect())
}

// GetSettings returns the hub's settings.
func (h *Hub) GetSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := h.store.Settings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

// UpdateSettings changes the settings given.
func (h *Hub) UpdateSettings(w http.ResponseWriter, r *http.Request) {
	var body api.SettingsUpdate
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}
	settings, err := h.store.UpdateSettings(r.Context(), body)
	if err != nil {
		writeStoreError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, settings)
}

// Close ends every running session, recording it as crashed, and returns once all are recorded.
func (h *Hub) Close() {
	h.smu.Lock()
	h.closing = true
	all := make([]*running, 0, len(h.running))
	for _, run := range h.running {
		all = append(all, run)
	}
	h.smu.Unlock()
	for _, run := range all {
		run.sess.Kill()
		<-run.ended
	}
}

func (h *Hub) runningSession(id int64) *running {
	h.smu.Lock()
	defer h.smu.Unlock()
	return h.running[id]
}

// sessionsMessageLocked reads the session list; callers hold h.listMu so no change
// can be broadcast between reading the list and acting on it.
func (h *Hub) sessionsMessageLocked() ([]byte, error) {
	list, err := h.store.Sessions(context.Background())
	if err != nil {
		return nil, err
	}
	return json.Marshal(api.SessionsMessage{Type: api.Sessions, Sessions: list})
}

// broadcastSessions sends the current session list to every client.
func (h *Hub) broadcastSessions() {
	h.listMu.Lock()
	defer h.listMu.Unlock()
	data, err := h.sessionsMessageLocked()
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.broadcastRawLocked(data)
}

// handleClientMessage applies one message from c. Only c's reader calls it, so c.subs needs no lock.
func (h *Hub) handleClientMessage(c *client, data []byte) {
	var m api.ClientMessage
	if err := json.Unmarshal(data, &m); err != nil {
		return
	}
	v, err := m.ValueByDiscriminator()
	if err != nil {
		return
	}
	switch m := v.(type) {
	case api.SubscribeMessage:
		run := h.runningSession(m.Session)
		if run == nil {
			return
		}
		if detach := c.subs[m.Session]; detach != nil {
			detach()
		}
		c.subs[m.Session] = run.sess.Attach(m.Since, func(offset int64, data []byte) {
			msg, _ := json.Marshal(api.OutputMessage{Type: api.Output, Session: m.Session, Offset: offset, Data: data})
			h.sendTo(c, msg)
		})
	case api.UnsubscribeMessage:
		if detach := c.subs[m.Session]; detach != nil {
			detach()
			delete(c.subs, m.Session)
		}
	case api.InputMessage:
		if run := h.runningSession(m.Session); run != nil {
			run.sess.Write([]byte(m.Data))
		}
	case api.ResizeMessage:
		if run := h.runningSession(m.Session); run != nil && m.Cols > 0 && m.Rows > 0 {
			run.sess.Resize(m.Cols, m.Rows)
		}
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, err error) {
	writeJSON(w, status, api.Error{Message: err.Error()})
}

func writeStoreError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, err)
	case errors.Is(err, store.ErrInvalid):
		writeError(w, http.StatusBadRequest, err)
	case errors.Is(err, store.ErrConflict):
		writeError(w, http.StatusConflict, err)
	default:
		writeError(w, http.StatusInternalServerError, err)
	}
}
