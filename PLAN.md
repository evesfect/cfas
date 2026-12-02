# unity-orchestration — Implementation Plan

Version 3.1 · 2026-12-01 · Final

---

## 0. How to use this document

- This is the single source of truth. Each fact is stated once; other sections refer to it by number (e.g. "see §5.3").
- Coding agents: read §1–§7 before any session, then only your session in §9.
- **Respect the service boundaries in §3.2.** A change that puts one service's responsibility into another is a plan change: update this document first.
- Anything not described here is out of scope (§11).
- Ports, endpoints, file names and command names are defaults. The verification sessions (S01–S02) can change them; when they do, update this document.

---

## 1. Goal

Several coding agents (Claude Code, Codex CLI) and humans work at the same time in **one Unity project, with one running Unity Editor, on one PC**. Each agent implements a whole task and then waits **without making model calls**. The changes are compiled and tested together in batches inside that Editor. A human approves each finished task before it is committed. Humans assign, oversee, approve and analyse all of this from one web app, the hub.

**Success criteria (measured in S21):**
1. At least 3 agents work at the same time on separate issues, with no file conflicts that need fixing by hand.
2. No model calls happen while a task waits for validation.
3. There are fewer than 1 Editor compilation per completed task, which shows that batching works.
4. Automation follows the Editor priority setting (§5.4) every time.
5. Every commit follows the commit format (§5.8) and was approved by a human.

---

## 2. Principles

1. **One workspace.** One git working tree, one Unity project, one running Unity Editor. No worktrees, copies or second Editor instances.
2. **Clear service boundaries.** Each service owns one concern and its own data, and talks to the others only through their public APIs (§3.2).
3. **The hub manages; the services orchestrate.** The hub is where humans assign tasks, watch work, approve and analyse. Coordination mechanics (claims, conflicts, rounds, waiting and waking agents) live entirely in `workreg` and `unityval`, and no service calls the hub.
4. **Unity access goes through Unity CLI.** Automation talks to the running Editor only through the official Unity CLI (`unity`) and the project's Unity Pipeline package (`com.unity.pipeline`). Custom C# is added only as `[CliCommand]` tools, for gaps the Pipeline package does not cover (§6.3).
5. **Local execution.** Agents, services and Unity run on the development PC. Remote access only connects to that PC.
6. **Deterministic coordination.** No supervisor LLM, no LLM conflict checks, and no agent polling loops.
7. **Implement fully, then validate.** Agents never compile, run tests or enter Play Mode themselves. They submit their work to `unityval`.
8. **Humans decide.** A task is done and committed only after a human approves it. The human chooses who has priority in the Editor (§5.4).
9. **Reuse before building.** Use Unity CLI + Pipeline, the native agent CLIs, GitHub Projects, node-pty, xterm.js and Unity Test Framework.
10. **Visible from day one.** Each service is built together with its hub view, so it can be tested and watched in the browser.
11. **Accepted risks.** In a shared tree, one agent can break compilation for everyone. Semantic conflicts cannot always be detected, and participants have to cooperate.

---

## 3. Architecture

### 3.1 Components

| Component | Kind | Language | One-line concern |
|---|---|---|---|
| `workreg` | Service + CLI, single executable | Go | **Work coordination:** who works on what, task state, waiting, approval, commits |
| `unityval` | Service + CLI, single executable | Go | **Editor use:** when and how the one Editor compiles, sets up and tests |
| `unity-extensions` | Unity package of `[CliCommand]` tools | C# | Editor operations that Unity Pipeline lacks: one tool (§6.3). |
| `hub` | Web app (Node backend + React frontend) | TypeScript | **Management:** terminals, task assignment, GitHub, dashboards, approvals, Editor controls, metrics, remote access |
| `agent-kit` | Configuration files | Markdown / JSON / scripts | Shared policy, skills, CLAUDE.md / AGENTS.md templates, hooks, permission rules |

### 3.2 Service boundaries

| | `workreg` | `unityval` | `hub` |
|---|---|---|---|
| **Owns** | Participants, tasks, scopes, conflicts, task state, write-holds, questions, commit info, approvals, commits, **waiting for agents** | Editor priority, Editor lock, rounds, compile/setup/test execution, results, evidence | Terminal sessions, issue→session assignment, GitHub sync, UI, agent activity display, metrics, remote auth |
| **Depends on** | git, file system | `workreg` API, Unity CLI | `workreg` API, `unityval` API, GitHub API, node-pty |
| **Called by** | agents, humans, `unityval`, `hub` | agents, humans, `hub` | humans (browser) |
| **Knows nothing about** | Unity, rounds, GitHub, the hub, terminals | git, GitHub, the hub, terminals, commit format | How coordination decisions are made; it only shows state and sends human actions |
| **Never does** | Talk to Unity; decide validation | Write to git; store task state itself; wake agents | Wake or prompt agents; change service state except through the same API calls a human could make with the CLI; store coordination data |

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
  unity-extensions/   Unity package (installed into the game via git URL), only if needed
  hub/                server/ (Fastify) + web/ (React)
  agent-kit/          policy, skills, CLAUDE.md/AGENTS.md templates, hooks, install script
  docs/findings/      S01/S02 results
  PLAN.md             this document
