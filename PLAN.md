# unity-orchestration — Implementation Plan

Version 4.0 · 2026-12-02

---

## 0. How to use this document

- This is the single source of truth. Each fact is stated once; other sections refer to it by number (e.g. "see §5.3").
- `AGENTS.md` at the repo root holds the rules every agent working on this repository must follow. It is separate from the game repo's AGENTS.md that agent-kit generates.
- `HUB-UI-PLAN.md` is the source of truth for the hub's user interface: layout, windows, sidebar pages, shortcuts, states shown and theme. This plan does not repeat it.
- Coding agents: read §1–§7 before any session, then only your session in §9.
- **Respect the service boundaries in §3.2.** A change that puts one service's responsibility into another is a plan change: update this document first.
- Anything not described here is out of scope (§11).
- Ports, endpoints, file names and command names are defaults. When a session finds that something works differently, it updates the affected sections of this plan in the same session. The plan describes only the current design, with no history or superseded options.
- A session writes a document only when its **Build** line asks for one.

---

## 1. Goal

Several coding agents (Claude Code, Codex CLI) and humans work at the same time in **one Unity project, with one running Unity Editor, on one PC**. Each agent implements a whole task and then waits **without making model calls**. The changes are compiled together in that Editor; each agent then tests its own work there in its turn. A human approves each finished task before it is committed. Humans assign, oversee, approve and analyse all of this from one web app, the hub.

**Success criteria (measured in S20):**
1. At least 3 agents work at the same time on separate issues, with no file conflicts that need fixing by hand.
2. No model calls happen while a task waits for a turn, an answer or approval.
3. There are fewer than 1 Editor compilation per completed task, which shows that batching works.
4. Automation follows the Editor priority setting (§5.4) every time.
5. Every commit follows the commit format (§5.8) and was approved by a human.

---

## 2. Principles

1. **One workspace.** One git working tree, one Unity project, one running Unity Editor. No worktrees, copies or second Editor instances.
2. **Clear service boundaries.** Each service owns one concern and its own data, and talks to the others only through their public APIs (§3.2).
3. **The hub manages; the services orchestrate.** The hub is where humans assign tasks, watch work, approve and analyse. Coordination mechanics (claims, conflicts, rounds, turns, waiting and waking agents) live entirely in `workreg` and `unityval`, and no service calls the hub.
4. **Unity access goes through Unity CLI.** Automation talks to the running Editor only through the official Unity CLI (`unity`) and the project's Unity Pipeline package (`com.unity.pipeline`).
5. **Local execution.** Agents, services and Unity run on the development PC. Remote access only connects to that PC.
6. **Deterministic coordination.** No supervisor LLM, no LLM conflict checks, and no agent polling loops.
7. **Implement fully, then test in your turn.** Agents implement the whole task, declare ready, and drive the Editor only during their own turn. They never recompile.
8. **Humans decide.** A task is done and committed only after a human approves it. The human chooses who has priority in the Editor (§5.4).
9. **Reuse before building.** Use Unity CLI + Pipeline, the native agent CLIs, GitHub Projects, a pseudo-terminal library (`go-pty`) and xterm.js.
10. **Visible from day one.** Each service is built together with its hub view, so it can be tested and watched in the browser.
11. **Accepted risks.** Ready changes from different tasks can still break the combined compile. Semantic conflicts cannot always be detected, and participants have to cooperate.

---

## 3. Architecture

### 3.1 Components

| Component | Kind | Language | One-line concern |
|---|---|---|---|
| `workreg` | Service + CLI, single executable | Go | **Work coordination:** who works on what, task state, waiting, approval, commits |
| `unityval` | Service + CLI, single executable | Go | **Editor use:** when the one Editor compiles, and whose turn it is to use it |
| `hub` | Service, single executable | Go | **Management:** terminals, task assignment, GitHub, dashboards, approvals, Editor controls, metrics, remote access |
| `hub-web` | Web client of the hub | TypeScript (React) | **Presentation only:** shows the hub's state and sends human actions through the hub API |
| `agent-kit` | Configuration files | Markdown / JSON / scripts | Shared policy, skills, CLAUDE.md / AGENTS.md templates, hooks, permission rules, game repo onboarding |

### 3.2 Service boundaries

| | `workreg` | `unityval` | `hub` |
|---|---|---|---|
| **Owns** | Participants, tasks, scopes, conflicts, task state, write-holds, questions, commit info, approvals, commits, **waiting for agents** | Editor priority, Editor lock, rounds, turns, compile and setup results, turn reports, evidence | Terminal sessions, issue→session assignment, GitHub sync, UI, agent activity display, metrics, remote auth |
| **Depends on** | git, file system | `workreg` API, Unity CLI | `workreg` API, `unityval` API, GitHub API, pseudo-terminals |
| **Called by** | agents, humans, `unityval`, `hub` | agents, humans, `hub` | hub clients (`hub-web` now; a native client may follow) |
| **Knows nothing about** | Unity, rounds, turns, GitHub, the hub, terminals | git, GitHub, the hub, terminals, commit format | How coordination decisions are made; it only shows state and sends human actions |
| **Never does** | Talk to Unity; decide whether work passes | Write to git; store task state itself; wake agents | Wake or prompt agents; change service state except through the same API calls a human could make with the CLI; store coordination data |

Consequences:
- Every hub action is one call to a public `workreg` or `unityval` endpoint, and every such action also exists in the CLI. The hub adds no hidden mechanics.
- `workreg` is general-purpose. Its concepts (task, scope, hold, approval) contain nothing Unity-specific, so it could coordinate a non-Unity project.
- `unityval` is the only Unity-specific service. It uses `workreg` to read members, set holds and move task state.
- Services keep working when the hub is restarted. The hub catches up by replaying event streams.

### 3.3 Repository layout

There is one monorepo, `unity-orchestration`, containing separate, independently built and run deliverables. Code is not shared between `workreg` and `unityval`. They share only `contracts/`.

