package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestUnitySetupPackage(t *testing.T) {
	t.Parallel()
	const (
		unity    = "validator: {engine: unity, unity: {projectPath: .}}"
		empty    = `{"dependencies":{}}`
		manifest = `{"dependencies":{"com.unity.pipeline":"1.0.1"}}`
		locked   = `{"dependencies":{"com.unity.pipeline":{"version":"1.0.1"}}}`
	)
	for _, tc := range []struct {
		name, config, manifest, lock, want string
	}{
		{"fake skips invalid project path", "validator: {engine: fake, unity: {projectPath: ../other}}", "", "", ""},
		{"unreadable config", "[", "", "", "  Unity setup unknown: could not read cfas.yaml.\n"},
		{"unknown engine", "validator: {engine: other}", "", "", "  Unity setup unknown: validator.engine must be unity or fake.\n"},
		{"missing project path does not default", "validator: {engine: unity}", manifest, "", "  Unity setup unknown: validator.unity.projectPath must be relative to and inside the repo.\n"},
		{"outside project path", "validator: {engine: unity, unity: {projectPath: ../game}}", manifest, "", "  Unity setup unknown: validator.unity.projectPath must be relative to and inside the repo.\n"},
		{"absolute project path", "validator: {engine: unity, unity: {projectPath: /game}}", manifest, "", "  Unity setup unknown: validator.unity.projectPath must be relative to and inside the repo.\n"},
		{"missing project folder", "validator: {engine: unity, unity: {projectPath: Game}}", manifest, "", "  Unity setup unknown: project folder \"Game\" is unavailable.\n"},
		{"nested project", "validator: {engine: unity, unity: {projectPath: Game Folder}}", manifest, locked, "  Unity Pipeline: com.unity.pipeline is resolved (packages-lock.json).\n"},
		{"declared only", unity, manifest, "", "  Unity Pipeline: com.unity.pipeline is declared; resolution is not confirmed.\n"},
		{"transitively resolved", unity, empty, locked, "  Unity Pipeline: com.unity.pipeline is resolved (packages-lock.json).\n"},
		{"absent", unity, empty, empty, "  Unity Pipeline: com.unity.pipeline was not found. Use the CFAS setup skill to install it.\n"},
		{"absent without lockfile", unity, empty, "", "  Unity Pipeline: com.unity.pipeline was not found. Use the CFAS setup skill to install it.\n"},
		{"embedded", unity, empty, "", "  Unity Pipeline: com.unity.pipeline is embedded in Packages.\n"},
		{"malformed manifest", unity, "{", "", "  Unity Pipeline unknown: could not read package declarations.\n"},
		{"malformed lockfile", unity, empty, "{", "  Unity Pipeline unknown: could not read package declarations.\n"},
		{"not a manifest", unity, `{}`, "", "  Unity Pipeline unknown: could not read package declarations.\n"},
		{"missing manifest", unity, "", "", "  Unity Pipeline unknown: could not read package declarations.\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := t.TempDir()
			writeUnitySetupFile(t, repo, "cfas.yaml", tc.config)
			project := repo
			if tc.name == "nested project" {
				project = filepath.Join(repo, "Game Folder")
			}
			writeUnitySetupFile(t, project, "Packages/manifest.json", tc.manifest)
			writeUnitySetupFile(t, project, "Packages/packages-lock.json", tc.lock)
			if tc.name == "embedded" {
				writeUnitySetupFile(t, project, "Packages/com.unity.pipeline/package.json", `{"name":"com.unity.pipeline","version":"1.0.1"}`)
			}
			var out bytes.Buffer
			c := cli{ctx: context.Background(), stdout: &out}
			c.reportUnitySetup(repo, "")
			want := tc.want
			if tc.name == "nested project" || tc.config == unity {
				want += "  Unity Auto Refresh unknown: Unity CLI is not on PATH.\n"
			}
			if got := out.String(); got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

func TestUnitySetupLive(t *testing.T) {
	t.Parallel()
	const (
		ready   = `{"success":true,"data":{"items":[{"state":"ready"}]}}`
		unknown = "Unity Editor status unknown: could not read live status; Auto Refresh unknown."
		auto    = "Unity Auto Refresh unknown: could not read the live Editor setting."
	)
	for _, tc := range []struct {
		name, status, editor, want string
		statusErr, editorErr       error
	}{
		{name: "disabled", status: ready, editor: `{"status":"ready","autoRefresh":"disabled"}`, want: "Unity Auto Refresh: disabled."},
		{name: "enabled", status: ready, editor: `{"status":"ready","autoRefresh":"enabled"}`, want: "Unity Auto Refresh: enabled. Use the CFAS setup skill to disable it."},
		{name: "non-disabled mode", status: ready, editor: `{"autoRefresh":"enabledOutsidePlayMode"}`, want: "Unity Auto Refresh: enabledOutsidePlayMode. Use the CFAS setup skill to disable it."},
		{name: "missing setting", status: ready, editor: `{"status":"ready"}`, want: auto},
		{name: "unreadable setting", status: ready, editor: `{`, want: auto},
		{name: "editor command failed", status: ready, editor: `{"autoRefresh":"disabled"}`, editorErr: errors.New("failed"), want: auto},
		{name: "invalid status", status: `{`, want: unknown},
		{name: "command timed out", status: ready, statusErr: context.DeadlineExceeded, want: unknown},
		{name: "no editor", status: `{"success":false,"data":{"items":[]},"errors":[{"code":"STATUS_NO_INSTANCES"}]}`, statusErr: errors.New("exit 12"), want: "Unity Editor not detected: open this project in Unity; Auto Refresh unknown."},
		{name: "pipeline pending", status: `{"success":false,"data":{"items":[]},"errors":[{"code":"STATUS_PIPELINE_LOAD_PENDING"}]}`, statusErr: errors.New("exit 6"), want: "Unity Pipeline is not responding yet: check the Editor for loading or compile errors; Auto Refresh unknown."},
		{name: "editor still starting", status: `{"success":false,"data":{"items":[{"state":"starting"}]}}`, statusErr: errors.New("exit 6"), want: "Unity Editor is not ready yet; Auto Refresh unknown."},
		{name: "dialog on nonzero exit", status: `{"success":false,"data":{"items":[{"state":"starting","blockedBy":{"reason":"dialog","dialogs":[{"title":"Save scene?"}]}}]}}`, statusErr: errors.New("exit 18"), want: `Unity Editor is blocked by a dialog ("Save scene?"): answer it in Unity; Auto Refresh unknown.`},
		{name: "safe mode", status: `{"success":false,"data":{"items":[{"state":"unreachable","safeMode":{"detected":true}}]}}`, statusErr: errors.New("exit 6"), want: "Unity Editor is in Safe Mode: resolve compile errors in Unity; Auto Refresh unknown."},
		{name: "unreachable", status: `{"success":false,"data":{"items":[{"state":"unreachable"}]}}`, statusErr: errors.New("exit 12"), want: "Unity Editor is unreachable; Auto Refresh unknown."},
		{name: "multiple instances", status: `{"success":true,"data":{"items":[{"state":"ready"},{"state":"ready"}]}}`, want: unknown},
		{name: "failed status despite ready row", status: ready, statusErr: errors.New("exit 6"), want: unknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := t.TempDir()
			project := filepath.Join(repo, "Game Folder")
			writeUnitySetupFile(t, repo, "cfas.yaml", "validator: {engine: unity, unity: {projectPath: Game Folder}}")
			writeUnitySetupFile(t, project, "Packages/manifest.json", `{"dependencies":{"com.unity.pipeline":"1.0.1"}}`)
			var out bytes.Buffer
			c := cli{ctx: context.Background(), stdout: &out}
			calls := 0
			c.reportUnitySetupWith(repo, func(ctx context.Context, args ...string) ([]byte, error) {
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > 3*time.Second {
					t.Error("Unity call needs a short deadline")
				}
				calls++
				target := []string{"--project-path", project, "--format", "json"}
				switch {
				case calls == 1 && slices.Equal(args, append([]string{"status"}, target...)):
					return []byte(tc.status), tc.statusErr
				case calls == 2 && tc.editor != "" && slices.Equal(args, append([]string{"command", "editor", "status"}, target...)):
					return []byte(tc.editor), tc.editorErr
				default:
					t.Fatalf("unexpected Unity call %d: %q", calls, args)
					return nil, nil
				}
			})
			want := "  Unity Pipeline: com.unity.pipeline is declared; resolution is not confirmed.\n  " + tc.want + "\n"
			if got := out.String(); got != want {
				t.Errorf("got %q, want %q", got, want)
			}
		})
	}
}

func writeUnitySetupFile(t *testing.T, root, rel, content string) {
	t.Helper()
	if content == "" {
		return
	}
	path := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
