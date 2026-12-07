package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"

	"strings"

	"github.com/evesfect/cfas/cfas/internal/monitor"
	"github.com/evesfect/cfas/cfas/internal/validator"
	"github.com/evesfect/cfas/cfas/internal/workreg"
)

func tui(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, workregURL, validatorURL string, getenv func(string) string) int {
	flags := flag.NewFlagSet("tui", flag.ContinueOnError)
	flags.SetOutput(stderr)
	view := flags.String("view", "", "open a saved view or a monitor panel")
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		return 0
	} else if err != nil {
		return 1
	}
	if flags.NArg() != 0 {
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
	repo, _ := findRepo(".")
	supervised, active := running(ctx)
	if active == nil {
		repo = supervised.Repo
	}
	options := monitor.Options{Repo: repo, LayoutPath: filepath.Join(dataDir(getenv), "monitor-layout.json")}
	if repo != "" {
		path := filepath.Join(repo, "cfas.yaml")
		options.ReadSettings = func() (map[string]string, error) { return monitor.LoadSettings(path) }
		if control != nil {
			options.WriteSetting = func(id, value string) error {
				if _, err := c.user(""); err != nil {
					return err
				}
				if id == "project" {
					if st, err := running(ctx); err == nil && sameDir(st.Repo, repo) {
						return errors.New("stop this project's CFAS services before changing the Project ID")
					}
				}
				return monitor.SaveSetting(path, id, value)
			}
		}
	}
	updates, err := monitor.Watch(ctx, workregURL, validatorURL, "")
	if err == nil {
		err = monitor.Run(ctx, stdin, stdout, *view, updates, control, options)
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
