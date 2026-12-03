package server

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/evesfect/cfas/hub/internal/api"
)

// workregRequest is one request the fake workreg received.
type workregRequest struct {
	method, uri, participant, body string
}

// fakeWorkreg records every request except the event stream, which the hub follows on its own,
// and answers each with status and body.
func fakeWorkreg(t *testing.T, status int, body string) (string, func() []workregRequest) {
	t.Helper()
	var (
		mu  sync.Mutex
		got []workregRequest
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/events" {
			http.Error(w, "no events here", http.StatusNotFound)
			return
		}
		data, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = append(got, workregRequest{r.Method, r.URL.RequestURI(), r.Header.Get("X-Cfas-Participant"), string(data)})
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, func() []workregRequest {
		mu.Lock()
		defer mu.Unlock()
		return append([]workregRequest(nil), got...)
	}
}

// workregHub runs a hub that follows the given workreg, with owner as its owner setting.
func workregHub(t *testing.T, workregURL, owner string) string {
	t.Helper()
	url, h := startHubWith(t, Options{}, Service{Name: api.Workreg, URL: workregURL})
	if owner != "" {
		if _, err := h.store.UpdateSettings(context.Background(), api.SettingsUpdate{Owner: &owner}); err != nil {
			t.Fatal(err)
		}
	}
	return url
}

func send(t *testing.T, method, url, body string) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

// Every /workreg operation is exactly one call to workreg at the same path, as the
// owner where workreg needs a participant, and workreg's answer comes back unchanged.
func TestWorkregOperationsForwardOneCallAsOwner(t *testing.T) {
	t.Parallel()
	const owner = "human:eve"
	tests := []struct {
		name, method, path, body string
		participant              string // the participant workreg must see
	}{
		{"list", "GET", "/tasks?active=true", "", ""},
		{"history", "GET", "/tasks/T1/history", "", ""},
		{"holds", "GET", "/holds", "", ""},
		{"audit", "GET", "/audit?task=T1", "", ""},
		{"owner", "GET", "/owners?path=Assets%2FA.cs", "", ""},
		{"conflicts", "POST", "/conflicts/check", `{"issue":1,"paths":["Assets/**"]}`, ""},
		{"claim", "POST", "/tasks", `{"issue":4,"systems":["ui"],"mode":"write"}`, owner},
		{"claim with override", "POST", "/tasks", `{"issue":4,"paths":["Assets/**"],"force":true}`, owner},
		{"scope add with override", "PATCH", "/tasks/T1/scope", `{"add":[{"glob":"Assets/B/**","mode":"write"}],"force":true}`, owner},
		{"scope remove", "PATCH", "/tasks/T1/scope", `{"remove":["Assets/B/**"]}`, owner},
		{"answer", "DELETE", "/tasks/T1/blocker", `{"answer":"use the old API"}`, owner},
		{"approve", "POST", "/tasks/T1/approve", "", owner},
		{"reject", "POST", "/tasks/T1/reject", `{"feedback":"dash is too short"}`, owner},
		{"release", "POST", "/tasks/T1/release", `{"keepFiles":false}`, owner},
		{"release keeping files", "POST", "/tasks/T1/release", `{"keepFiles":true}`, owner},
		{"recover to", "POST", "/tasks/T1/recover", `{"to":"claude:2"}`, owner},
		{"recover release", "POST", "/tasks/T1/recover", `{"release":true,"keepFiles":true}`, owner},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const answer = `{"answer":"from workreg"}`
			wr, got := fakeWorkreg(t, http.StatusTeapot, answer)
			hub := workregHub(t, wr, owner)
			status, body := send(t, tc.method, hub+"/workreg"+tc.path, tc.body)
			if status != http.StatusTeapot || body != answer {
				t.Errorf("hub answered %d %s; want workreg's %d %s", status, body, http.StatusTeapot, answer)
			}
			want := []workregRequest{{tc.method, tc.path, tc.participant, tc.body}}
			if reqs := got(); len(reqs) != 1 || reqs[0] != want[0] {
				t.Errorf("workreg received %+v; want %+v", reqs, want)
			}
		})
	}
}

// A conflict answer, which the UI needs to show the holders, comes back unchanged.
func TestWorkregConflictIsForwarded(t *testing.T) {
	t.Parallel()
	const conflict = `{"error":{"code":"conflict","message":"scope conflict"},"conflicts":[{"glob":"Assets/**","otherGlob":"Assets/A/**","task":{"id":"T1","issue":3,"owner":"claude:1"}}]}`
	wr, _ := fakeWorkreg(t, http.StatusConflict, conflict)
	status, body := send(t, "POST", workregHub(t, wr, "human:eve")+"/workreg/tasks", `{"issue":4,"paths":["Assets/**"]}`)
	if status != http.StatusConflict || body != conflict {
		t.Errorf("got %d %s; want 409 %s", status, body, conflict)
	}
}

func TestWorkregWithoutOwnerOrService(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		owner        string
		down         bool
		method, path string
		wantStatus   int
	}{
		{"action without owner", "", false, "POST", "/workreg/tasks/T1/approve", http.StatusForbidden},
		{"query without owner", "", false, "GET", "/workreg/holds", http.StatusTeapot},
		{"workreg unreachable", "human:eve", true, "GET", "/workreg/tasks", http.StatusBadGateway},
		{"not a human action: wait", "human:eve", false, "GET", "/workreg/tasks/T1/wait", http.StatusNotFound},
		{"not a human action: record an edit", "human:eve", false, "POST", "/workreg/edits", http.StatusMethodNotAllowed},
		{"not a human action: place a hold", "human:eve", false, "POST", "/workreg/holds", http.StatusMethodNotAllowed},
		{"not a human action: change state", "human:eve", false, "PATCH", "/workreg/tasks/T1/state", http.StatusMethodNotAllowed},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			wr, got := fakeWorkreg(t, http.StatusTeapot, `{}`)
			if tc.down {
				wr = "http://127.0.0.1:1"
			}
			status, _ := send(t, tc.method, workregHub(t, wr, tc.owner)+tc.path, "")
			if status != tc.wantStatus {
				t.Errorf("got %d; want %d", status, tc.wantStatus)
			}
			wantCalls := 0
			if tc.wantStatus == http.StatusTeapot {
				wantCalls = 1
			}
			if reqs := got(); len(reqs) != wantCalls {
				t.Errorf("workreg received %d requests; want %d", len(reqs), wantCalls)
			}
		})
	}
}
