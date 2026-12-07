# CFAS — Completely Fair Agent Scheduler — Plan

## 0. Rules for this document

- Single source of truth. `AGENTS.md` holds the rules for agents working on this repository.
- Anything not described here is out of scope (§8). Before building a step, check it against this scope and raise anything that falls outside it.
- When a step finds that something works differently, it updates the affected section in the same step. The plan describes only the current design.

## 1. Goal

Several coding agents (Claude Code, Codex CLI) work at the same time in **one project, one git working tree and one running engine (Unity Editor), on one PC**. Each agent implements a whole task, then waits **without model calls**. Ready changes are compiled together, and each agent then tests its own work in the engine in its turn, unless the testing mode lets it skip the turn. CFAS commits each finished task, after the user's approval when the approval mode asks for it (§5.8).

CFAS is used by agents that are **already running** and have registered. How they were started is not CFAS's concern. The user keeps working with agents in their own terminals. CFAS makes that clearer: it shows who needs the user and why, and the user answers, approves or rejects by typing to that agent (§5.8).

CFAS does not impose a way of working: issue numbers, commit message style, approval and testing are each a project's choice in `cfas.yaml` (§3.5).

**CFAS is:**
1. `workreg`, the work registry: participants, claims, scopes, conflicts, task state, agent activity, waiting and waking, approval, commits.
2. `validator`, the engine scheduler: priority, rounds, the barrier, batched compiles, setup scripts, test turns.
3. `cfas`, the CLI: runs the services, registers agents, onboards a game repo, and gives short commands for everything a human does (§6.6).
4. `agent-kit`: the opt-in `cfas` skill, the `/approve` and `/reject` commands, and the hooks that `cfas init` writes into a game repo.
5. `cfas tui`, a terminal monitor that shows what every agent and the engine are doing, with engine controls in Step 4.

**Success criteria** (measured in the trial):
1. At least 3 agents work at the same time on separate tasks, with no file conflicts that need fixing by hand.
2. No model calls happen while a task waits for a turn, an answer or approval.
3. Fewer than 1 engine compilation per completed task.
4. Automation follows the priority setting (§5.4) every time.
5. Every commit follows the project's approval mode (§5.8): under `manual`, a human approved it.

## 2. Principles

1. **One workspace:** one working tree, one project, one engine instance. No worktrees, copies or second Editors.
2. **Two services, clear boundaries:** each owns its concern and data, and talks to the other only through its public API (§3.2).
3. **Opt-in:** only processes that ran `cfas register` take part. Others are refused by the CLIs and ignored by the hooks.
4. **Deterministic:** no LLM in coordination, and no polling loops. Agents wait on a long-poll that returns when they are needed.
5. **Humans decide:** the user chooses how much agents decide alone (the approval and testing modes) and sets the engine priority. Decisions about a task are made in that agent's own session (§5.8) or with `cfas`.
6. **The monitor shows, it doesn't manage:** it shows state and offers only the engine controls (priority, run, abort, end turn) and the approval and testing modes. It never approves, rejects or answers, and never shows commands to copy.
7. **Engines behind one interface:** rounds, barrier and turns are engine-independent; an adapter (Unity first) does compile, setup and cleanup. The Unity adapter uses only the Unity CLI (`unity`) and the project's `com.unity.pipeline`.
8. **Local only:** everything runs on the development PC and binds to `127.0.0.1`.
9. **Working core first:** the steps in §7 get the core loop working end to end before anything else, and the trial comes last.

## 3. Architecture

### 3.1 Components

| Component | Kind | Concern |
|---|---|---|
| `workreg` | Go service + CLI | Who takes part, who works on what, task state, agent activity, waiting, approval, commits |
| `validator` | Go service + CLI | When the engine compiles and whose turn it is; engine adapters (`unity`, `fake`) |
| `cfas` | Go CLI | Run the services, register agents, onboard a repo, human commands (§6.6) |
| `agent-kit` | Markdown, JSON, scripts | Policy, skill, templates, commands, hooks, permission rules |
| `monitor` | Go terminal UI in `cfas` | What every agent and the engine are doing; engine controls from Step 4 |

### 3.2 Service boundaries

| | `workreg` | `validator` |
|---|---|---|
| **Owns** | Participants (with optional names) and their agent-session bindings, agent activity (display only), tasks, scopes, task state, write-holds, questions, commit info, approvals, commits, waiting | Priority, engine lock, rounds, turns, compile and setup results, turn reports, evidence |
| **Depends on** | git, file system | `workreg` API, an engine |
| **Called by** | agents, humans, hooks, `cfas`, `validator`, `monitor` (reads) | agents, humans, hooks, `cfas`, `monitor` (reads and engine controls) |
| **Knows nothing about** | engines, rounds, turns | git, commit messages, the approval mode |
| **Never does** | Talk to the engine; decide whether work passes | Write to git; store task state itself; contact agents |

