// Package agentkit holds what cfas init writes into a game repo (PLAN.md §6.4): the
// agent policy, the cfas skill, the /approve and /reject commands, the hook and
// permission settings and the cfas.yaml template.
package agentkit

import "embed"

// Files are the kit's files; the .tmpl ones are text/template sources.
//
//go:embed files
var Files embed.FS
