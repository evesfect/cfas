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
npx --yes @redocly/cli@2.86.0 lint workreg.openapi.yaml unityval.openapi.yaml hub.openapi.yaml
```

In hub-web:

```bash
npm run generate && git diff --exit-code   # src/api.gen.ts matches contracts/hub.openapi.yaml
npm run lint
npm test
npm run build                              # also type-checks
```

After changing a contract, run `go generate ./...` in the modules that use it (and `npm run generate` in hub-web for the hub contract) and commit the regenerated code.

## Running workreg

```bash
cd workreg
go build -o workreg.exe ./cmd/workreg
./workreg.exe serve --repo <game repository>
```

The game repository must contain `orchestration.yaml` (PLAN.md §3.6). The database goes to `%LOCALAPPDATA%\unity-orchestration\workreg.db` unless `--data` names another folder; the service listens on `127.0.0.1:7410` unless `--addr` says otherwise.

Every other command is a client of that service, for example:

```bash
./workreg.exe --as claude:1 claim --issue 12 --systems ui
./workreg.exe list --active
./workreg.exe --help
```

The participant comes from `--as` or `ORCH_ID`, and the service address from `--url` or `WORKREG_URL`.

## Running the hub

```bash
cd hub
go build -o hub.exe ./cmd/hub
./hub.exe serve --repo <game repo> --owner human:<name>
```

It listens on `127.0.0.1:7400` (`--addr`) and follows workreg at `http://127.0.0.1:7410` (`--workreg`) and unityval at `http://127.0.0.1:7420` (`--unityval`). A service that is not running shows as unreachable until it starts.

The Work tab's actions go to workreg as the owner, so they need the owner set.

The Issues page and the Status sync need the game repository's `origin` remote on GitHub, a token (`gh auth login`, then `gh auth refresh -s project`; or `GH_TOKEN`), and the Project's URL set on the Settings page. The Project needs a Status field with the options in PLAN.md §7.

Sessions run in the game repository given by `--repo`. Agent sessions run `claude`, or `codex --sandbox danger-full-access`, found on `PATH`. A shell session runs as the owner, which `--owner` sets and the Settings page changes. The hub keeps `hub.db` in `--data`, by default `%LOCALAPPDATA%\unity-orchestration` on Windows and `$XDG_DATA_HOME/unity-orchestration` (or `~/.local/share/unity-orchestration`) elsewhere. Sessions end when the hub stops; on its next start, the ones that were still running show as crashed.

The web client, in another terminal:

```bash
cd hub-web
npm run dev
```

Open the address it prints. The dev server forwards `/health`, `/issues`, `/sessions`, `/shells`, `/settings`, `/workreg` and `/ws` to the hub at `127.0.0.1:7400`.
