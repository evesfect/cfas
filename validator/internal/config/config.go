// Package config reads the project name and the validator section of cfas.yaml.
package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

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
	// Testing is strict (the default), balanced or custom (PLAN.md §5.6).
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
		c.Validator.Testing.Mode = "strict"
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
