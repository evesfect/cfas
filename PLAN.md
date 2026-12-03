# CFAS — Completely Fair Agent Scheduler — Implementation Plan

Version 5.0 · 2026-12-03

---

## 0. How to use this document

- This is the single source of truth. Each fact is stated once; other sections refer to it by number (e.g. "see §5.3").
- `AGENTS.md` at the repo root holds the rules every agent working on this repository must follow. It is separate from the game repo's AGENTS.md that agent-kit generates.
- `HUB-UI-PLAN.md` is the source of truth for the hub's user interface: pages, states shown, shortcuts and theme. This plan does not repeat it.
- Coding agents: read §1–§7 before any session, then only your session in §9.
- **Respect the service boundaries in §3.2.** A change that puts one service's responsibility into another is a plan change: update this document first.
- Anything not described here is out of scope (§11).
- Ports, endpoints, file names and command names are defaults. When a session finds that something works differently, it updates the affected sections of this plan in the same session. The plan describes only the current design, with no history or superseded options.
- A session writes a document only when its **Build** line asks for one.

---

## 1. Goal

Several coding agents (Claude Code, Codex CLI) and humans work at the same time in **one project, in one working tree, with one running engine instance, on one PC**. The first engine is Unity: one Unity project and one running Unity Editor. Each agent implements a whole task and then waits **without making model calls**. The changes are compiled together by the engine; each agent then tests its own work there in its turn. A human approves each finished task before it is committed. Humans assign, oversee, approve and analyse all of this from one web app, the hub.

CFAS needs no terminal manager: any agent or shell that runs `cfas register` takes part, wherever it runs. When Herdr runs the agents, the hub also starts, prompts and shows them through it (§6.6).

**Success criteria (measured in S22):**
1. At least 3 agents work at the same time on separate issues, with no file conflicts that need fixing by hand.
2. No model calls happen while a task waits for a turn, an answer or approval.
3. There are fewer than 1 engine compilation per completed task, which shows that batching works.
4. Automation follows the priority setting (§5.4) every time.
5. Every commit follows the commit format (§5.8) and was approved by a human.

---

## 2. Principles

1. **One workspace.** One git working tree, one project, one running engine instance. No worktrees, copies or second Editor instances.
2. **Clear service boundaries.** Each service owns one concern and its own data, and talks to the others only through their public APIs (§3.2).
3. **The hub manages; the services orchestrate.** The hub is where humans assign tasks, watch work, approve and analyse. Coordination mechanics (participants, claims, conflicts, rounds, turns, waiting and waking agents) live entirely in `workreg` and `validator`, and no service calls the hub.
4. **Opt-in participation.** Only agents and shells that ran `cfas register` take part. Every other process is invisible to CFAS: its CLI calls are refused and its hooks do nothing (§3.6).
5. **No required terminal manager.** CFAS works with agents started in any terminal. A runtime adapter (Herdr first, §6.6) adds starting, prompting and showing agents; it never decides anything.
6. **Engines behind one interface.** `validator`'s rounds, barrier and turns are engine-independent; an engine adapter (Unity first, §6.3) does the compiling, setup and cleanup.
7. **Unity access goes through Unity CLI.** The Unity adapter talks to the running Editor only through the official Unity CLI (`unity`) and the project's Unity Pipeline package (`com.unity.pipeline`).
8. **Local execution.** Agents, services and the engine run on the development PC. Remote access only connects to that PC.
9. **Deterministic coordination.** No supervisor LLM, no LLM conflict checks, and no agent polling loops.
10. **Implement fully, then test in your turn.** Agents implement the whole task, declare ready, and drive the engine only during their own turn. They never recompile.
11. **Humans decide.** A task is done and committed only after a human approves it. The human chooses who has priority in the engine (§5.4).
12. **Reuse before building.** Use Unity CLI + Pipeline, the native agent CLIs and their hooks, GitHub Projects, and Herdr when it is installed.
13. **Visible from day one.** Each service is built together with its hub view, so it can be tested and watched in the browser.
14. **Accepted risks.** Ready changes from different tasks can still break the combined compile. Semantic conflicts cannot always be detected, and participants have to cooperate. Unregistered agents are not held back by write-holds.

---

## 3. Architecture

### 3.1 Components

| Component | Kind | Language | One-line concern |
|---|---|---|---|
| `workreg` | Service + CLI, single executable | Go | **Work coordination:** who takes part, who works on what, task state, waiting, approval, commits |
| `validator` | Service + CLI, single executable | Go | **Engine use:** when the one engine compiles, and whose turn it is to use it; engine adapters (Unity, fake) |
| `hub` | Service, single executable | Go | **Management:** task assignment, GitHub, agent activity, dashboards, approvals, engine controls, metrics, remote access; runtime adapters (Herdr) |
| `hub-web` | Web client of the hub, served by the hub | TypeScript (React) | **Presentation only:** shows the hub's state and sends human actions through the hub API |
| `cfas` | CLI, single executable | Go | **Entry point:** `cfas up` launches the three services; `cfas register` lets an agent or shell take part |
| `agent-kit` | Configuration files | Markdown / JSON / scripts | Shared policy, the `cfas` skill, CLAUDE.md / AGENTS.md templates, hooks, permission rules, game repo onboarding |

The three services stay separate processes, so that a hub restart or a validator crash never interrupts an agent's wait or the registry (§3.6), and `cfas up` starts them with one command.

### 3.2 Service boundaries

| | `workreg` | `validator` | `hub` |
|---|---|---|---|
| **Owns** | Participants and their agent-session bindings, tasks, scopes, conflicts, task state, write-holds, questions, commit info, approvals, commits, **waiting for agents** | Priority, engine lock, rounds, turns, compile and setup results, turn reports, evidence | Issue→agent assignment, GitHub sync, UI, observed agent activity, runtime adapters, metrics, remote auth |
| **Depends on** | git, file system | `workreg` API, an engine (Unity CLI) | `workreg` API, `validator` API, GitHub API, a runtime (Herdr), if configured |
| **Called by** | agents, humans, `cfas`, `validator`, `hub` | agents, humans, `hub` | hub clients (`hub-web` now; a native client may follow), agent hooks (activity only) |
| **Knows nothing about** | engines, rounds, turns, GitHub, the hub, runtimes | git, GitHub, the hub, runtimes, commit format | How coordination decisions are made; it only shows state and sends human actions |
| **Never does** | Talk to the engine; decide whether work passes | Write to git; store task state itself; wake agents | Wake agents for coordination; change service state except through the same API calls a human could make with the CLI; store coordination data |

Consequences:
- Every hub action is one call to a public `workreg` or `validator` endpoint, and every such action also exists in the CLI. The hub adds no hidden mechanics. Starting or prompting an agent for an assigned issue (§6.4) is not coordination: it only types the first prompt a human would type.
- `workreg` is general-purpose. Its concepts (participant, task, scope, hold, approval) contain nothing engine-specific.
- `validator` is the only engine-aware service, and only its engine adapters know a specific engine. It uses `workreg` to resolve participants, read members, set holds and move task state.
- Services keep working when the hub is restarted. The hub catches up by replaying event streams.

### 3.3 Repository layout

There is one monorepo, `cfas`, containing separate, independently built and run deliverables. Code is not shared between Go modules. They share only `contracts/`.

