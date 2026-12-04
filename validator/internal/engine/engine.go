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
	// CleanupTurn returns the engine to its state before a turn: no Play Mode, no
	// unsaved scene changes, the prior scene open.
	CleanupTurn(ctx context.Context) error
}

// CompileResult is the outcome of one compile.
type CompileResult struct {
	Failed bool
	Errors []api.CompileError
	// Output is the full compiler output, kept for `validator result --full`.
	Output string
}
