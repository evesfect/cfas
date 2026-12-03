// Command hub is the hub server: it follows the services' event streams, keeps
// the game repository's GitHub Project Status in step with workreg, and serves
// the hub API (contracts/hub.openapi.yaml) that hub clients present.
//
// Usage: hub serve --repo <game repository> [--owner human:<name>] [--data folder]
// [--addr host:port] [--workreg url] [--validator url]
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
	"regexp"

	"github.com/evesfect/cfas/hub/internal/api"
	"github.com/evesfect/cfas/hub/internal/github"
	"github.com/evesfect/cfas/hub/internal/server"
	"github.com/evesfect/cfas/hub/internal/store"
	"go.yaml.in/yaml/v3"
)

const usage = "usage: hub serve --repo <game repository> [--owner human:<name>] [--data folder] [--addr host:port] [--workreg url] [--validator url]"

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
	validator := fs.String("validator", "http://127.0.0.1:7420", "validator service address")
	repo := fs.String("repo", "", "the game repository, whose origin is the GitHub repository")
	owner := fs.String("owner", "", "set the owner's human:<name> participant ID")
	data := fs.String("data", "", "folder for hub.db (default: the project's data folder)")
	if fs.Parse(args[1:]) != nil {
		return 1
	}
	if *repo == "" {
		fmt.Fprintln(stderr, usage)
		return 1
	}
	if *data == "" {
		name, err := project(*repo)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		*data = filepath.Join(dataDir(), name)
	}
	st, err := store.Open(filepath.Join(*data, "hub.db"))
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer st.Close()
	if *owner != "" {
		if _, err := st.UpdateSettings(context.Background(), api.SettingsUpdate{Owner: owner}); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
	}
	log := slog.New(slog.NewTextHandler(stderr, nil))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	hub := server.New([]server.Service{{Name: api.Workreg, URL: *workreg}, {Name: api.Validator, URL: *validator}}, server.Options{
		Store:  st,
		Repo:   *repo,
		GitHub: &github.Config{},
	})
	go hub.Run(ctx)
	// Request contexts derive from ctx, so open client connections end on interrupt.
	srv := &http.Server{Addr: *addr, Handler: hub.Handler(), BaseContext: func(net.Listener) context.Context { return ctx }}
	go func() {
		<-ctx.Done()
		srv.Shutdown(context.Background())
	}()
	log.Info("hub serving", "addr", *addr, "repo", *repo, "data", *data, "workreg", *workreg, "validator", *validator)
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(stderr, err)
		return 1
	}
	return 0
}

// project reads the project name from the game repository's cfas.yaml.
func project(repo string) (string, error) {
	data, err := os.ReadFile(filepath.Join(repo, "cfas.yaml"))
	if err != nil {
		return "", err
	}
	var c struct{ Project string }
	if err := yaml.Unmarshal(data, &c); err != nil {
		return "", fmt.Errorf("cfas.yaml: %w", err)
	}
	if !projectName.MatchString(c.Project) {
		return "", fmt.Errorf("cfas.yaml: project %q must be letters, digits, '.', '_' or '-', not starting with '.'", c.Project)
	}
	return c.Project, nil
}

// projectName is the form of a project name, which names the services' data folder.
var projectName = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9._-]*$`)

// dataDir is the per-user application data folder; each project's databases are
// in a folder named after it (PLAN.md §3.6).
func dataDir() string {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		base = os.Getenv("XDG_DATA_HOME")
	}
	if base == "" {
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(base, "cfas")
}