```
cfas/
  contracts/          OpenAPI specs + event schemas (the only shared code surface)
  workreg/            Go module → workreg.exe
  validator/          Go module → validator.exe (engine adapters in internal/engine/)
  hub/                Go module → hub.exe (runtime adapters in internal/runtime/; embeds hub-web's build)
  hub-web/            web client of the hub (React)
  cfas/               Go module → cfas.exe (launcher and registration)
  agent-kit/          policy, skills, CLAUDE.md/AGENTS.md templates, hooks, install script
  docs/findings/      verified Unity CLI, agent CLI and Herdr behaviour (reference for §5–§6)
  AGENTS.md           rules for agents working on this repository
  HUB-UI-PLAN.md      the hub's user interface design
  PLAN.md             this document
```

agent-kit's install script writes these files into a game repository (S13):

```
<game>/
  cfas.yaml                    systems map and policies (§3.6)
  CLAUDE.md, AGENTS.md         generated from agent-kit
  .claude/settings.json        Claude Code hooks + permission rules
  .codex/hooks.json            Codex hooks
  .claude/skills/, .agents/skills/   the cfas skill for Claude Code and Codex
  .github/ISSUE_TEMPLATE/task.yml
```

### 3.4 Topology

```
 hub clients: hub-web in a browser (local, or remote via Tailscale); a native client later
        │ hub API: REST + one WebSocket for pushed events (contracts/hub.openapi.yaml)
 ┌──────▼────────────────────────────────┐  socket API   ┌─────────────────────┐
 │ hub :7400  (management)               │──────────────►│ Herdr (optional)     │
 │ runtime adapter, GitHub sync          │──── GitHub    │ panes running agents │
 └──┬──────────────┬─────────────▲───────┘               └─────────────────────┘
    │ REST + SSE   │ REST + SSE  │ activity hooks         (hub → services only; never the reverse)
 ┌──▼───────┐   ┌──▼────────┐    │      engine adapter   ┌──────────────────────────┐
 │ workreg  │◄──┤ validator ├────┼──────────────────────►│ Unity Editor (one)       │
 │ :7410    │   │ :7420     │    │      (Unity CLI)      │  + com.unity.pipeline    │
 └──▲───────┘   └──▲────────┘    │                       └────────────┬─────────────┘
    │ CLI          │ CLI         │                                    │ imports on recompile
 ┌──┴──────────────┴─────────────┴┐                                   │
 │ registered agents + humans     │── edit files ──► shared game working tree (git)
 └────────────────────────────────┘
 cfas up: starts and supervises workreg, validator and hub
```

**Engine access path (Unity):** `validator` runs `unity command <name> --project-path <game> --format json`, which reaches the Pipeline Editor server (ports 7800–7849). Only `validator` drives the engine, except an agent during its own turn (§5.6).

### 3.5 Data ownership

Each fact has exactly one owner (see §3.2). Everyone else reads it through the owner's API or events.

| Data | Owner |
|---|---|
| Issues, backlog, priorities, Project fields, discussion | GitHub |
| Participants, agent-session bindings, tasks, scopes, task state, commit info, approvals, questions, write-holds, history | `workreg` |
| Priority, engine lock, rounds, turns, compile and setup results, turn reports, evidence files | `validator` |
| Issue→agent assignments, added GitHub Projects and their column mappings, GitHub sync position, settings (owner, runtime), observed agent activity, metric rollups | `hub` |
| Panes, layout, agent screen state | Herdr, when used |
| Systems map, budgets, round and turn policy, commit types, engine choice | `cfas.yaml` in the game repo |
| Code and assets | git working tree |

### 3.6 Shared conventions

- **Network:** every service binds to `127.0.0.1`. Ports are hub 7400, workreg 7410 and validator 7420, which avoids Pipeline's 7800–7949.
- **REST:** JSON. Errors use the form `{"error":{"code":"...","message":"..."}}`.
- **Events:** each service exposes `GET /events?since=<seq>` as Server-Sent Events, with the envelope `{seq, ts, type, project, task?, data}`. `seq` is persisted, so consumers resume after a restart without losing events.
- **Human-attention events** (e.g. a round is waiting for "Run now", a question was asked, a task is awaiting approval) are marked `attention: true`. The hub shows them. A service can also run an optional `notifyCommand` from `cfas.yaml` for them, for example to show a desktop notification.
- **CLI:** every command supports `--json` (compact, single line). Exit codes are `0` ok, `1` error and `2` conflict/denied/held. The CLI is a thin REST client, and `serve` runs the service. The CLI finds its service with `--url` or the env `WORKREG_URL` / `VALIDATOR_URL`, defaulting to the local port.
- **Identity and registration:**
  - Participant IDs are `human:<name>`, `claude:<n>`, `codex:<n>`; `n` is allocated by `workreg` and never reused. Services call other services as `service:<name>`.
  - **Agents:** `cfas register`, run by the agent itself (the `cfas` skill tells it to), binds the agent's own session ID to a participant in `workreg` and prints the participant ID. The session ID is what the agent CLI gives every command it runs: Claude Code `CLAUDE_CODE_SESSION_ID`, Codex `CODEX_THREAD_ID`. Registering again from the same session returns the same ID, so it is safe at the start of every task.
  - **Shells and other agents:** `eval "$(cfas register --shell)"` (or `--human <name>`) registers and exports `CFAS_ID` into that shell, so the shell and everything started from it take part, including an agent CLI that has no known session ID.
  - **Resolving identity:** the CLIs take `--as`, then `CFAS_ID`, then the agent session ID, which `workreg` resolves to its participant. With none of these, or an unregistered session, a command that needs a participant fails with "not registered: run cfas register". `validator` resolves through `workreg` the same way.
  - **Hooks** resolve the session ID from their payload (`session_id`) the same way. For an unregistered session they allow everything and record nothing.
  - `cfas unregister` ends a binding; it is refused while the participant owns an active task.
- **Persistence:** SQLite in WAL mode (Go: `modernc.org/sqlite`, no cgo). Every service has its own database and an append-only `events` table. No service reads another service's database. Each service keeps its database in the per-user application data folder (`%LOCALAPPDATA%\cfas\` on Windows), overridable with `--data`; the game repo holds only configuration. A service finds the game repo with `serve --repo <path>`.
- **Launching:** `cfas up --repo <path>` starts `workreg`, `validator` and `hub` (found next to `cfas.exe`) in the foreground with prefixed logs, restarts one that exits unexpectedly with a growing delay (1 s up to 30 s), and stops all three on Ctrl+C. Each service still runs alone with `serve`. `cfas status` shows the three services' health.
- **Contracts:** OpenAPI files in `contracts/`. The Go services generate their server types and interfaces, and the client their CLI uses, from them with `oapi-codegen` (generated code is committed; CI fails if it differs from the contract). The hub and `cfas` generate their `workreg` and `validator` clients the same way, and `hub-web` generates its TypeScript types from `contracts/hub.openapi.yaml`.
- **Go:** standard library `net/http`, `log/slog` and `flag`; `go.yaml.in/yaml/v3` for `cfas.yaml`; `github.com/bmatcuk/doublestar/v4` for scope globs; git through the `git` command. Domain rules (state machines, conflicts, the barrier, turns, error attribution, activity mapping) are plain functions without I/O.
- **`cfas.yaml`** (each service reads only its own sections):

