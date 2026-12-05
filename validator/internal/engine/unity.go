package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/evesfect/cfas/validator/internal/api"
)

// Unity drives one running Unity Editor through the Unity CLI (PLAN.md §6.3,
// docs/findings/unity.md). Every call names the project with --project-path.
type Unity struct {
	// Repo is the game repo, absolute; Project is the Unity project inside it,
	// relative to Repo ("." for the repo itself).
	Repo, Project string
	// CompileTimeout bounds one `unity recompile` (validator.unity.compileTimeoutMinutes).
	CompileTimeout time.Duration
	// Run runs the unity CLI; nil runs the `unity` on PATH. Tests replace it.
	Run func(ctx context.Context, args ...string) (stdout, stderr []byte, exit int, err error)

	mu sync.Mutex // the Editor runs commands one at a time
}

// Exit codes of the Unity CLI that mean "try again later": the Editor is unreachable,
// busy, reloading or waiting on a dialog (unity-cli exit-code table, Retry = yes).
var retryable = map[int]string{7: "unreachable", 10: "not ready", 12: "unreachable", 14: "timed out", 17: "busy", 18: "waiting on a dialog"}

const (
	exitOK     = 0
	exitError  = 1 // a newer Editor's own exit code for a failed `unity command`
	exitFailed = 6 // the command ran and reported a failure
)

// envelope is the CLI's --format json output.
type envelope struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
	Errors  []struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"errors"`
}

func (e envelope) messages() string {
	var m []string
	for _, x := range e.Errors {
		m = append(m, x.Message)
	}
	return strings.Join(m, "; ")
}

// exec runs the CLI against the project with JSON output. A retryable exit or any
// exit but 0, 1 and 6 is an engine error; stdout is returned with it when there was one.
func (u *Unity) exec(ctx context.Context, args ...string) (stdout, stderr []byte, exit int, err error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	args = append(args, "--project-path", filepath.Join(u.Repo, u.Project), "--format", "json")
	run := u.Run
	if run == nil {
		run = runUnity
	}
	what := strings.Join(args[:min(2, len(args))], " ")
	stdout, stderr, exit, err = run(ctx, args...)
	switch why, retry := retryable[exit]; {
	case err != nil:
		return nil, nil, 0, fmt.Errorf("unity %s: %w", what, err)
	case retry:
		return stdout, stderr, exit, fmt.Errorf("unity %s: the Editor is %s (exit %d): %s", what, why, exit, bytes.TrimSpace(stderr))
	case exit != exitOK && exit != exitError && exit != exitFailed:
		return stdout, stderr, exit, fmt.Errorf("unity %s exited %d: %s%s", what, exit, bytes.TrimSpace(stdout), bytes.TrimSpace(stderr))
	}
	return stdout, stderr, exit, nil
}

// call runs a top-level CLI command (status, recompile) and decodes its JSON envelope.
// ok is false when the command reported a failure (exit 1 or 6). On an engine error
// env is still decoded when the output allowed it.
func (u *Unity) call(ctx context.Context, args ...string) (env envelope, out []byte, ok bool, err error) {
	stdout, stderr, exit, err := u.exec(ctx, args...)
	jsonErr := json.Unmarshal(stdout, &env)
	if err != nil {
		return env, nil, false, err
	}
	if jsonErr != nil {
		return env, nil, false, fmt.Errorf("unity %s: unreadable output (exit %d): %w", args[0], exit, jsonErr)
	}
	return env, append(stdout, stderr...), exit == exitOK && env.Success, nil
}

// command runs an Editor command (`unity command <group> <name>`). The Editor prints
// its bare result, possibly nothing; a failed command exits 1 or 6 with its error on
// stderr, returned as failure.
func (u *Unity) command(ctx context.Context, args ...string) (result json.RawMessage, failure string, err error) {
	stdout, stderr, exit, err := u.exec(ctx, append([]string{"command"}, args...)...)
	if err != nil {
		return nil, "", err
	}
	if exit != exitOK {
		failure = strings.TrimPrefix(strings.TrimSpace(string(stderr)), "error: ")
		if failure == "" {
			return nil, "", fmt.Errorf("unity command %s failed (exit %d) without an error", strings.Join(args, " "), exit)
		}
		return nil, failure, nil
	}
	return bytes.TrimSpace(stdout), "", nil
}

// do runs an Editor command whose failure is an engine error.
func (u *Unity) do(ctx context.Context, args ...string) (json.RawMessage, error) {
	result, failure, err := u.command(ctx, args...)
	if err == nil && failure != "" {
		err = fmt.Errorf("unity command %s: %s", strings.Join(args[:min(2, len(args))], " "), failure)
	}
	return result, err
}

func runUnity(ctx context.Context, args ...string) ([]byte, []byte, int, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, "unity", args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return stdout.Bytes(), stderr.Bytes(), exit.ExitCode(), nil
	}
	return stdout.Bytes(), stderr.Bytes(), 0, err
}

// Check reads the Editor's state from `unity status` (dialogs) and `editor status`
// (auto-refresh). An unreachable Editor is a result, not an error.
func (u *Unity) Check(ctx context.Context) (api.EditorHealth, error) {
	env, _, _, _ := u.call(ctx, "status") // a dialog exits 18 but still describes itself
	var st struct {
		Items []struct {
			State     string `json:"state"`
			BlockedBy *struct {
				Reason  string `json:"reason"`
				Dialogs []struct {
					Level   string   `json:"level"`
					Title   string   `json:"title"`
					Message string   `json:"message"`
					Buttons []string `json:"buttons"`
				} `json:"dialogs"`
			} `json:"blockedBy"`
		} `json:"items"`
	}
	if err := json.Unmarshal(env.Data, &st); err != nil || len(st.Items) == 0 {
		return api.EditorHealth{}, nil
	}
	h := api.EditorHealth{Reachable: true}
	if b := st.Items[0].BlockedBy; b != nil && len(b.Dialogs) > 0 {
		d := b.Dialogs[0]
		h.Dialog = &api.Dialog{Level: &d.Level, Title: d.Title, Message: d.Message, Buttons: append([]string{}, d.Buttons...)}
		return h, nil
	}
	status, err := u.do(ctx, "editor", "status")
	if err != nil {
		h.Reachable = false
		return h, nil
	}
	var es struct {
		AutoRefresh string `json:"autoRefresh"`
	}
	if json.Unmarshal(status, &es) == nil && es.AutoRefresh != "" {
		h.AutoRefresh = &es.AutoRefresh
	}
	return h, nil
}

// Unity Test Framework runs asynchronously on the Editor thread. A successful
// eval alone does not establish that the runner stopped.
const editorIdleProbe = `
if (UnityEditor.EditorApplication.isCompiling || UnityEditor.EditorApplication.isUpdating ||
    UnityEditor.EditorApplication.isPlaying != UnityEditor.EditorApplication.isPlayingOrWillChangePlaymode)
    return false;