```
unity-orchestration/
  contracts/          OpenAPI specs + event schemas (the only shared code surface)
  workreg/            Go module → workreg.exe
  unityval/           Go module → unityval.exe
  hub/                Go module → hub.exe (the hub server)
  hub-web/            web client of the hub (React)
  agent-kit/          policy, skills, CLAUDE.md/AGENTS.md templates, hooks, install script
  docs/findings/      verified Unity CLI and agent CLI behaviour (reference for §5–§6)
  AGENTS.md           rules for agents working on this repository
  HUB-UI-PLAN.md      the hub's user interface design
  PLAN.md             this document
```

agent-kit's install script writes these files into a game repository (S10):

```
<game>/
  orchestration.yaml           systems map and policies (§3.6)
  CLAUDE.md, AGENTS.md         generated from agent-kit
  .claude/settings.json        Claude Code hooks + permission rules
  .codex/hooks.json            Codex hooks
  .claude/skills/, .agents/skills/   skills for Claude Code and Codex
  .github/ISSUE_TEMPLATE/task.yml
```

### 3.4 Topology

```
 hub clients: hub-web in a browser (local, or remote via Tailscale); a native client later
        │ hub API: REST + one WebSocket (contracts/hub.openapi.yaml)
 ┌──────▼────────────────────────────────┐
 │ hub :7400  (management)               │──── GitHub (REST)
 │ pseudo-terminals: claude / codex / sh │
 └──┬──────────────┬─────────────────────┘
    │ REST + SSE   │ REST + SSE            (hub → services only; never the reverse)
 ┌──▼───────┐   ┌──▼────────┐  unity command   ┌──────────────────────────┐
 │ workreg  │◄──┤ unityval  ├─────────────────►│ Unity Editor (one)       │
 │ :7410    │   │ :7420     │  (Unity CLI)     │  + com.unity.pipeline    │
 └──▲───────┘   └──▲────────┘                  └────────────┬─────────────┘
    │ CLI          │ CLI                                    │ imports on recompile
 ┌──┴──────────────┴───┐                                    │
 │ agents + humans     │── edit files ──► shared game working tree (git)
 └─────────────────────┘
```

**Editor access path:** `unityval` runs `unity command <name> --project-path <game> --format json`, which reaches the Pipeline Editor server (ports 7800–7849). Only `unityval` drives the Editor, except an agent during its own turn (§5.6).

### 3.5 Data ownership

Each fact has exactly one owner (see §3.2). Everyone else reads it through the owner's API or events.

| Data | Owner |
|---|---|
| Issues, backlog, priorities, Project fields, discussion | GitHub |
| Participants, tasks, scopes, task state, commit info, approvals, questions, write-holds, history | `workreg` |
| Editor priority, Editor lock, rounds, turns, compile and setup results, turn reports, evidence files | `unityval` |
| Terminal sessions, session↔issue↔task links, added GitHub Projects and their column mappings, GitHub sync position, agent conversation IDs, observed agent activity, metric rollups | `hub` |
| Systems map, budgets, round and turn policy, commit types | `orchestration.yaml` in the game repo |
| Code and assets | git working tree |

### 3.6 Shared conventions

- **Network:** every service binds to `127.0.0.1`. Ports are hub 7400, workreg 7410 and unityval 7420, which avoids Pipeline's 7800–7949.
- **REST:** JSON. Errors use the form `{"error":{"code":"...","message":"..."}}`.
- **Events:** each service exposes `GET /events?since=<seq>` as Server-Sent Events, with the envelope `{seq, ts, type, project, task?, data}`. `seq` is persisted, so consumers resume after a restart without losing events.
- **Human-attention events** (e.g. a round is waiting for "Run now", a question was asked, a task is awaiting approval) are marked `attention: true`. The hub shows them. A service can also run an optional `notifyCommand` from `orchestration.yaml` for them, for example to show a desktop notification.
- **CLI:** every command supports `--json` (compact, single line). Exit codes are `0` ok, `1` error and `2` conflict/denied/held. The CLI is a thin REST client, and `serve` runs the service. The CLI finds its service with `--url` or the env `WORKREG_URL` / `UNITYVAL_URL`, defaulting to the local port.
- **Identity:** the participant ID comes from env `ORCH_ID` (`human:<name>`, `claude:<n>`, `codex:<n>`) or `--as`. The hub sets it for the sessions it launches. Services call other services as `service:<name>` (e.g. `unityval` as `service:unityval`). A participant is registered the first time it is used.
- **Persistence:** SQLite in WAL mode (Go: `modernc.org/sqlite`, no cgo). Every service has its own database and an append-only `events` table. No service reads another service's database. Each service keeps its database in the per-user application data folder (`%LOCALAPPDATA%\unity-orchestration\` on Windows), overridable with `--data`; the game repo holds only configuration. A service finds the game repo with `serve --repo <path>`.
- **Contracts:** OpenAPI files in `contracts/` are written in S03, before any code. The Go services generate their server types and interfaces, and the client their CLI uses, from them with `oapi-codegen` (generated code is committed; CI fails if it differs from the contract). The hub server generates its `workreg` and `unityval` clients the same way, and `hub-web` generates its TypeScript types from `contracts/hub.openapi.yaml`.
- **Go services:** standard library `net/http`, `log/slog` and `flag`; `go.yaml.in/yaml/v3` for `orchestration.yaml`; `github.com/bmatcuk/doublestar/v4` for scope globs; git through the `git` command. Domain rules (state machines, conflicts, the barrier, turns, error attribution) are plain functions without I/O.
- **`orchestration.yaml`** (each service reads only its own sections):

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
unityval:
  projectPath: .
  importedRoots: [Assets, Packages, ProjectSettings]
  priority: agents             # default; changed at runtime (§5.4)
  noticeSeconds: 10            # heads-up before an automatic round in agent priority
  round:   { attentionAfterMinutes: 45 }
  turn:    { maxMinutes: 20 }
  budget:  { maxFailedRoundsPerTask: 3 }
  results: { maxDiagnosticLinesPerTask: 20 }
  notifyCommand: ""            # optional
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