```yaml
project: mygame
workreg:
  systems:                     # name → path globs
    player-movement: ["Assets/Game/Player/Movement/**"]
    combat:          ["Assets/Game/Combat/**"]
    ui:              ["Assets/Game/UI/**"]
  exclusive:                   # always exclusive-write
    - "**/*.unity"
    - "**/*.prefab"
    - "**/*.asset"
    - "ProjectSettings/**"
    - "Packages/manifest.json"
  commit:
    types: [feat, fix, refactor, perf, test, art, chore, docs]
  staleAfterHours: 6
  notifyCommand: ""            # optional
validator:
  engine: unity                # unity | fake
  roots: [Assets, Packages, ProjectSettings]   # paths the engine compiles or imports
  priority: agents             # default; changed at runtime (§5.4)
  noticeSeconds: 10            # heads-up before an automatic round in agent priority
  round:   { attentionAfterMinutes: 45 }
  turn:    { maxMinutes: 20 }
  budget:  { maxFailedRoundsPerTask: 3 }
  results: { maxDiagnosticLinesPerTask: 20 }
  notifyCommand: ""            # optional
  unity:
    projectPath: .
```

---

## 4. State machines

### 4.1 Task (owned by `workreg`)

| State | Meaning |
|---|---|
| `implementing` | Claimed, being implemented |
| `blocked` | Waiting for a person or another task (includes agent questions) |
| `awaiting-test` | Implementation complete; waiting for a round and its turn |
| `testing` | Its agent is testing in its turn |
| `failed` | Compile, setup, the agent's own test or the human requires fixes |
| `awaiting-approval` | The agent's test passed; waiting for a human |
| `done` | Approved, committed, scope released |
| `released` | Scope released without completion (abandoned or recovered) |

On GitHub, the hub labels a `blocked` task's issue `blocked`, and moves the issue to the column each added Project maps the task's state to (§6.4).

Task IDs are `T` followed by a number (`T1`, `T2`, …).

Transitions: `implementing ⇄ blocked`, `implementing → awaiting-test → testing → {failed | awaiting-approval}`, `awaiting-test → failed` (compile or setup errors), `awaiting-test → implementing` (readiness withdrawn), `testing → awaiting-test` (emergency stop, §5.4), `failed → implementing`, `awaiting-approval → {done | failed}`, and any state except `done` and `released` `→ released`. Entering `awaiting-test` requires commit info (§5.8). A task keeps its scope until `done` or `released`.

### 4.2 Round (owned by `validator`)

`open → [waiting-run] → compiling → setup → turns → closed`. Any state can move to `aborted`. `waiting-run` happens only under user priority (§5.4). Only one round is active at a time.

### 4.3 Engine (owned by `validator`)

- **Priority setting:** `user` | `agents`. It is persisted and changed with `validator priority` or from the hub.
- **Lock:** `idle` | `round:<id>`. Only `validator` takes it. The current turn is part of the round.

### 4.4 Agent activity (observed by `hub`, display only)

