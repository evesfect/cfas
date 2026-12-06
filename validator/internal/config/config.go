// Package config reads the project name and the validator section of cfas.yaml.
package config

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Config is the part of cfas.yaml that validator reads.
type Config struct {
	Project   string    `yaml:"project"`
	Validator Validator `yaml:"validator"`
}

// Validator is the validator section of cfas.yaml (PLAN.md §3.5).
type Validator struct {
	Engine   string   `yaml:"engine"`
	Roots    []string `yaml:"roots"`
	Priority string   `yaml:"priority"`
	// Testing is balanced (the default), strict or custom (PLAN.md §5.6).
	Testing       Policy `yaml:"testing"`
	NoticeSeconds int    `yaml:"noticeSeconds"`
	Round         struct {
		AttentionAfterMinutes int `yaml:"attentionAfterMinutes"`
	} `yaml:"round"`
	Turn struct {
		MaxMinutes int `yaml:"maxMinutes"`
	} `yaml:"turn"`
	Budget struct {
		MaxFailedRoundsPerTask int `yaml:"maxFailedRoundsPerTask"`
	} `yaml:"budget"`
	Results struct {
		MaxDiagnosticLinesPerTask int `yaml:"maxDiagnosticLinesPerTask"`
	} `yaml:"results"`
	// NotifyCommand runs once for each new attention event; "" runs nothing.
	NotifyCommand string `yaml:"notifyCommand"`
	// Unity is required only with engine: unity.
	Unity struct {
		ProjectPath           string `yaml:"projectPath"`
		CompileTimeoutMinutes int    `yaml:"compileTimeoutMinutes"`
	} `yaml:"unity"`
}

// Policy is a mode, written as a word or as { mode, rule }; custom needs the rule.
type Policy struct {
	Mode string `yaml:"mode"`
	Rule string `yaml:"rule"`
}

// UnmarshalYAML accepts a bare mode as well as the mapping.
func (p *Policy) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		return n.Decode(&p.Mode)
	}
	type plain Policy
	return n.Decode((*plain)(p))
}

// Load reads and validates a cfas.yaml file.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	return Parse(data)
}

// DefaultMaxFailedRoundsPerTask is the retry budget of a cfas.yaml that does not set one.
const DefaultMaxFailedRoundsPerTask = 3

// Parse validates cfas.yaml content. Every value is required, except the retry
// budget, the testing mode and notifyCommand, which a cfas.yaml from an earlier cfas init lacks:
// the template writes the rest, so a missing one is a mistake, not a default.
func Parse(data []byte) (Config, error) {
	var c Config
	c.Validator.Budget.MaxFailedRoundsPerTask = DefaultMaxFailedRoundsPerTask
	if err := yaml.Unmarshal(data, &c); err != nil {
		return Config{}, fmt.Errorf("cfas.yaml: %w", err)
	}
	if c.Validator.Testing.Mode == "" {
		c.Validator.Testing.Mode = "balanced"
	}
	v := c.Validator
	switch {
	case c.Project == "":
		return Config{}, errors.New("cfas.yaml: project is required")
	case !slices.Contains([]string{"unity", "fake"}, v.Engine):
		return Config{}, errors.New("cfas.yaml: validator.engine must be unity or fake")
	case len(v.Roots) == 0:
		return Config{}, errors.New("cfas.yaml: validator.roots needs at least one folder")
	case !slices.Contains([]string{"agents", "user"}, v.Priority):
		return Config{}, errors.New("cfas.yaml: validator.priority must be agents or user")
	case !slices.Contains([]string{"strict", "balanced", "custom"}, v.Testing.Mode):
		return Config{}, errors.New("cfas.yaml: validator.testing must be strict, balanced or custom")
	case v.Testing.Mode == "custom" && v.Testing.Rule == "":
		return Config{}, errors.New("cfas.yaml: validator.testing custom needs a rule")
	case v.NoticeSeconds < 0:
		return Config{}, errors.New("cfas.yaml: validator.noticeSeconds must not be negative")
	case v.Round.AttentionAfterMinutes <= 0:
		return Config{}, errors.New("cfas.yaml: validator.round.attentionAfterMinutes must be positive")
	case v.Turn.MaxMinutes <= 0:
		return Config{}, errors.New("cfas.yaml: validator.turn.maxMinutes must be positive")
	case v.Budget.MaxFailedRoundsPerTask <= 0:
		return Config{}, errors.New("cfas.yaml: validator.budget.maxFailedRoundsPerTask must be positive")
	case v.Results.MaxDiagnosticLinesPerTask <= 0:
		return Config{}, errors.New("cfas.yaml: validator.results.maxDiagnosticLinesPerTask must be positive")
	case v.Engine == "unity" && !filepath.IsLocal(v.Unity.ProjectPath):
		return Config{}, errors.New("cfas.yaml: validator.unity.projectPath must be a folder inside the repo, relative to it")
	case v.Engine == "unity" && v.Unity.CompileTimeoutMinutes <= 0:
		return Config{}, errors.New("cfas.yaml: validator.unity.compileTimeoutMinutes must be positive")
	}
	return c, nil
}

