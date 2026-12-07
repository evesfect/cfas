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

Run `cfas` in a terminal to start the services if needed and open the monitor. `cfas up` starts only the services; `cfas tui` opens only the monitor. Click a view or cycle with Tab. Press `/` to open the filterable command picker and `?` for help. On Timeline, ↑/↓ changes the time window and ←/→ inspects spans. The monitor keeps the terminal's background. Use `cfas tui --view timeline` or pass a saved view's name to open it directly. `q`, `/quit`, and Ctrl+C close only the monitor; use `cfas down` to stop the services.

Use `/layout` to create, rename, and order views and panels. Enter saves the layout to `monitor-layout.json` in your CFAS data folder; Esc discards the draft. Overview and Timeline are the defaults. Use `/settings` to edit the project's `cfas.yaml`. Priority, approval, and testing mode use the running services and take effect immediately; other settings take effect after restart. Choosing a custom rule file copies its text into `cfas.yaml`, so the rule does not depend on the selected file remaining on disk. Stop the project's services before changing its Project ID. Changing that ID points CFAS to a different data folder; it does not migrate existing data.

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

It reads the `validator` section of `cfas.yaml`, which must set every value (PLAN.md §3.5) except `budget.maxFailedRoundsPerTask` (3 when absent, as in a `cfas.yaml` from an earlier `cfas init`) and `notifyCommand`. With `engine: unity` it drives the Unity Editor open on `validator.unity.projectPath` through the `unity` CLI, which must be on PATH, with the Editor's Pipeline package installed; `--engine fake` uses a simulator instead. `priority` is the priority on first start; after that the one last set with `cfas priority` is kept. The database and turn evidence go to `%LOCALAPPDATA%\cfas\<project>\` unless `--data` names another folder; it listens on `127.0.0.1:7420` unless `--addr` says otherwise, and finds workreg at `WORKREG_URL` (default `http://127.0.0.1:7410`).

Every other command is a client of that service:

```bash
./validator.exe ready T1 [--setup AgentScripts/12/Setup.cs:Setup.Run] [--reason "why it passes now"] [--no-turn "why no Editor turn"]
./validator.exe done T1 --passed --report "what was tested" [--skip-approval "why no review"]
./validator.exe result T1
./validator.exe status
./validator.exe --as human:<you> priority user|agents
./validator.exe --as human:<you> round show|run|abort [--now]
./validator.exe --as human:<you> turn end ["reason"]
```

The participant comes from `--as`, `CFAS_ID`, `--session` or the agent session, as for workreg; the service address from `--url` or `VALIDATOR_URL`. validator's tests build workreg from `../workreg` and run it, so they need the whole repository; so do the `cfas` tests, which build and run both services.

Failed compiles, setup scripts and turns count against a task, including turns you end with `cfas turn end`; aborts and emergency stops do not. After `budget.maxFailedRoundsPerTask` of them, `ready` needs `--reason`. At twice that, and after each further failure, validator blocks the task with a question for you. To grant one attempt for that failure, answer the budget question with the exact lowercase token `retry` in the agent's session or run `cfas answer <task> retry`. If several tasks are blocked in the same session, name the task explicitly. Workreg consumes the grant when the task enters `awaiting-test`. Another answer unblocks the task and a subsequent `ready` asks for a fresh grant. The failure count stays cumulative.

Before every compile validator checks the Editor; while it is unreachable, shows a dialog or has Auto Refresh on, the round waits, raises one attention event per problem, and checks again every 30 seconds. After fixing it, `cfas round run` checks again at once. While preflight waits, a member can withdraw. Withdrawal cancels the queued run, so a round that required an explicit run needs a fresh request after the barrier is met again.

Set `notifyCommand` in the `workreg` and `validator` sections of `cfas.yaml` to hear about attention events (an approval, a question, a waiting round, an Editor problem, a stale claim) while the monitor is closed. Each service runs its command once per new attention event with the event as JSON on stdin, through `cmd /S /C` on Windows and `sh -c` elsewhere, quotes as written; events from before a restart are skipped, and failures are logged. The service bounds its wait for the shell to about one minute. Descendant processes may outlive that shell or a service restart. Notification commands that launch children own their lifecycle.