`working`, `idle`, `needs-input` (a permission prompt or question in the agent's UI), `unknown` or `gone` (the agent ended). It comes from activity hooks, and from the runtime for agents it hosts (§6.6). It is used only for dashboards and metrics and never drives coordination.

---

## 5. Workflow and policies

### 5.1 Agent workflow

This is the shared policy. CLAUDE.md, AGENTS.md and the `cfas` skill are generated from it.

0. **At the start of every turn on a task,** run `cfas register` (it returns your existing ID if you have one) and `workreg list --mine` to pick up any rejection or answer that arrived while you were not waiting.
1. **Read the issue**: `gh issue view <N>`, including the acceptance criteria and "How to test".
2. **Claim it**: `workreg claim --issue N --systems ... [--paths ...]`. Exit code 2 means a conflict: stop, report it with `workreg blocker`, and do not work around it.
3. **Implement the whole task.** Run `workreg scope add` before touching any path outside your scope.
   - Code: edit source files on disk.
   - Scenes, prefabs, ScriptableObjects and other assets: never hand-edit their YAML. Write an idempotent setup script instead (§5.6).
   - Outside your turn, engine commands are **read-only** (for Unity: `unity status`, `unity command editor status`, `unity command` (listing), and `unity command script eval` for read-only inspection).
   - Never switch, rebase, stash, reset, commit or push in git.
4. **Self-check statically.** Read every API you call, check references, leave no TODOs and cover every acceptance criterion. Write tests only when the acceptance criteria ask for them.
5. **Describe and declare ready:**
   ```
   workreg describe T --type feat --summary "Add dash ability" --notes "- Dash on Shift\n- 0.5s cooldown"
   validator ready T [--setup AgentScripts/<issue>/Setup.cs:Setup.Run]
   ```
6. **Wait** with `workreg wait T` (§5.7).
7. **When the wait returns,** act on its `reason`:
   - `testing`: it is your turn; test your own behaviour (§5.6), then end the turn with `validator done T --passed|--failed --report "..." [--evidence <files>]`. After a failed turn, fix and declare ready again; after a passed turn, wait again for approval.
   - `failed`: read `validator result T` (compile or setup errors) or the rejection feedback, fix only what is reported, and declare ready again. Once the retry budget is used up, add `--reason` to `ready` (§5.9).
   - `answered`: continue. `done` or `released`: stop.
8. **Questions** go through `workreg blocker T --question "..."`, then wait the same way.
9. **Never commit or release yourself.** A human approves the task, and approval commits it (§5.8).

### 5.2 Scopes and conflicts (`workreg`)

- A scope is a set of path globs, each with a mode: `write`, `exclusive` or `read`. Systems expand to globs through `cfas.yaml`. `.meta` files follow their asset, paths that match `exclusive` patterns are always exclusive, and paths compare case-insensitively.
- **Conflict rules:** two `write` globs that overlap conflict. `exclusive` conflicts with any write. `read` never conflicts; overlapping holders are only shown as watchers. Globs are treated as overlapping if the literal prefix of one is a prefix of the other's. This is conservative, and false positives are acceptable.
- Claims and scope additions are atomic (one SQLite transaction). A conflict returns exit code 2 with the holders and their issues. A human resolves it by overriding (`--force`), waiting or re-splitting the issue.
- **Human-only actions:** only `human:` participants may force a claim or scope change, answer a question, approve, reject or recover a task; `workreg` refuses these from agents and services.
- **Scope audit**, which runs on `describe` and is also available as `workreg audit`: changed files from `git status` are matched against active scopes. Files changed in another task's scope are reported as conflicts. Unowned changed files are attributed using the PostToolUse edit records (§6.5) where they exist; otherwise they are reported as "unattributed".
- **Owner of a path:** the task whose write scope contains it. Write scopes cannot overlap, so a path has at most one owner (`workreg owner <path>`).
- **Write-holds** are generic: any client can place a hold on a set of paths with a reason, a time limit and a list of exempt tasks. `workreg hold-check <path>`, which agent hooks call, refuses a write to a held path unless the path's owner is exempt; a path no task owns is refused while held. `validator` is the client that uses holds (§5.3).
- **Stale claims:** a claim is flagged when nothing has changed in its scope for `staleAfterHours` (no state change and no file mtime change). A human recovers stale claims with `workreg recover`.
- **Releasing an unfinished task** reverts its changed files by default; the human can choose to keep them.

### 5.3 Rounds and write-hold (`validator`)

When the engine compiles, it sees every file on disk. So a round compiles only when no member has unfinished work.

- A round **opens** when a task declares ready and no round is open. When a round closes, the next one opens at once if any task is `awaiting-test`.
- **Membership is fixed when the round opens.** Members are every `workreg` task in `implementing`, `blocked`, `failed` or `awaiting-test` whose write scope touches `roots`. Members that release leave the round.
- **Barrier:** the round compiles only when every member is `awaiting-test`. There is no timeout. After `attentionAfterMinutes`, an attention event names the members still being waited for; a human may wait, answer a question or release a task.
- **Write-hold:** when the round opens, `validator` places a hold on `roots` that exempts the round's members. A task claimed after that may read and plan, but may not write there until the round has compiled and run its setup scripts. It belongs to the next round. The hold is enforced by a PreToolUse hook in both Claude Code and Codex (§6.5).

### 5.4 Priority and engine access (`validator`)

There is a single setting, `priority`. Change it with `validator priority user|agents` or with the switch in the hub.

| | **`user` priority** | **`agents` priority** (default) |
|---|---|---|
| Use when | You are doing something in the engine that must not be interrupted | You are working on other things (art, sound, design) or are away |
| When the barrier is met | The round waits in `waiting-run` and emits **one** attention event ("Round 12: 3 tasks ready"). Nothing runs until a human runs `validator round run` or clicks "Run now" in the hub | It starts after a `noticeSeconds` heads-up event, even if you are using the engine (for Unity: recompile, Play Mode and domain reload will happen) |
| Your engine | Never touched by automation | Used by `validator` and by agents in their turns while the round runs |

Applies to both modes:
- **Switching to `user` during a round:** the round stops at the next safe boundary (after setup or between turns). Members that have not had their turn go back to `awaiting-test`.
- **Emergency stop** (`validator round abort --now`): ends the current turn, has the engine stop what the turn started (§6.3), releases the lock and returns members that have not finished a turn to `awaiting-test`.
- **Before each round:** the engine's pre-round check runs (§6.3). A problem it reports (unreachable, a modal dialog, a setting that would import unfinished work) makes the round wait or abort with an attention event naming it.
- **Engine not reachable:** the round is aborted with an attention event; a human fixes it. Rule: never restart the engine while a round is open.
- `validator` never kills or restarts the engine.

### 5.5 Compilation (`validator`)

1. Take the lock (`round:R`) according to §5.4.
2. Ask the engine to compile (§6.3). The engine picks up every changed file under `roots`, including scenes and assets.
3. Read the result: failed or not, and each error with its file path, line, column and message.
4. Attribute each error by its file path to the owner of that scope, which `validator` looks up in `workreg`. Errors with no owner emit an attention event and go to all members.
5. On failure: each owner gets only its own errors (at most `maxDiagnosticLinesPerTask` lines, with the full output saved to disk), and its task is moved to `failed` in `workreg`. The other members stay `awaiting-test` and are not woken. The round closes (§5.3).

Known consequence: if a human compiles by hand in the engine, it also imports agents' unfinished code. This is accepted.

### 5.6 Setup scripts and turns (`validator`)

- **Setup scripts** are how agents change scenes, prefabs and assets persistently without touching their files by hand. For Unity, a script is a static C# entry point in `AgentScripts/<issue>/` (outside `Assets/`, so writing it triggers no import). After the compile, `validator` runs each member's script through the engine, one at a time. A script may use the newly compiled types and must save what it changes. Scripts must be **idempotent**, because a round can rerun them. The assets they modify must be in the task's exclusive scope. A failing script fails only its own task. Scripts are committed together with their task.
- After setup, `validator` lifts the round's write-hold in `workreg`.
- **Turns** go one at a time, in the order the members declared ready. `validator` moves the task to `testing` in `workreg`, which wakes its agent with `testing`.
- **During its turn** an agent tests only its own task's behaviour. It may use any engine command and change anything live (for Unity: `script eval`, method reload, inspector values, Play Mode, MPPM scenarios, profiling, screenshots), but it never recompiles or refreshes assets. It starts and stops Play Mode itself. Unsaved changes are discarded when the turn ends; anything meant to persist goes into code or a setup script.
- **A turn ends** with `validator done T --passed|--failed --report "..." [--evidence <files>]`. `validator` stores the report and evidence and moves the task to `awaiting-approval` or `failed`. A turn that exceeds `turn.maxMinutes` ends as failed.
- **Between turns** the engine cleans up (§6.3): for Unity it stops Play Mode and any MPPM scenario, discards unsaved scene changes and reopens the scene that was open before the turn.
- **After its turn** an agent may keep working. Its edits are not compiled until the next round.
- The round closes after the last turn.

### 5.7 Waiting (`workreg`)

An agent uses credits only while it is taking a turn of its CLI. After declaring ready or asking a question, it waits with **`workreg wait T`**. That command holds a long-poll connection to `workreg` (`GET /tasks/:id/wait`) and reconnects on its own if the service restarts. It returns compact JSON `{reason, next}` as soon as the task needs its agent:

| `reason` | Trigger | `next` |
|---|---|---|
| `testing` | The task moved to `testing` (set by `validator`) | What to test: the issue's "How to test" |
| `failed` | Compile or setup errors (set by `validator`), or a human rejected the task | `validator result T` or the feedback text |
| `answered` | Someone other than the owner unblocked the task, usually answering its question | The answer text, or that it may continue |
| `done` / `released` | Approved and committed, or released | Stop |

The agent starts `workreg wait T` and ends its turn while it runs, so waiting costs nothing; the agent takes one short turn when the wait returns. This covers the whole task lifetime, including turns, approval and rejection.
- **Claude Code:** the agent starts the wait as a background command (`run_in_background`). Claude Code wakes the agent when the command exits.
- **Codex:** a command keeps running after the turn ends, but its exit does not wake the agent. So when `CODEX_THREAD_ID` is set, `workreg wait` itself wakes the agent on return with `codex queue --thread <id> --message <result>`.

`validator` never contacts agents: it only changes task state in `workreg`, and `workreg wait` returns because of that change. Waking never goes through a runtime, so it works the same with or without Herdr.

### 5.8 Approval and commits (`workreg`)

- In `awaiting-approval`, a human reviews the task: the diff of its files, the agent's summary and notes, and its turn report and evidence (in the hub's review view, by asking the agent, or with `workreg show T` + `validator result T` in a shell), then approves or rejects from the hub or a shell. Several tasks can be approved at once from a shell.
- **Approve** (`workreg approve T`, or the hub button that calls it): `workreg` stages exactly the task's changed files (pathspec from the scope audit), commits with the standard message below, and releases the scope (`done`). Commits run one at a time.
- **Reject** (`workreg reject T --feedback "..."`): the task becomes `failed`, and the agent's `workreg wait` returns with the feedback.
- Human-owned tasks may use the same flow, or the human commits by hand.
- **Push** is done by a human at any time. **Pull** happens only when no round is compiling or in turns (`validator status`). Git refuses changes that would overwrite dirty files, and the next round compiles what was pulled.

**Commit message format**, built by `workreg` from `describe` and approval data, so that no model call is needed:

