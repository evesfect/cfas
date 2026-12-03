package server

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/term"

	"github.com/evesfect/unity-orchestration/hub/internal/api"
)

// TestMain lets the test binary act as an agent's process: `<test binary> hub-test-helper <mode>`.
func TestMain(m *testing.M) {
	if len(os.Args) < 3 || os.Args[1] != "hub-test-helper" {
		os.Exit(m.Run())
	}
	mode := os.Args[2]
	if code, ok := strings.CutPrefix(mode, "exit:"); ok {
		n, _ := strconv.Atoi(code)
		os.Exit(n)
	}
	// lines: reports its identity and arguments, then answers each input line with the line and the terminal size.
	dir, _ := os.Getwd()
	fmt.Printf("id:%s\r\nsession:%s\r\ndir:%s\r\nworkreg:%s\r\nargs:%q\r\n", os.Getenv("ORCH_ID"), os.Getenv("ORCH_SESSION"), filepath.Base(dir), os.Getenv("WORKREG_URL"), os.Args[3:])
	in := bufio.NewScanner(os.Stdin)
	for in.Scan() {
		cols, rows, _ := term.GetSize(int(os.Stdout.Fd()))
		fmt.Printf("got:%s size:%dx%d\r\n", strings.TrimSpace(in.Text()), cols, rows)
	}
	os.Exit(0)
}

func helper(mode string) []string { return []string{os.Args[0], "hub-test-helper", mode} }

// sessionsHub runs a hub whose Claude sessions run the helper in claudeMode and Codex sessions in codexMode.
func sessionsHub(t *testing.T, claudeMode, codexMode string) (url, repo string) {
	t.Helper()
	repo, err := os.MkdirTemp(t.TempDir(), "repo")
	if err != nil {
		t.Fatal(err)
	}
	url, _ = startHubWith(t, Options{
		Repo:   repo,
		Agents: map[api.AgentName][]string{api.Claude: helper(claudeMode), api.Codex: helper(codexMode)},
		Env:    []string{"WORKREG_URL=http://workreg.test"},
	})
	return url, repo
}

func call(t *testing.T, method, url string, body any, out any) int {
	t.Helper()
	var r io.Reader
	if body != nil {
		data, _ := json.Marshal(body)
		r = bytes.NewReader(data)
	}
	req, _ := http.NewRequest(method, url, r)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

func newAgent(t *testing.T, url string, agent api.AgentName) api.Session {
	t.Helper()
	var s api.Session
	if code := call(t, "POST", url+"/sessions", api.NewSession{Kind: api.Agent, Agent: &agent}, &s); code != http.StatusCreated {
		t.Fatalf("create %s session: status %d", agent, code)
	}
	return s
}

// output reads a client's output for one session until it contains text.
type output struct {
	session int64
	text    strings.Builder
}

func (o *output) waitFor(t *testing.T, c *wsClient, text string) {
	t.Helper()
	for !strings.Contains(o.text.String(), text) {
		if m := recv(t, c.msgs); m.Type == "output" && m.Session == o.session {
			o.text.Write(m.Data)
		}
	}
}

// waitSession skips messages until a sessions message shows session id matching ok.
func waitSession(t *testing.T, c *wsClient, id int64, ok func(api.Session) bool) {
	t.Helper()
	for {
		m := recv(t, c.msgs)
		if i := slices.IndexFunc(m.Sessions, func(s api.Session) bool { return s.Id == id }); m.Type == "sessions" && i >= 0 && ok(m.Sessions[i]) {
			return
		}
	}
}

func TestCommandFor(t *testing.T) {
	t.Parallel()
	settings := api.Settings{Shell: api.Command{"bash.exe"}}
	claude, codex := api.Claude, api.Codex
	for _, tc := range []struct {
		rule    string
		session api.NewSession
		want    []string
	}{
		{"Claude runs its CLI", api.NewSession{Kind: api.Agent, Agent: &claude}, []string{"claude"}},
		{"Codex runs outside its sandbox, where unity and codex queue work", api.NewSession{Kind: api.Agent, Agent: &codex}, []string{"codex", "--sandbox", "danger-full-access"}},
		{"a shell runs the shell setting", api.NewSession{Kind: api.Shell}, []string{"bash.exe"}},
		{"a shell runs the shell it is given", api.NewSession{Kind: api.Shell, Shell: &api.Command{"git-bash", "--login"}}, []string{"git-bash", "--login"}},
	} {
		if got := commandFor(DefaultAgents, tc.session, settings); !slices.Equal(got, tc.want) {
			t.Errorf("%s: got %q", tc.rule, got)
		}
	}
}

func TestSessionRunsInTheRepoAsItsParticipant(t *testing.T) {
	t.Parallel()
	url, repo := sessionsHub(t, "lines", "lines")
	c := connect(t, url)
	s := newAgent(t, url, api.Claude)
	if want := map[bool]api.TerminalKind{true: api.Conpty, false: api.Unix}[runtime.GOOS == "windows"]; s.Terminal != want {
		t.Errorf("terminal = %q, want %q", s.Terminal, want)
	}
	c.send(t, api.SubscribeMessage{Type: api.Subscribe, Session: s.Id, Since: 0})
	out := &output{session: s.Id}
	for _, want := range []string{"id:claude:1", "session:1", "dir:" + filepath.Base(repo), "workreg:http://workreg.test"} {
		out.waitFor(t, c, want)
	}

	c.send(t, api.InputMessage{Type: api.Input, Session: s.Id, Data: "hi\r"})
	out.waitFor(t, c, "got:hi size:80x24")
	c.send(t, api.ResizeMessage{Type: api.Resize, Session: s.Id, Cols: 100, Rows: 30})
	c.send(t, api.InputMessage{Type: api.Input, Session: s.Id, Data: "again\r"})
	out.waitFor(t, c, "got:again size:100x30")
}

func TestSessionOutlivesItsClients(t *testing.T) {
	t.Parallel()
	url, _ := sessionsHub(t, "lines", "lines")
	s := newAgent(t, url, api.Claude)
	first := connect(t, url)
	first.send(t, api.SubscribeMessage{Type: api.Subscribe, Session: s.Id, Since: 0})
	first.send(t, api.InputMessage{Type: api.Input, Session: s.Id, Data: "one\r"})
	(&output{session: s.Id}).waitFor(t, first, "got:one")
	first.close()

	second := connect(t, url)
	waitSession(t, second, s.Id, func(s api.Session) bool { return s.State == api.Running })
	second.send(t, api.SubscribeMessage{Type: api.Subscribe, Session: s.Id, Since: 0})
	out := &output{session: s.Id}
	out.waitFor(t, second, "got:one") // replayed
	second.send(t, api.InputMessage{Type: api.Input, Session: s.Id, Data: "two\r"})
	out.waitFor(t, second, "got:two")
}

func TestSessionEnd(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		rule     string
		mode     string
		kill     bool
		want     api.SessionState
		wantCode *int
	}{
		{"a kill through the API is exited", "lines", true, api.Exited, nil},
		{"exit code 0 is exited", "exit:0", false, api.Exited, ptr(0)},
		{"any other exit is crashed, with its code", "exit:3", false, api.Crashed, ptr(3)},
	} {
		url, _ := sessionsHub(t, tc.mode, tc.mode)
		c := connect(t, url)
		s := newAgent(t, url, api.Claude)
		if tc.kill {
			if code := call(t, "DELETE", fmt.Sprintf("%s/sessions/%d", url, s.Id), nil, nil); code != http.StatusNoContent {
				t.Fatalf("%s: kill status %d", tc.rule, code)
			}
			var list []api.Session
			call(t, "GET", url+"/sessions", nil, &list)
			if len(list) != 1 || list[0].State != tc.want {
				t.Errorf("%s: right after the kill, sessions = %+v", tc.rule, list)
			}
		}
		waitSession(t, c, s.Id, func(s api.Session) bool {
			return s.State == tc.want && s.EndedAt != nil && fmt.Sprint(deref(s.ExitCode)) == fmt.Sprint(deref(tc.wantCode)) && (s.ExitCode == nil) == (tc.wantCode == nil)
		})
	}
}

