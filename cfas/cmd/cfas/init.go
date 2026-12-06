package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"text/template"

	agentkit "github.com/evesfect/cfas/agent-kit"
)

// agentCLI is what the generated instructions say differently per agent CLI.
type agentCLI struct {
	Agent, Instructions, Approve, Reject, Wait string
}

var (
	claudeCLI = agentCLI{Agent: "Claude Code", Instructions: "CLAUDE.md", Approve: "/approve", Reject: "/reject",
		Wait: "run `workreg wait T` as a background command (`run_in_background`) and end your turn; Claude Code wakes you with its result when it returns."}
	codexCLI = agentCLI{Agent: "Codex", Instructions: "AGENTS.md", Approve: "$approve", Reject: "$reject",
		Wait: "run `workreg wait T` in the background and end your turn; when it returns it wakes you with a message that starts with `[cfas wake]` and holds the result."}
)

const (
	blockBegin = "<!-- cfas:begin -->"
	blockEnd   = "<!-- cfas:end -->"
	// hookCommand starts every hook command CFAS installs; merging replaces those entries.
	hookCommand = "cfas hook "
	// ownMarker is in every command and skill file CFAS writes, and only overwritten where present.
	ownMarker = "CFAS"
)

// initRepo onboards a game repo (PLAN.md §6.4): it writes cfas.yaml if absent and
// installs or updates the agent instructions, skills, commands and hooks. Running it
// again updates CFAS's parts and leaves everything else as it is.
func (c cli) initRepo(args []string) int {
	fl := flag.NewFlagSet("init", flag.ContinueOnError)
	fl.SetOutput(c.stderr)
	owner := fl.String("owner", "", "the human who approves, rejects and answers (cfas.yaml owner)")
	if fl.Parse(args) != nil || fl.NArg() > 1 {
		fmt.Fprintln(c.stderr, "usage: cfas init [--owner <name>] [<repo-path>]")
		return 1
	}
	var repo string
	var err error
	if fl.NArg() == 0 {
		var root []byte
		root, err = exec.CommandContext(c.ctx, "git", "-c", "core.quotePath=false", "rev-parse", "--show-toplevel").Output()
		if err != nil {
			fmt.Fprintln(c.stderr, "cfas init: open your Git repository and run cfas init there")
			return 1
		}
		repo = filepath.FromSlash(strings.TrimRight(string(root), "\r\n"))
	} else {
		repo, err = filepath.Abs(fl.Arg(0))
	}
	if err == nil {
		err = c.initFiles(repo, *owner)
	}
	if err != nil {
		fmt.Fprintln(c.stderr, "cfas init:", err)
		return 1
	}
	return 0
}

func (c cli) initFiles(repo, owner string) error {
	if st, err := os.Stat(repo); err != nil || !st.IsDir() {
		return fmt.Errorf("%s is not a folder", repo)
	}
	w := writer{repo: repo, out: c.stdout}
	if err := w.config(owner); err != nil {
		return err
	}
	for _, cli := range []struct {
		agentCLI
		skills string
	}{{claudeCLI, ".claude/skills"}, {codexCLI, ".agents/skills"}} {
		policy, err := render("policy.md.tmpl", cli.agentCLI)
		if err != nil {
			return err
		}
		if err := w.block(cli.Instructions, policy); err != nil {
			return err
		}
		skill, err := render("skill.md.tmpl", cli.agentCLI)
		if err != nil {
			return err
		}
		if err := w.own(cli.skills+"/cfas/SKILL.md", skill); err != nil {
			return err
		}
	}
	for dst, src := range map[string]string{
		".claude/commands/approve.md":               "approve-claude.md",
		".claude/commands/reject.md":                "reject-claude.md",
		".agents/skills/approve/SKILL.md":           "approve-codex.md",
		".agents/skills/reject/SKILL.md":            "reject-codex.md",
		".agents/skills/approve/agents/openai.yaml": "codex-skill-openai.yaml",
		".agents/skills/reject/agents/openai.yaml":  "codex-skill-openai.yaml",
	} {
		data, err := fs.ReadFile(agentkit.Files, "files/"+src)
		if err != nil {
			return err
		}
		if err := w.own(dst, string(data)); err != nil {
			return err
		}
	}
	for dst, src := range map[string]string{".claude/settings.json": "claude-settings.json", ".codex/hooks.json": "codex-hooks.json"} {
		if err := w.settings(dst, src); err != nil {
			return err
		}
	}
	var missing []string
	for _, tool := range []string{"cfas", "workreg", "validator", "unity"} {
		if _, err := exec.LookPath(tool); err != nil {
			missing = append(missing, tool)
		}
	}
	fmt.Fprintf(c.stdout, `
Next:
  1. Configure workreg.systems in %s for your repository.
  2. Claude Code: start it in the repo and trust the folder.
  3. Codex: start it with --sandbox danger-full-access (in its sandbox, unity and codex queue
     need approval), trust the folder, and trust the CFAS hooks with /hooks.
  4. cfas up, with the Unity Editor open on the project.

Unity's auto-refresh stays off under CFAS, so the Editor does not see changes made on disk
outside it. After pulling, checking out or reverting files, press Ctrl+R (Assets > Refresh)
before saving or entering Play Mode, or the Editor can save stale settings over them.
`, filepath.Join(repo, "cfas.yaml"))
	if len(missing) > 0 {
		fmt.Fprintf(c.stdout, `  Not on PATH yet: %s. Without cfas every hook silently does nothing. After adding
  them, restart what runs the agents so it sees the new PATH: open terminals, Herdr's
  server, and the Codex daemon (codex app-server daemon restart), which runs Codex's
  commands and hooks with the PATH it started with.
`, strings.Join(missing, ", "))
	}
	return nil
}

