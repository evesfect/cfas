package engine

import (
	"path/filepath"
	"slices"
	"strings"
)

var _ Engine = (*Unity)(nil)

// Classify tells how a shell command uses the Editor. Each `unity` call in a compound
// command is classified and the strictest wins (§5.6).
//
// shortcut: this reads the command text, so a unity call hidden in a script, a
// variable or a subshell is missed, and `script eval` counts as read-only though its
// C# could refresh or enter Play Mode; the hook is a guard for well-meaning agents,
// not a sandbox. Upgrade only if agents are seen getting around it.
func (u *Unity) Classify(command string) Class {
	worst := ReadOnly
	for _, words := range commands(command) {
		for len(words) > 0 && strings.Contains(words[0], "=") && !strings.HasPrefix(words[0], "-") {
			words = words[1:] // VAR=value prefixes
		}
		if len(words) == 0 {
			continue
		}
		if name := strings.ToLower(filepath.Base(strings.ReplaceAll(words[0], `\`, "/"))); name != "unity" && name != "unity.exe" {
			continue
		}
		if c := classifyUnity(words[1:]); rank(c) > rank(worst) {
			worst = c
		}
	}
	return worst
}

func rank(c Class) int { return slices.Index([]Class{ReadOnly, Driving, Forbidden}, c) }

// Top-level unity commands. recompile and refresh are validator's; test, run, build,
// open and close start, stop or batch-run an Editor, which no agent may do (§8).
var (
	topForbidden = []string{"recompile", "test", "run", "build", "open", "close"}
	topReadOnly  = []string{"status", "version", "help", "commands", "docs", "list"}
	// Editor commands, by name in any group, that only read.
	readOnlyNames = []string{"status", "list", "get", "eval", "eval_file", "get_hierarchy"}
	// Options that take a separate value; every other option is a switch.
	valueOptions = []string{"--project-path", "--format", "--timeout", "--color", "--proxy", "--instance", "--fields", "--query"}
)

func classifyUnity(args []string) Class {
	var words []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--help" || a == "-h" || a == "--version" {
			return ReadOnly
		}
		if strings.HasPrefix(a, "-") {
			if slices.Contains(valueOptions, strings.ToLower(a)) {
				i++ // its value is not a command word
			}
			continue
		}
		words = append(words, strings.ToLower(a))
	}
	if len(words) == 0 {
		return ReadOnly
	}
	top := words[0]
	switch {
	case slices.Contains(topForbidden, top):
		return Forbidden
	case slices.Contains(topReadOnly, top):
		return ReadOnly
	case top != "command" && top != "cmd":
		return Driving
	}
	if len(words) < 2 {
		return ReadOnly // lists the Editor's commands
	}
	// `command <group> <name>`, or an old flat name such as editor_status.
	name := words[1]
	if len(words) >= 3 {
		name = words[2]
	}
	switch {
	case strings.HasSuffix(name, "recompile") || strings.HasSuffix(name, "refresh"):
		return Forbidden
	case slices.Contains(readOnlyNames, name) || slices.ContainsFunc(readOnlyNames, func(n string) bool { return strings.HasSuffix(name, "_"+n) }):
		return ReadOnly
	}
	return Driving
}

// commands splits a shell command line into the words of each simple command,
// honoring quotes and the separators ; & | && || and newlines.
func commands(line string) [][]string {
	var (
		all    [][]string
		words  []string
		word   strings.Builder
		inWord bool
		quote  rune
	)
	endWord := func() {
		if inWord {
			words = append(words, word.String())
			word.Reset()
			inWord = false
		}
	}
	endCommand := func() {
		endWord()
		if len(words) > 0 {
			all = append(all, words)
			words = nil
		}
	}
	for _, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				word.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote, inWord = r, true
		case r == ' ' || r == '\t':
			endWord()
		case r == ';' || r == '&' || r == '|' || r == '\n' || r == '(' || r == ')' || r == '`':
			endCommand()
		default:
			word.WriteRune(r)
			inWord = true
		}
	}
	endCommand()
	return all
}
