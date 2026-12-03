# Development

## Requirements

- Go 1.27 or newer (`go version`)
- git on `PATH` (the tests create real temporary repositories)
- GNU Make (`make --version`)
- Node.js 26 with `npm` (hub-web, and linting the contracts)
- GitHub CLI `gh`, signed in, to run the hub with GitHub (not needed for the tests)

Before the first test run, install the hub-web packages:

```bash
cd hub-web
npm ci
```

## Tests

From the repository root:

```bash
make test
```

It runs the tests of every Go module (each folder with a `go.mod`), then the hub-web tests with Vitest. Go tests run with [gotestsum](https://github.com/gotestyourself/gotestsum), which prints each test's `PASS` or `FAIL` as it finishes, a failing test's output, and a `DONE` summary per module. It exits non-zero when a test fails or a package does not build. The first run downloads gotestsum and builds the test binaries, which can take a minute.

To run one module's tests with Go directly:

```bash
cd workreg
go test ./...
```

## Checks CI runs

In each Go module:

```bash
go generate ./... && git diff --exit-code   # generated API code matches contracts/
gofmt -l .                                  # prints nothing when formatting is right
go vet ./...
```

For the contracts:

```bash
cd contracts
npx --yes @redocly/cli@2.86.0 lint workreg.openapi.yaml validator.openapi.yaml hub.openapi.yaml
```

In hub-web:

```bash
npm run generate && git diff --exit-code   # src/api.gen.ts matches contracts/hub.openapi.yaml
npm run lint
npm test
npm run build                              # also type-checks
```

After changing a contract, run `go generate ./...` in the modules that use it (and `npm run generate` in hub-web for the hub contract) and commit the regenerated code.

## Running everything

From the repository root:

```bash
make build
cd <game repository>
<path to this repository>/bin/cfas.exe up
```

`make build` builds hub-web into `hub/internal/web/dist`, which the hub embeds, then every command into `bin/`. `cfas up` finds the game repository as the nearest folder, from the current one upwards, that holds `cfas.yaml` (`--repo <folder>` searches from another folder). It starts a supervisor in the background, which runs `workreg`, `validator` and `hub` from the folder `cfas.exe` is in, and returns once they answer. A service missing from that folder is reported in `cfas.log` and not started. Closing the terminal stops nothing; `cfas down` stops everything. The supervisor restarts a service that exits, after 1 s, doubling up to 30 s. On Windows the services are in a job object that ends them when the supervisor ends, even if it crashes. Each service writes its output to `%LOCALAPPDATA%\cfas\<project>\logs\<service>.log`, and the supervisor to `cfas.log` there. The hub serves hub-web at `http://127.0.0.1:7400`. `cfas status` shows the game repository CFAS runs for and which services accept connections. The supervisor listens on `127.0.0.1:7401`; only one CFAS runs per machine.

An agent takes part once it runs `cfas register` in its own session (it prints `claude:<n>` or `codex:<n>`); a shell takes part after `eval "$(./bin/cfas.exe register --shell)"`, which exports `CFAS_ID`. `cfas whoami` prints the caller's ID and `cfas unregister` ends the binding. Humans need no registration.

## Running workreg

```bash
cd workreg
go build -o workreg.exe ./cmd/workreg
./workreg.exe serve --repo <game repository>
```

The game repository must contain `cfas.yaml` (PLAN.md §3.6). The database goes to `%LOCALAPPDATA%\cfas\<project>\workreg.db`, `<project>` being `project` in `cfas.yaml`, unless `--data` names another folder; the service listens on `127.0.0.1:7410` unless `--addr` says otherwise.

Every other command is a client of that service, for example:

```bash
./workreg.exe --as claude:1 claim --issue 12 --systems ui
./workreg.exe list --active
./workreg.exe --help
```

The participant comes from `--as`, `CFAS_ID`, `--session <kind>/<id>`, or the Claude Code or Codex session the command runs in (`CLAUDE_CODE_SESSION_ID`, `CODEX_THREAD_ID`), which must be registered. The service address comes from `--url` or `WORKREG_URL`.

## Running the hub

```bash
cd hub
go build -o hub.exe ./cmd/hub
./hub.exe serve --repo <game repo> --owner human:<name>
```

It listens on `127.0.0.1:7400` (`--addr`) and follows workreg at `http://127.0.0.1:7410` (`--workreg`) and validator at `http://127.0.0.1:7420` (`--validator`). A service that is not running shows as unreachable until it starts.

The Work page's actions go to workreg as the owner, so they need the owner set: `--owner` sets it, and the Settings page changes it.

The Issues page and the GitHub sync need the game repository's `origin` remote on GitHub and a token (`gh auth login`, then `gh auth refresh -s project`; or `GH_TOKEN`). GitHub Projects are added, and their columns mapped, from the Issues page's Project menu.

The hub keeps `hub.db` in `--data`, by default the project's folder: `%LOCALAPPDATA%\cfas\<project>` on Windows and `$XDG_DATA_HOME/cfas/<project>` (or `~/.local/share/cfas/<project>`) elsewhere, `<project>` being `project` in the game repository's `cfas.yaml`.

The hub serves the hub-web build it was built with at `/`; built without one, it shows a page saying so. For development with live reload, run the web client in another terminal:

```bash
cd hub-web
npm run dev
```

Open the address it prints. The dev server forwards `/github`, `/health`, `/issues`, `/settings`, `/workreg` and `/ws` to the hub at `127.0.0.1:7400`.
