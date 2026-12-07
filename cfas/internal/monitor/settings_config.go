package monitor

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

type settingKind int

const (
	settingText settingKind = iota
	settingInt
	settingList
	settingSystems
	settingMode
	settingRule
)

type configSetting struct {
	path     string
	kind     settingKind
	fallback string
}

var configSettings = map[string]configSetting{
	"project":          {"project", settingText, ""},
	"owner":            {"owner", settingText, ""},
	"issues":           {"workreg.issues", settingText, "optional"},
	"approval":         {"workreg.approval", settingMode, "balanced"},
	"approval-rule":    {"workreg.approval", settingRule, ""},
	"systems":          {"workreg.systems", settingSystems, "{}"},
	"exclusive":        {"workreg.exclusive", settingList, "[]"},
	"stale":            {"workreg.staleAfterHours", settingInt, "0"},
	"workreg-notify":   {"workreg.notifyCommand", settingText, ""},
	"engine":           {"validator.engine", settingText, ""},
	"roots":            {"validator.roots", settingList, "[]"},
	"priority":         {"validator.priority", settingMode, ""},
	"testing":          {"validator.testing", settingMode, "balanced"},
	"testing-rule":     {"validator.testing", settingRule, ""},
	"notice":           {"validator.noticeSeconds", settingInt, "0"},
	"round":            {"validator.round.attentionAfterMinutes", settingInt, ""},
	"turn":             {"validator.turn.maxMinutes", settingInt, ""},
	"budget":           {"validator.budget.maxFailedRoundsPerTask", settingInt, "3"},
	"results":          {"validator.results.maxDiagnosticLinesPerTask", settingInt, ""},
	"validator-notify": {"validator.notifyCommand", settingText, ""},
	"unity-path":       {"validator.unity.projectPath", settingText, ""},
	"unity-timeout":    {"validator.unity.compileTimeoutMinutes", settingInt, ""},
}

// LoadSettings reads cfas.yaml using the monitor's setting IDs. Lists and maps
// are returned as JSON, and custom rules as their inline text, not file paths.
func LoadSettings(path string) (map[string]string, error) {
	doc, _, err := readSettingsDocument(path)
	if err != nil {
		return nil, err
	}
	values := make(map[string]string, len(configSettings))
	for id, setting := range configSettings {
		value, err := setting.read(doc.Content[0])
		if err != nil {
			return nil, fmt.Errorf("cfas.yaml: %s: %w", setting.path, err)
		}
		values[id] = value
	}
	return values, nil
}

// SaveSetting writes one restart-time setting to cfas.yaml. Priority, approval
// and testing modes must be set through the live service. For a rule, value is
// the rule file's contents; the caller must read the selected file first.
func SaveSetting(path, id, value string) error {
	s, ok := configSettings[id]
	if !ok {
		return fmt.Errorf("unknown setting %q", id)
	}
	if s.kind == settingMode {
		return fmt.Errorf("%s must be changed through the live service", id)
	}
	replacement, err := s.encode(id, value)
	if err != nil {
		return fmt.Errorf("%s: %w", id, err)
	}
	lock, err := lockSettings(path)
	if err != nil {
		return err
	}
	defer lock.Close()
	doc, perm, err := readSettingsDocument(path)
	if err != nil {
		return err
	}
	root := doc.Content[0]
	if id == "engine" && value == "unity" {
		if err := checkUnitySettings(root); err != nil {
			return err
		}
	}
	if err := s.change(root, replacement); err != nil {
		return fmt.Errorf("cfas.yaml: %s: %w", s.path, err)
	}
	return writeSettingsDocument(path, doc, perm)
}

func checkUnitySettings(root *yaml.Node) error {
	path, err := configSettings["unity-path"].read(root)
	if err != nil || !filepath.IsLocal(path) {
		return errors.New("set a relative Unity project path before selecting the Unity engine")
	}
	timeout, err := configSettings["unity-timeout"].read(root)
	minutes, parseErr := strconv.Atoi(timeout)
	if err != nil || parseErr != nil || minutes <= 0 {
		return errors.New("set a positive Unity compile timeout before selecting the Unity engine")
	}
	return nil
}