func render(name string, data any) (string, error) {
	t, err := template.ParseFS(agentkit.Files, "files/"+name)
	if err != nil {
		return "", err
	}
	var b bytes.Buffer
	if err := t.Execute(&b, data); err != nil {
		return "", err
	}
	return b.String(), nil
}

// writer writes files into the repo and reports each.
type writer struct {
	repo string
	out  interface{ Write([]byte) (int, error) }
}

func (w writer) write(rel, content, verb string) error {
	path := filepath.Join(w.repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return err
	}
	fmt.Fprintf(w.out, "%-9s %s\n", verb, rel)
	return nil
}

// read returns a repo file's content, and "" with exists false when it is absent.
func (w writer) read(rel string) (content string, exists bool, err error) {
	data, err := os.ReadFile(filepath.Join(w.repo, filepath.FromSlash(rel)))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	return string(data), err == nil, err
}

// config writes cfas.yaml from the template if the repo has none.
func (w writer) config(owner string) error {
	_, exists, err := w.read("cfas.yaml")
	if err != nil {
		return err
	}
	if exists {
		if _, err := ownerOf(w.repo); err != nil {
			return fmt.Errorf("%w (cfas.yaml exists, so cfas init keeps it: add the owner by hand)", err)
		}
		fmt.Fprintf(w.out, "%-9s %s\n", "kept", "cfas.yaml")
		return nil
	}
	if owner == "" {
		owner = "owner"
	}
	if !humanName.MatchString(owner) {
		return errors.New("--owner must name the human who approves (letters, digits, '.', '_' or '-')")
	}
	name := filepath.Base(w.repo)
	if !projectName.MatchString(name) {
		return fmt.Errorf("the folder name %q cannot be the project name; create cfas.yaml with a project name first", name)
	}
	content, err := render("cfas.yaml.tmpl", struct{ Project, Owner string }{name, owner})
	if err != nil {
		return err
	}
	return w.write("cfas.yaml", content, "wrote")
}

// block puts CFAS's section between the markers, adding it to the end the first time.
func (w writer) block(rel, section string) error {
	old, _, err := w.read(rel)
	if err != nil {
		return err
	}
	block := blockBegin + "\n" + section + blockEnd + "\n"
	begin, end := strings.Index(old, blockBegin), strings.Index(old, blockEnd)
	switch {
	case begin >= 0 && end > begin:
		return w.write(rel, old[:begin]+block+strings.TrimPrefix(old[end+len(blockEnd):], "\n"), "updated")
	case begin >= 0 || end >= 0:
		return fmt.Errorf("%s has only one of the %s and %s markers; fix it by hand", rel, blockBegin, blockEnd)
	case old == "":
		return w.write(rel, block, "wrote")
	}
	return w.write(rel, strings.TrimRight(old, "\n")+"\n\n"+block, "updated")
}

// own writes a file CFAS owns, refusing to replace one with the same name that is not CFAS's.
func (w writer) own(rel, content string) error {
	old, exists, err := w.read(rel)
	switch {
	case err != nil:
		return err
	case exists && !strings.Contains(old, ownMarker):
		return fmt.Errorf("%s exists and is not CFAS's; rename it, then run cfas init again", rel)
	case old == content:
		fmt.Fprintf(w.out, "%-9s %s\n", "unchanged", rel)
		return nil
	}
	return w.write(rel, content, "wrote")
}

// settings merges CFAS's hooks and deny rules into a JSON settings file: CFAS's
// earlier hook entries are replaced, everything else is kept.
func (w writer) settings(rel, src string) error {
	kitData, err := fs.ReadFile(agentkit.Files, "files/"+src)
	if err != nil {
		return err
	}
	var kit map[string]any
	if err := json.Unmarshal(kitData, &kit); err != nil {
		return err
	}
	old, _, err := w.read(rel)
	if err != nil {
		return err
	}
	cur := map[string]any{}
	if strings.TrimSpace(old) != "" {
		if err := json.Unmarshal([]byte(old), &cur); err != nil {
			return fmt.Errorf("%s is not valid JSON, so CFAS cannot merge into it: %w", rel, err)
		}
	}
	hooks, _ := cur["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
	}
	for event, entries := range kit["hooks"].(map[string]any) {
		existing, _ := hooks[event].([]any)
		kept := slices.DeleteFunc(slices.Clone(existing), isCFASHook)
		hooks[event] = append(kept, entries.([]any)...)
	}
	cur["hooks"] = hooks
	if perms, ok := kit["permissions"].(map[string]any); ok {
		curPerms, _ := cur["permissions"].(map[string]any)
		if curPerms == nil {
			curPerms = map[string]any{}
		}
		deny, _ := curPerms["deny"].([]any)
		for _, rule := range perms["deny"].([]any) {
			if !slices.Contains(deny, rule) {
				deny = append(deny, rule)
			}
		}
		curPerms["deny"] = deny
		cur["permissions"] = curPerms
	}
	data, err := json.MarshalIndent(cur, "", "  ")
	if err != nil {
		return err
	}
	content := string(data) + "\n"
	if content == old {
		fmt.Fprintf(w.out, "%-9s %s\n", "unchanged", rel)
		return nil
	}
	return w.write(rel, content, "merged")
}

// isCFASHook reports whether a hook entry runs a CFAS hook command.
func isCFASHook(entry any) bool {
	e, _ := entry.(map[string]any)
	hooks, _ := e["hooks"].([]any)
	for _, h := range hooks {
		if m, _ := h.(map[string]any); m != nil {
			if cmd, _ := m["command"].(string); strings.HasPrefix(cmd, hookCommand) {
				return true
			}
		}
	}
	return false
}
