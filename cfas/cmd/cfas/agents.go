package main

import (
	"fmt"
	"strings"

	"github.com/evesfect/cfas/cfas/internal/agentview"
	"github.com/evesfect/cfas/cfas/internal/workreg"
)

func (c cli) agents(args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(c.stderr, "usage: cfas agents")
		return 1
	}
	participants, err := c.client.ListParticipantsWithResponse(c.ctx)
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	if participants.JSON200 == nil {
		return c.failed(participants.StatusCode(), participants.Body)
	}
	active := true
	tasks, err := c.client.ListTasksWithResponse(c.ctx, &workreg.ListTasksParams{Active: &active})
	if err != nil {
		fmt.Fprintln(c.stderr, err)
		return 1
	}
	if tasks.JSON200 == nil {
		return c.failed(tasks.StatusCode(), tasks.Body)
	}
	anyAgent := false
	for _, p := range *participants.JSON200 {
		switch p.Kind {
		case workreg.Claude, workreg.Codex, workreg.Agent:
		default:
			continue
		}
		anyAgent = true
		fmt.Fprintln(c.stdout, agentview.Status(p, *tasks.JSON200))
		for _, t := range agentview.ActiveTasks(p, *tasks.JSON200) {
			var scope []string
			seen := map[string]bool{}
			for _, e := range t.Scope {
				label := or(deref(e.System), e.Glob)
				if !seen[label] {
					scope = append(scope, label)
					seen[label] = true
				}
			}
			fmt.Fprintf(c.stdout, "  %s · %s", t.Id, agentview.TaskLabel(t.Issue, t.Title))
			if len(scope) > 0 {
				fmt.Fprintf(c.stdout, " · %s", strings.Join(scope, ", "))
			}
			fmt.Fprintln(c.stdout)
		}
	}
	if !anyAgent {
		fmt.Fprintln(c.stdout, "No agents registered.")
	}
	return 0
}