```

The game repository gets these files (created in S03):

```
<game>/
  orchestration.yaml           systems map, profiles, policies (§3.6)
  CLAUDE.md, AGENTS.md         generated from agent-kit
  .claude/settings.json        hooks + permission rules
  <skills dirs>                installed by agent-kit (locations confirmed in S02)
  AgentScripts/                setup scripts outside Assets/ (§5.6)
  .github/ISSUE_TEMPLATE/task.yml
```

### 3.4 Topology

```
 Browser (local, or remote via Tailscale)
        │ HTTP + one WebSocket
 ┌──────▼───────────────────────────┐
 │ hub :7400  (management)          │──── GitHub (Octokit REST + GraphQL)
 │ node-pty: claude / codex / shell │
 └──┬──────────────┬────────────────┘
    │ REST + SSE   │ REST + SSE            (hub → services only; never the reverse)
 ┌──▼───────┐   ┌──▼────────┐  unity command   ┌──────────────────────────┐
 │ workreg  │◄──┤ unityval  ├─────────────────►│ Unity Editor (one)       │
 │ :7410    │   │ :7420     │  (Unity CLI)     │  + com.unity.pipeline    │
 └──▲───────┘   └──▲────────┘                  │  + unity-extensions      │
    │ CLI          │ CLI                       └────────────┬─────────────┘
 ┌──┴──────────────┴───┐                                    │ imports on recompile
 │ agents + humans     │── edit files ──► shared game working tree (git)
 └─────────────────────┘
```

**Editor access path:** `unityval` runs `unity command <name> --project-path <game> --format json`, which reaches the Pipeline Editor server (ports 7800–7849). No other component drives the Editor, except agents using the read-only commands allowed in §5.1.

### 3.5 Data ownership

Each fact has exactly one owner (see §3.2). Everyone else reads it through the owner's API or events.

| Data | Owner |
|---|---|
| Issues, backlog, priorities, Project fields, discussion | GitHub |
| Participants, tasks, scopes, task state, commit info, approvals, questions, write-holds, history | `workreg` |
| Editor priority, Editor lock, rounds, compile and test results, evidence files | `unityval` |
| Terminal sessions, session↔issue↔task links, agent conversation IDs, observed agent activity, metric rollups | `hub` |
| Systems map, profiles, budgets, round policy, commit types | `orchestration.yaml` in the game repo |
| Code and assets | git working tree |

### 3.6 Shared conventions

- **Network:** every service binds to `127.0.0.1`. Ports are hub 7400, workreg 7410 and unityval 7420, which avoids Pipeline's 7800–7949.
- **REST:** JSON. Errors use the form `{"error":{"code":"...","message":"..."}}`.
- **Events:** each service exposes `GET /events?since=<seq>` as Server-Sent Events, with the envelope `{seq, ts, type, project, task?, data}`. `seq` is persisted, so consumers resume after a restart without losing events.
- **Human-attention events** (e.g. a round is waiting for "Run now", a question was asked, a task is awaiting approval) are marked `attention: true`. The hub shows them. A service can also run an optional `notifyCommand` from `orchestration.yaml` for them, for example to show a desktop notification.
- **CLI:** every command supports `--json` (compact, single line). Exit codes are `0` ok, `1` error, `2` conflict/denied/held and `3` timeout. The CLI is a thin REST client, and `serve` runs the service.
- **Identity:** the participant ID comes from env `ORCH_ID` (`human:<name>`, `claude:<n>`, `codex:<n>`) or `--as`. The hub sets it for the sessions it launches. A participant is registered the first time it is used.
- **Persistence:** SQLite in WAL mode (Go: `modernc.org/sqlite`, no cgo). Every service has its own database and an append-only `events` table. No service reads another service's database.
- **Contracts:** OpenAPI files in `contracts/` are written in S03, before any code. The hub generates its TypeScript types and mock servers from them.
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
  profiles:
    static:     {}
    compile:    { compile: true }
    edit-tests: { compile: true, tests: editor }
    play-tests: { compile: true, tests: playmode }
    visual:     { compile: true, tests: playmode, capture: screenshots }
  round:   { maxWaitMinutes: 45, autoSealOnTimeout: true }
  budget:  { maxFailedRoundsPerTask: 3 }
  results: { maxDiagnosticLinesPerTask: 20 }
  notifyCommand: ""            # optional
```

---

## 4. State machines

### 4.1 Task (owned by `workreg`)

| State | Meaning | GitHub Status (synced by hub) |
|---|---|---|
| `implementing` | Claimed, being implemented | Implementing |
| `blocked` | Waiting for a person or another task (includes agent questions) | Implementing + label `blocked` |
| `submitted` | Implementation complete, waiting for verification | Awaiting validation |
| `validating` | Being verified | Validating |
| `failed` | Verification or the human requires fixes | Implementing |
| `awaiting-approval` | Verification passed; waiting for a human | Awaiting human review |
| `done` | Approved, committed, scope released | Done |
| `released` | Scope released without completion (abandoned or recovered) | Ready |

Transitions: `implementing ⇄ blocked`, `implementing → submitted → validating → {failed | awaiting-approval}`, `failed → implementing`, `awaiting-approval → {done | failed}`, and any state `→ released`. Entering `submitted` requires commit info (§5.8). A task keeps its scope until `done` or `released`.

### 4.2 Validation round (owned by `unityval`)