## Engine controls and task decisions

Run these as yourself in any terminal. They act as `--as <id>`, else `CFAS_ID`, else `human:<owner>` from `cfas.yaml`; agents are refused.

| Command | Does |
|---|---|
| `cfas priority user` | No round takes the Editor until you run it: a round whose barrier is met waits in `waiting-run` and shows up in Needs You. Switching mid-round lets the current operation or turn reach its safe boundary, then stops the round; members without a turn stay `awaiting-test`. |
| `cfas priority agents` | Rounds start `noticeSeconds` after their barrier is met (the default). |
| `cfas round run` | Runs the round whose barrier is met now: starts a waiting round, or skips the notice. For a round waiting on the Editor, checks it again at once. |
| `cfas round abort` | Aborts a round that has not started compiling at once; otherwise it stops at the next safe boundary (after the current operation or turn, before the next one). Unfinished members stay `awaiting-test`, and the next round waits for `cfas round run`, whatever the priority. |
| `cfas round abort --now` | Emergency stop: ends the current turn at once (its agent loses the Editor, and its task goes back to `awaiting-test` with no result and no failure), cleans up the Editor and releases the lock. A compile or setup script already running in the Editor is never interrupted: the lock is kept until it finishes, and its result is dropped. If an operation times out or validator restarts, the lock stays held until the Editor confirms it is safe. An unknown state raises attention and `cfas round run` retries the safety check. The next round waits for `cfas round run`, whatever the priority. |
| `cfas turn end [<reason>]` | Ends the current turn; its task fails with your reason in `validator result`. |
| `cfas review <agent\|task>` | The task's commit message, turn report and the diff of exactly the files approval commits. |
| `cfas approve <agent\|task>...` | Commits each task awaiting approval. |
| `cfas reject <agent\|task> <feedback>` | Sends a task awaiting approval back to its agent with your feedback. |
| `cfas answer <agent\|task> <answer>` | Answers a blocked task's question; its agent continues. |

An agent, by display name or ID, stands for its one task in the state the command needs. In the monitor, `/` lists the same engine controls: `/priority` (switches to the other priority), `/run`, `/abort`, `/stop` (the emergency stop) and `/endturn`; the result shows in the bottom bar until the next key. The monitor uses `CFAS_ID` when set and the configured owner in a human terminal without an explicit ID. Agent sessions and agent shell IDs have a read-only monitor.

## Onboarding a game repository

```bash
cd <repository>
cfas init
```

Init creates `cfas.yaml` only if absent, installs the skills and hooks, and reports missing tools, Unity Pipeline package status, and Auto Refresh when the configured Editor answers. The checks are advisory: init does not install Unity dependencies or change Editor preferences.

1. In Claude Code run `/cfas-setup`, or in Codex run `$cfas-setup`. The agent prepares `cfas.yaml` for the repository layout, including `workreg.systems`, and checks the Unity prerequisites. Auto Refresh is a machine-wide Unity preference; the agent asks before changing it. With Auto Refresh off, press Ctrl+R (Assets > Refresh) after pulls, checkouts, or reverts before saving or entering Play Mode so Unity doesn't overwrite the on-disk changes with stale state.
2. Review and trust the hooks yourself in your agent client (in Codex, use `/hooks`). The Claude Code hooks run the CFAS executable directly from PATH, without Git Bash or PowerShell as a hook dependency (verified with Claude Code 2.1.337 on Windows). The Unity CLI and Codex wake-up may require running outside the Codex sandbox.
3. Run `cfas up`, then explicitly invoke `/cfas` in Claude Code or `$cfas` in Codex to join. Sessions that don't join use the ordinary repository workflow. A hook can stop joined work when a service is down, but cannot enforce anything if the client doesn't run it or the executable is missing. Don't mix uncoordinated edits or Editor use into an active CFAS checkout.

Rerun init to migrate an older checkout: it refreshes CFAS's hooks and skills, removes its marked root instructions, and preserves `cfas.yaml`. Run `cfas init --remove-legacy-denies` only if all matching Claude deny rules came from CFAS; otherwise remove only CFAS's rules. Locally ignored copies of `CLAUDE.md` need the migration in each checkout that has one.
