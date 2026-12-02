// Package config reads the project name and the workreg section of orchestration.yaml.
package config

import (
	"errors"
	"fmt"
	"os"

	"go.yaml.in/yaml/v3"
)

// Config is the part of orchestration.yaml that workreg reads.
type Config struct {
	Project string  `yaml:"project"`
	Workreg Workreg `yaml:"workreg"`
}

// Workreg is the workreg section of orchestration.yaml.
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

// Load reads and validates an orchestration.yaml file.
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	return Parse(data)
}

// Parse validates orchestration.yaml content.
func Parse(data []byte) (Config, error) {
	var c Config
	if err := yaml.Unmarshal(data, &c); err != nil {
		return Config{}, fmt.Errorf("orchestration.yaml: %w", err)
	}
	if c.Project == "" {
		return Config{}, errors.New("orchestration.yaml: project is required")
	}
	for name, globs := range c.Workreg.Systems {
		if len(globs) == 0 {
			return Config{}, fmt.Errorf("orchestration.yaml: system %q has no globs", name)
		}
	}
	return c, nil
}
