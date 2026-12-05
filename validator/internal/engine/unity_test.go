package engine

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestClassify(t *testing.T) {
	u := &Unity{}
	for command, want := range map[string]Class{
		"git status":    ReadOnly,
		"unity status":  ReadOnly,
		"unity command": ReadOnly,
		"unity command editor status --project-path .":                     ReadOnly,
		`unity command script eval "return 1;"`:                            ReadOnly,
		"unity command test list":                                          ReadOnly,
		"unity command script recompile_status":                            ReadOnly,
		"unity cmd editor_status":                                          ReadOnly,
		"unity command editor.playmode start":                              Driving,
		"unity --project-path . command capture game_view":                 Driving,
		"unity command script recompile":                                   Forbidden,
		"unity recompile":                                                  Forbidden,
		"unity cmd recompile":                                              Forbidden,
		"unity command asset refresh":                                      Forbidden,
		"unity test --platform editmode":                                   Forbidden,
		"unity open .":                                                     Forbidden,
		"echo hi && unity status; unity.exe command editor.playmode start": Driving,
		`X=1 C:\Users\me\AppData\Local\Unity\bin\unity.exe recompile`:      Forbidden,
		"unity status | unity recompile":                                   Forbidden,
		`echo "unity recompile"`:                                           ReadOnly,
		"unity recompile --help":                                           ReadOnly,
		"unity --no-banner recompile":                                      Forbidden,
		"unity --json recompile":                                           Forbidden,
		"unity command --project-path P script recompile":                  Forbidden,
		"unity command --query scene":                                      ReadOnly,
	} {
		if got := u.Classify(command); got != want {
			t.Errorf("Classify(%q) = %s, want %s", command, got, want)
		}
	}
}

// answer is the CLI's output for a call; the fakes below copy what the real CLI
// printed (docs/findings/unity.md).
type answer struct {
	out, stderr string
	exit        int
}

// fakeCLI answers unity CLI calls by their first words; other calls succeed silently,
// as `editor.playmode stop` does.
type fakeCLI struct {
	answers map[string]answer
	calls   [][]string
}

func (f *fakeCLI) run(_ context.Context, args ...string) ([]byte, []byte, int, error) {
	f.calls = append(f.calls, args)
	for key, a := range f.answers {
		if strings.HasPrefix(strings.Join(args, " "), key) {
			return []byte(a.out), []byte(a.stderr), a.exit, nil
		}
	}
	return nil, nil, 0, nil
}

func newUnity(answers map[string]answer) (*Unity, *fakeCLI) {
	f := &fakeCLI{answers: answers}
	repo, _ := filepath.Abs("repo")
	return &Unity{Repo: repo, Project: "Game", CompileTimeout: 10 * time.Minute, Run: f.run}, f
}

func TestCompile(t *testing.T) {
	ctx := context.Background()
	u, f := newUnity(map[string]answer{"recompile": {`{"success":false,"data":{"failed":true,"errors":[
		{"file":"Assets\\Game\\Combat\\Hit.cs","line":3,"column":7,"code":"CS0103","message":"no x"},
		"Assets\\Game\\UI\\Menu.cs(10,2): error CS1002: ; expected"]}}`, "", 6}})
	r, err := u.Compile(ctx)
	if err != nil || !r.Failed || len(r.Errors) != 2 {
		t.Fatalf("Compile = %+v, %v", r, err)
	}
	if e := r.Errors[0]; e.Path != "Game/Assets/Game/Combat/Hit.cs" || e.Line != 3 || *e.Code != "CS0103" {
		t.Errorf("object error: %+v", e)
	}
	if e := r.Errors[1]; e.Path != "Game/Assets/Game/UI/Menu.cs" || e.Column != 2 || e.Message != "; expected" {
		t.Errorf("text error: %+v", e)
	}
	if got := f.calls[0]; !slices.Equal(got[:3], []string{"recompile", "--timeout", "600"}) || !slices.Contains(got, "--project-path") {
		t.Errorf("args %q", got)
	}

	for name, a := range map[string]answer{
		"no Editor":       {`{"success":false,"data":null,"errors":[{"code":"EDITOR_NOT_RUNNING","message":"none"}]}`, "", 12},
		"several Editors": {`{"success":false,"data":null,"errors":[{"code":"X","message":"pick one"}]}`, "", 6},
		"not JSON":        {`oops`, "", 0},
	} {
		u, _ := newUnity(map[string]answer{"recompile": a})
		if r, err := u.Compile(ctx); err == nil {
			t.Errorf("%s: Compile = %+v, want an engine error", name, r)
		}
	}
	u, _ = newUnity(map[string]answer{"recompile": {`{"success":true,"data":{"failed":false,"errors":[]}}`, "", 0}})
	if r, err := u.Compile(ctx); err != nil || r.Failed {
		t.Errorf("clean compile = %+v, %v", r, err)
	}
}

