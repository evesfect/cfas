# Development

## Requirements

- Go 1.27 or newer (`go version`)
- git on `PATH` (the tests create real temporary repositories)
- GNU Make (`make --version`)
- Node.js with `npx`, only for linting the contracts

## Tests

From the repository root:

```bash
make test
```

It runs the tests of every Go module (each folder with a `go.mod`) with [gotestsum](https://github.com/gotestyourself/gotestsum), which prints each test's `PASS` or `FAIL` as it finishes, a failing test's output, and a `DONE` summary per module. It exits non-zero when a test fails or a package does not build. The first run downloads gotestsum and builds the test binaries, which can take a minute.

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
npx --yes @redocly/cli@2.86.0 lint workreg.openapi.yaml unityval.openapi.yaml
```

After changing a contract, run `go generate ./...` in the modules that use it and commit the regenerated code.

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