```
<type>(<system>): <summary> (#<issue>)

<notes: 1–5 bullet lines>

Issue: #<issue>
Task: <task-id>
Agent: <participant-id>
Tested: <test reference passed by validator>
Approved-by: <human-participant-id>
```

- `type` is one of `workreg.commit.types`.
- `system` is the task's primary system; a task claimed only by paths has none, and its subject omits `(<system>)`.
- `summary` is imperative and at most 72 characters (`describe` rejects longer ones).
- The test reference is an opaque string that `validator` attaches when it moves the task to `awaiting-approval` (e.g. `round 12, turn 2`). `workreg` does not interpret it.

### 5.9 Retry budget and credit rules (`validator`)

- Failed compiles, setup scripts and turns count against a task. After `maxFailedRoundsPerTask` failures, `ready` requires `--reason` (what changed and why it should pass now). At twice the budget, `validator` moves the task to `blocked` with a question for a human.
- Agents receive compact, task-specific diagnostics only. Full logs stay on disk.
- No LLM is used anywhere in coordination, and there are no polling loops.

### 5.10 Questions (`workreg`)

`workreg blocker T --question "..."` moves the task to `blocked` and emits an attention event. `workreg unblock T --answer "..."` (CLI or hub) returns it to `implementing`, and the agent's wait returns with `answered`.

---

## 6. Component specifications

Behaviour is defined in §4–§5. This section lists only the interfaces.

### 6.1 `workreg`

| CLI | REST |
|---|---|
| `serve` | — |
| — (called by `cfas register` / `unregister`) | `POST /participants` (kind + agent session or shell), `DELETE /participants/:id/binding`, `GET /participants`, `GET /participants/resolve?agentSession=` |
| `list [--active] [--mine]` / `show T` | `GET /projects`, `GET /tasks?active=1`, `GET /tasks/:id` |
| `claim --issue N --systems/--paths [--mode] [--force]` | `POST /tasks` |
| `conflicts --systems/--paths` (dry run) | `POST /conflicts/check` |
| `scope add T --systems/--paths [--force]` / `scope remove T <glob>...` | `PATCH /tasks/:id/scope` |
| `status T <state> [--note] [--ref]` | `PATCH /tasks/:id/state` |
| `describe T --type --summary --notes` | `PUT /tasks/:id/commit-info` |
| `wait T` | `GET /tasks/:id/wait` (long-poll) |
| `blocker T --reason\|--question` / `unblock T [--answer]` | `POST /tasks/:id/blocker`, `DELETE /tasks/:id/blocker` |
| `audit [T]` | `GET /audit` |
| `owner <path>` | `GET /owners?path=` |
| `record-edit <path>` (PostToolUse hook) | `POST /edits` |
| `hold-check <path>` | `GET /holds/check?path=`; `GET /holds`, `POST /holds`, `DELETE /holds/:id` |
| `approve T…` / `reject T --feedback` | `POST /tasks/:id/approve`, `POST /tasks/:id/reject` |
| `release T [--keep-files]` / `recover T --to <id>\|--release` | `POST /tasks/:id/release`, `POST /tasks/:id/recover` |
| `history [T]` | `GET /tasks/:id/history`, `GET /events` |

An agent session is stored as `<kind>/<session-id>` (e.g. `claude/246d…`). Participant registration and unbinding emit events, so the hub sees agents join and leave.

### 6.2 `validator`

| CLI | REST |
|---|---|
| `serve [--engine unity\|fake]` | — |
| `ready T [--setup] [--reason]` / `cancel T` | `POST /tasks/:task/ready`, `DELETE /tasks/:task/ready` |
| `done T --passed\|--failed --report [--evidence]` | `POST /turns/current/done` |
| `turn end` (human; ends the current turn as failed) | `POST /turns/current/end` |
| `result T [--full]` | `GET /tasks/:task/result` (compile and setup errors, turn report) |
| `turn-check <command>` | `GET /turns/check?participant=&command=` (for hooks) |
| `status` | `GET /status` (round, members and readiness, who the barrier waits for, current turn and queue, lock, priority, engine health) |
| `priority user\|agents` | `PUT /priority` |
| `round show\|run\|abort [--now]` | `GET /rounds/current`, `POST /rounds/current/{run,abort}` |
| `history` | `GET /rounds`, `GET /events` |
| — | `GET /evidence/:file` |

`--engine` overrides `validator.engine` in `cfas.yaml`.

### 6.3 Engines (`validator` adapters)

An engine adapter is a Go package in `validator/internal/engine/` implementing one interface; `validator.engine` picks it. Adding an engine (Godot, Unreal, a plain `dotnet build`) means adding an adapter and its `cfas.yaml` subsection; the round, barrier and turn logic does not change.

| Operation | Used by | Returns |
|---|---|---|
| `Check` | Pre-round check (§5.4) | reachable or not; a blocking dialog (title, message, buttons); settings that break batching |
| `Prepare` | Before each round | error |
| `Compile` | §5.5 | failed or not; errors with path, line, column, message; full output |
| `RunSetup(file, entry)` | §5.6 | error with message |
| `CleanupTurn` | Between turns (§5.6) | error |
| `Stop` | Emergency stop (§5.4) | error |
| `Classify(command)` | `turn-check` (§6.5) | `read-only` \| `driving` \| `forbidden` |

**`fake`:** a simulator with configurable compile errors, setup results, cleanup, dialogs and delays, so that `validator` and the hub can be developed and tested without an engine.

**`unity`:** verified with Unity CLI 1.1.0 and Pipeline 1.0.1; details and timings in `docs/findings/unity.md`.

| Operation | Command | Behaviour |
|---|---|---|
| `Check` | `editor status`, `unity status` | Dialog: exit 18 with title, message and buttons; the CLI cannot click dialogs. Safe Mode: only seen as "running, server unreachable" (`STATUS_PIPELINE_LOAD_PENDING`). `autoRefresh` not `disabled` is reported, since auto-refresh would import unfinished work |
| `Prepare` | `editor set_auto_tick --enabled true` | Needed when the Editor is not focused; survives domain reloads, not restarts |
| `Compile` | `script recompile`, then poll `script recompile_status` until `completed` or `up_to_date` | Connection errors during the domain reload are expected. Read `failed` and the `errors` array (`path(line,col): error ...`), not `compilationFailed`, which can lag. Refreshes the whole Asset Database, so changed scenes and assets are imported too; 10–16 s for a change |
| Auto-refresh off | Auto Refresh preference (`kAutoRefreshMode` = 0), read as `editor status` `autoRefresh` | Holds across reloads and restarts |
| `RunSetup` | `script run --file --entry` | Sees newly compiled types; saves scenes and prefabs |
| `CleanupTurn` | `editor.playmode stop`, `editor.playmode stop_scenario`, reopen the scene with `script eval` | Unsaved scene changes stay in memory until the scene is reopened from disk |
| `Stop` | as `CleanupTurn` | Leaves the Editor usable |
| `Classify` | `unity status`, `editor status`, listing and `script eval` are read-only; `script recompile` and asset refresh are forbidden; everything else drives the Editor | — |
| Concurrency | — | Commands run one at a time; read-only calls answer during rounds; an agent's `test run` in its own turn is allowed |

### 6.4 `hub`