var configProjectID = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)

func (s configSetting) encode(id, value string) (yaml.Node, error) {
	switch id {
	case "project":
		if !configProjectID.MatchString(value) {
			return yaml.Node{}, errors.New("project ID must use letters, digits, underscores, hyphens or dots and not start with a dot")
		}
	case "owner":
		if strings.TrimSpace(value) == "" {
			return yaml.Node{}, errors.New("owner is required")
		}
	case "issues":
		if value != "optional" && value != "required" {
			return yaml.Node{}, errors.New("must be optional or required")
		}
	case "engine":
		if value != "unity" && value != "fake" {
			return yaml.Node{}, errors.New("must be unity or fake")
		}
	case "unity-path":
		if !filepath.IsLocal(value) {
			return yaml.Node{}, errors.New("must be a path relative to the project repository")
		}
	}
	var typed any = value
	switch s.kind {
	case settingInt:
		n, err := strconv.Atoi(value)
		if err != nil {
			return yaml.Node{}, errors.New("must be an integer")
		}
		if id == "notice" && n < 0 {
			return yaml.Node{}, errors.New("must be nonnegative")
		}
		if id != "notice" && n <= 0 {
			return yaml.Node{}, errors.New("must be positive")
		}
		typed = n
	case settingList:
		var paths []string
		if err := json.Unmarshal([]byte(value), &paths); err != nil || paths == nil {
			return yaml.Node{}, errors.New("must be a JSON list of paths")
		}
		if id == "roots" && len(paths) == 0 {
			return yaml.Node{}, errors.New("needs at least one root")
		}
		typed = paths
	case settingSystems:
		var systems map[string][]string
		if err := json.Unmarshal([]byte(value), &systems); err != nil || systems == nil {
			return yaml.Node{}, errors.New("must be a JSON object mapping system names to path lists")
		}
		for name, globs := range systems {
			if len(globs) == 0 {
				return yaml.Node{}, fmt.Errorf("system %q needs at least one path glob", name)
			}
		}
		typed = systems
	}
	var replacement yaml.Node
	err := replacement.Encode(typed)
	return replacement, err
}

func (s configSetting) change(root *yaml.Node, replacement yaml.Node) error {
	n := root
	for _, key := range strings.Split(s.path, ".") {
		var err error
		n, err = settingsChildForWrite(n, key)
		if err != nil {
			return err
		}
	}
	if n.Anchor != "" {
		return errors.New("cannot edit an anchored value")
	}
	if s.kind == settingRule {
		modeSetting := configSetting{s.path, settingMode, "balanced"}
		mode, err := modeSetting.read(root)
		if err != nil {
			return err
		}
		if mode == "custom" && strings.TrimSpace(replacement.Value) == "" {
			return errors.New("custom mode requires a rule")
		}
		if n.Kind == yaml.AliasNode {
			return errors.New("cannot edit an aliased policy")
		}
		if n.Kind != yaml.MappingNode {
			modeNode := yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: mode}
			copySettingComments(&modeNode, n)
			*n = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{
				{Kind: yaml.ScalarNode, Tag: "!!str", Value: "mode"}, &modeNode,
			}}
		}
		modeNode, err := settingsChildForWrite(n, "mode")
		if err != nil {
			return err
		}
		if modeNode.IsZero() || modeNode.ShortTag() == "!!null" || modeNode.Kind == yaml.ScalarNode && modeNode.Value == "" {
			if modeNode.Anchor != "" {
				return errors.New("cannot edit an anchored mode")
			}
			modeNode.SetString(mode)
		}
		n, err = settingsChildForWrite(n, "rule")
		if err != nil {
			return err
		}
		if n.Anchor != "" {
			return errors.New("cannot edit an anchored rule")
		}
	}
	if replacement.Kind == n.Kind && replacement.Kind != yaml.ScalarNode {
		replacement.Style = n.Style
	}
	copySettingComments(&replacement, n)
	*n = replacement
	return nil
}

func copySettingComments(dst, src *yaml.Node) {
	dst.HeadComment, dst.LineComment, dst.FootComment = src.HeadComment, src.LineComment, src.FootComment
}

