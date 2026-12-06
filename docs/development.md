# Development

## Requirements

- Go 1.27 or newer (`go version`)
- git on `PATH` (the tests create real temporary repositories)
- GNU Make (`make --version`)
- Node.js 26 with `npx` (linting the contracts)

## Tests

From the repository root:

```bash
make test
```

It runs the tests of every Go module (each folder with a `go.mod`). Go tests run with [gotestsum](https://github.com/gotestyourself/gotestsum), which prints each test's `PASS` or `FAIL` as it finishes, a failing test's output, and a `DONE` summary per module. It exits non-zero when a test fails or a package does not build. The first run downloads gotestsum and builds the test binaries, which can take a minute.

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
npx --yes @redocly/cli@2.86.0 lint workreg.openapi.yaml validator.openapi.yaml
```

After changing a contract, run `go generate ./...` in the modules that use it and commit the regenerated code.

## Preparing a release

From the CFAS checkout you want to release, run `python scripts/prepare-release.py dist/vX.Y.Z` (Python 3.12+ and Go 1.27+). Use a new output directory. The script cross-builds Windows and Linux x64 bundles, each with `cfas`, `workreg`, and `validator` together, and writes `SHA256SUMS`, `install.ps1`, and `install.sh`. Upload all five files to the same GitHub release. The script does not tag or publish anything.

Once the release is published, users can install without Go or Make. These commands run the hosted installer; only run them if you trust the source. Stop a running CFAS with `cfas down` before updating.

- Windows (from PowerShell): `irm https://github.com/evesfect/cfas/releases/latest/download/install.ps1 | iex`. Installs to `%LOCALAPPDATA%\CFAS\bin` and adds it to user PATH. Open a new terminal to use CFAS.
- Linux: `curl -fsSL https://github.com/evesfect/cfas/releases/latest/download/install.sh | sh`. Installs to `~/.local/bin`; add it to PATH if it isn't already there.

The installers use the latest published release by default and verify its archive against `SHA256SUMS` before extracting it. Set `CFAS_RELEASE_URL` to a specific release's download directory to pin the version. Unity and its CLI are separate prerequisites for running against a real Editor.

Run `python scripts/test_release.py` to check both bundles and smoke-test the installer for the host OS against a local HTTP server.

## Running everything

From the repository root:

```bash
make build
cd <game repository>
<path to this repository>/bin/cfas.exe up
```

`make build` builds every command into `bin/`. `cfas up` finds the game repository as the nearest folder, from the current one upwards, that holds `cfas.yaml` (`--repo <folder>` searches from another folder). It starts a supervisor in the background, which runs `workreg` and `validator` from the folder `cfas.exe` is in, and returns once they answer. A service missing from that folder is reported in `cfas.log` and not started. Closing the terminal stops nothing; `cfas down` stops everything. The supervisor restarts a service that exits, after 1 s, doubling up to 30 s. On Windows the services are in a job object that ends them when the supervisor ends, even if it crashes. Each service writes its output to `%LOCALAPPDATA%\cfas\<project>\logs\<service>.log`, and the supervisor to `cfas.log` there. `cfas status` shows the game repository CFAS runs for and which services accept connections. The supervisor listens on `127.0.0.1:7401`; only one CFAS runs per machine.

An agent takes part once it runs `cfas register` in its own session (it prints `claude:<n>` or `codex:<n>`); a shell takes part after `eval "$(./bin/cfas.exe register --shell)"`, which exports `CFAS_ID`. `cfas whoami` prints the caller's ID and `cfas unregister` ends the binding. Humans need no registration.

`cfas restart` stops and starts the running project's services, even when called from another directory. If CFAS is stopped, it starts the nearest game repository (or the one specified with `--repo <folder>`). An explicit `--repo` will not stop a different running project. The command does not rebuild binaries.

Use `cfas register -n <name>` to set an agent's display name, and `cfas agents` to see agents, activity, and tasks without opening the monitor. Rerun `cfas init` on an existing game repository to install the activity hooks and review the updated hooks in Codex with `/hooks`.

Run `cfas` in a terminal to start the services if needed and open the monitor. `cfas up` starts only the services; `cfas tui` opens only the monitor. Click Overview or Timeline, or cycle them with Tab. Click `/ commands` or press `/` to open the command picker. On Timeline, ↑/↓ changes the time window and ←/→ inspects spans. The monitor keeps the terminal's background; use `cfas tui --no-color` to also disable text colors or `cfas tui --view timeline` to open directly to Timeline. `/quit` and Ctrl+C close only the monitor; use `cfas down` to stop the services.

## Running workreg

```bash
cd workreg
go build -o workreg.exe ./cmd/workreg
./workreg.exe serve --repo <game repository>
```

The game repository must contain `cfas.yaml` (PLAN.md §3.5). The database goes to `%LOCALAPPDATA%\cfas\<project>\workreg.db`, `<project>` being `project` in `cfas.yaml`, unless `--data` names another folder; the service listens on `127.0.0.1:7410` unless `--addr` says otherwise.

Every other command is a client of that service, for example:

```bash
./workreg.exe --as claude:1 claim --issue 12 --systems ui
./workreg.exe list --active
./workreg.exe --help
```

The participant comes from `--as`, `CFAS_ID`, `--session <kind>/<id>`, or the Claude Code or Codex session the command runs in (`CLAUDE_CODE_SESSION_ID`, `CODEX_THREAD_ID`), which must be registered. The service address comes from `--url` or `WORKREG_URL`.

## Running validator

```bash
cd validator
go build -o validator.exe ./cmd/validator
./validator.exe serve --repo <game repository>
```

It reads the `validator` section of `cfas.yaml`, which must set every value (PLAN.md §3.5). With `engine: unity` it drives the Unity Editor open on `validator.unity.projectPath` through the `unity` CLI, which must be on PATH, with the Editor's Pipeline package installed; `--engine fake` uses a simulator instead. Only `agents` priority is built so far; with `priority: user` it refuses to start. The database and turn evidence go to `%LOCALAPPDATA%\cfas\<project>\` unless `--data` names another folder; it listens on `127.0.0.1:7420` unless `--addr` says otherwise, and finds workreg at `WORKREG_URL` (default `http://127.0.0.1:7410`).

Every other command is a client of that service:

```bash
./validator.exe ready T1 [--setup AgentScripts/12/Setup.cs:Setup.Run]
./validator.exe done T1 --passed --report "what was tested"
./validator.exe result T1
./validator.exe status
```

The participant comes from `--as`, `CFAS_ID`, `--session` or the agent session, as for workreg; the service address from `--url` or `VALIDATOR_URL`. validator's tests build workreg from `../workreg` and run it, so they need the whole repository.

## Onboarding a game repository

```bash
cd <repository>
cfas init
```

This writes `cfas.yaml` only if absent. Fill in `workreg.systems` for the repository. Init also installs the manual CFAS skill, approval commands, and hooks. Rerun init to migrate an older checkout: it removes CFAS's marked root instructions, refreshes the hooks and skills, and preserves `cfas.yaml`. Review matching legacy Claude deny rules in `.claude/settings.json`. Run `cfas init --remove-legacy-denies` only if all matching rules came from CFAS; otherwise remove just the CFAS rules by hand. Locally ignored copies of `CLAUDE.md` need the migration in each checkout that has one.

To participate, put `cfas`, `workreg`, and `validator` on PATH, start the services, and trust the CFAS hooks in your agent client. The Claude Code hooks use Bash (Git Bash on Windows). In Codex, use `/hooks` to review and trust them; the Unity CLI and Codex wake-up may require running outside its sandbox. Explicitly invoke `/cfas` in Claude Code or `$cfas` in Codex to register that session. Sessions that don't join use the ordinary repository workflow, even without CFAS installed. An installed hook can stop joined work when a service is down, but cannot enforce anything when the client doesn't run the hook or the executable is missing. Don't mix uncoordinated edits or Editor use into an active CFAS checkout.
