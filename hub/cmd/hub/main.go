// Command hub is the hub server: it follows the services' event streams, keeps
// the game repository's GitHub Project Status in step with workreg, and serves
// the hub API (contracts/hub.openapi.yaml) that hub clients present.
//
// Usage: hub serve --repo <game repository> [--owner human:<name>] [--data folder]
// [--addr host:port] [--workreg url] [--unityval url]
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"time"

	"github.com/evesfect/unity-orchestration/hub/internal/api"
	"github.com/evesfect/unity-orchestration/hub/internal/github"
	"github.com/evesfect/unity-orchestration/hub/internal/server"
	"github.com/evesfect/unity-orchestration/hub/internal/shells"
	"github.com/evesfect/unity-orchestration/hub/internal/store"
)

const usage = "usage: hub serve --repo <game repository> [--owner human:<name>] [--data folder] [--addr host:port] [--workreg url] [--unityval url]"

func main() { os.Exit(run(os.Args[1:], os.Stderr)) }

func run(args []string, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "serve" {
		fmt.Fprintln(stderr, usage)
		return 1
	}
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(stderr)
	addr := fs.String("addr", "127.0.0.1:7400", "listen address")
	workreg := fs.String("workreg", "http://127.0.0.1:7410", "workreg service address")
	unityval := fs.String("unityval", "http://127.0.0.1:7420", "unityval service address")
	repo := fs.String("repo", "", "the game repository, where sessions start")
	owner := fs.String("owner", "", "set the owner's human:<name> participant ID")
	data := fs.String("data", dataDir(), "folder for hub.db")
	if fs.Parse(args[1:]) != nil {
		return 1
	}
	if *repo == "" {
		fmt.Fprintln(stderr, usage)
		return 1
	}
	st, err := store.Open(filepath.Join(*data, "hub.db"), api.Settings{ScrollbackBytes: 1 << 20, Shell: defaultShell(shells.Detect())})
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	// This hub process starts with no sessions; any recorded as running ended with the previous one.
	if err := st.CrashRunning(context.Background(), time.Now()); err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	if *owner != "" {
		if _, err := st.UpdateSettings(context.Background(), api.SettingsUpdate{Owner: owner}); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	log := slog.New(slog.NewTextHandler(stderr, nil))
	if err := restoreCtrlC(); err != nil {
		log.Warn("could not restore Ctrl+C handling; Ctrl+C may not reach terminals", "err", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	hub := server.New([]server.Service{{Name: api.Workreg, URL: *workreg}, {Name: api.Unityval, URL: *unityval}}, server.Options{
		Store:  st,
		Repo:   *repo,
		Env:    []string{"WORKREG_URL=" + *workreg},
		GitHub: &github.Config{},
	})
	go hub.Run(ctx)
	// Request contexts derive from ctx, so open client connections end on interrupt.
	srv := &http.Server{Addr: *addr, Handler: hub.Handler(), BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() {
		<-ctx.Done()
		srv.Shutdown(context.Background())
	}()
	defer hub.Close()
	log.Info("hub serving", "addr", *addr, "repo", *repo, "data", *data, "workreg", *workreg, "unityval", *unityval)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

// dataDir is the per-user application data folder for the services' databases (PLAN.md §3.6).
func dataDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.Getenv("XDG_DATA_HOME")
	}
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "unity-orchestration")
}

// defaultShell is the shell setting until the owner changes it: the user's login
// shell outside Windows, else the first shell found.
func defaultShell(found []api.ShellCommand) api.Command {
	if sh := os.Getenv("SHELL"); sh != "" && runtime.GOOS != "windows" {
		return api.Command{sh}
	}
	if len(found) > 0 {
		return found[0].Command
	}
	return api.Command{"/bin/sh"}
}