### 4.2 Round (owned by `unityval`)

`open → [waiting-run] → compiling → setup → turns → closed`. Any state can move to `aborted`. `waiting-run` happens only under user priority (§5.4). Only one round is active at a time.

### 4.3 Editor (owned by `unityval`)

- **Priority setting:** `user` | `agents`. It is persisted and changed with `unityval priority` or from the hub.
- **Lock:** `idle` | `round:<id>`. Only `unityval` takes it. The current turn is part of the round.

### 4.4 Agent session activity (observed by `hub`, display only)

`starting`, `working`, `idle`, `needs-permission`, `exited` or `crashed`. It comes from hook events and PTY process state. It is used only for dashboards and metrics and never drives coordination.

---

## 5. Workflow and policies

### 5.1 Agent workflow

This is the shared policy. CLAUDE.md, AGENTS.md and the skills are generated from it.

0. **At the start of every turn on a task,** run `workreg list --mine` to pick up any rejection or answer that arrived while you were not waiting.
1. **Read the issue**: `gh issue view <N>`, including the acceptance criteria and "How to test".
2. **Claim it**: `workreg claim --issue N --systems ... [--paths ...]`. Exit code 2 means a conflict: stop, report it with `workreg blocker`, and do not work around it.
3. **Implement the whole task.** Run `workreg scope add` before touching any path outside your scope.
   - Code: edit `.cs` files on disk.
   - Scenes, prefabs, ScriptableObjects and other assets: never hand-edit their YAML. Write an idempotent setup script instead (§5.6).
   - Outside your turn, Unity commands are **read-only**: `unity status`, `unity command editor status`, `unity command` (listing), and `unity command script eval` for read-only inspection.
   - Never switch, rebase, stash, reset, commit or push in git.
4. **Self-check statically.** Read every API you call, check references, leave no TODOs and cover every acceptance criterion. Write Test Framework tests only when the acceptance criteria ask for them.
5. **Describe and declare ready:**
   ```
   workreg describe T --type feat --summary "Add dash ability" --notes "- Dash on Shift\n- 0.5s cooldown"
   unityval ready T [--setup AgentScripts/<issue>/Setup.cs:Setup.Run]
   ```
6. **Wait** with `workreg wait T` (§5.7).
7. **When the wait returns,** act on its `reason`:
   - `testing`: it is your turn; test your own behaviour (§5.6), then end the turn with `unityval done T --passed|--failed --report "..." [--evidence <files>]`. After a failed turn, fix and declare ready again; after a passed turn, wait again for approval.
   - `failed`: read `unityval result T` (compile or setup errors) or the rejection feedback, fix only what is reported, and declare ready again. Once the retry budget is used up, add `--reason` to `ready` (§5.9).
   - `answered`: continue. `done` or `released`: stop.
8. **Questions** go through `workreg blocker T --question "..."`, then wait the same way.
9. **Never commit or release yourself.** A human approves the task, and approval commits it (§5.8).

### 5.2 Scopes and conflicts (`workreg`)

- A scope is a set of path globs, each with a mode: `write`, `exclusive` or `read`. Systems expand to globs through `orchestration.yaml`. `.meta` files follow their asset, paths that match `exclusive` patterns are always exclusive, and paths compare case-insensitively.
- **Conflict rules:** two `write` globs that overlap conflict. `exclusive` conflicts with any write. `read` never conflicts; overlapping holders are only shown as watchers. Globs are treated as overlapping if the literal prefix of one is a prefix of the other's. This is conservative, and false positives are acceptable.
- Claims and scope additions are atomic (one SQLite transaction). A conflict returns exit code 2 with the holders and their issues. A human resolves it by overriding (`--force`), waiting or re-splitting the issue.
- **Human-only actions:** only `human:` participants may force a claim or scope change, answer a question, approve, reject or recover a task; `workreg` refuses these from agents and services.
- **Scope audit**, which runs on `describe` and is also available as `workreg audit`: changed files from `git status` are matched against active scopes. Files changed in another task's scope are reported as conflicts. Unowned changed files are attributed using the PostToolUse edit records (§6.5) where they exist; otherwise they are reported as "unattributed".
- **Owner of a path:** the task whose write scope contains it. Write scopes cannot overlap, so a path has at most one owner (`workreg owner <path>`).
- **Write-holds** are generic: any client can place a hold on a set of paths with a reason, a time limit and a list of exempt tasks. `workreg hold-check <path>`, which agent hooks call, refuses a write to a held path unless the path's owner is exempt; a path no task owns is refused while held. `unityval` is the client that uses holds (§5.3).
- **Stale claims:** a claim is flagged when nothing has changed in its scope for `staleAfterHours` (no state change and no file mtime change). A human recovers stale claims with `workreg recover`.
- **Releasing an unfinished task** reverts its changed files by default; the human can choose to keep them.

### 5.3 Rounds and write-hold (`unityval`)

When the Editor recompiles, it sees every file on disk. So a round compiles only when no member has unfinished work.

- A round **opens** when a task declares ready and no round is open. When a round closes, the next one opens at once if any task is `awaiting-test`.
- **Membership is fixed when the round opens.** Members are every `workreg` task in `implementing`, `blocked`, `failed` or `awaiting-test` whose write scope touches `importedRoots`. Members that release leave the round.
- **Barrier:** the round compiles only when every member is `awaiting-test`. There is no timeout. After `attentionAfterMinutes`, an attention event names the members still being waited for; a human may wait, answer a question or release a task.
- **Write-hold:** when the round opens, `unityval` places a hold on `importedRoots` that exempts the round's members. A task claimed after that may read and plan, but may not write there until the round has compiled and run its setup scripts. It belongs to the next round. The hold is enforced by a PreToolUse hook in both Claude Code and Codex (§6.5).

### 5.4 Editor priority and access (`unityval`)

There is a single setting, `priority`. Change it with `unityval priority user|agents` or with the switch in the hub header.