`open → sealed → [waiting-run] → compiling → setup → testing → closed`. Any state can move to `aborted`. `waiting-run` happens only under user priority (§5.4). Only one round is active at a time.

### 4.3 Editor (owned by `unityval`)

- **Priority setting:** `user` | `agents`. It is persisted and changed with `unityval priority` or from the hub.
- **Lock:** `idle` | `round:<id>`. Only `unityval` takes it.

### 4.4 Agent session activity (observed by `hub`, display only)

`starting`, `working`, `idle`, `needs-permission`, `exited` or `crashed`. It comes from hook events and PTY process state. It is used only for dashboards and metrics and never drives coordination.

---

## 5. Workflow and policies

### 5.1 Agent workflow

This is the shared policy. CLAUDE.md, AGENTS.md and the skills are generated from it.

0. **At the start of every turn on a task,** run `workreg list --mine` to pick up any rejection or answer that arrived while you were not waiting.
1. **Read the issue**: `gh issue view <N>`, including the acceptance criteria and the Validation field.
2. **Claim it**: `workreg claim --issue N --systems ... [--paths ...]`. Exit code 2 means a conflict: stop, report it with `workreg blocker`, and do not work around it.
3. **Implement the whole task.** Run `workreg scope add` before touching any path outside your scope.
   - Code: edit `.cs` files on disk.
   - Scenes, prefabs, ScriptableObjects and other assets: never hand-edit their YAML. Write an idempotent setup script instead (§5.6).
   - Allowed Unity commands are **read-only**: `unity status`, `unity command editor status`, `unity command test list`, `unity command` (listing), and `unity command script eval` for read-only inspection.
   - Forbidden: `script recompile`, `test run`, `test cancel`, `editor.playmode start`, `script run`, any mutating `script eval`, and `unity test`/`run`/`build`/`recompile`. A `test run` also cancels any test run in progress, including a round's. Never switch, rebase, stash, reset, commit or push in git.
4. **Self-check statically.** Read every API you call, check references, leave no TODOs, cover every acceptance criterion, and write the tests your validation profile requires.
5. **Describe and submit:**
   ```
   workreg describe T --type feat --summary "Add dash ability" --notes "- Dash on Shift\n- 0.5s cooldown"
   unityval submit  T --profile P [--tests <filter>] [--setup AgentScripts/<issue>/Setup.cs:Setup.Run]
   ```
6. **Wait** with `workreg wait T`, using the method for your CLI (§5.7).
7. **When the wait returns,** act on its `reason`: for `failed`, run `unityval result T` (validation) or read the feedback (rejection), fix only what is reported, and resubmit; for `answered`, continue; for `done` or `released`, stop. Once the retry budget is used up, add `--reason` to `submit` (§5.9).
8. **Questions** go through `workreg blocker T --question "..."`, then wait the same way.
9. **Never commit or release yourself.** A human approves the task, and approval commits it (§5.8).

### 5.2 Scopes and conflicts (`workreg`)

- A scope is a set of path globs, each with a mode: `write`, `exclusive` or `read`. Systems expand to globs through `orchestration.yaml`. `.meta` files follow their asset, and paths that match `exclusive` patterns are always exclusive.
- **Conflict rules:** two `write` globs that overlap conflict. `exclusive` conflicts with any write. `read` never conflicts; overlapping holders are only shown as watchers. Globs are treated as overlapping if the literal prefix of one is a prefix of the other's. This is conservative, and false positives are acceptable.
- Claims and scope additions are atomic (one SQLite transaction). A conflict returns exit code 2 with the holders and their issues. A human resolves it by overriding, waiting or re-splitting the issue.
- **Scope audit**, which runs on `describe` and is also available as `workreg audit`: changed files from `git status` are matched against active scopes. Files changed in another task's scope are reported as conflicts. Unowned changed files are attributed using the PostToolUse edit records (§6.5) where they exist; otherwise they are reported as "unattributed".
- **Write-holds** are generic: any client can place a hold on a set of paths with a reason and a time limit. Writes to held paths are refused by `workreg hold-check <path>`, which agent hooks call. `unityval` is the client that uses holds (§5.3).
- **Stale claims:** a claim is flagged when nothing has changed in its scope for `staleAfterHours` (no state change and no file mtime change). A human recovers stale claims with `workreg recover`.

### 5.3 Validation rounds and write-hold (`unityval`)

When the Editor recompiles, it sees every file on disk. So a round has to include every task that has unfinished work under `importedRoots`, not only the tasks that submitted.

- A round **opens** when a task submits and no round is open.
- **Membership is fixed when the round opens.** Members are every `workreg` task in `implementing`, `blocked`, `failed` or `submitted` whose write scope touches `importedRoots`. Members that release leave the round.
- **Write-hold:** when the round opens, `unityval` places a hold on `importedRoots` for every task that is not a member. A task claimed after that may read and plan, but may not write there until the round has compiled and the hold is lifted. It belongs to the next round. The hold is enforced by the Claude Code PreToolUse hook and, for Codex, by the mechanism S02 chooses.
- **Seal:** the round seals when all members have submitted. If `maxWaitMinutes` passes first, the round seals anyway (`autoSealOnTimeout`) or emits an attention event. A human can seal or abort it at any time.
- Compile errors in files of members that were not ready count against those members only. If such errors block a ready task, that task is carried into the next round at no cost.
- **Workspace fingerprint** = git HEAD plus a content hash of the changed files under `importedRoots`. If the fingerprint and profile match an earlier result, that result is reused and does not count as an attempt.
- The trade-off: late tasks can be write-held for up to `maxWaitMinutes`. Write-hold time is tracked as a metric. If it turns out to be a real cost, add a join window as a follow-up.

