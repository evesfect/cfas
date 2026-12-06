package engine

import (
	"context"
	"sync"

	"github.com/evesfect/cfas/validator/internal/api"
)

// Fake simulates an engine for tests and for `serve --engine fake`. Its zero value
// passes every compile and setup.
type Fake struct {
	mu sync.Mutex
	// Compiles are the results of the next compiles, in order; once used up, compiles pass.
	Compiles []CompileResult
	// SetupFailures maps a setup entry point to its error.
	SetupFailures map[string]string
	// Gate, when set, holds each compile until it receives a value.
	Gate chan struct{}
	// Classes classifies commands; a command not in it is read-only.
	Classes map[string]Class
	// Calls records each operation: "compile", "setup <entry>", "begin", "cleanup <state>".
	Calls []string
	// health is what Check reports once SetHealth set it; before that the Editor is usable.
	health *api.EditorHealth
}

// SetHealth sets what Check reports from now on.
func (f *Fake) SetHealth(h api.EditorHealth) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.health = &h
}

// Release lets every compile held by Gate, and every later one, through.
func (f *Fake) Release() { close(f.Gate) }

func (f *Fake) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, call)
}

// Recorded returns the operations so far.
func (f *Fake) Recorded() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.Calls...)
}

func (f *Fake) Check(context.Context) (api.EditorHealth, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.health != nil {
		return *f.health, nil
	}
	return api.EditorHealth{Reachable: true}, nil
}

func (f *Fake) Prepare(context.Context) error { return nil }

func (f *Fake) Compile(ctx context.Context) (CompileResult, error) {
	if f.Gate != nil {
		select {
		case <-f.Gate:
		case <-ctx.Done():
			return CompileResult{}, ctx.Err()
		}
	}
	f.record("compile")
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.Compiles) == 0 {
		return CompileResult{}, nil
	}
	r := f.Compiles[0]
	f.Compiles = f.Compiles[1:]
	return r, nil
}

func (f *Fake) RunSetup(_ context.Context, _, entry string) (string, error) {
	f.record("setup " + entry)
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.SetupFailures[entry], nil
}

// BeginTurn records "begin" and returns the scene a turn starts in.
func (f *Fake) BeginTurn(context.Context) (string, error) {
	f.record("begin")
	return "Assets/Scenes/Main.unity", nil
}

func (f *Fake) CleanupTurn(_ context.Context, state string) error {
	f.record("cleanup " + state)
	return nil
}

// ConfirmSafe succeeds because the fake has no background Editor work.
func (f *Fake) ConfirmSafe(context.Context, string) error { return nil }

func (f *Fake) Classify(command string) Class {
	if c, ok := f.Classes[command]; ok {
		return c
	}
	return ReadOnly
}