| | **`user` priority** | **`agents` priority** (default) |
|---|---|---|
| Use when | You are doing something in the Editor that must not be interrupted | You are working on other things (art, sound, design) or are away |
| When the barrier is met | The round waits in `waiting-run` and emits **one** attention event ("Round 12: 3 tasks ready"). Nothing runs until a human runs `unityval round run` or clicks "Run now" in the hub | It starts after a `noticeSeconds` heads-up event, even if you are using the Editor (recompile, Play Mode and domain reload will happen) |
| Your Editor | Never touched by automation | Used by `unityval` and by agents in their turns while the round runs |

Applies to both modes:
- **Switching to `user` during a round:** the round stops at the next safe boundary (after setup or between turns). Members that have not had their turn go back to `awaiting-test`.
- **Emergency stop** (`unityval round abort --now`): ends the current turn, stops Play Mode and any MPPM scenario, releases the lock and returns members that have not finished a turn to `awaiting-test`.
- **Before each round:** `unityval` runs `editor set_auto_tick --enabled true` (needed when the Editor is not focused; lost when the Editor restarts) and checks `editor status`. If `autoRefresh` is not `disabled`, it emits an attention event. If the call exits 18, a modal dialog is open: the round waits and emits an attention event with the dialog's title, message and buttons. The CLI cannot click dialogs.
- **Editor not reachable:** for example in Safe Mode after a restart with compile errors. `unity status` then reports the Editor running but its Pipeline server unreachable (`STATUS_PIPELINE_LOAD_PENDING`); it does not name Safe Mode. The round is aborted with an attention event; a human fixes it and restarts Unity. Rule: never restart the Editor while a round is open.
- `unityval` never kills or restarts Unity.

### 5.5 Compilation (`unityval`)

1. Take the lock (`round:R`) according to §5.4.
2. `unity command script recompile`, then poll `script recompile_status` until it reports `completed` or `up_to_date`. Connection errors during the domain reload are expected. Recompile refreshes the whole Asset Database, so it also imports changed scenes and assets. Auto-refresh stays off between rounds through the machine-wide Auto Refresh preference (checked in §5.4).
3. Read `failed` and the `errors` array (`path(line,col): error ...`), not `compilationFailed`, which can lag.
4. Attribute each error by its file path to the owner of that scope, which `unityval` looks up in `workreg`. Errors with no owner emit an attention event and go to all members.
5. On failure: each owner gets only its own errors (at most `maxDiagnosticLinesPerTask` lines, with the full output saved to disk), and its task is moved to `failed` in `workreg`. The other members stay `awaiting-test` and are not woken. The round closes (§5.3).

Known consequence: if a human recompiles by hand in the Editor, it also imports agents' unfinished code. This is accepted.

### 5.6 Setup scripts and turns (`unityval`)

- **Setup scripts** are how agents change scenes, prefabs and assets persistently without touching YAML. A script is a static C# entry point in `AgentScripts/<issue>/` (outside `Assets/`, so writing it triggers no import). After the compile, `unityval` runs each member's script with `unity command script run --file ... --entry ...`, one at a time. A script may use the newly compiled types and must save what it changes. Scripts must be **idempotent**, because a round can rerun them. The assets they modify must be in the task's exclusive scope. A failing script fails only its own task. Scripts are committed together with their task.
- After setup, `unityval` lifts the round's write-hold in `workreg`.
- **Turns** go one at a time, in the order the members declared ready. `unityval` moves the task to `testing` in `workreg`, which wakes its agent with `testing`.
- **During its turn** an agent tests only its own task's behaviour. It may use any Unity command and change anything live (`script eval`, method reload, inspector values, Play Mode, MPPM scenarios, profiling, screenshots), but it never recompiles or refreshes the Asset Database. It starts and stops Play Mode itself. Unsaved changes are discarded when the turn ends; anything meant to persist goes into code or a setup script.
- **A turn ends** with `unityval done T --passed|--failed --report "..." [--evidence <files>]`. `unityval` stores the report and evidence and moves the task to `awaiting-approval` or `failed`. A turn that exceeds `turn.maxMinutes` ends as failed.
- **Between turns** `unityval` stops Play Mode and any MPPM scenario, discards unsaved scene changes and reopens the scene that was open before the turn.
- **After its turn** an agent may keep working. Its edits are not imported until the next round's compile.
- The round closes after the last turn.

### 5.7 Waiting (`workreg`)

An agent uses credits only while it is taking a turn of its CLI. After declaring ready or asking a question, it waits with **`workreg wait T`**. That command holds a long-poll connection to `workreg` (`GET /tasks/:id/wait`) and reconnects on its own if the service restarts. It returns compact JSON `{reason, next}` as soon as the task needs its agent:

| `reason` | Trigger | `next` |
|---|---|---|
| `testing` | The task moved to `testing` (set by `unityval`) | What to test: the issue's "How to test" |
| `failed` | Compile or setup errors (set by `unityval`), or a human rejected the task | `unityval result T` or the feedback text |
| `answered` | Someone other than the owner unblocked the task, usually answering its question | The answer text, or that it may continue |
| `done` / `released` | Approved and committed, or released | Stop |

The agent starts `workreg wait T` and ends its turn while it runs, so waiting costs nothing; the agent takes one short turn when the wait returns. This covers the whole task lifetime, including turns, approval and rejection.
- **Claude Code:** the agent starts the wait as a background command (`run_in_background`). Claude Code wakes the agent when the command exits.
- **Codex:** a command keeps running after the turn ends, but its exit does not wake the agent. So when `CODEX_THREAD_ID` is set, `workreg wait` itself wakes the agent on return with `codex queue --thread <id> --message <result>`.

`unityval` never contacts agents: it only changes task state in `workreg`, and `workreg wait` returns because of that change.

### 5.8 Approval and commits (`workreg`)

