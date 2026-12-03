// Package config reads the project name and the workreg section of cfas.yaml.
package config

import (
	"errors"
	"fmt"
	"os"
	"regexp"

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
	Systems         map[string][]string `yaml:"systems"`
	Exclusive       []string            `yaml:"exclusive"`
	Commit          Commit              `yaml:"commit"`
	StaleAfterHours int                 `yaml:"staleAfterHours"`
	NotifyCommand   string              `yaml:"notifyCommand"`
}

// Commit configures commit messages.
type Commit struct {
	Types []string `yaml:"types"`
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
	for name, globs := range c.Workreg.Systems {
		if len(globs) == 0 {
			return Config{}, fmt.Errorf("cfas.yaml: system %q has no globs", name)
		}
	}
	return c, nil
}
