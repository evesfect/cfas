package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"go.yaml.in/yaml/v3"
)

// reportUnitySetup is advisory. An empty unityPath leaves CLI availability to init's PATH report.
func (c cli) reportUnitySetup(repo, unityPath string) {
	var run func(context.Context, ...string) ([]byte, error)
	if unityPath != "" {
		run = func(ctx context.Context, args ...string) ([]byte, error) {
			cmd := exec.CommandContext(ctx, unityPath, args...)
			cmd.WaitDelay = 100 * time.Millisecond
			return cmd.Output()
		}
	}
	c.reportUnitySetupWith(repo, run)
}

func (c cli) reportUnitySetupWith(repo string, run func(context.Context, ...string) ([]byte, error)) {
	var config struct {
		Validator struct {
			Engine string `yaml:"engine"`
			Unity  struct {
				ProjectPath string `yaml:"projectPath"`
			} `yaml:"unity"`
		} `yaml:"validator"`
	}
	data, err := os.ReadFile(filepath.Join(repo, "cfas.yaml"))
	if err != nil || yaml.Unmarshal(data, &config) != nil {
		fmt.Fprintln(c.stdout, "  Unity setup unknown: could not read cfas.yaml.")
		return
	}
	switch config.Validator.Engine {
	case "fake":
		return
	case "unity":
	default:
		fmt.Fprintln(c.stdout, "  Unity setup unknown: validator.engine must be unity or fake.")
		return
	}
	rel := config.Validator.Unity.ProjectPath
	if !filepath.IsLocal(rel) {
		fmt.Fprintln(c.stdout, "  Unity setup unknown: validator.unity.projectPath must be relative to and inside the repo.")
		return
	}
	project := filepath.Join(repo, rel)
	if st, err := os.Stat(project); err != nil || !st.IsDir() {
		fmt.Fprintf(c.stdout, "  Unity setup unknown: project folder %q is unavailable.\n", rel)
		return
	}
	fmt.Fprintln(c.stdout, "  "+unityPipelineSetup(project))
	if run != nil {
		ctx, cancel := context.WithTimeout(c.ctx, 3*time.Second)
		defer cancel()
		fmt.Fprintln(c.stdout, "  "+unityLiveSetup(ctx, project, run))
	} else {
		fmt.Fprintln(c.stdout, "  Unity Auto Refresh unknown: Unity CLI is not on PATH.")
	}
}

func unityPipelineSetup(project string) string {
	const id = "com.unity.pipeline"
	packages := filepath.Join(project, "Packages")
	locked, lockErr := unityPackageDependencies(filepath.Join(packages, "packages-lock.json"))
	var resolved struct{ Version string }
	if lockErr == nil && json.Unmarshal(locked[id], &resolved) == nil && resolved.Version != "" {
		return "Unity Pipeline: " + id + " is resolved (packages-lock.json)."
	}
	manifest, manifestErr := unityPackageDependencies(filepath.Join(packages, "manifest.json"))
	var declared string
	if manifestErr == nil && json.Unmarshal(manifest[id], &declared) == nil && declared != "" {
		return "Unity Pipeline: " + id + " is declared; resolution is not confirmed."
	}
	data, embeddedErr := os.ReadFile(filepath.Join(packages, id, "package.json"))
	if embeddedErr == nil {
		var pkg struct{ Name string }
		if json.Unmarshal(data, &pkg) == nil && pkg.Name == id {
			return "Unity Pipeline: " + id + " is embedded in Packages."
		}
	}
	if manifestErr != nil || !errors.Is(embeddedErr, fs.ErrNotExist) ||
		(lockErr != nil && !errors.Is(lockErr, fs.ErrNotExist)) || locked[id] != nil || manifest[id] != nil {
		return "Unity Pipeline unknown: could not read package declarations."
	}
	return "Unity Pipeline: " + id + " was not found. Use the CFAS setup skill to install it."
}

func unityPackageDependencies(file string) (map[string]json.RawMessage, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	var doc struct {
		Dependencies map[string]json.RawMessage `json:"dependencies"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, err
	}
	if doc.Dependencies == nil {
		return nil, errors.New("missing dependencies")
	}
	return doc.Dependencies, nil
}

func unityLiveSetup(ctx context.Context, project string, run func(context.Context, ...string) ([]byte, error)) string {
	const (
		unknown = "Unity Editor status unknown: could not read live status; Auto Refresh unknown."
		noAuto  = "; Auto Refresh unknown."
	)
	probe := func(args ...string) ([]byte, error) {
		return run(ctx, append(args, "--project-path", project, "--format", "json")...)
	}
	// Like validator's Unity.Check: status uses a CLI envelope, even on a dialog exit.
	var status struct {
		Success bool
		Data    struct {
			Items []struct {
				State     string
				BlockedBy *struct {
					Reason  string
					Dialogs []struct{ Title string }
				}
				SafeMode *struct{ Detected bool }
			}
		}
		Errors []struct{ Code string }
	}
	raw, err := probe("status")
	if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) ||
		json.Unmarshal(raw, &status) != nil || len(status.Data.Items) > 1 {
		return unknown
	}
	if len(status.Data.Items) == 1 {
		item := status.Data.Items[0]
		if block := item.BlockedBy; block != nil && (block.Reason == "dialog" || len(block.Dialogs) > 0) {
			dialog := "Unity Editor is blocked by a dialog"
			if len(block.Dialogs) > 0 && block.Dialogs[0].Title != "" {
				dialog += fmt.Sprintf(" (%q)", block.Dialogs[0].Title)
			}
			return dialog + ": answer it in Unity" + noAuto
		}
		if item.SafeMode != nil && item.SafeMode.Detected {
			return "Unity Editor is in Safe Mode: resolve compile errors in Unity" + noAuto
		}
	}
	for _, failure := range status.Errors {
		switch failure.Code {
		case "STATUS_NO_INSTANCES":
			return "Unity Editor not detected: open this project in Unity" + noAuto
		case "STATUS_PIPELINE_LOAD_PENDING":
			return "Unity Pipeline is not responding yet: check the Editor for loading or compile errors" + noAuto
		case "STATUS_ALL_UNREACHABLE":
			return "Unity Editor is unreachable" + noAuto
		}
	}
	if len(status.Data.Items) == 0 {
		return unknown
	}
	switch status.Data.Items[0].State {
	case "starting":
		return "Unity Editor is not ready yet" + noAuto
	case "unreachable":
		return "Unity Editor is unreachable" + noAuto
	case "ready":
		if err != nil || !status.Success {
			return unknown
		}
	default:
		return unknown
	}

	// Editor commands return bare results, not a CLI envelope.
	raw, err = probe("command", "editor", "status")
	var editor struct{ AutoRefresh string }
	if err != nil || json.Unmarshal(raw, &editor) != nil || editor.AutoRefresh == "" {
		return "Unity Auto Refresh unknown: could not read the live Editor setting."
	}
	if editor.AutoRefresh == "disabled" {
		return "Unity Auto Refresh: disabled."
	}
	return fmt.Sprintf("Unity Auto Refresh: %s. Use the CFAS setup skill to disable it.", editor.AutoRefresh)
}