func TestRunSetupAndCheck(t *testing.T) {
	ctx := context.Background()
	u, _ := newUnity(map[string]answer{"command script run": {"", "error: The entry point threw Exception: probe failed\n  at Setup.Run () in C:/game/AgentScripts/3/Setup.cs:4", 6}})
	if failure, err := u.RunSetup(ctx, "AgentScripts/3/Setup.cs", "Setup.Run"); err != nil || !strings.HasPrefix(failure, "The entry point threw") || !strings.Contains(failure, "Setup.cs:4") {
		t.Errorf("RunSetup = %q, %v", failure, err)
	}
	u, _ = newUnity(map[string]answer{"command script run": {"", "a dialog is open", 18}})
	if _, err := u.RunSetup(ctx, "AgentScripts/3/Setup.cs", "Setup.Run"); err == nil {
		t.Error("a dialog is an engine error, not a setup failure")
	}

	u, _ = newUnity(map[string]answer{"status": {`{"success":true,"data":{"items":[{"state":"blocked","blockedBy":{"reason":"dialog","dialogs":[{"level":"warning","title":"Save scene?"}]}}]}}`, "", 18}})
	if h, _ := u.Check(ctx); !h.Reachable || h.Dialog == nil || h.Dialog.Title != "Save scene?" {
		t.Errorf("Check with a dialog = %+v", h)
	}
	u, _ = newUnity(map[string]answer{
		"status":                {`{"success":true,"data":{"items":[{"state":"ready"}]}}`, "", 0},
		"command editor status": {`{"status":"ready","autoRefresh":"enabled","playMode":"stopped"}`, "", 0},
	})
	if h, _ := u.Check(ctx); !h.Reachable || h.AutoRefresh == nil || *h.AutoRefresh != "enabled" {
		t.Errorf("Check = %+v", h)
	}
	u, _ = newUnity(map[string]answer{"status": {`{"success":false,"data":{"items":[]}}`, "", 6}})
	if h, _ := u.Check(ctx); h.Reachable {
		t.Error("no Editor is unreachable")
	}
}

func TestTurnScene(t *testing.T) {
	ctx := context.Background()
	u, f := newUnity(map[string]answer{"command script eval": {`"Assets/Scenes/Main.unity"`, "", 0}})
	scene, err := u.BeginTurn(ctx)
	if err != nil || scene != "Assets/Scenes/Main.unity" {
		t.Fatalf("BeginTurn = %q, %v", scene, err)
	}
	f.answers["command script eval"] = answer{out: "true"}
	if err := u.CleanupTurn(ctx, scene); err != nil {
		t.Fatal(err)
	}
	var ran []string
	for _, c := range f.calls[1:] {
		ran = append(ran, strings.Join(c[:3], " "))
	}
	if !slices.Equal(ran, []string{"command editor.playmode stop", "command editor.playmode stop_scenario", "command script eval"}) ||
		!strings.Contains(f.calls[3][3], `OpenScene("Assets/Scenes/Main.unity")`) {
		t.Errorf("cleanup ran %q", f.calls[1:])
	}
}

func TestConfirmSafeRequiresPositiveEditorEvidence(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, operation string
		compile, eval   answer
		safe            bool
	}{
		{"compile still pending", "compile", answer{out: `{"status":"compiling"}`}, answer{out: "true"}, false},
		{"compile status unavailable", "compile", answer{exit: 12}, answer{out: "true"}, false},
		{"compile finished unsuccessfully", "compile", answer{out: `{"status":"failed"}`}, answer{out: "true"}, true},
		{"Editor busy", "setup", answer{}, answer{out: "false"}, false},
		{"Editor output unknown", "turn cleanup", answer{}, answer{out: "null"}, false},
		{"Editor dialogue blocks probe", "setup", answer{}, answer{exit: 18}, false},
		{"Editor idle", "setup", answer{}, answer{out: "true"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			u, f := newUnity(map[string]answer{"command script recompile_status": tc.compile, "command script eval": tc.eval})
			if err := u.ConfirmSafe(t.Context(), tc.operation); (err == nil) != tc.safe {
				t.Fatalf("ConfirmSafe error %v, want safe=%v", err, tc.safe)
			}
			for _, call := range f.calls {
				if call[2] == "eval" && !strings.Contains(call[3], "IsAnyRunActive") {
					t.Fatalf("Editor probe omitted asynchronous tests: %q", call)
				}
			}
		})
	}
}