func settingsChildForWrite(parent *yaml.Node, key string) (*yaml.Node, error) {
	if parent.Anchor != "" || parent.Kind == yaml.AliasNode {
		return nil, errors.New("cannot edit through an anchor or alias")
	}
	if parent.IsZero() || parent.ShortTag() == "!!null" {
		parent.Kind, parent.Tag, parent.Value, parent.Style = yaml.MappingNode, "!!map", "", 0
	}
	if parent.Kind != yaml.MappingNode {
		return nil, errors.New("expected a mapping")
	}
	effective, err := settingsLookup(*parent, key)
	if err != nil {
		return nil, err
	}
	for i := 0; i < len(parent.Content); i += 2 {
		if parent.Content[i].Value == key {
			return parent.Content[i+1], nil
		}
	}
	if !effective.IsZero() {
		return nil, errors.New("cannot edit through a merged key")
	}
	child := &yaml.Node{}
	parent.Content = append(parent.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, child)
	return child, nil
}

func lockSettings(path string) (*os.File, error) {
	dir := filepath.Dir(path)
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--git-common-dir").Output()
	if err != nil {
		return nil, fmt.Errorf("cfas.yaml must be in a git repository: %w", err)
	}
	common := strings.TrimSpace(string(out))
	if !filepath.IsAbs(common) {
		common = filepath.Join(dir, common)
	}
	lock, err := os.OpenFile(filepath.Join(common, "cfas.yaml.lock"), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := lockSettingsFile(lock); err != nil {
		lock.Close()
		return nil, err
	}
	return lock, nil
}

func writeSettingsDocument(path string, doc *yaml.Node, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".cfas.yaml.*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	enc := yaml.NewEncoder(tmp)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// Replacing a collection can remove an anchor referenced elsewhere.
	if _, _, err := readSettingsDocument(tmp.Name()); err != nil {
		return err
	}
	return replaceSettingsFile(tmp.Name(), path)
}

func readSettingsDocument(path string) (*yaml.Node, os.FileMode, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, 0, err
	}
	dec := yaml.NewDecoder(file)
	var doc, extra yaml.Node
	if err := dec.Decode(&doc); err != nil {
		return nil, 0, fmt.Errorf("cfas.yaml: %w", err)
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, 0, errors.New("cfas.yaml: not a mapping")
	}
	if err := dec.Decode(&extra); err != io.EOF {
		if err != nil {
			return nil, 0, fmt.Errorf("cfas.yaml: %w", err)
		}
		return nil, 0, errors.New("cfas.yaml: expected one YAML document")
	}
	return &doc, info.Mode().Perm(), nil
}

func settingsLookup(n yaml.Node, key string) (yaml.Node, error) {
	var fields map[string]yaml.Node
	err := n.Decode(&fields)
	return fields[key], err
}

func (s configSetting) read(root *yaml.Node) (string, error) {
	n := *root
	for _, key := range strings.Split(s.path, ".") {
		var err error
		n, err = settingsLookup(n, key)
		if err != nil {
			return "", err
		}
	}
	if s.kind == settingRule || (s.kind == settingMode && s.path != "validator.priority") {
		if n.Kind == yaml.AliasNode {
			n = *n.Alias
		}
		if n.Kind == yaml.MappingNode {
			key := "mode"
			if s.kind == settingRule {
				key = "rule"
			}
			var err error
			n, err = settingsLookup(n, key)
			if err != nil {
				return "", err
			}
		} else if s.kind == settingRule {
			return "", nil
		}
	}
	if n.IsZero() || n.ShortTag() == "!!null" {
		return s.fallback, nil
	}
	switch s.kind {
	case settingInt:
		var value int
		err := n.Decode(&value)
		return fmt.Sprint(value), err
	case settingList:
		return settingsJSON[[]string](n)
	case settingSystems:
		return settingsJSON[map[string][]string](n)
	default:
		var value string
		err := n.Decode(&value)
		if value == "" {
			value = s.fallback
		}
		return value, err
	}
}

func settingsJSON[T any](n yaml.Node) (string, error) {
	var value T
	if err := n.Decode(&value); err != nil {
		return "", err
	}
	data, err := json.Marshal(value)
	return string(data), err
}