// SetMode writes mode as section.key of the cfas.yaml at path. Only that value
// changes, so the file's layout and comments stay; in a { mode, rule } mapping the
// mode changes and the rule stays. The file is replaced only if it still parses.
// workreg and validator both write the file, so each change holds a lock in the
// repository's git directory from reading to replacing it.
func SetMode(path, section, key, mode string) error {
	unlock, err := lockConfig(path)
	if err != nil {
		return err
	}
	defer unlock()
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("cfas.yaml: %w", err)
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return errors.New("cfas.yaml: not a mapping")
	}
	newline := "\n"
	if strings.Contains(string(data), "\r\n") {
		newline = "\r\n"
	}
	lines := strings.SplitAfter(string(data), "\n")
	sec := child(doc.Content[0], section)
	var val *yaml.Node
	if sec != nil {
		val = child(sec, key)
	}
	if val != nil && val.Kind == yaml.MappingNode {
		if val = child(val, "mode"); val == nil {
			return fmt.Errorf("cfas.yaml: %s.%s has no mode", section, key)
		}
	}
	switch {
	case val != nil && val.Kind == yaml.ScalarNode:
		line := []rune(lines[val.Line-1])
		start := val.Column - 1
		end := start + len([]rune(val.Value))
		if q := line[start]; q == '"' || q == '\'' {
			end = start + 1 + slices.Index(line[start+1:], q) + 1
		}
		lines[val.Line-1] = string(line[:start]) + mode + string(line[end:])
	case val != nil:
		return fmt.Errorf("cfas.yaml: %s.%s is not a mode", section, key)
	case sec != nil && sec.Kind == yaml.MappingNode && sec.Style&yaml.FlowStyle == 0 && len(sec.Content) > 0:
		first := sec.Content[0]
		entry := strings.Repeat(" ", first.Column-1) + key + ": " + mode + newline
		lines = slices.Insert(lines, first.Line-1, entry)
	case sec != nil:
		return fmt.Errorf("cfas.yaml: cannot add %s to %s", key, section)
	default:
		if len(data) > 0 && !strings.HasSuffix(string(data), "\n") {
			lines = append(lines, newline)
		}
		lines = append(lines, section+":"+newline+"  "+key+": "+mode+newline)
	}
	out := []byte(strings.Join(lines, ""))
	if _, err := Parse(out); err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".cfas.yaml.*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(out); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp.Name(), info.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// lockConfig takes the lock on the cfas.yaml at path. It lives in the git directory,
// which both services share and git ignores, and the OS releases it if a process dies.
func lockConfig(path string) (func(), error) {
	dir := filepath.Dir(path)
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--git-common-dir").Output()
	if err != nil {
		return nil, fmt.Errorf("cfas.yaml must be in a git repository: %w", err)
	}
	gitDir := strings.TrimSpace(string(out))
	if !filepath.IsAbs(gitDir) {
		gitDir = filepath.Join(dir, gitDir)
	}
	f, err := os.OpenFile(filepath.Join(gitDir, "cfas.yaml.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := lockFile(f); err != nil {
		f.Close()
		return nil, err
	}
	return func() { f.Close() }, nil
}

// child is the value under key in a mapping node, or nil.
func child(n *yaml.Node, key string) *yaml.Node {
	if n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}