`workreg` is engine-agnostic. `validator` is the only engine-aware part, and only its adapters know a specific engine. It resolves participants, reads round members, sets holds and moves task state through `workreg`'s API.

### 3.3 Repository layout

```
cfas/
  contracts/     OpenAPI specs (the only shared surface between modules)
  workreg/       Go module → workreg.exe
  validator/     Go module → validator.exe (engine adapters in internal/engine/)
  cfas/          Go module → cfas.exe (terminal monitor in internal/monitor/)
  agent-kit/     policy, skill, templates, commands, hooks, init templates
  docs/          development.md; findings/ (verified Unity and agent-CLI behaviour)
```

`cfas init` writes into a game repo: `cfas.yaml`, hooks in `.claude/settings.json` and `.codex/hooks.json`, the `/approve` and `/reject` commands, and the manual `cfas` skill in `.claude/skills/` and `.agents/skills/`. It does not enroll agents or add repo-wide instructions or denies.

### 3.4 Topology

```
 cfas tui ─────────────── REST + SSE ──┬───────────────┐
                                       ▼               ▼
 registered agents + humans ── CLI ──► workreg :7410 ◄── validator :7420 ── Unity CLI ──► Unity Editor
   │  (hooks: holds, edits, activity,      │
   │   /approve, /reject)                  │
   └── edit files ──► shared git working tree ◄── commits on approval
 cfas up: starts and supervises workreg and validator until cfas down
```

### 3.5 Conventions

- **Network:** services bind to `127.0.0.1`. Ports: `cfas` supervisor 7401, workreg 7410, validator 7420 (Pipeline uses 7800–7949).
- **REST:** JSON. Errors are `{"error":{"code":"...","message":"..."}}`. The caller is named in the `X-Cfas-Participant` header.
- **Events:** each service serves `GET /events?since=<seq>` as Server-Sent Events, with envelope `{seq, ts, type, project, task?, data}`. `seq` is persisted. Events that need a human (an approval, a question, a round waiting to run, an engine dialog, a stale claim) carry `attention: true`.
- **CLI:** every command supports `--json`. Exit codes: `0` ok, `1` error, `2` conflict, denied or held. The CLI is a thin REST client; `serve` runs the service. The service address comes from `--url` or `WORKREG_URL`/`VALIDATOR_URL`.
- **Identity:**
  - IDs are `human:<name>`, `claude:<n>`, `codex:<n>` and `agent:<n>` (a registered shell); `n` is never reused. Services call as `service:<name>`.
  - `cfas register [-n <name>]`, run by the agent, binds its session ID (`CLAUDE_CODE_SESSION_ID` or `CODEX_THREAD_ID`) to a participant and prints the ID. The optional name (e.g. `Joshy`, unique among bound participants) is what the monitor and `cfas` show, and is accepted wherever a participant ID is. Registering again returns the same ID.
  - `eval "$(cfas register --shell)"` registers an `agent:<n>` and exports `CFAS_ID`. Humans need no registration.
  - The CLIs resolve the caller from `--as`, then `CFAS_ID`, then the session ID. Hooks (`cfas hook`) resolve the payload's `<kind>/<session_id>` through workreg. An unregistered caller is refused; for an unregistered session, hooks allow everything and record nothing.
  - `cfas unregister` ends a binding, and is refused while the participant owns an active task.
- **Persistence:** SQLite in WAL mode (`modernc.org/sqlite`), one database per service, with an append-only `events` table, in `%LOCALAPPDATA%\cfas\<project>\` (`--data` overrides). The game repo holds only configuration.
- **Launching:** `cfas up` finds the game repo (the nearest folder upwards with `cfas.yaml`, or `--repo`). It starts a detached supervisor that runs `workreg` and `validator`, logs to `logs/<service>.log`, and restarts a crashed service with a growing delay. On Windows a kill-on-close job object ensures nothing outlives it. `cfas down` stops it; `cfas status` shows the repo and each service's health. One CFAS runs per machine.
- **Contracts:** OpenAPI files in `contracts/`. Go servers and clients are generated with `oapi-codegen`. Generated code is committed, and CI fails if it differs.
- **Go:** standard library `net/http`, `log/slog` and `flag`; `go.yaml.in/yaml/v3`; `bmatcuk/doublestar/v4` for globs; git through the `git` command. Domain rules are plain functions without I/O.
- **`cfas.yaml`** (each service reads only its own section; validator requires every value in its section, which the `cfas init` template writes, except `budget`, which defaults to 3, `testing`, which defaults to `balanced`, and `notifyCommand`, so a `cfas.yaml` from an earlier `cfas init` still works; workreg's `issues` defaults to `optional` and `approval` to `balanced`, and an old `commit` key is ignored. A mode switched at runtime (`priority`, `approval`, `testing`) is written back to it by its service, changing only that value, so `cfas.yaml` is the one place every setting lives; a hand edit takes effect when the services restart):
- **`notifyCommand`:** each service runs its own once for each attention event it records while running, with the event's JSON envelope on stdin, through `cmd /S /C` on Windows and `sh -c` elsewhere, as written, one at a time with a one-minute shell timeout. A command that starts descendants owns their lifecycle. Events recorded before the service started are never sent. A failing command is logged; it holds up nothing and the event stays in the history. `""` sends nothing.

```yaml
project: mygame
owner: eve                     # the human who approves, rejects and answers in agent sessions
workreg:
  systems:                     # name → path globs
    combat: ["Assets/Game/Combat/**"]
    ui:     ["Assets/Game/UI/**"]
  exclusive: ["**/*.unity", "**/*.prefab", "**/*.asset", "ProjectSettings/**", "Packages/manifest.json"]
  issues: optional             # optional | required (§5.1)
  approval: balanced           # balanced | manual | auto, or { mode: custom, rule: "..." } (§5.8)
  staleAfterHours: 6
  notifyCommand: ""