### 5.4 Editor priority and access (`unityval`)

There is a single setting, `priority`. Change it with `unityval priority user|agents` or with the switch in the hub header.

| | **`user` priority** | **`agents` priority** (default) |
|---|---|---|
| Use when | You are doing something in the Editor that must not be interrupted | You are working on other things (art, sound, design) or are away |
| When a round is sealed | It waits in `waiting-run` and emits **one** attention event ("Round 12: 3 tasks, play-tests, about 4 min"). Nothing runs until a human runs `unityval round run` or clicks "Run now" in the hub | It starts after a `noticeSeconds` heads-up event, even if you are using the Editor (recompile, Play Mode and domain reload will happen) |
| Your Editor | Never touched by automation | May be suspended while the round runs |

Applies to both modes:
- **Switching to `user` during a round:** the round stops at the next safe boundary (after the compile or between test runs). Its members go back to `submitted`.
- **Emergency stop** (`unityval round abort --now`): cancels tests, exits Play Mode, releases the lock and returns members to `submitted`.
- **Before each round:** `unityval` runs `editor set_auto_tick --enabled true` (needed when the Editor is not focused; lost when the Editor restarts) and checks `editor status`. If `autoRefresh` is not `disabled`, it emits an attention event. If the call exits 18, a modal dialog is open: the round waits and emits an attention event with the dialog's title, message and buttons. The CLI cannot click dialogs.
- **Editor not reachable:** for example in Safe Mode after a restart with compile errors. `unity status` then reports the Editor running but its Pipeline server unreachable (`STATUS_PIPELINE_LOAD_PENDING`); it does not name Safe Mode. The round is aborted with an attention event; a human fixes it and restarts Unity. Rule: never restart the Editor while a round is open.
- `unityval` never kills or restarts Unity.

### 5.5 Compilation (`unityval`)

1. Take the lock (`round:R`) according to §5.4.
2. `unity command script recompile`, then poll `script recompile_status` until it reports `completed` or `up_to_date`. Connection errors during the domain reload are expected. Recompile refreshes the whole Asset Database, so it also imports changed scenes and assets. Auto-refresh stays off between rounds through the machine-wide Auto Refresh preference (checked in §5.4).
3. Read `failed` and the `errors` array (`path(line,col): error ...`), not `compilationFailed`, which can lag.
4. Lift the round's write-hold in `workreg`.
5. Attribute each error by its file path to the owner of that scope, which `unityval` looks up in `workreg`. Errors with no owner emit an attention event and go to all members.
6. On failure: each owner gets only its own errors (at most `maxDiagnosticLinesPerTask` lines, with the full output saved to disk), and its task is moved to `failed` in `workreg`. Tasks that were not implicated stay `submitted`. The round closes, and the next round opens at once.

Known consequence: if a human recompiles by hand in the Editor, it also imports agents' unfinished code. This is accepted.

### 5.6 Setup scripts, tests and evidence (`unityval`)

- **Setup scripts** are how agents change scenes, prefabs and assets without touching YAML or driving the Editor themselves. A script is a static C# entry point in `AgentScripts/<issue>/` (outside `Assets/`, so writing it triggers no import). After the compile and before any tests, `unityval` runs each member's script with `unity command script run --file ... --entry ...`, one at a time. A script may use the newly compiled types and must save what it changes. Scripts must be **idempotent**, because a round can rerun them. The assets they modify must be in the task's exclusive scope. A failing script fails only its own task. Scripts are committed together with their task.
- **Gameplay scenarios are PlayMode tests.** There is no separate scenario format. State is reset with the Test Framework's setup and teardown and by reloading the scene.
- **Batching:** take the union of the tests the members requested, removing duplicates by full test name. Run all EditMode tests in one run and all PlayMode tests in one run, through the exact-name test command in `unity-extensions` (§6.3), started async and polled. Tests marked `[Category("Isolated")]` each get their own run.
- **Failure details:** each failed test's message and `file:line` stack trace come from `test status --detail failures`.
- **Evidence:** console output per run, saved test results, and screenshots for the `visual` profile (`capture game_view --output-path`). Video recording is out of scope until a task needs it.
- **Results:** each test result goes only to the tasks that requested that test. If all of a task's tests pass, `unityval` moves it to `awaiting-approval`; otherwise to `failed`.

### 5.7 Waiting (`workreg`)

An agent uses credits only while it is taking a turn. After submitting or asking a question, it waits with **`workreg wait T`**. That command holds a long-poll connection to `workreg` (`GET /tasks/:id/wait`) and reconnects on its own if the service restarts. It returns compact JSON `{reason, next}` as soon as the task needs its agent:

| `reason` | Trigger | `next` |
|---|---|---|
| `failed` | Validation failed (set by `unityval`) or a human rejected the task | `unityval result T` or the feedback text |
| `answered` | A human answered the agent's question | The answer text |
| `done` / `released` | Approved and committed, or released | Stop |
| `awaiting-approval` | Only with `--stop-at-approval` (method C) | Stop |