- In `awaiting-approval`, a human reviews the task: the diff of its files, the agent's summary and notes, and its turn report and evidence (by asking the agent in its terminal, or with `workreg show T` + `unityval result T` in a shell), then approves or rejects in the agent's window or a shell session (`HUB-UI-PLAN.md` §5.5). Several tasks can be approved at once from a shell.
- **Approve** (`workreg approve T`, or the hub button that calls it): `workreg` stages exactly the task's changed files (pathspec from the scope audit), commits with the standard message below, and releases the scope (`done`). Commits run one at a time.
- **Reject** (`workreg reject T --feedback "..."`): the task becomes `failed`, and the agent's `workreg wait` returns with the feedback.
- Human-owned tasks may use the same flow, or the human commits by hand.
- **Push** is done by a human at any time. **Pull** happens only when no round is compiling or in turns (`unityval status`). Git refuses changes that would overwrite dirty files, and the next round imports what was pulled.

**Commit message format**, built by `workreg` from `describe` and approval data, so that no model call is needed:

```
<type>(<system>): <summary> (#<issue>)

<notes: 1–5 bullet lines>

Issue: #<issue>
Task: <task-id>
Agent: <participant-id>
Tested: <test reference passed by unityval>
Approved-by: <human-participant-id>
```

- `type` is one of `workreg.commit.types`.
- `system` is the task's primary system; a task claimed only by paths has none, and its subject omits `(<system>)`.
- `summary` is imperative and at most 72 characters (`describe` rejects longer ones).
- The test reference is an opaque string that `unityval` attaches when it moves the task to `awaiting-approval` (e.g. `round 12, turn 2`). `workreg` does not interpret it.

### 5.9 Retry budget and credit rules (`unityval`)

- Failed compiles, setup scripts and turns count against a task. After `maxFailedRoundsPerTask` failures, `ready` requires `--reason` (what changed and why it should pass now). At twice the budget, `unityval` moves the task to `blocked` with a question for a human.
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

### 6.2 `unityval`

| CLI | REST |
|---|---|
| `serve [--fake-editor]` | — |
| `ready T [--setup] [--reason]` / `cancel T` | `POST /tasks/:task/ready`, `DELETE /tasks/:task/ready` |
| `done T --passed\|--failed --report [--evidence]` | `POST /turns/current/done` |
| `turn end` (human; ends the current turn as failed) | `POST /turns/current/end` |
| `result T [--full]` | `GET /tasks/:task/result` (compile and setup errors, turn report) |
| `turn-check <command>` | `GET /turns/check?participant=&command=` (for hooks) |
| `status` | `GET /status` (round, members and readiness, who the barrier waits for, current turn and queue, lock, priority, Editor health) |
| `priority user\|agents` | `PUT /priority` |
| `round show\|run\|abort [--now]` | `GET /rounds/current`, `POST /rounds/current/{run,abort}` |
| `history` | `GET /rounds`, `GET /events` |
| — | `GET /evidence/:file` |

`--fake-editor` swaps the Unity CLI adapter for a simulator with configurable compile errors, setup results, Play Mode, turn cleanup, dialogs and delays, so that `unityval` and the hub can be developed and tested without Unity.

### 6.3 Unity integration (`unityval` adapter)

Verified with Unity CLI 1.1.0 and Pipeline 1.0.1; details and timings in `docs/findings/unity.md`.

| Need | Command | Behaviour |
|---|---|---|
| Health, dialogs | `editor status`, `unity status` | Dialog: exit 18 with title, message and buttons. Safe Mode: only seen as "running, server unreachable" |
| Unfocused operation | `editor set_auto_tick --enabled true` | Survives domain reloads, not restarts |
| Compile | `script recompile` + `script recompile_status` (`failed`, `errors`) | Picks up new and changed files with auto-refresh off; 10–16 s for a change |
| Auto-refresh off | Auto Refresh preference (`kAutoRefreshMode` = 0), read as `editor status` `autoRefresh` | Holds across reloads and restarts |
| Setup scripts | `script run --file --entry` | Sees newly compiled types; saves scenes and prefabs |
| Turn cleanup | `editor.playmode stop`, `editor.playmode stop_scenario`, reopen the scene with `script eval` | Unsaved scene changes stay in memory until the scene is reopened from disk |
| Concurrency | — | Commands run one at a time; read-only calls answer during rounds; an agent's `test run` in its own turn is allowed |

### 6.4 `hub`