var runner = System.Type.GetType("UnityEditor.TestTools.TestRunner.Api.TestRunnerApi, UnityEditor.TestRunner");
if (runner != null)
{
    var probe = runner.GetMethod("IsAnyRunActive") ?? runner.GetMethod("IsRunActive",
        System.Reflection.BindingFlags.Static | System.Reflection.BindingFlags.NonPublic,
        null, System.Type.EmptyTypes, null);
    if (probe == null || !(probe.Invoke(null, null) is bool active) || active)
        return false;
}
`

// ConfirmSafe waits for a successful main-thread idle probe after an interrupted call.
func (u *Unity) ConfirmSafe(ctx context.Context, operation string) error {
	if operation == "compile" {
		raw, err := u.do(ctx, "script", "recompile_status")
		if err != nil {
			return err
		}
		var status struct{ Status string }
		if err := json.Unmarshal(raw, &status); err != nil {
			return fmt.Errorf("read compile status: %w", err)
		}
		switch status.Status {
		case "completed", "up_to_date", "failed":
		default:
			return fmt.Errorf("compile completion is unconfirmed (status %q)", status.Status)
		}
	}
	raw, err := u.eval(ctx, editorIdleProbe+"return true;")
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, []byte("true")) {
		return errors.New("the Editor did not confirm it was idle")
	}
	return nil
}

// Prepare keeps the Editor ticking while unfocused; the setting is lost on restart.
func (u *Unity) Prepare(ctx context.Context) error {
	_, err := u.do(ctx, "editor", "set_auto_tick", "--enabled", "true")
	return err
}

// Compile runs `unity recompile`, which refreshes, recompiles and waits for the result itself.
func (u *Unity) Compile(ctx context.Context) (CompileResult, error) {
	env, out, ok, err := u.call(ctx, "recompile", "--timeout", strconv.Itoa(int(u.CompileTimeout.Seconds())))
	if err != nil {
		return CompileResult{}, err
	}
	var data struct {
		Failed bool              `json:"failed"`
		Errors []json.RawMessage `json:"errors"`
	}
	if len(env.Data) > 0 && string(env.Data) != "null" {
		if err := json.Unmarshal(env.Data, &data); err != nil {
			return CompileResult{}, fmt.Errorf("unity recompile: unreadable result: %w", err)
		}
	}
	r := CompileResult{Output: string(out)}
	for _, raw := range data.Errors {
		e, err := u.compileError(raw)
		if err != nil {
			return CompileResult{}, err
		}
		r.Errors = append(r.Errors, e)
	}
	if ok {
		return r, nil
	}
	// Exit 6 is also "several Editors" or "no project": only a reported compile failure fails tasks.
	if len(r.Errors) == 0 && !data.Failed {
		return CompileResult{}, fmt.Errorf("unity recompile failed: %s", env.messages())
	}
	r.Failed = true
	return r, nil
}

// diagnostic is the documented text form of a compile error:
// Assets\Game\File.cs(12,5): error CS0103: message
var diagnostic = regexp.MustCompile(`^(.+?)\((\d+),(\d+)\): error (\w+): (.*)$`)

// compileError reads one error, given as an object {file, line, column, code, message}
// or as the compiler's text line, and makes its path relative to the repo with /.
func (u *Unity) compileError(raw json.RawMessage) (api.CompileError, error) {
	var obj struct {
		File, Code, Message string
		Line, Column        int
	}
	var text string
	switch {
	case json.Unmarshal(raw, &obj) == nil && obj.File != "":
	case json.Unmarshal(raw, &text) == nil && diagnostic.MatchString(text):
		m := diagnostic.FindStringSubmatch(text)
		obj.File, obj.Code, obj.Message = m[1], m[4], m[5]
		obj.Line, _ = strconv.Atoi(m[2])
		obj.Column, _ = strconv.Atoi(m[3])
	default:
		return api.CompileError{}, fmt.Errorf("unity recompile: unreadable compile error %s", raw)
	}
	e := api.CompileError{Path: u.repoPath(obj.File), Line: obj.Line, Column: obj.Column, Message: obj.Message}
	if obj.Code != "" {
		e.Code = &obj.Code
	}
	return e, nil
}

// repoPath turns a path the Editor reports (relative to the Unity project, or
// absolute) into one relative to the repo, as workreg's owners use.
func (u *Unity) repoPath(p string) string {
	if filepath.IsAbs(p) {
		if rel, err := filepath.Rel(u.Repo, p); err == nil {
			return filepath.ToSlash(rel)
		}
	}
	return path.Join(filepath.ToSlash(u.Project), strings.ReplaceAll(p, `\`, "/"))
}

// RunSetup runs a setup script's static entry point in the Editor.
func (u *Unity) RunSetup(ctx context.Context, file, entry string) (string, error) {
	_, failure, err := u.command(ctx, "script", "run", "--file", filepath.Join(u.Repo, file), "--entry", entry)
	return failure, err
}

// eval runs C# in the Editor and returns its result.
func (u *Unity) eval(ctx context.Context, code string) (json.RawMessage, error) {
	return u.do(ctx, "script", "eval", code)
}

// BeginTurn records the active scene's path ("" for an unsaved scene).
func (u *Unity) BeginTurn(ctx context.Context) (string, error) {
	data, err := u.eval(ctx, "return UnityEngine.SceneManagement.SceneManager.GetActiveScene().path;")
	if err != nil {
		return "", err
	}
	var scene string
	if err := json.Unmarshal(data, &scene); err != nil {
		return "", fmt.Errorf("script eval: the active scene is not a string: %s", data)
	}
	return scene, nil
}

// CleanupTurn stops Play Mode and any scenario, then reopens the turn's first scene,
// discarding unsaved changes (a new empty scene if it had no path).
func (u *Unity) CleanupTurn(ctx context.Context, scene string) error {
	for _, stop := range []string{"stop", "stop_scenario"} {
		if _, err := u.do(ctx, "editor.playmode", stop); err != nil {
			return err
		}
	}
	open := "UnityEditor.SceneManagement.EditorSceneManager.NewScene(UnityEditor.SceneManagement.NewSceneSetup.DefaultGameObjects);"
	if scene != "" {
		open = "UnityEditor.SceneManagement.EditorSceneManager.OpenScene(" + strconv.Quote(scene) + ");"
	}
	// An asynchronous test or Play Mode transition may still own the scene.
	raw, err := u.eval(ctx, editorIdleProbe+"if (UnityEditor.EditorApplication.isPlaying) return false; "+open+" return true;")
	if err != nil {
		return err
	}
	if !bytes.Equal(raw, []byte("true")) {
		return errors.New("the Editor did not confirm turn cleanup")
	}
	return nil
}
