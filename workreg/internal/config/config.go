// Package config reads the project name and the workreg section of cfas.yaml.
package config

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"

	"go.yaml.in/yaml/v3"
)

// projectName is the form of a project name, which names the services' data folder.
var projectName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)

// Config is the part of cfas.yaml that workreg reads.
type Config struct {
	Project string  `yaml:"project"`
	Workreg Workreg `yaml:"workreg"`
}

// Workreg is the workreg section of cfas.yaml.
type Workreg struct {
	Systems   map[string][]string `yaml:"systems"`
	Exclusive []string            `yaml:"exclusive"`
	// Issues is required (the default) or optional (PLAN.md §5.1).
	Issues string `yaml:"issues"`
	// Approval is manual (the default), balanced, auto or custom (PLAN.md §5.8).
	Approval        Policy `yaml:"approval"`
	StaleAfterHours int    `yaml:"staleAfterHours"`
	NotifyCommand   string `yaml:"notifyCommand"`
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

// Parse validates cfas.yaml content.
func Parse(data []byte) (Config, error) {
	var c Config
	if err := yaml.Unmarshal(data, &c); err != nil {
		return Config{}, fmt.Errorf("cfas.yaml: %w", err)
	}
	if c.Project == "" {
		return Config{}, errors.New("cfas.yaml: project is required")
	}
	if !projectName.MatchString(c.Project) {
		return Config{}, fmt.Errorf("cfas.yaml: project %q must be letters, digits, '.', '_' or '-', not starting with '.'", c.Project)
	}
	w := &c.Workreg
	if w.Issues == "" {
		w.Issues = "required"
	}
	if w.Approval.Mode == "" {
		w.Approval.Mode = "manual"
	}
	switch {
	case !slices.Contains([]string{"required", "optional"}, w.Issues):
		return Config{}, errors.New("cfas.yaml: workreg.issues must be required or optional")
	case !slices.Contains([]string{"manual", "balanced", "auto", "custom"}, w.Approval.Mode):
		return Config{}, errors.New("cfas.yaml: workreg.approval must be manual, balanced, auto or custom")
	case w.Approval.Mode == "custom" && w.Approval.Rule == "":
		return Config{}, errors.New("cfas.yaml: workreg.approval custom needs a rule")
	}
	for name, globs := range c.Workreg.Systems {
		if len(globs) == 0 {
			return Config{}, fmt.Errorf("cfas.yaml: system %q has no globs", name)
		}
	}
	return c, nil
}
