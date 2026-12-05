// Package engine is the interface between validator and a game engine (PLAN.md §6.3).
// Rounds, the barrier and turns are engine-independent; an adapter compiles, runs
// setup scripts and cleans up between turns.
package engine

import (
	"context"

	"github.com/evesfect/cfas/validator/internal/api"
)

// Engine is one engine instance. An error return means the engine could not do the
// operation (unreachable, say), not that the project failed; validator retries it.
type Engine interface {
	// Check reports whether the engine is reachable and usable for a round.
	Check(ctx context.Context) (api.EditorHealth, error)
	// Prepare readies the engine before a round compiles.
	Prepare(ctx context.Context) error
	// Compile compiles every changed file under the project's roots.
	Compile(ctx context.Context) (CompileResult, error)
	// RunSetup runs one setup script; failure is the script's error, "" when it succeeded.
	RunSetup(ctx context.Context, file, entry string) (failure string, err error)
	// BeginTurn records what CleanupTurn restores after the turn, such as the open
	// scene. validator stores it with the turn, so a restart can still restore it.
	BeginTurn(ctx context.Context) (state string, err error)
	// CleanupTurn returns the engine to the state BeginTurn recorded: no Play Mode,
	// no unsaved scene changes, the prior scene open.
	CleanupTurn(ctx context.Context, state string) error
	// ConfirmSafe establishes that an interrupted operation can no longer mutate
	// the Editor. A busy, unreachable or ambiguous Editor must return an error.
	ConfirmSafe(ctx context.Context, operation string) error
	// Classify tells how a shell command uses the engine (the turn-check hook).
	Classify(command string) Class
}

// Class is how a shell command uses the engine (PLAN.md §5.6).
type Class string

const (
	// ReadOnly commands may run at any time.
	ReadOnly Class = "read-only"
	// Driving commands change the engine's state; only the task whose turn it is may run them.
	Driving Class = "driving"
	// Forbidden commands are validator's alone (compile, asset refresh) or start
	// a second engine; no agent may run them.
	Forbidden Class = "forbidden"
)

// CompileResult is the outcome of one compile.
type CompileResult struct {
	Failed bool
	Errors []api.CompileError
	// Output is the full compiler output, kept for `validator result --full`.
	Output string
}