Waiting methods per CLI (S02 confirms which applies to each):

| Method | How | Cost while waiting |
|---|---|---|
| **B. Background wait** (default) | The agent starts `workreg wait T` as a background command and ends its turn. The agent CLI wakes the agent when the command exits. Covers the whole task lifetime, including approval and rejection | None. One short turn when it returns |
| **C. Blocking wait** (fallback for CLIs without background wake) | The agent runs `workreg wait T --timeout 9m --stop-at-approval` in the foreground and calls it again on exit code 3. Once the task reaches `awaiting-approval`, the agent stops waiting and ends its turn; a later rejection is picked up at the start of its next turn (§5.1 step 0) | One small turn per timeout |

Validation passing on its own is not a wake reason. `unityval` never contacts agents: it only changes task state in `workreg`, and `workreg wait` returns because of that change.

### 5.8 Approval and commits (`workreg`)

- In `awaiting-approval`, a human reviews the task: the diff of its files, the agent's summary and notes, the test results and the evidence (in the hub inbox, or `workreg show T` + `unityval result T`). Several tasks can be approved at once.
- **Approve** (`workreg approve T`, or the hub button that calls it): `workreg` stages exactly the task's changed files (pathspec from the scope audit), commits with the standard message below, and releases the scope (`done`). Commits run one at a time.
- **Reject** (`workreg reject T --feedback "..."`): the task becomes `failed`, and the agent's `workreg wait` returns with the feedback.
- Human-owned tasks may use the same flow, or the human commits by hand.
- **Push** is done by a human at any time. **Pull** happens only when no round is compiling or testing (`unityval status`). Git refuses changes that would overwrite dirty files, and the next round imports what was pulled.

**Commit message format**, built by `workreg` from `describe` and approval data, so that no model call is needed:

```
<type>(<system>): <summary> (#<issue>)

<notes: 1–5 bullet lines>

Issue: #<issue>
Task: <task-id>
Agent: <participant-id>
Validated: <validation reference passed by unityval>
Approved-by: <human-participant-id>
```

- `type` is one of `workreg.commit.types`.
- `system` is the task's primary system.
- `summary` is imperative and at most 72 characters (`describe` rejects longer ones).
- The validation reference is an opaque string that `unityval` attaches when it moves the task to `awaiting-approval` (e.g. `round 12, profile play-tests`). `workreg` does not interpret it.

### 5.9 Retry budget and credit rules (`unityval`)

- After `maxFailedRoundsPerTask` failures, `submit` requires `--reason` (what changed and why it should pass now). At twice the budget, `unityval` moves the task to `blocked` with a question for a human.
- Agents receive compact, task-specific diagnostics only. Full logs stay on disk.
- No LLM is used anywhere in coordination, and there are no polling loops beyond `workreg wait`'s timeout in method C.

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
| `claim --issue N --systems/--paths [--mode]` | `POST /tasks` |
| `conflicts --systems/--paths` (dry run) | `POST /conflicts/check` |
| `scope add\|remove T ...` | `PATCH /tasks/:id/scope` |
| `status T <state> [--note] [--ref]` | `PATCH /tasks/:id/state` |
| `describe T --type --summary --notes` | `PUT /tasks/:id/commit-info` |
| `wait T [--timeout] [--stop-at-approval]` | `GET /tasks/:id/wait?timeout=<s>` |
| `blocker T --reason\|--question` / `unblock T [--answer]` | `POST /tasks/:id/blocker`, `DELETE /tasks/:id/blocker` |
| `audit [T]` | `GET /audit` |
| `hold-check <path>` | `GET /holds?path=`; `POST /holds`, `DELETE /holds/:id` |
| `approve T…` / `reject T --feedback` | `POST /tasks/:id/approve`, `POST /tasks/:id/reject` |
| `release T` / `recover T --to <id>\|--release` | `POST /tasks/:id/release`, `POST /tasks/:id/recover` |
| `history [T]` | `GET /tasks/:id/history`, `GET /events` |

### 6.2 `unityval`

| CLI | REST |
|---|---|
| `serve [--fake-editor]` | — |
| `submit T --profile P [--tests] [--setup] [--reason]` | `POST /submissions` |
| `result T [--full]` | `GET /submissions/:task/result` |
| `cancel T` | `DELETE /submissions/:task` |
| `status` | `GET /status` (round, lock, priority, Editor health) |
| `priority user\|agents` | `PUT /priority` |
| `round show\|run\|seal\|abort [--now]` | `GET /rounds/current`, `POST /rounds/current/{run,seal,abort}` |
| `history` | `GET /rounds`, `GET /events` |
| — | `GET /evidence/:file` |

`--fake-editor` swaps the Unity CLI adapter for a simulator with configurable compile errors, test results, dialogs and delays, so that `unityval` and the hub can be developed and tested without Unity.

### 6.3 Unity integration (`unityval` adapter + `unity-extensions`)

Verified with Unity CLI 1.1.0 and Pipeline 1.0.1; details and timings in `docs/findings/unity.md`.

