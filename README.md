<h1 align="center">completely fair agent scheduler</h1>

<p align="center">
  <img width="320" height="384" alt="CFAS illustration" src="https://github.com/user-attachments/assets/6a38fa67-fcee-4b44-bced-7aef03df9357" />
</p>

<p align="center">
  collision-free parallel agent coordination for projects <br/>with a singleton worktree and shared build/test pipeline, especially for game engines
  <br />
  <a href="#install">install</a> · <a href="#quick-start">quick start</a>
</p>

<p align="center">
  <a href="LICENSE"><img src="https://img.shields.io/badge/license-MIT-666666?labelColor=333333" alt="MIT license" /></a>
  <a href="https://github.com/evesfect/cfas/releases"><img src="https://img.shields.io/badge/release-v0.1.0-666666?labelColor=333333" alt="v0.1.0" /></a>
  <img src="https://img.shields.io/badge/-Go-666666?labelColor=333333&logo=go&logoColor=white" alt="Go" />
  <img src="https://img.shields.io/badge/-Unity-666666?labelColor=333333&logo=unity" alt="Unity" />
</p>

<p align="center">
  English · <a href="README.zh-CN.md">简体中文</a>
</p>

<p align="center">
<em>parallel coding, batched compilation, serialized runtime testing</em>
</p>

---
- **<1 compilation per task on average** : batch compilation and runtime tests across agents
- **no additional LLM usage** : deterministic coordination, without a 'coordinator' agent
- **shared worktree** : task-level asset claims to prevent collisions during parallel work
- **user/agent priority modes** : control when agents can interrupt your workflow
- **opt-in coordination** : enabled per project, with optional registration per agent
<br/><br/>
<p align="center">
  <img width="514" height="211" alt="image" src="https://github.com/user-attachments/assets/07f1ca7e-e6aa-4548-8a5e-d53f63196363" />
</p> 

## install

**Windows x64 (PowerShell)**

```powershell
irm https://github.com/evesfect/cfas/releases/latest/download/install.ps1 | iex
```

open a new terminal after installation.

**Linux x64**

```bash
curl -fsSL https://github.com/evesfect/cfas/releases/latest/download/install.sh | sh
```

add `~/.local/bin` to your `PATH` if needed.

## prerequisites

- unity Auto Refresh disabled.
- [unity pipeline package](https://docs.unity.com/en-us/unity-cli/unity-pipeline/unity-pipeline-package) installed.
- [unity CLI](https://docs.unity.com/en-us/unity-cli) available on your PATH.
- CFAS hooks trusted in your agent client.

## quick start

1. run `cfas init` in your project's Git repository.
2. use `/cfas-setup` or `$cfas-setup` (codex) skill with your agent to create a CFAS config for your project.
3. `cfas` starts the TUI and launches the service in the background, use `cfas down` to stop the service.
4. use `/cfas` in Claude Code or `$cfas` in Codex to register the active agent session with CFAS.
5. you can monitor and manage the cfas from the TUI.

## docs

- [Configuration, commands, and troubleshooting](docs/development.md)
- [Engine controls and task decisions](docs/development.md#engine-controls-and-task-decisions)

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
