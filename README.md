<h1 align="center">completely fair agent scheduler</h1>

<p align="center">
  <img width="320" height="384" alt="CFAS illustration" src="https://github.com/user-attachments/assets/6a38fa67-fcee-4b44-bced-7aef03df9357" />
</p>

<p align="center">
  collision-free parallel agent coordination for projects <br /> with a singleton worktree/build/test bottleneck, especially for game engines.
  <br />
  <a href="#install">install</a> · <a href="#quick-start">quick start</a>
</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-666666?labelColor=333333" alt="MIT license" /></a>
  <a href="https://github.com/evesfect/cfas/releases"><img src="https://img.shields.io/badge/release-v0.1.0-666666?labelColor=333333" alt="v0.1.0" /></a>
  <img src="https://img.shields.io/badge/engine-Unity-666666?labelColor=333333&amp;logo=unity" alt="Unity" />
</p>

---

- **<1 compilation per task goal** : batch tests for agents to reduce the total time spent compiling and runtime testing
- **0 extra credit usage** : cfas is deterministic, it does not use any 'coordinator' agent
- **multiple agents working on a single worktree** : asset claims per task to avoid collisions during parallel work
- **user-agent priority modes** : barriers for agents to not interrupt your work, or give them the priority
- **per project, per agent** : cfas is enabled per project, and registration is optional per agent

## install

**Windows x64 (PowerShell)**

```powershell
irm https://github.com/evesfect/cfas/releases/latest/download/install.ps1 | iex
```

Open a new terminal after installation.

**Linux x64**

```bash
curl -fsSL https://github.com/evesfect/cfas/releases/latest/download/install.sh | sh
```

Add `~/.local/bin` to your `PATH` if needed.

## prerequisites

- For Editor validation, open the Unity project with Auto Refresh disabled. CFAS needs the Pipeline package and the `unity` CLI on your `PATH`.
- Trust the CFAS hooks in your agent client before registering. Claude Code hooks require Bash (Git Bash on Windows). (this needs fixing, it shouldnt REQUIRE git bash)

## quick start

1. Run `cfas init` in your Unity project's Git repository.
2. `cfas` starts the TUI and the service detached. Use `cfas down` to stop the service.
3. Use `/cfas` in Claude Code or `$cfas` in Codex to register the active agent session with CFAS.

## docs

- [Configuration, commands, and troubleshooting](docs/development.md)
- [Engine controls and task decisions](docs/development.md#engine-controls-and-task-decisions)

## agent instructions

Read [AGENTS.md](AGENTS.md) before making changes to this repository.

## development

With Go 1.27 or newer, Git, Bash, and GNU Make installed:

```bash
git clone https://github.com/evesfect/cfas.git
cd cfas
make build
make test
```

Binaries are written to `bin/`. See the [development guide](docs/development.md) for CI checks and release packaging.

## license

CFAS is licensed under the [MIT License](LICENSE).