| Need | Command | Behaviour |
|---|---|---|
| Health, dialogs | `editor status`, `unity status` | Dialog: exit 18 with title, message and buttons. Safe Mode: only seen as "running, server unreachable" |
| Unfocused operation | `editor set_auto_tick --enabled true` | Survives domain reloads, not restarts |
| Compile | `script recompile` + `script recompile_status` (`failed`, `errors`) | Picks up new and changed files with auto-refresh off; 10–16 s for a change |
| Auto-refresh off | Auto Refresh preference (`kAutoRefreshMode` = 0), read as `editor status` `autoRefresh` | Holds across reloads and restarts |
| Tests | `test list`, `test status --detail failures`, `test cancel`; exact-name runs via `unity-extensions` | Per-test failure details available; `test run --filter` takes one substring only |
| Setup scripts | `script run --file --entry` | Sees newly compiled types; saves scenes and prefabs |
| Play Mode | `editor.playmode start` / `stop` | Clean exit; unsaved scene changes kept in memory, not saved |
| Screenshots | `capture game_view --output-path` | Works in Play Mode while unfocused |
| Concurrency | — | Commands run one at a time; read-only calls answer during rounds; any `test run` cancels the run in progress |

`unity-extensions` contains one `[CliCommand]` tool: run an exact list of test names in one run, with results that survive the Play Mode domain reload.

### 6.4 `hub`

- **Stack:** Fastify, React + Vite + Tailwind, TanStack Query, SQLite, node-pty, xterm.js, Octokit (REST + GraphQL). The component library and page layouts are decided in S06.
- **Features:**
  - **Terminals:** create, rename, interrupt and kill sessions; tabs and split panes; sessions that survive a browser disconnect.
  - **Task assignment:** start a session for an issue (or reuse an idle one), with cwd set to the game repo, env `ORCH_ID` and `ORCH_SESSION`, and a one-line first prompt: *"Work on issue #N following CLAUDE.md/AGENTS.md."* This is the only time the hub sends text to an agent; after that, only humans type into terminals.
  - **GitHub:** issues and Projects, plus Status sync from `workreg` events.
  - **Views:** work, validation, agent activity, the approval and question inbox, Editor priority and round controls, and metrics.
  - **Remote access.**
- **Server modules:** `sessions`, `github`, `services` (typed clients + SSE fan-in), `activity`, `metrics`, `auth`.
- **Browser transport:** REST for queries and commands, plus one WebSocket for terminal streams and pushed events.
- **Auth:** in local mode the hub binds to localhost and needs no login. In remote mode, Tailscale Serve proxies the hub and the user comes from the `Tailscale-User-Login` header, checked against an allowlist. Roles are `owner`, `collaborator` (terminals, issues, approvals) and `viewer`. Terminal input, launching processes, approvals and Editor controls need `owner` or `collaborator`.

### 6.5 `agent-kit`

- `policy.md` holds the §5.1 text and is the single source.
- The CLAUDE.md/AGENTS.md templates and the two skills (`workreg`, `unityval`) are generated from it, with the waiting method per CLI (§5.7).
- Coordination hooks (to `workreg`): PreToolUse → `hold-check`; PostToolUse → records edited paths.
- Observation hooks (to the hub, for dashboards and metrics only): Stop/Notification → `POST hub /api/agent-events`. These do nothing if the hub is not reachable.
- Permission rules deny the forbidden Unity commands and git commands from §5.1.
- An install script copies all of this into a game repo.

---

## 7. GitHub configuration

- **Status:** Backlog, Ready, Implementing, Awaiting validation, Validating, Awaiting human review, Done. These map to task states as in §4.1.
- **Fields:** Priority (P0–P3), Execution owner (Human / Claude / Codex / Any), Validation (profile name), Complexity (S / M / L).
- **Systems:** labels `sys:<name>` (multi-valued). They seed `workreg claim --systems`.
- **Dependencies:** GitHub's built-in "blocked by" relationships and sub-issues.
- **Issue form** `task.yml`: Objective · Scope (systems/paths) · Requirements · Acceptance criteria (checklist) · Validation (profile + tests) · Dependencies · Context.
- Terminal sessions and process state stay out of GitHub.

---

## 8. Milestones and parallel work

| Milestone | Sessions | Definition of done |
|---|---|---|
| **M0 Ground truth** | S01–S03 | Unity CLI and agent-CLI behaviour verified; contracts written; game repo and GitHub Project prepared. |
| **M1 Coordinated agents** | S04–S10 | From the hub: assign 3 issues to 3 agent terminals; the agents claim, detect a deliberate overlap, report it, and wait without model calls; active work is visible live. |
| **M2 Batched validation with approval** | S11–S18 | 3 agents submit and wait without model calls; their changes are compiled, set up and tested together in the one Editor under both priority modes; only owners of failing tasks are woken (through `workreg wait`); approved tasks are committed in the standard format; everything is visible and controllable in the hub. |
| **M3 Remote and measured** | S19–S21 | Metrics show the §1 criteria; a collaborator works remotely; one week-long trial is completed on the real game. |

**Parallel work.** Each session's **Depends** line is authoritative; any sessions whose dependencies are met can run at the same time. The hub runs against mock servers generated from `contracts/`, so the service and hub tracks don't block each other. Typical groups:
- S01 ‖ S02
- S04 ‖ S06 (after S03)
- S05 ‖ S07 ‖ S09
- S11 any time
- S12–S14 ‖ S08, S10
- S15 ‖ S16
- S19 ‖ S20

---