- **The hub server holds all behaviour; clients are presentation only.** Every human action in a client is one hub API call, and a terminal is a byte stream the client renders. A native client (Tauri) can be added later without changing the server.
- **Server stack:** Go (§3.6), `go-pty` for pseudo-terminals (Windows ConPTY), `go-github` for issues and Projects (GitHub's REST API covers Projects v2), SQLite, a WebSocket library. On Windows the server restores normal Ctrl+C handling at startup, because terminals inherit an "ignore Ctrl+C" setting from a parent that has one.
- **Web client stack (`hub-web`):** React + Vite + Blueprint.js, TanStack Query, xterm.js. Its interface follows `HUB-UI-PLAN.md`; windows, workspaces and layouts are client state and never reach the server.
- **Features:**
  - **Sessions:** agent sessions (Claude Code or Codex, with or without an issue) and shell sessions (a plain terminal running as the signed-in user, `ORCH_ID` = their `human:` ID). The API creates, renames and kills sessions; everything else, such as interrupting an agent, is typed into its terminal.
    - Sessions belong to the hub server: closing, reloading or reconnecting a client never affects them. They end when the hub server stops; on its next start, a session still recorded as running is marked crashed.
    - An agent session's participant ID is `claude:<n>` or `codex:<n>`, where `n` is the session's number, never reused.
    - A session has one terminal size, set by the most recent window showing it to be resized or activated. Windows take their size from the layout grid, so other windows showing the same session keep their own size.
    - The server keeps the newest output of each session, up to the scrollback setting, and replays it to a client that subscribes.
    - A shell session runs the shell chosen when it is started, from the shells the hub finds on its machine (on Windows: Windows PowerShell, PowerShell 7, Command Prompt, Git Bash, WSL), or else the default shell setting.
  - **Settings:** stored in the hub's database and changed from the Settings page: the owner's `human:` ID (also `hub serve --owner`), the scrollback size and the default shell.
  - **Approval in a window:** Approve and Reject call `workreg` as the signed-in user (`HUB-UI-PLAN.md` §5.5).
  - **Work tab:** the hub's `/workreg/...` operations, one per human `workreg` CLI command. Each makes one call to the `workreg` endpoint at the same path, as the signed-in user where `workreg` needs a participant, and returns its answer unchanged. Agent and hook endpoints (`wait`, `record-edit`, `hold-check`, placing and lifting holds) have no hub operation.
  - **Task assignment:** start a session for an issue (or reuse an idle one), with cwd set to the game repo, env `ORCH_ID` and `ORCH_SESSION`, Codex started with `--sandbox danger-full-access` (inside its sandbox neither `unity` nor `codex queue` works without an approval prompt), and a one-line first prompt: *"Work on issue #N following CLAUDE.md/AGENTS.md."* This is the only time the hub sends text to an agent; after that, only humans type into terminals.
    - A new session gets the prompt as its CLI's first-prompt argument, since one-time prompts take the first keystrokes typed (`docs/findings/agents.md`). An idle session gets it typed into its terminal, Enter sent separately.
    - A session is idle when it is a running agent session whose task for the issue the hub last assigned it (same issue, owned by its participant) is `done` or `released`. Sessions the hub never assigned an issue are never reused.
  - **GitHub:** the game repo's `origin` repository, and the GitHub Projects added to the hub, chosen from those GitHub lists for the user and their organizations. The hub works with none. It authenticates with the `gh` token (`GH_TOKEN`, `GITHUB_TOKEN` or `gh auth token`, with the `project` scope), so its GitHub changes appear as that user. It reads, creates and edits issues and their column in a Project.
    - **Columns:** each added Project has its own settings in the hub's database: the single-select field that holds its columns, and for each task state the column (option ID) its issues move to. A state not mapped leaves the column alone; nothing is matched by name.
    - **Sync:** the hub follows `workreg` events from a cursor it saves after each applied batch, reads each changed task, sets or clears its issue's `blocked` label, and moves the issue to the mapped column in every added Project that holds it; it never adds an issue to a Project. Writes set the current state, so replaying events is harmless; after a restart it resumes from the cursor. A column edited on GitHub is overwritten at the task's next event; of two tasks on one issue, the one changed last decides. A mapping changed in the hub applies from each task's next event. A mapped field or column deleted on GitHub stops the sync, with an error naming the Project, until the mapping is fixed.
    - **Completion comment:** when a task is `done`, the hub comments once on its issue (owner, task, short commit hash, summary), marked so a replay does not repeat it. It does not close the issue; a Project workflow can.
  - **Interface:** windows, sidebar pages and the toolbar as defined in `HUB-UI-PLAN.md`.
  - **Remote access.**
- **Server modules:** `sessions`, `github`, `services` (typed clients + SSE fan-in), `activity`, `metrics`, `auth`.
- **Client transport:** REST for queries and commands, plus one WebSocket for terminal streams and pushed events, both described in `contracts/hub.openapi.yaml`. The server sends terminals' raw output and keeps recent output to replay when a client reconnects; it never interprets terminal output.
- **Auth:** in local mode the hub binds to localhost and needs no login; the signed-in user is the owner, whose `human:` participant ID is a hub setting. In remote mode, Tailscale Serve proxies the hub and the user comes from the `Tailscale-User-Login` header, checked against an allowlist. Roles are `owner`, `collaborator` (terminals, issues, approvals) and `viewer`. Terminal input, launching processes, approvals and Editor controls need `owner` or `collaborator`.

### 6.5 `agent-kit`

- `policy.md` holds the §5.1 text and is the single source.
- The CLAUDE.md/AGENTS.md templates and the two skills (`workreg`, `unityval`) are generated from it, with the waiting method per CLI (§5.7).
- Coordination hooks, in both Claude Code and Codex (the human trusts each Codex hook once with `/hooks`):
  - PreToolUse on file writes (Claude Code `Write|Edit|MultiEdit|NotebookEdit`, Codex `apply_patch`) → `workreg hold-check`. Writes made through shell commands are not caught; the scope audit (§5.2) reports them.
  - PreToolUse on shell commands that call `unity` → `unityval turn-check`: read-only commands are always allowed, Editor-driving commands only during the agent's own turn, and recompile or refresh never.
  - PostToolUse → `workreg record-edit`, which records edited paths with the participant.
- Observation hooks (to the hub, for dashboards and metrics only): Stop/Notification → `POST hub /api/agent-events`. These do nothing if the hub is not reachable.
- Claude Code permission rules deny the forbidden git commands from §5.1 and `unity` recompile commands with infix wildcards (`Bash(unity *script recompile*)`), and deny the PowerShell tool, so Bash is the only shell.
- **Install script:** onboards a game repo by writing the files in §3.3 (`orchestration.yaml` from a template, leaving only the systems map to fill in) and creating the GitHub labels and Project fields (§7).

---

## 7. GitHub configuration

- **Columns:** the team's own, in any single-select field; each Project's settings in the hub map task states to them (§6.4).
- **Fields:** Priority (P0–P3), Execution owner (Human / Claude / Codex / Any), Complexity (S / M / L).
- **Systems:** labels `sys:<name>` (multi-valued). They seed `workreg claim --systems`.
- **Dependencies:** GitHub's built-in "blocked by" relationships and sub-issues.
- **Issue form** `task.yml`: Objective · Scope (systems/paths) · Requirements · Acceptance criteria (checklist) · How to test (what the agent checks in its turn) · Dependencies · Context.
- Terminal sessions and process state stay out of GitHub.

---

## 8. Milestones and parallel work

| Milestone | Sessions | Definition of done |
|---|---|---|
| **M0 Ground truth** | S01–S03 | Unity CLI and agent-CLI behaviour verified; repository skeleton and contracts written. |
| **M1 Coordinated agents** | S04–S10 | A game repo is onboarded by the install script. From the hub: assign 3 issues to 3 agent terminals; the agents claim, detect a deliberate overlap, report it, and wait without model calls; active work is visible live. |
| **M2 Batched testing with approval** | S11–S17 | 3 agents declare ready and wait without model calls; their changes compile together once; each agent tests its own behaviour in its turn, under both priority modes; only owners of compile or setup errors are woken with `failed`; approved tasks are committed in the standard format; everything is visible and controllable in the hub. |
| **M3 Remote and measured** | S18–S20 | Metrics show the §1 criteria; a collaborator works remotely; one week-long trial is completed on the real game. |

**Parallel work.** Each session's **Depends** line is authoritative; any sessions whose dependencies are met can run at the same time. The hub's tests use fake services and the hub shows a missing service as unreachable, so the service and hub tracks don't block each other. Typical groups:
- S04 ‖ S06 (after S03)
- S05 ‖ S07 ‖ S09
- S11–S13 ‖ S08, S10
- S14 ‖ S15
- S18 ‖ S19

---

## 9. Sessions

Format: **Depends** · **Build** · **Done when**.

### M0 — Ground truth

**S01 · Unity CLI verification** — done. Results are in §5.4–§5.6 and §6.3; reference in `docs/findings/unity.md`.

**S02 · Agent CLI verification** — done. Results are in §5.7 and §6.4–§6.5; reference and sample hooks in `docs/findings/`.

**S03 · Contracts and Go skeletons**
- **Depends:** —
- **Build:**
  - Full OpenAPI contracts and event schemas for `workreg` and `unityval` (§6.1–6.2), with a lint CI.
  - Go module skeletons for `workreg` and `unityval` (§3.3, §3.6), with format, vet and test CI per module.
- **Done when:** the contracts pass linting and respect §3.2 (no endpoint gives one service another's responsibility); CI passes for the contracts and each Go module.

### M1 — Coordinated agents

**S04 · workreg core**
- **Depends:** S03
- **Build:** Go service and CLI, SQLite schema, participants, claim/release/status/list/show/history, the task state machine (§4.1), REST and SSE events, its `orchestration.yaml` section.
- **Done when:** the implementation matches the contract; state survives restarts; invalid transitions are rejected; integration tests cover each endpoint.

**S05 · workreg scopes, holds, waiting and commits**
- **Depends:** S04
- **Build:** scopes and conflict rules (§5.2), atomic claims, overrides, generic write-holds and `hold-check`, scope audit, stale detection, `recover`, release with file revert, blockers and questions (§5.10), `wait` with long-poll, reconnect and the Codex wake (§5.7), `describe`, and approve/reject with commit building and serialized git operations (§5.8).
- **Done when:**
  - Concurrent-claim tests prove atomicity, and table-driven tests cover every conflict rule.
  - `wait` returns within 1 s of the triggering transition and survives a service restart.
  - `approve` commits exactly the task's files, with the exact message format, in a dirty shared tree.
  - `release` reverts exactly the task's changed files unless `--keep-files` is given.

**S06 · Hub foundation and UI design**
- **Depends:** S03
- **Build:** `contracts/hub.openapi.yaml`; the `hub/` server skeleton (§6.4): following each service's event stream, fan-in to one client WebSocket, service health; the `hub-web/` skeleton with its types generated from the hub contract, and the app shell from `HUB-UI-PLAN.md` §2–§4 and §11 (top bar with workspace tabs and service health, toolbar, sidebar toggle, empty window panel, theme variables); lint/test CI for both.
- **Done when:** the hub shows live events from the running services, shows a missing service as unreachable, and recovers when a service restarts. Automated tests use fake services; mock servers generated from the contracts cannot stream live events.

**S07 · Sessions and windows**
- **Depends:** S06
- **Build:** the hub's SQLite database; agent and shell sessions in the hub server (create, rename, kill), independent of clients, with scrollback replay; settings (owner ID, scrollback size, default shell) and the shells found on the hub's machine; in `hub-web`, the window panel of `HUB-UI-PLAN.md` §5 with the terminal view (xterm.js): layout grid, resizing, moving, minimizing, hide others, workspaces, selection, the Sessions and Settings sidebar pages, the saved layout, and the appearance of `HUB-UI-PLAN.md` §11. The Task and Stats views are not in S07 and not yet assigned to a session.
- **Done when:** a Claude session keeps running through a browser close and reopen; input, resize and scrollback behave the same as in a native terminal; and every window action in `HUB-UI-PLAN.md` §5 works with the mouse and its shortcut.

**S08 · Work tab**
- **Depends:** S05, S07
- **Build:** the Work tab (`HUB-UI-PLAN.md` §3): active tasks, scopes, conflicts, holds, stale flags and waiting state; human actions (claim, release, recover, override) through the `workreg` API; links from a task to its session's window.
- **Done when:** every human-facing `workreg` CLI action is also available in the UI, and each one maps to exactly one API call.

**S09 · GitHub integration and task assignment**
- **Depends:** S06, S07
- **Build:** auth through the `gh` token; the repository's issues (read, create, edit); adding GitHub Projects and mapping task states to their columns; sync from `workreg` events, with catch-up by replay; completion comments; assigning an issue to a new or idle session (§6.4).
- **Done when:** assigning an issue from the hub starts an agent on it, and its column in each added Project follows the task's state, as mapped, with no manual edits, including after a hub restart.

**S10 · Agent kit v1, onboarding and coordination trial**
- **Depends:** S05, S08, S09
- **Build:** `policy.md`, the workreg skill, CLAUDE.md/AGENTS.md templates, the hold-check and observation hooks, permission rules, the waiting method per CLI, and the install script that onboards a game repo (§6.5).
- **Done when:** onboarding a game repo needs no hand edits besides its systems map, and M1 DoD is met with at least one Claude and one Codex agent, including one question answered while the agent waited without model calls. Registry tool calls per task are counted and recorded.

### M2 — Batched testing with approval

**S11 · unityval core and Editor priority**
- **Depends:** S04
- **Build:** Go service and CLI (§6.2); SQLite; the Unity CLI adapter and the fake editor; Editor lock, priority setting and the pre-round checks (§5.4); attention events and `notifyCommand`; `ready`/`result` with a stubbed pipeline.
- **Done when:** against the fake editor, user priority never runs without `round run`, agent priority runs after the notice, and dialog and unreachable states produce attention events; state survives restarts.

**S12 · Rounds, compilation and setup**
- **Depends:** S05, S11
- **Build:** round lifecycle, fixed membership read from `workreg` and the barrier (§5.3); write-holds through `workreg`; run and abort; compilation, error attribution and failure handling (§5.5); setup scripts (§5.6); task state changes through the `workreg` API only.
- **Done when:**
  - Fake-editor scenarios pass: the barrier waits for the last member; a task claimed after the round opens is write-held until setup ends; a compile failure attributed to one of three tasks; an unattributed error; a failing setup script fails only its task; switching to user priority mid-round.
  - A failing task's `workreg wait` returns, and the others' do not.
  - Against the real Editor, two tasks compile together in one round.

**S13 · Turns**
- **Depends:** S12
- **Build:** the turn queue, waking through `workreg` state, `done` with reports and evidence, `turn-check`, the turn time limit, cleanup between turns, emergency stop and the retry budget (§5.6, §5.9).
- **Done when:** three members get their turns in ready order; a scene change left unsaved in one turn is gone in the next; a turn that exceeds `turn.maxMinutes` ends as failed and the next turn starts; `turn-check` refuses Editor-driving commands outside the agent's turn and recompile always; an emergency stop during Play Mode leaves the Editor usable.

**S14 · Testing tab**
- **Depends:** S08, S13
- **Build:** the Testing tab (`HUB-UI-PLAN.md` §3): the current round with members, readiness and who the barrier waits for; the current turn and queue; "end turn" and the emergency stop; compile and setup results; turn reports and the evidence viewer; history. The priority switch in the toolbar and the "Run now" notification.
- **Done when:** every human-facing `unityval` action is also available in the UI, and each one maps to exactly one API call.

**S15 · Agent activity view**
- **Depends:** S07, S10
- **Build:** `/api/agent-events` ingest from observation hooks, PTY process state, the activity display (§4.4), conversation IDs, crashed and exited sessions shown next to their tasks (a human can then use `recover`).
- **Done when:** each agent's activity and current task are visible live, and stopping the hub has no effect on any agent's work or waiting.

**S16 · Approval and question inbox** — scope to be decided before this session: approval now happens in the agent's window or a shell, and questions in the terminal (`HUB-UI-PLAN.md` §5.5), so what remains of the inbox is open.
- **Depends:** S14
- **Build:** one inbox for `awaiting-approval` tasks and open questions: the diff, summary and notes, turn report and evidence; approve (single and batch), reject with feedback, and answer, all through `workreg`; grouping of attention events into a digest.
- **Done when:** a task goes from declaring ready through its turn and approval to a correctly formatted commit and Done on GitHub, and a rejection resumes the waiting agent, with every action taken in the hub.

**S17 · Agent kit v2 and testing trial**
- **Depends:** S15, S16
- **Build:** the unityval skill (ready, turns, `done`), the turn-check hook, setup-script guidance, policy updates.
- **Done when:** M2 DoD is met on real issues, with at least one failed and one passed turn in each priority mode, with both Claude Code and Codex agents, and including one turn that uses an MPPM scenario.

### M3 — Remote and measured

**S18 · Metrics**
- **Depends:** S17
- **Build:** rollups from service events plus token and model usage per session from the native CLI logs. Measured:
  - Agent active and idle time; tasks per day; task duration.
  - Compile count and duration; round size; turn duration; Editor lock time.
  - Barrier wait, write-hold and approval wait time.
  - Human interruptions; failure and retry rates; token usage.
- **Done when:** each §1 success criterion is a number on the metrics page.

**S19 · Remote access**
- **Depends:** S17
- **Build:** a Tailscale Serve setup document, identity from the header, an allowlist and roles (§6.4), and an audit log of terminal input, process launches, approvals and Editor controls.
- **Done when:** a collaborator on another machine can assign an issue, watch a terminal and approve a task, and a viewer can do none of these.

**S20 · End-to-end trial**
- **Depends:** S18, S19
- **Build:** one week of real development on the game with at least 3 agents and 2 humans, followed by tuning of `orchestration.yaml` defaults and the policy text.
- **Done when:** M3 DoD is met, and a short retrospective lists what to change next.

---

## 10. Open questions and where they are resolved

| Question | Resolved in |
|---|---|
| How are changes and compile errors attributed in a shared tree? | §5.2, tested in S05 and S12 |
| Are barrier wait and write-hold time acceptable costs? | Measured in S18 and S20 |
| Do MPPM clones stay free of unfinished files during a turn? | Checked in S17 |

---

## 11. Out of scope

Do not build any of these unless a demonstrated requirement is recorded in this document first:

- A custom coding agent, terminal emulator, issue tracker or supervisor LLM.
- Coordination logic in the hub (waking agents, deciding rounds or conflicts), or services calling the hub.
- Shared code or a shared database between `workreg` and `unityval`.
- Separate workspaces, worktrees or Editor instances; Unity CLI batch commands (`unity test`/`run`/`build`) for rounds; cloud execution; microservice or container deployment.
- A custom Unity communication layer or MCP server (Unity CLI + Pipeline covers this), or mandatory MCP of any kind.
- A separate UI for `workreg` or `unityval` (the hub is the UI); behaviour in a hub client instead of the hub server; Electron-style wrappers of `hub-web`.
- Automatic commits without human approval.
- A custom test or scenario format (agents test interactively), video recording (until a task needs it), and a custom auth system (Tailscale identity first).