- **The hub server holds all behaviour; clients are presentation only.** Every human action in a client is one hub API call. The hub serves the built `hub-web`, so `cfas up` gives one URL. A native client (Tauri) can be added later without changing the server.
- **Server stack:** Go (§3.6), `go-github` for issues and Projects (GitHub's REST API covers Projects v2), SQLite, a WebSocket library for pushed events.
- **Web client stack (`hub-web`):** React + Vite + Blueprint.js, TanStack Query. Its interface follows `HUB-UI-PLAN.md`; page and view choices are client state and never reach the server.
- **Features:**
  - **Agents:** every registered participant (from `workreg`), with its activity (§4.4), its current task and, where a runtime hosts it, its place there. Activity comes from the activity hooks (§6.5) for every agent, and from the runtime for agents it hosts, which wins.
  - **Settings:** stored in the hub's database and changed from the Settings page: the owner's `human:` ID (also `hub serve --owner`) and the runtime (`none` or `herdr`, with Herdr's session name).
  - **Work tab:** the hub's `/workreg/...` operations, one per human `workreg` CLI command. Each makes one call to the `workreg` endpoint at the same path, as the signed-in user where `workreg` needs a participant, and returns its answer unchanged. Agent and hook endpoints (`wait`, `record-edit`, `hold-check`, placing and lifting holds, registration) have no hub operation.
  - **Approval:** Approve and Reject call `workreg` as the signed-in user, from the Agents page, the Work tab and the review view.
  - **Task assignment:** assign an issue to a new agent (Claude Code or Codex) or to an idle one. The first prompt is one line: *"Work on issue #N following CLAUDE.md/AGENTS.md."* This and nothing else is the text the hub ever sends an agent.
    - **With a runtime that can start agents** (Herdr), the hub starts the agent in the game repo through it, Codex with `--sandbox danger-full-access` (inside its sandbox neither `unity` nor `codex queue` works without an approval prompt), with the prompt as the CLI's first-prompt argument, since one-time prompts take the first keystrokes typed (`docs/findings/agents.md`). An idle agent gets the prompt through the runtime.
    - **Without one,** the hub shows the command line to run in a terminal (`claude "Work on issue #N following CLAUDE.md"`, or the Codex equivalent) and, for an idle agent, the prompt to paste.
    - The hub records the assignment (issue, agent kind, runtime place) and links it to the participant once that agent registers. An agent is idle when it is registered, the task for the issue the hub last assigned it (same issue, owned by its participant) is `done` or `released`, and its activity is `idle`. Agents the hub never assigned an issue are never reused.
  - **GitHub:** the game repo's `origin` repository, and the GitHub Projects added to the hub, chosen from those GitHub lists for the user and their organizations. The hub works with none. It authenticates with the `gh` token (`GH_TOKEN`, `GITHUB_TOKEN` or `gh auth token`, with the `project` scope), so its GitHub changes appear as that user. It reads, creates and edits issues and their column in a Project.
    - **Columns:** each added Project has its own settings in the hub's database: the single-select field that holds its columns, and for each task state the column (option ID) its issues move to. A state not mapped leaves the column alone; nothing is matched by name.
    - **Sync:** the hub follows `workreg` events from a cursor it saves after each applied batch, reads each changed task, sets or clears its issue's `blocked` label, and moves the issue to the mapped column in every added Project that holds it; it never adds an issue to a Project. Writes set the current state, so replaying events is harmless; after a restart it resumes from the cursor. A column edited on GitHub is overwritten at the task's next event; of two tasks on one issue, the one changed last decides. A mapping changed in the hub applies from each task's next event. A mapped field or column deleted on GitHub stops the sync, with an error naming the Project, until the mapping is fixed.
    - **Completion comment:** when a task is `done`, the hub comments once on its issue (owner, task, short commit hash, summary), marked so a replay does not repeat it. It does not close the issue; a Project workflow can.
  - **Interface:** the pages defined in `HUB-UI-PLAN.md`.
  - **Remote access.**
- **Server modules:** `runtime` (interface, `none`, `herdr`), `activity`, `github`, `services` (typed clients + SSE fan-in), `metrics`, `auth`.
- **Client transport:** REST for queries and commands, plus one WebSocket for pushed events, both described in `contracts/hub.openapi.yaml`.
- **Auth:** in local mode the hub binds to localhost and needs no login; the signed-in user is the owner, whose `human:` participant ID is a hub setting. In remote mode, Tailscale Serve proxies the hub and the user comes from the `Tailscale-User-Login` header, checked against an allowlist. Roles are `owner`, `collaborator` (issues, assignment, approvals) and `viewer`. Assigning, approvals and engine controls need `owner` or `collaborator`.

### 6.5 `agent-kit`

- `policy.md` holds the §5.1 text and is the single source.
- The CLAUDE.md/AGENTS.md templates and the `cfas` skill (registration, `workreg`, later `validator`) are generated from it, with the waiting method per CLI (§5.7).
- Coordination hooks, in both Claude Code and Codex (the human trusts each Codex hook once with `/hooks`). Each resolves the payload's `session_id` (§3.6) and does nothing for an unregistered session:
  - PreToolUse on file writes (Claude Code `Write|Edit|MultiEdit|NotebookEdit`, Codex `apply_patch`) → `workreg hold-check`. Writes made through shell commands are not caught; the scope audit (§5.2) reports them.
  - PreToolUse on shell commands that call the engine → `validator turn-check`: read-only commands are always allowed, engine-driving commands only during the agent's own turn, and forbidden commands never (§6.3 `Classify`).
  - PostToolUse → `workreg record-edit`, which records edited paths with the participant.
- Activity hooks (to the hub, display only): Claude Code `UserPromptSubmit`/`PreToolUse` → working, `Stop` → idle, `Notification` → needs-input, `SessionEnd` → gone; Codex the same events it has (no `Notification`). They post to `POST hub /api/agent-events` and do nothing if the hub is not reachable or the session is unregistered.
- Claude Code permission rules deny the forbidden git commands from §5.1 and `unity` recompile commands with infix wildcards (`Bash(unity *script recompile*)`), and deny the PowerShell tool, so Bash is the only shell.
- **Install script** (`cfas init <game repo>`): onboards a game repo by writing the files in §3.3 (`cfas.yaml` from a template, leaving only the systems map to fill in) and creating the GitHub labels and Project fields (§7). It lists what only the human can do: trusting the folder in Claude Code and Codex, trusting the Codex hooks, and, with Herdr, `herdr integration install claude` and `codex`, trusting Herdr's Codex hook with `/hooks`, and having `claude` and `codex` on the Windows `PATH`, since Herdr starts them from Windows PowerShell.

### 6.6 Runtimes (`hub` adapters)

A runtime hosts agents in terminals. The hub uses at most one, chosen in Settings; `none` is the default and needs nothing installed. An adapter is a Go package in `hub/internal/runtime/` implementing:

| Operation | Returns | `none` | `herdr` |
|---|---|---|---|
| `Agents` | the agents it hosts: agent session, place, activity | empty | `agent.list` |
| `Watch` | activity changes | — | `events.subscribe` |
| `Start(kind, cwd, prompt)` | place | unsupported | below |
| `Prompt(agent, text)` | — | unsupported | `agent.prompt` |
| `Show(agent)` | — | unsupported | `agent.focus` |
| `Label(agent, text)` | — | — | `pane.report_metadata` |

**Herdr** (TUI server 0.9.5, Apache-2.0; reference in `docs/findings/herdr.md`):
- **Connection:** one newline-delimited JSON request `{id, method, params}` per connection to the Herdr session's socket, a named pipe on Windows named by the socket path; `events.subscribe` keeps its connection. The socket is found as Herdr's own CLI finds it: `HERDR_SOCKET_PATH`, else the session named in Settings, else the default session. `herdr-core` (`hc`) is a separate runtime that does not share agents with the TUI and is not supported.
- **Mapping:** `agent.list` and `agent.get` carry `agent_session.value`, the agent CLI's own session ID, reported by Herdr's integrations (`herdr integration install claude`, `codex`). The hub matches it to the participant bound to the same session (§3.6). Herdr agents that never registered are ignored.
- **Activity:** Herdr's `working` → working, `blocked` → needs-input, `idle` and `done` → idle, `unknown` → unknown; a closed or exited pane → gone.
- **Keeping in sync:** on connect, and after `events_lost` or a reconnect, the adapter reads `agent.list` and then subscribes to `pane.agent_detected`, `pane.exited` and `pane.closed`, and to `pane.agent_status_changed` for each pane hosting a registered agent (Herdr requires a pane ID for it), subscribing again when that set of panes changes. Events are not durable, so the snapshot is the truth. Herdr not running shows as an unreachable runtime; the hub keeps working without it.
- **Start:** reuse the Herdr workspace labelled `cfas` (`workspace.list`), or create it with the game repo as cwd (`workspace.create`); open a tab (`tab.create`) and start the agent in its root pane with `agent.start --kind claude|codex`, passing the CLI's arguments and the first prompt after `--`.
- **Prompt:** `agent.prompt` with the one-line assignment prompt. `agent_blocked` (the agent shows a prompt or question) is returned to the user, never answered.
- **Label:** when a hosted participant's task changes, the hub sets the pane's `summary` token (`T12 · awaiting-test`, source `cfas`), so Herdr's sidebar shows it.
- The adapter never sends other input and never answers an agent's prompts.

---

## 7. GitHub configuration

- **Columns:** the team's own, in any single-select field; each Project's settings in the hub map task states to them (§6.4).
- **Fields:** Priority (P0–P3), Execution owner (Human / Claude / Codex / Any), Complexity (S / M / L).
- **Systems:** labels `sys:<name>` (multi-valued). They seed `workreg claim --systems`.
- **Dependencies:** GitHub's built-in "blocked by" relationships and sub-issues.
- **Issue form** `task.yml`: Objective · Scope (systems/paths) · Requirements · Acceptance criteria (checklist) · How to test (what the agent checks in its turn) · Dependencies · Context.
- Agent processes and runtime state stay out of GitHub.

---

## 8. Milestones and parallel work

| Milestone | Sessions | Definition of done |
|---|---|---|
| **M0 Ground truth** | S01–S03 | Unity CLI and agent-CLI behaviour verified; repository skeleton and contracts written. |
| **M1 Coordinated agents** | S04–S13 | `cfas up` starts the services. A game repo is onboarded by the install script. From the hub: assign 3 issues to 3 agents, with Herdr and with no runtime; the agents register, claim, detect a deliberate overlap, report it, and wait without model calls; active work is visible live; an unregistered agent is refused. |
| **M2 Batched testing with approval** | S14–S19 | 3 agents declare ready and wait without model calls; their changes compile together once; each agent tests its own behaviour in its turn, under both priority modes; only owners of compile or setup errors are woken with `failed`; approved tasks are committed in the standard format; everything is visible and controllable in the hub. |
| **M3 Remote and measured** | S20–S22 | Metrics show the §1 criteria; a collaborator works remotely; one week-long trial is completed on the real game. |

**Parallel work.** Each session's **Depends** line is authoritative; any sessions whose dependencies are met can run at the same time. The hub's tests use fake services and a fake Herdr, and the hub shows a missing service or runtime as unreachable, so the service and hub tracks don't block each other. Typical groups:
- S11 ‖ S14 (after S10)
- S12 ‖ S15
- S16 ‖ S13
- S17 ‖ S18
- S20 ‖ S21

---

## 9. Sessions

Format: **Depends** · **Build** · **Done when**.

### M0 — Ground truth

**S01 · Unity CLI verification** — done. Results are in §5.4–§5.6 and §6.3; reference in `docs/findings/unity.md`.

**S02 · Agent CLI verification** — done. Results are in §5.7 and §6.4–§6.5; reference and sample hooks in `docs/findings/`.

**S03 · Contracts and Go skeletons** — done.

### M1 — Coordinated agents

**S04 · workreg core** — done.

**S05 · workreg scopes, holds, waiting and commits** — done.

**S06 · Hub foundation and UI design** — done.

**S07 · Sessions and windows** — done; its terminals, sessions and windows are removed in S10.

**S08 · Work tab** — done.

**S09 · GitHub integration and task assignment** — done; assignment moves to runtimes in S12.

**S10 · CFAS rename and hub strip**
- **Depends:** —
- **Build:**
  - Rename: Go module paths to `github.com/evesfect/cfas/...`; `unityval` to `validator` (folder, module, executable, contract, generated code, env `VALIDATOR_URL`); `orchestration.yaml` to `cfas.yaml` with the `validator:` section of §3.6; `ORCH_ID` to `CFAS_ID`; the data folder to `%LOCALAPPDATA%\cfas\`; `docs/development.md`.
  - Remove from the hub: sessions, `go-pty`, shells, the terminal WebSocket stream, window and workspace state, the session-based assignment, and their contract operations, store tables (a schema migration that drops them) and tests. Remove from `hub-web`: the window panel, workspaces, xterm.js, terminal appearance settings and the Sessions page.
  - `hub-web`: the page layout of `HUB-UI-PLAN.md` §2–§3 with the Work, Issues (assignment hidden until S12) and Settings pages.
- **Done when:** every module builds and its tests pass; no terminal or window code is left; the Work and Issues pages work against the running services as before.

**S11 · Registration and launcher**
- **Depends:** S10
- **Build:**
  - `workreg`: participants with agent-session and shell bindings, the registration endpoints (§6.1), identity resolution in its CLI and hooks (§3.6), and refusal of unregistered callers.
  - `validator` CLI: the same resolution, through `workreg`.
  - `cfas` module: `register [--shell|--human <name>]`, `unregister`, `whoami`, `up`, `status` (§3.6).
  - The hub serves the built `hub-web`.
  - First verify, and record in `docs/findings/agents.md`: Codex's hook `session_id` equals `CODEX_THREAD_ID`, and `codex resume` keeps it (verified for Claude Code in `docs/findings/herdr.md`).
- **Done when:** an unregistered Claude session's `workreg claim` is refused and its hooks allow everything; after `cfas register` the same session claims as `claude:<n>` and keeps that ID after a resume; a shell after `eval "$(cfas register --shell)"` takes part; `cfas up` starts all three services, restarts one that is killed, and stops all on Ctrl+C.

**S12 · Agents page and runtimes**
- **Depends:** S11
- **Build:**
  - First verify what `docs/findings/herdr.md` leaves open, and record it there: with Herdr's Codex hook trusted and `--sandbox danger-full-access`, Codex gets an `agent_session` equal to `CODEX_THREAD_ID`, and its commands see the pane's env.
  - The runtime interface with `none` and `herdr` (§6.6), and a fake Herdr server (JSON lines over a pipe) for tests.
  - `/api/agent-events` ingest from the activity hooks; activity per participant (§4.4).
  - The Agents page (`HUB-UI-PLAN.md` §4); assignment from the Issues page through the runtime, or the command to run without one (§6.4); the runtime setting.
- **Done when:** with Herdr, assigning an issue starts Claude in a new Herdr tab, it registers and claims, its Herdr sidebar shows the task state, and the Agents page shows working, needs-input and idle within 1 s; an idle agent takes a second issue through `agent.prompt`; with runtime `none`, the same works from the shown command, with activity from hooks; stopping the hub or Herdr has no effect on any agent's work or waiting.

**S13 · Agent kit v1, onboarding and coordination trial**
- **Depends:** S05, S11, S12
- **Build:** `policy.md`, the `cfas` skill (registration and `workreg`), CLAUDE.md/AGENTS.md templates, the coordination and activity hooks, permission rules, the waiting method per CLI, and `cfas init` (§6.5).
- **Done when:** onboarding a game repo needs no hand edits besides its systems map and the trust steps `cfas init` lists, and M1 DoD is met with at least one Claude and one Codex agent, including one question answered while the agent waited without model calls. Registry tool calls per task are counted and recorded.

### M2 — Batched testing with approval

**S14 · validator core, engines and priority**
- **Depends:** S10
- **Build:** Go service and CLI (§6.2); SQLite; the engine interface with the `unity` and `fake` adapters (§6.3); engine lock, priority setting and the pre-round checks (§5.4); attention events and `notifyCommand`; `ready`/`result` with a stubbed pipeline.
- **Done when:** against the fake engine, user priority never runs without `round run`, agent priority runs after the notice, and dialog and unreachable states produce attention events; state survives restarts; the Unity adapter's operations are each checked once against a real Editor by hand, never in automated tests.

**S15 · Rounds, compilation and setup**
- **Depends:** S05, S14
- **Build:** round lifecycle, fixed membership read from `workreg` and the barrier (§5.3); write-holds through `workreg`; run and abort; compilation, error attribution and failure handling (§5.5); setup scripts (§5.6); task state changes through the `workreg` API only.
- **Done when:**
  - Fake-engine scenarios pass: the barrier waits for the last member; a task claimed after the round opens is write-held until setup ends; a compile failure attributed to one of three tasks; an unattributed error; a failing setup script fails only its task; switching to user priority mid-round.
  - A failing task's `workreg wait` returns, and the others' do not.
  - Against the real Editor, two tasks compile together in one round.

**S16 · Turns**
- **Depends:** S15
- **Build:** the turn queue, waking through `workreg` state, `done` with reports and evidence, `turn-check` through the engine's `Classify`, the turn time limit, cleanup between turns, emergency stop and the retry budget (§5.6, §5.9).
- **Done when:** three members get their turns in ready order; a scene change left unsaved in one turn is gone in the next; a turn that exceeds `turn.maxMinutes` ends as failed and the next turn starts; `turn-check` refuses engine-driving commands outside the agent's turn and recompile always; an emergency stop during Play Mode leaves the Editor usable.

**S17 · Testing tab**
- **Depends:** S08, S16
- **Build:** the Testing page (`HUB-UI-PLAN.md` §3): the current round with members, readiness and who the barrier waits for; the current turn and queue; "end turn" and the emergency stop; compile and setup results; turn reports and the evidence viewer; history. The priority switch in the top bar and the "Run now" notification.
- **Done when:** every human-facing `validator` action is also available in the UI, and each one maps to exactly one API call.

**S18 · Review view**
- **Depends:** S16
- **Build:** the review view (`HUB-UI-PLAN.md` §5) for an `awaiting-approval` task: the diff of its files, summary and notes, turn report and evidence; approve (single and batch) and reject with feedback through `workreg`; grouping of attention events into a digest.
- **Done when:** a task goes from declaring ready through its turn and approval to a correctly formatted commit and Done on GitHub, and a rejection resumes the waiting agent, with every action taken in the hub.

**S19 · Agent kit v2 and testing trial**
- **Depends:** S13, S17, S18
- **Build:** the `validator` part of the `cfas` skill (ready, turns, `done`), the turn-check hook, setup-script guidance, policy updates.
- **Done when:** M2 DoD is met on real issues, with at least one failed and one passed turn in each priority mode, with both Claude Code and Codex agents, and including one turn that uses an MPPM scenario.

### M3 — Remote and measured

**S20 · Metrics**
- **Depends:** S19
- **Build:** rollups from service events and agent activity, plus token and model usage per agent session from the native CLI logs. Measured:
  - Agent active and idle time; tasks per day; task duration.
  - Compile count and duration; round size; turn duration; engine lock time.
  - Barrier wait, write-hold and approval wait time.
  - Human interruptions; failure and retry rates; token usage.
- **Done when:** each §1 success criterion is a number on the Stats page.

**S21 · Remote access**
- **Depends:** S19
- **Build:** a Tailscale Serve setup document, identity from the header, an allowlist and roles (§6.4), and an audit log of assignments, approvals and engine controls.
- **Done when:** a collaborator on another machine can assign an issue and approve a task, and a viewer can do neither.

**S22 · End-to-end trial**
- **Depends:** S20, S21
- **Build:** one week of real development on the game with at least 3 agents and 2 humans, followed by tuning of `cfas.yaml` defaults and the policy text.
- **Done when:** M3 DoD is met, and a short retrospective lists what to change next.

---

## 10. Open questions and where they are resolved

| Question | Resolved in |
|---|---|
| How are changes and compile errors attributed in a shared tree? | §5.2, tested in S05 and S15 |
| Are barrier wait and write-hold time acceptable costs? | Measured in S20 and S22 |
| Do MPPM clones stay free of unfinished files during a turn? | Checked in S19 |
| Does a Codex session ID survive a resume, and does its hook see the same ID? | Verified in S11 (Claude Code: yes, `docs/findings/herdr.md`) |
| Does Herdr report Codex's session ID and pass the pane's env to Codex? | Verified in S12 (Claude Code: yes, `docs/findings/herdr.md`) |

---

## 11. Out of scope

Do not build any of these unless a demonstrated requirement is recorded in this document first:

- A custom coding agent, terminal emulator, terminal multiplexer, issue tracker or supervisor LLM.
- Terminals in the hub; embedding Herdr or `herdr-core`; requiring any runtime.
- Coordination logic in the hub (waking agents, deciding rounds or conflicts), or services calling the hub.
- Shared code or a shared database between Go modules.
- Separate workspaces, worktrees or engine instances; Unity CLI batch commands (`unity test`/`run`/`build`) for rounds; cloud execution; microservice or container deployment.
- A custom Unity communication layer or MCP server (Unity CLI + Pipeline covers this), or mandatory MCP of any kind.
- A separate UI for `workreg` or `validator` (the hub is the UI); behaviour in a hub client instead of the hub server; a native wrapper of `hub-web` (Tauri) before M3 is done.
- Automatic commits without human approval.
- A custom test or scenario format (agents test interactively), video recording (until a task needs it), and a custom auth system (Tailscale identity first).