## 9. Sessions

Format: **Depends** · **Build** · **Done when**. Each session ends with a short note in `docs/` on anything that differs from this plan.

### M0 — Ground truth

**S01 · Unity CLI verification** — done. Results are in §5.4–§5.6 and §6.3; reference in `docs/findings/unity.md`.

**S02 · Agent CLI verification**
- **Depends:** —
- **Build:** `docs/findings/agents.md` + sample hook scripts. Answer:
  1. Claude Code: does a background command that exits wake an idle session (method B), and how long can it run? Hook payloads (PreToolUse, PostToolUse, Stop, Notification); permission deny rules for the §5.1 commands.
  2. Codex CLI: does an equivalent background wake exist? If not, confirm method C. Whether hooks exist (for write-hold); where skills are stored; whether it can reach localhost services and `unity` from its sandbox on Windows.
  3. The foreground tool-call time limit in each CLI (sets method C's `--timeout`).
  4. Whether node-pty on Windows (ConPTY) runs both CLIs interactively without problems (input, resize, colors).
  5. Where each CLI records token and model usage.
- **Done when:** each question has a verdict; the waiting method per CLI and the Codex write-hold mechanism are chosen; §5.7 is updated.

**S03 · Repository, contracts and game setup**
- **Depends:** S01, S02
- **Build:**
  - Monorepo skeleton (§3.3) with lint/test CI per module.
  - Full OpenAPI contracts and event schemas for `workreg` and `unityval` (§6.1–6.2).
  - In the game repo: `orchestration.yaml` with the real systems map; EditMode and PlayMode test assemblies with one sample test each; assembly definitions per system where they are cheap to add (recommended); the issue form; an `AgentScripts/` folder.
  - On GitHub: the Project fields, labels and Status options (§7).
- **Done when:** the contracts pass linting and respect §3.2 (no endpoint gives one service another's responsibility); the sample tests run through `unity command test run`; one real issue is written using the template.

### M1 — Coordinated agents

**S04 · workreg core**
- **Depends:** S03
- **Build:** Go service and CLI, SQLite schema, participants, claim/release/status/list/show/history, the task state machine (§4.1), REST and SSE events, its `orchestration.yaml` section.
- **Done when:** the implementation matches the contract; state survives restarts; invalid transitions are rejected; integration tests cover each endpoint.

**S05 · workreg scopes, holds, waiting and commits**
- **Depends:** S04
- **Build:** scopes and conflict rules (§5.2), atomic claims, overrides, generic write-holds and `hold-check`, scope audit, stale detection, `recover`, blockers and questions (§5.10), `wait` with long-poll and reconnect (§5.7), `describe`, and approve/reject with commit building and serialized git operations (§5.8).
- **Done when:**
  - Concurrent-claim tests prove atomicity, and table-driven tests cover every conflict rule.
  - `wait` returns within 1 s of the triggering transition and survives a service restart.
  - `approve` commits exactly the task's files, with the exact message format, in a dirty shared tree.

**S06 · Hub foundation and UI design**
- **Depends:** S03
- **Build:** server and web skeleton (§6.4), SQLite, typed clients and mock servers from `contracts/`, SSE fan-in to one browser WebSocket, a service-health page. Decide the component library and page layouts here.
- **Done when:** the hub shows live events from the mocks and from real services when they are running, and recovers when a service restarts.

**S07 · Terminals**
- **Depends:** S06
- **Build:** node-pty sessions (create, rename, interrupt, kill), xterm.js with resize, scrollback history, tabs and split panes, sessions that survive a browser disconnect, and reconnect with scrollback replay.
- **Done when:** a Claude session keeps running through a browser close and reopen, and input, resize and scrollback behave the same as in a native terminal.

**S08 · Work view**
- **Depends:** S05, S07
- **Build:** active tasks, scopes, conflicts, holds, stale flags and waiting state; human actions (claim, release, recover, override) through the `workreg` API; links from a task to its terminal.
- **Done when:** every human-facing `workreg` CLI action is also available in the UI, and each one maps to exactly one API call.

**S09 · GitHub integration and task assignment**
- **Depends:** S06, S07
- **Build:** auth (`gh` token or a GitHub App); repositories, Projects and issues (read, create, edit); Status sync from `workreg` events, with catch-up by replay; completion comments; assigning an issue to a new or idle session (§6.4).
- **Done when:** assigning an issue from the hub starts an agent on it, and Status follows the task's state with no manual edits, including after a hub restart.

**S10 · Agent kit v1 and coordination trial**
- **Depends:** S05, S08, S09
- **Build:** `policy.md`, the workreg skill, CLAUDE.md/AGENTS.md templates, coordination and observation hooks, permission rules, install script, the waiting method per CLI.
- **Done when:** M1 DoD is met with at least one Claude and one Codex agent, including one question answered while the agent waited without model calls. Registry tool calls per task are counted and recorded.

### M2 — Batched validation with approval

**S11 · unity-extensions**
- **Depends:** —
- **Build:** the `[CliCommand]` tool in §6.3.
- **Done when:** each command works through `unity command` 20 times in a row, including across domain reloads.

**S12 · unityval core and Editor priority**
- **Depends:** S04, S11
- **Build:** Go service and CLI (§6.2); SQLite; the Unity CLI adapter and the fake editor; Editor lock, priority setting and the pre-round checks (§5.4); attention events and `notifyCommand`; `submit`/`result` with a stubbed pipeline.
- **Done when:** against the fake editor, user priority never runs without `round run`, agent priority runs after the notice, and dialog and unreachable states produce attention events; state survives restarts.

**S13 · Rounds and batched compilation**
- **Depends:** S05, S12
- **Build:** round lifecycle and fixed membership read from `workreg`, write-holds through `workreg`, seal/timeout/run/abort (§5.3); compilation, error attribution and failure handling (§5.5); fingerprint reuse; task state changes through the `workreg` API only.
- **Done when:**
  - Fake-editor scenarios pass: all members ready, timeout seal, a compile failure attributed to one of three tasks, an unattributed error, a reused fingerprint, and switching to user priority mid-round.
  - A failing task's `workreg wait` returns, and the others' do not.
  - Against the real Editor, two tasks compile together in one round.

**S14 · Setup scripts, test batching and evidence**
- **Depends:** S13
- **Build:** setup-script execution (§5.6), profiles, test union and deduplication, EditMode/PlayMode/Isolated runs, per-test failure details, result routing per task, logs and screenshots, emergency stop, the retry budget (§5.9).
- **Done when:** a round with three tasks (one with a setup script, two requesting overlapping tests) runs each test once; each task gets only its own failures; an emergency stop during Play Mode leaves the Editor usable.

**S15 · Validation view**
- **Depends:** S08, S14
- **Build:** the current round with membership, readiness and phase; the priority switch in the header; the "Run now" prompt; the emergency stop; compile and test results; evidence viewer; history.
- **Done when:** every human-facing `unityval` action is also available in the UI, and each one maps to exactly one API call.

**S16 · Agent activity view**
- **Depends:** S07, S10
- **Build:** `/api/agent-events` ingest from observation hooks, PTY process state, the activity display (§4.4), conversation IDs, crashed and exited sessions shown next to their tasks (a human can then use `recover`).
- **Done when:** each agent's activity and current task are visible live, and stopping the hub has no effect on any agent's work or waiting.

**S17 · Approval and question inbox**
- **Depends:** S15
- **Build:** one inbox for `awaiting-approval` tasks and open questions: the diff, summary and notes, results and evidence; approve (single and batch), reject with feedback, and answer, all through `workreg`; grouping of attention events into a digest.
- **Done when:** a task goes from submission through approval to a correctly formatted commit and Done on GitHub, and a rejection resumes the waiting agent, with every action taken in the hub.

**S18 · Agent kit v2 and validation trial**
- **Depends:** S16, S17
- **Build:** the unityval skill, setup-script guidance, policy updates.
- **Done when:** M2 DoD is met on real issues, with at least one failed and one passed round in each priority mode, and with both waiting methods in use.

### M3 — Remote and measured

**S19 · Metrics**
- **Depends:** S18
- **Build:** rollups from service events plus token and model usage per session from the native CLI logs. Measured:
  - Agent active and idle time; tasks per day; task duration.
  - Compile count and duration; round size; Editor lock time.
  - Waiting, write-hold and approval wait time.
  - Human interruptions; failure and retry rates; token usage.
- **Done when:** each §1 success criterion is a number on the metrics page.

**S20 · Remote access**
- **Depends:** S18
- **Build:** a Tailscale Serve setup document, identity from the header, an allowlist and roles (§6.4), and an audit log of terminal input, process launches, approvals and Editor controls.
- **Done when:** a collaborator on another machine can assign an issue, watch a terminal and approve a task, and a viewer can do none of these.

**S21 · End-to-end trial**
- **Depends:** S19, S20
- **Build:** one week of real development on the game with at least 3 agents and 2 humans, followed by tuning of `orchestration.yaml` defaults and the policy text.
- **Done when:** M3 DoD is met, and a short retrospective lists what to change next.

---

## 10. Open questions and where they are resolved

| Question | Resolved in |
|---|---|
| Which Pipeline commands cover each need, and which need extensions? | S01 |
| How is auto-refresh kept off between rounds? | S01 |
| How are per-test failure details and screenshots obtained? | S01 |
| Which waiting method (B or C) does each agent CLI support? | S02 |
| How is write-hold enforced for Codex? | S02 |
| How much usage data is available programmatically? | S02, S19 |
| How are changes and compile errors attributed in a shared tree? | §5.2, tested in S05 and S13 |
| Is write-hold time an acceptable cost? | Measured in S19 and S21 |

---

## 11. Out of scope

Do not build any of these unless a demonstrated requirement is recorded in this document first:

- A custom coding agent, terminal emulator, issue tracker or supervisor LLM.
- Coordination logic in the hub (waking agents, deciding rounds or conflicts), or services calling the hub.
- Shared code or a shared database between `workreg` and `unityval`.
- Separate workspaces, worktrees or Editor instances; Unity CLI batch commands (`unity test`/`run`/`build`) for validation; cloud execution; microservice or container deployment.
- A custom Unity communication layer or MCP server (Unity CLI + Pipeline covers this), or mandatory MCP of any kind.
- A separate UI for `workreg` or `unityval` (the hub is the UI).
- Automatic commits without human approval.
- A custom scenario language (use PlayMode tests), video recording (until a task needs it), and a custom auth system (Tailscale identity first).