validator:
  engine: unity                # unity | fake
  roots: [Assets, Packages, ProjectSettings]
  priority: agents             # agents | user; changed at runtime (§5.4)
  testing: balanced            # balanced | strict, or { mode: custom, rule: "..." } (§5.6)
  noticeSeconds: 10
  round:   { attentionAfterMinutes: 45 }
  turn:    { maxMinutes: 20 }
  budget:  { maxFailedRoundsPerTask: 3 }
  results: { maxDiagnosticLinesPerTask: 20 }
  notifyCommand: ""
  unity: { projectPath: ., compileTimeoutMinutes: 10 }
```

## 4. State machines

### 4.1 Task (`workreg`)

| State | What the agent is doing |
|---|---|
| `implementing` | Writing the code |
| `blocked` | Waiting for a person: a question, or a reason it can't continue |
| `awaiting-test` | Done coding, waiting for the round to compile |
| `testing` | Its turn: testing its work in the engine |
| `failed` | Compile, setup or test failed, or the user rejected it; it has to fix it |
| `awaiting-approval` | Tested, waiting for the user's approval |
| `done` | Approved, committed, scope released |
| `released` | Scope released without completion |

IDs are `T<n>`. Transitions:
- `implementing ⇄ blocked`
- `implementing → awaiting-test → testing → {failed | awaiting-approval}`
- `awaiting-test → awaiting-approval` (passed without a turn, §5.6)
- `awaiting-test → failed` (compile or setup errors)
- `awaiting-test → implementing` (readiness withdrawn)
- `testing → awaiting-test` (emergency stop)
- `failed → implementing`
- `awaiting-approval → {done | failed}`
- anything except `done` and `released` → `released`

Entering `awaiting-test` requires a commit message (§5.8). A task keeps its scope until `done` or `released`.

### 4.2 Agent activity (`workreg`, display only)

`working`, `idle`, `needs-input` (a permission prompt or question in the agent's own UI), `gone` (the session ended), or `unknown`. It comes from the activity hooks (§6.4) and never drives coordination. What CFAS says an agent is doing combines its task state with its activity, so an agent that asks, waits on a prompt or has ended is never shown as just `implementing`.

### 4.3 Round and engine (`validator`)

- **Round:** `open → [waiting-run] → compiling → setup → turns → closed`; any state can go to `aborted`. `waiting-run` happens under user priority, and for the first round after an abort. One round at a time.
- **Restart:** `validator` keeps rounds in its database and resumes the open round where it stopped: a compile or setup in progress runs again (both are idempotent), and a turn continues until its deadline. A hold it placed but did not record is lifted.
- **Engine:** the priority is `user` or `agents` (kept in `cfas.yaml`); the lock is `idle` or `round:<id>`.

## 5. Workflow and policies

### 5.1 Agent workflow

0. The user invokes `/cfas` (Claude Code) or `$cfas` (Codex) to join for this session. The skill runs `cfas register` and only proceeds on success. Use `workreg list --mine` to resume an existing task rather than claiming again.
1. Read the task. Under `issues: required`, get its positive issue number from the user if missing; under `optional`, use one if the task has it, otherwise a title of one or two words.
2. Claim a new task with `workreg claim --issue N|--title "<words>" --systems ... [--paths ...]`. The claim prints the project's approval mode and rule. Exit code 2 is a conflict: report the holders and stop. A failed claim has no task ID to block.
3. Implement the whole task. Run `workreg scope add` before touching paths outside the scope.
   - Never hand-edit scene, prefab or asset YAML: write an idempotent setup script (§5.6).
   - Outside your turn, engine commands are read-only (`unity status`, `editor status`, listing, read-only `script eval`).
   - Never switch, rebase, stash, reset, commit or push.
4. Self-check statically, and cover every acceptance criterion.
5. Describe and declare ready: `workreg describe T --message "..."` (the commit message, written the way the repository writes them), then `validator ready T [--setup <file>:<entry>] [--no-turn "<why>"]` (§5.6; `validator status` shows the testing mode and rule).
6. Wait: `workreg wait T` (§5.7).
7. Act on the wait's `reason`:
   - `testing`: test your own behaviour, then `validator done T --passed|--failed --report "..." [--evidence ...] [--skip-approval "<why>"]` (§5.8), and wait again.
   - `approval`: tell the user in one short message what was done and tested, the diff size, and that they can run `/approve` or `/reject <what to fix>`; then wait again.
   - `failed`: read `validator result T` or the feedback, fix only that, and declare ready again.
   - `answered`: continue.
   - `done` or `released`: stop.
8. Questions: run `workreg blocker T --question "..."`, ask the question in your conversation, and end your turn. The user's reply continues you.
9. Never commit or release yourself.

### 5.2 Scopes and conflicts (`workreg`)

- A scope is path globs, each with a mode `write`, `exclusive` or `read`. Systems expand through `cfas.yaml`. `.meta` files follow their asset; `exclusive` patterns are always exclusive; paths compare case-insensitively.
- Two `write` globs that overlap conflict, and `exclusive` conflicts with any write. Globs overlap when the literal prefix of one is a prefix of the other's, which is conservative.
- Claims and scope changes are atomic. A conflict returns exit code 2 with the holders.
- Only `human:` participants may force a claim or scope change, answer, approve, reject or recover.
- **Audit** (on `describe`, and `workreg audit`): changed files from `git status` are matched to scopes. Files in another task's scope are conflicts; unowned files are attributed through the edit records (§6.4) or reported as "unattributed".
- **Owner of a path:** the task whose write scope contains it (`workreg owner <path>`).
- **Write-holds:** a hold on paths with a reason, exempt tasks and an optional time limit; without one it lasts until lifted. `workreg hold-check <path>` refuses a held write unless the path's owner is exempt.
- **Stale claims:** a claim is flagged after `staleAfterHours` with no change; a human runs `workreg recover`.
- Releasing an unfinished task reverts its changed files unless kept.

### 5.3 Rounds and write-hold (`validator`)

- A round opens when a task declares ready and none is open; after a round closes, the next opens if any task is `awaiting-test`.
- **Membership is fixed at opening:** every task in `implementing`, `blocked`, `failed` or `awaiting-test` whose write scope touches `roots`, and every task in `awaiting-test`. Released members leave. A task that declares ready while it is not a member waits for the next round. After a compile failure the next round's members include the failed tasks, so its barrier waits for their fixes: every task is tested on a tree that compiles.
- **Barrier:** the round compiles only when every member is `awaiting-test`. There is no timeout; after `attentionAfterMinutes`, an attention event names who it waits for.
- **Write-hold:** on opening, `validator` holds `roots`, exempting the members, until setup is done. A task claimed later belongs to the next round.

### 5.4 Priority (`validator`)

| | `user` | `agents` (default) |
|---|---|---|
| When the barrier is met | The round waits in `waiting-run` with one attention event until the user runs it | Starts after a `noticeSeconds` heads-up (a `round.notice` event), even if you are using the engine; a member withdrawing during it stops it |
| Your engine | Never touched by automation | Used by `validator` and by agents in their turns |

- Switching to `user` mid-round stops at the next safe boundary (after the current operation or turn, before the next one); members without a turn go back to `awaiting-test`.
- **Abort** (`round abort`): a round that has not compiled ends at once; otherwise it stops at the next safe boundary, like switching to `user`.
- **Emergency stop** (`round abort --now`): ends the turn at once, so its agent may no longer drive the engine, cleans it up, releases the lock, and returns the unfinished members to `awaiting-test`; the ended turn is not a failure. A compile or setup script already running in the engine is never interrupted: the lock is kept until it finishes, and its result is dropped. After a timeout or service restart, uncertain completion keeps the lock held and raises attention until the Editor confirms it is safe.
- After an abort, with or without `--now`, the next round waits in `waiting-run` for an explicit run even under `agents` priority. The requirement persists through preflight until engine operation admission. Withdrawing readiness cancels a pending request.
- **Before each round** the engine check runs; a problem (unreachable, dialog, auto-refresh on) makes the round wait, with one attention event per problem, and checks again every 30 seconds, or at once on `round run` once the user has fixed it. `validator` never kills or restarts the engine.

### 5.5 Compilation (`validator`)

1. Take the lock per §5.4.
2. Compile, which picks up every changed file under `roots`.
3. Read the errors (path, line, column, message).
4. Attribute each error to the owner of its path through `workreg`. Errors no member owns raise an attention event and go to all members, as does a failed compile with no error to attribute.
5. On failure: each member that got errors gets only those (at most `maxDiagnosticLinesPerTask`; the full output is saved) and moves to `failed`. Others stay `awaiting-test`. The round closes.

### 5.6 Setup scripts and turns (`validator`)

- **Setup scripts** change scenes, prefabs and assets persistently. For Unity, a script is a static C# entry point in `AgentScripts/<issue>/` (`AgentScripts/<task-id>/` for a task without an issue), outside `Assets/`. They run one at a time after compiling, must be idempotent, may only touch the task's exclusive scope, and are committed with the task. A failing script fails only its task. Afterwards the write-hold is lifted.
- **Testing mode** (`validator.testing`) decides whether a task may pass without an Editor turn. The round always compiles it and runs its setup script. `strict`: every task gets a turn and `ready --no-turn` is refused. `balanced` (default): the agent decides, and `--no-turn` needs a reason. `custom`: the agent follows the user's `rule`, and `--no-turn` needs a reason. A task that skips its turn moves from `awaiting-test` to `awaiting-approval` once setup is done, and its result records the reason.
- **Turns** go one at a time in ready order. `validator` moves the task to `testing`, which wakes its agent.
- In its turn, the agent tests only its own task. It may use any engine command except recompile and asset refresh, and starts and stops Play Mode itself. Unsaved changes are discarded afterwards.
- A turn ends with `validator done`, as failed after `turn.maxMinutes`, or as failed with the user's reason on `turn end`.
- Between turns the engine cleans up: stop Play Mode and scenarios, discard unsaved scene changes, reopen the prior scene.
- The round closes after the last turn.

### 5.7 Waiting (`workreg`)

`workreg wait T` holds a long-poll (`GET /tasks/:id/wait`), reconnects if the service restarts, and returns `{reason, next}` when the task needs its agent:

| `reason` | Trigger | `next` |
|---|---|---|
| `testing` | Moved to `testing` | What to test |
| `failed` | Compile or setup errors, or a rejection | `validator result T`, or the feedback |
| `approval` | Reached `awaiting-approval` and waits for the user; returned once | Tell the user and wait again |
| `answered` | Unblocked by someone else | The answer |
| `done` / `released` | Committed, or released | Stop |

- **Claude Code:** the agent runs the wait as a background command and ends its turn; Claude Code wakes it when the command exits.
- **Codex:** when `CODEX_THREAD_ID` is set, `workreg wait` wakes the agent on return with `codex queue --thread <id> --message "[cfas wake] <result>"`. The prefix tells the wake-up from a user reply (§5.10).

`validator` never contacts agents: it changes task state, and the wait returns.

### 5.8 Approval and commits (`workreg`)

- **Approval mode** (`workreg.approval`) decides whether a passed task waits for the user:

  | Mode | A passed task |
  |---|---|
  | `manual` | Waits for the user |
  | `auto` | Is committed at once |
  | `balanced` (default) | Waits, unless the agent passed `--skip-approval "<why>"` to `validator done` (or to `validator ready --no-turn`) |
  | `custom` | As `balanced`, with the agent following the user's `rule` |

  `validator` passes the agent's choice through; `workreg` applies the mode and keeps the choice and reason in the task's history. A commit made without waiting is recorded as approved by `service:workreg`. If it fails, the task stays `awaiting-approval` with an attention event.
- A task that waits tells its agent through the wait (`approval`), and the agent tells the user (§5.1 step 7). The user reviews it in the conversation, or with `cfas review <agent>` (diff, message, turn report).
- **In the agent's session** the user runs `/approve` or `/reject <feedback>` (in Codex `$approve`, `$reject <feedback>`). These are real commands that agent-kit installs: Claude Code commands, Codex skills only the user can invoke. Submitting one fires the agent-kit `UserPromptSubmit` hook, which calls workreg as the human owner and stops the command from reaching the model, so the model never approves its own work.
- From any terminal: `cfas approve <agent|task>…`, `cfas reject <agent|task> "<feedback>"`.
- **Approve** stages exactly the task's changed files, commits them with the task's message exactly as the agent wrote it, and releases the scope (`done`). Commits run one at a time. CFAS adds nothing to the message and checks nothing; the repository's own conventions apply.
- **Reject** makes the task `failed`, and its wait returns with the feedback.
- The user pushes and pulls; pulling happens only when no round is compiling or in turns.


### 5.9 Retry budget (`validator`)

Failed compiles, setups and turns count against a task, including timed-out turns and turns the user ended; aborts and emergency stops do not, and a rejection is not a failure here. The count is never reset. After `maxFailedRoundsPerTask` failures, `ready` needs `--reason`; at twice that, and after each failure beyond it, the task moves to `blocked` with a question for the user. From then on `ready` requires a grant for the current failure generation. A human grants one attempt by answering the matching budget question with the exact lowercase token `retry` in the agent's session or with `cfas answer <task> retry`. The grant is consumed when readiness is accepted. Any other answer unblocks the agent, and a subsequent `ready` asks for a fresh grant. Agents get compact, task-specific diagnostics; full logs stay on disk.

### 5.10 Questions (`workreg`)

- `workreg blocker T --question` moves the task to `blocked` with an attention event, so CFAS shows that the agent asked.
- The agent asks in its own conversation and ends its turn.
- The user replies there as usual. The `UserPromptSubmit` hook sees a user reply to a blocked task and unblocks it (`implementing`), and the reply itself continues the agent.
- From any terminal: `cfas answer <agent|task> "<answer>"`, which unblocks the task and makes its wait return `answered`.

## 6. Interfaces

### 6.1 `workreg` (built, except names and activity)

| CLI | REST |
|---|---|
| `serve` | — |
| (`cfas register`/`unregister`) | `POST /participants`, `DELETE /participants/:id/binding`, `GET /participants`, `GET /participants/resolve?agentSession=` |
| `activity <event>` (hooks) | `POST /participants/:id/activity` |
| `list [--active] [--mine]`, `show T` | `GET /tasks`, `GET /tasks/:id` |
| `claim --issue N\|--title <words> --systems/--paths [--mode] [--force]` | `POST /tasks`; `GET /projects` for the approval mode |
| (`cfas approval <mode>`) | `PUT /approval`: a human switches the mode, which workreg writes to cfas.yaml. `custom` needs cfas.yaml's rule |
| `conflicts` | `POST /conflicts/check` |
| `scope add\|remove` | `PATCH /tasks/:id/scope` |
| `status T <state>` | `PATCH /tasks/:id/state` |
| `describe T --message` | `PUT /tasks/:id/commit-info` |
| `wait T` | `GET /tasks/:id/wait` |
| `blocker` / `unblock` | `POST` / `DELETE /tasks/:id/blocker` |
| `audit`, `owner <path>` | `GET /audit`, `GET /owners?path=` |
| `record-edit <path>` (hook) | `POST /edits` |
| `hold-check <path>` | `GET /holds/check`; `GET`/`POST /holds`, `DELETE /holds/:id` |
| `approve`, `reject`, `release`, `recover` | `POST /tasks/:id/{approve,reject,release,recover}` |
| `history [T]` | `GET /tasks/:id/history`, `GET /events` |

### 6.2 `validator`

| CLI | REST |
|---|---|
| `serve [--engine unity\|fake]` | — |
| `ready T [--setup] [--reason] [--no-turn] [--skip-approval]`, `cancel T` | `POST` / `DELETE /tasks/:task/ready` |
| `done T --passed\|--failed --report [--evidence] [--skip-approval]` | `POST /turns/current/done` |
| `turn end` (human) | `POST /turns/current/end` |
| `result T [--full]` | `GET /tasks/:task/result` |
| `turn-check <command>` (hook) | `GET /turns/check?participant=&command=` |
| `status` | `GET /status`: round, members and readiness, who the barrier waits for, current turn and queue, lock, priority, testing mode, engine health |
| `priority user\|agents` | `PUT /priority` |
| (`cfas testing <mode>`) | `PUT /testing`: a human switches the mode, which validator writes to cfas.yaml. `custom` needs cfas.yaml's rule |
| `round show\|run\|abort [--now]` | `GET /rounds/current`, `POST /rounds/current/{run,abort}` |
| `history` | `GET /rounds`, `GET /events` |
| — | `GET /evidence/:file` |

### 6.3 Engine adapters (`validator/internal/engine/`)

| Operation | Used by | Returns |
|---|---|---|
| `Check` | Pre-round check | Reachable or not; a blocking dialog; settings that break batching |
| `Prepare` | Before each round | error |
| `Compile` | §5.5 | Failed or not; errors with path, line, column, message; full output |
| `RunSetup(file, entry)` | §5.6 | error |
| `BeginTurn` | Before a turn | What `CleanupTurn` restores (the open scene), stored with the turn |
| `CleanupTurn(state)` | Between turns | error |
| (emergency stop) | Lets a running `Compile` or `RunSetup` finish, then `CleanupTurn` for an ended turn | — |
| `Classify(command)` | `turn-check` | `read-only` \| `driving` \| `forbidden` |

**`fake`:** a simulator with configurable errors, setup results, dialogs and delays, for tests.

**`unity`** (verified in `docs/findings/unity.md`):

| Operation | Command |
|---|---|
| `Check` | `unity status --format json` (`blockedBy.dialogs`, also on exit 18), then `editor status` for `autoRefresh` |
| `Prepare` | `editor set_auto_tick --enabled true` |
| `Compile` | `unity recompile --timeout <compileTimeoutMinutes>`, which refreshes, recompiles and waits through the domain reload itself. Exit 0 compiled; 6 with `failed` or `errors` is a failed compile; any other failure is an engine error and the compile is retried. Error paths are made relative to the repo |
| `RunSetup` | `script run --file <absolute> --entry`. Exit 1 or 6 with an error is the script's failure; the CLI's retryable exits are engine errors |
| `BeginTurn` | `script eval` reads the active scene's path |
| `CleanupTurn` | `editor.playmode stop`, `editor.playmode stop_scenario`, then `script eval` reopens the stored scene (`OpenScene`, discarding changes; a new scene if it was untitled), refusing during active tests, imports, compilation or Play Mode. |
| `ConfirmSafe` | Terminal `script recompile_status` for an interrupted compile and a main-thread `script eval` that checks for compilation, imports, Play Mode transitions and active tests |
| `Classify` | Each `unity` call in the command line; the strictest wins. Read-only: `unity status`, `editor status`, listings, `script eval`, `--help`. Forbidden: any recompile or refresh, `unity test\|run\|build\|open\|close`. Everything else drives the Editor |

Commands run one at a time; read-only calls answer during rounds.

### 6.4 `agent-kit`

- The manually invoked `cfas` skill holds §5.1, with the waiting method per CLI. The skill does not load implicitly.
- **Commands:** `/approve` and `/reject <feedback>` as Claude Code commands (`.claude/commands/`, not model-invocable), `$approve` and `$reject <feedback>` as Codex skills (`.agents/skills/`, implicit invocation off; Codex has no custom commands). Their text only says the hooks are not active, so they never approve by themselves.
- **Hooks** (Claude Code and Codex) quietly skip execution if CFAS is not installed. Otherwise `cfas hook claude|codex <event>` reads the payload on stdin and only applies CFAS behavior to enrolled sessions. A joined session must pause coordinated work if CFAS cannot check it:
  - UserPromptSubmit → the `/approve` and `/reject` commands approve or reject the session's one task awaiting approval as `human:<owner>` (cfas.yaml `owner`), and are not passed to the model. Any other user reply unblocks the session's `blocked` tasks. CFAS's own wake-ups (`<task-notification>`, `[cfas wake]`) are not replies.
  - PreToolUse on file writes (`Write|Edit|MultiEdit|NotebookEdit`; Codex `apply_patch`) → `workreg hold-check`.
  - PreToolUse on shell commands → refuse the forbidden git commands (§5.1) and anything acting as a human or as CFAS (`workreg approve|reject|release|recover`, `cfas approve|reject|answer|priority|approval|testing|round|turn`, `--as human:`, `cfas hook`, `codex queue`); a command that calls `unity` → `validator` turn check (refused if validator is down). Text matching guards well-meaning agents; it is not a sandbox.
  - PostToolUse on writes → `workreg record-edit`.
  - Activity → `workreg activity`: UserPromptSubmit, PreToolUse and PostToolUse → working; Stop → idle; PermissionRequest and Notification → needs-input (Notification `idle_prompt` → idle); SessionEnd → gone.
- **`cfas init`** finds the root of the current Git repository and writes the files in §3.3. It creates `cfas.yaml` only if absent. A rerun refreshes CFAS's commands, skills and hooks, and removes its legacy marked instructions. Init reports PATH and Unity prerequisites without changing them. The separately invoked `cfas-setup` skill lets an agent prepare the project's configuration and check Unity before enrolling. The user reviews and trusts hooks in their client. Since old shared denies have no ownership marker, remove matching rules only with explicit confirmation via `--remove-legacy-denies` or by hand. Uncoordinated sessions follow normal repo rules but must not edit the same checkout or use its Editor during active CFAS work.

### 6.5 `monitor`

`cfas tui [--view <view>]` opens a Go terminal monitor. It attaches to workreg and validator through REST snapshots and resumable SSE, marks retained data stale when a service disconnects, and never starts or stops the services. Step 3 is read-only.

- **Overview:** Agents is the highest-priority panel, followed by Needs You and Round. Show display name, dim agent type, activity and task; show the issue (or title) and scope in the agent details. Show service health, last-checked Editor health, priority, lock, barrier readiness, compile and setup results, current turn and queue. Smaller windows stack or collapse panels by priority; wider windows use the available width. Keep the gaps between panels minimal.
- **Timeline:** one lane per agent on a shared time axis, each a colored line with a thin mark where a span ends: work, wait, approval, compile (its task is in the round's compile) and testing (its Editor turn); idle is grey and not in the legend. A short label (work, wait, testing, approval, question, …) sits at the right end of its span, and is left out where it does not fit, never cut; the compile color needs none. A plain `✓` (`done`) between two thin marks shows where its task was committed. Markers cross every lane where a compile or the test turns start and end; underneath, the markers continue onto a thin line under the lanes and through a row under it that names each, centered between its markers in its color: the longest of `compile`, `comp`, `c` or `tests`, `test`, `t` that fits. No span is selected until ←/→; the selected span is a cut line with its label in capitals, and its box keeps the full details; Esc clears it. A one-line legend `● work  ● wait  ● approval  ● compile  ● testing` follows. `/labels` and `/legend` toggle the text and the legend, both on by default and not saved. `Implementing` can be a task state without a report of current activity. Mark unknown history instead of inferring it. Up/down changes the visible time window; left/right inspects spans. On small windows keep the selected lane visible.
- **Navigation:** Tab cycles the main tabs and wraps. A compact bottom bar shows `priority:<p>  approval:<a>  testing:<t>` (narrow windows drop testing, then approval) and `/` opens a filterable command picker for the main tabs, details, holds, audit, events, help, and quitting. Needs You shows reasons such as an approval, question, input prompt, waiting round, engine dialog or stale claim. Step 3 does not send desktop notifications or alert after the TUI closes.
- Step 4 adds engine controls through validator as the owner. `/approval` and `/testing` list their modes to pick from; a refusal shows in the bottom bar. Task decisions stay outside the TUI.
- The Round panel marks a member without an Editor turn `compile only` on its one row. `/events` shows a commit's hash and, when it was made without the user, `approval skipped` with the agent's reason; `/agents` shows that for the agent's last commit until it claims again.

### 6.6 `cfas` commands

| Command | Does |
|---|---|
| `cfas` (no subcommand) | Start the services if needed, then open the monitor. Closing the monitor leaves the services running. |
| `up [--repo]`, `down`, `restart [--repo]`, `status` | Run, stop, restart and check the services |
| `register [-n <name>] [--shell\|--human <name>]`, `unregister`, `whoami` | Take part |
| `init` | Set up CFAS in the current Git repository (§6.4) |
| `agents` | Every agent: name, what it is doing, its task |
| `tui [--view <view>]` | Open the terminal monitor without changing service state |
| `priority agents\|user` | Set the engine priority |
| `approval manual\|balanced\|auto\|custom`, `testing strict\|balanced\|custom` | Switch the approval and testing modes |
| `round run\|abort [--now]`, `turn end` | Engine controls |
| `approve <agent\|task>…`, `reject <agent\|task> "<feedback>"`, `answer <agent\|task> "<answer>"` | Task decisions, as the user |
| `review <agent\|task>` | The task's diff, summary and turn report |

They are thin calls to the services' endpoints, made as the user (`--as human:<name>` or `CFAS_ID`).

## 7. Build order

One list, in order. Each step builds on the last and ends working, tested (fake engine, real git and SQLite in temporary folders) and checked live where it says so.

**Done:** Unity CLI and agent-CLI verification (`docs/findings/`), contracts, `workreg`, registration, `cfas up`/`down`/`status`, steps 1–5.

**1 · Cut and validator core** (done)
- Delete `hub/`, `hub-web/`, `contracts/hub.openapi.yaml`, the GitHub code and `docs/findings/herdr.md`. `cfas up` runs workreg and validator.
- validator with the `fake` engine: `ready`, rounds with fixed membership, the barrier and the write-hold, compile with error attribution, setup scripts, turns in ready order with `done`, results, `agents` priority. Tasks move through workreg, so agents' `workreg wait` wakes them.
- **Done when:** with the fake engine, three tasks go ready → one compile → setup → three turns → `awaiting-approval`; a compile error fails only its owner, whose wait alone returns; a task claimed mid-round is held until setup ends.

**2 · Unity and agent kit** (done)
- The `unity` adapter (§6.3).
- agent-kit (§6.4): the manual skill, `/approve` and `/reject`, the hold, turn and edit hooks, and `cfas init`.
- **Done when:** `cfas init` and the setup skill onboard the game without the user having to edit the systems map, and on the real Editor two agents (one Claude, one Codex) claim, implement, compile together in one round, test in their turns, and are approved with `/approve` into correctly formatted commits.

**3 · Visibility** (done)
- Activity hooks and `workreg activity`; participant names (`cfas register -n`); `cfas agents`; the terminal monitor (§6.5) with persistent in-TUI attention.
- **Done when:** the monitor shows each agent by name with what it is doing (never just `implementing` when it asked, needs input or has ended), the round and the turns live, and shows why the user is needed. With the fake engine, the timeline shows overlapping implementation states, barrier waiting, one shared compile, and named, non-overlapping Editor turns. Closing the TUI leaves CFAS running.

**4 · Control** (done)
- `user` priority with run now, the emergency stop, `turn end`, and the `cfas` human commands (`priority`, `round`, `turn`, `approve`, `reject`, `answer`, `review`); the monitor's engine controls.
- **Done when:** under `user` priority no round runs until the user starts it; the emergency stop returns unfinished members to `awaiting-test`; every `cfas` command and monitor control works against the fake engine.

**5 · Robustness** (done)
- Retry budget, stale claims, the pre-round engine check's attention events, `notifyCommand`.
- **Done when:** fake-engine tests cover each.

**6 · Trial**
- A week of real work on the game with at least 3 agents, using everything above; fix what blocks it.
- **Done when:** the five success criteria hold, measured from the services' event history.

## 8. Out of scope

Not built unless this document is changed first:
- Starting, hosting, prompting or showing agents or terminals (runtimes such as Herdr); issue assignment.
- GitHub integration of any kind in CFAS (agents may use `gh` themselves).
- A web hub or hub server; task decisions (approve, reject, answer) or commands to copy in the monitor; remote access, logins, roles, multiple users.
- Metrics beyond the five success criteria; dashboards and statistics pages.
- A supervisor LLM or LLM-based checks; polling loops. (An agent's own choice under the `balanced` and `custom` modes is the agent's, not CFAS's.)
- Worktrees, copies or second engine instances; Unity batch commands (`unity test`/`run`/`build`) for rounds; cloud execution; containers.
- A custom Unity communication layer or MCP server; a custom test format; a commit message format.
