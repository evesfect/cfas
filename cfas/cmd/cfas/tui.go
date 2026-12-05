package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"slices"

	"github.com/evesfect/cfas/cfas/internal/monitor"
)

func tui(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, workregURL, validatorURL string) int {
	flags := flag.NewFlagSet("tui", flag.ContinueOnError)
	flags.SetOutput(stderr)
	view := flags.String("view", "overview", "open overview, timeline, agents, round, attention, holds, audit, events or help")
	noColor := flags.Bool("no-color", false, "do not use terminal colors")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 1
	}
	if flags.NArg() != 0 || !slices.Contains([]string{"overview", "timeline", "agents", "round", "attention", "holds", "audit", "events", "help"}, *view) {
		fmt.Fprintln(stderr, "usage: cfas tui [--view <view>] [--no-color]")
		return 1
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	updates, err := monitor.Watch(ctx, workregURL, validatorURL, "")
	if err == nil {
		err = monitor.Run(ctx, stdin, stdout, *view, *noColor, updates)
	}
	if err != nil && ctx.Err() == nil {
		fmt.Fprintln(stderr, "cfas tui:", err)
		return 1
	}
	return 0
}