func TestRenameReachesEveryClient(t *testing.T) {
	t.Parallel()
	url, _ := sessionsHub(t, "lines", "lines")
	c := connect(t, url)
	s := newAgent(t, url, api.Claude)
	var renamed api.Session
	if code := call(t, "PATCH", fmt.Sprintf("%s/sessions/%d", url, s.Id), api.SessionRename{Name: "combat"}, &renamed); code != http.StatusOK || renamed.Name != "combat" {
		t.Fatalf("rename: status %d, %+v", code, renamed)
	}
	waitSession(t, c, s.Id, func(s api.Session) bool { return s.Name == "combat" })
}

func TestRequestStatus(t *testing.T) {
	t.Parallel()
	url, _ := sessionsHub(t, "lines", "lines")
	claude := api.Claude
	for _, tc := range []struct {
		rule   string
		method string
		path   string
		body   any
		want   int
	}{
		{"a shell session needs the owner set", "POST", "/sessions", api.NewSession{Kind: api.Shell}, http.StatusBadRequest},
		{"an agent session needs an agent", "POST", "/sessions", api.NewSession{Kind: api.Agent}, http.StatusBadRequest},
		{"an agent session takes no shell", "POST", "/sessions", api.NewSession{Kind: api.Agent, Agent: &claude, Shell: &api.Command{"bash"}}, http.StatusBadRequest},
		{"a shell needs a program", "POST", "/sessions", api.NewSession{Kind: api.Shell, Shell: &api.Command{}}, http.StatusBadRequest},
		{"renaming an unknown session", "PATCH", "/sessions/99", api.SessionRename{Name: "x"}, http.StatusNotFound},
		{"killing an unknown session", "DELETE", "/sessions/99", nil, http.StatusNotFound},
		{"the owner must be human", "PATCH", "/settings", api.SettingsUpdate{Owner: ptr("claude:1")}, http.StatusBadRequest},
		{"setting the owner", "PATCH", "/settings", api.SettingsUpdate{Owner: ptr("human:eve")}, http.StatusOK},
		{"an agent session starts", "POST", "/sessions", api.NewSession{Kind: api.Agent, Agent: &claude}, http.StatusCreated},
	} {
		if got := call(t, tc.method, url+tc.path, tc.body, nil); got != tc.want {
			t.Errorf("%s: status %d, want %d", tc.rule, got, tc.want)
		}
	}
	var settings api.Settings
	call(t, "GET", url+"/settings", nil, &settings)
	if settings.Owner != "human:eve" {
		t.Errorf("settings after the update = %+v", settings)
	}
}
