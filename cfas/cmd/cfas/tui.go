package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"

	"slices"
	"strings"

	"github.com/evesfect/cfas/cfas/internal/monitor"
	"github.com/evesfect/cfas/cfas/internal/validator"
	"github.com/evesfect/cfas/cfas/internal/workreg"
)

func tui(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, workregURL, validatorURL string, getenv func(string) string) int {
	flags := flag.NewFlagSet("tui", flag.ContinueOnError)
	flags.SetOutput(stderr)
	view := flags.String("view", "overview", "open overview, timeline, agents, round, attention, holds, audit, events or help")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 1
	}
	if flags.NArg() != 0 || !slices.Contains([]string{"overview", "timeline", "agents", "round", "attention", "holds", "audit", "events", "help"}, *view) {
		fmt.Fprintln(stderr, "usage: cfas tui [--view <view>]")
		return 1
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	v, err := validator.NewClientWithResponses(validatorURL)
	if err != nil {
		fmt.Fprintln(stderr, "cfas tui:", err)
		return 1
	}
	w, err := workreg.NewClientWithResponses(workregURL)
	if err != nil {
		fmt.Fprintln(stderr, "cfas tui:", err)
		return 1
	}
	c := cli{ctx: ctx, client: w, validator: v, getenv: getenv}
	control := c.monitorControl()
	updates, err := monitor.Watch(ctx, workregURL, validatorURL, "")
	if err == nil {
		err = monitor.Run(ctx, stdin, stdout, *view, updates, control)
	}
	if err != nil && ctx.Err() == nil {
		fmt.Fprintln(stderr, "cfas tui:", err)
		return 1
	}
	return 0
}

func (c cli) monitorControl() monitor.Control {
	if _, session := c.session(); session != "" {
		return nil
	}
	if id := c.getenv("CFAS_ID"); id != "" && !strings.HasPrefix(id, "human:") {
		return nil
	}
	return func(action string) (string, error) {
		caller, err := c.user("")
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(action, "approval-") || strings.HasPrefix(action, "testing-") {
			return modeControl(c.ctx, c.client, c.validator, caller, action)
		}
		return engineControl(c.ctx, c.validator, caller, action, "ended from the monitor")
	}
}
