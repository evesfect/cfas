# Agent CLI reference

Claude Code 2.1.334 and Codex CLI 0.172.0 on Windows 11, verified 2026-12-02.

| | Claude Code | Codex CLI |
|---|---|---|
| Waiting (§5.7) | `workreg wait T` with `run_in_background`; the CLI wakes the session when it exits | `workreg wait T` keeps running after the turn; on return it calls `codex queue --thread $CODEX_THREAD_ID` |
| Sandbox | None | Started with `--sandbox danger-full-access` |
| Write-hold | PreToolUse hook on `Write\|Edit\|MultiEdit\|NotebookEdit` | PreToolUse hook on `apply_patch` |
| Blocking commands | `permissions.deny` rules (PowerShell tool must be denied too) or a PreToolUse hook on `Bash` | PreToolUse hook on `Bash`; no deny rules |
| Skills | `.claude/skills/` | `~/.agents/skills/`, `<repo>/.agents/skills/` |
| User commands | `.claude/commands/<name>.md`, typed `/<name>`; the UserPromptSubmit hook gets the typed text | Custom prompts were removed (0.117); a skill typed `$<name>` takes their place |
| Shell | Git Bash | Windows PowerShell 5.1 (`curl` is `Invoke-WebRequest`; use `curl.exe`) |

Samples: [hooks/hold-check.js](hooks/hold-check.js) (works with both CLIs), [hooks/claude-settings.json](hooks/claude-settings.json), [hooks/codex-hooks.json](hooks/codex-hooks.json).

## Claude Code

**Wake.** When a background command exits, an idle session gets a `UserPromptSubmit` whose `prompt` is a `<task-notification>` (task id, status, output file), then takes a normal turn.

**Hook payloads.** Every event has `session_id`, `transcript_path`, `cwd`, `hook_event_name`.

| Event | Extra fields |
|---|---|
| PreToolUse | `tool_name`, `tool_input` (`file_path` + `content` for Write; `command` + `description` for Bash), `tool_use_id`, `permission_mode`, `prompt_id`, `effort` |
| PostToolUse | the PreToolUse fields + `tool_response` (Write: `filePath`, `structuredPatch`; Bash: `stdout`, `stderr`, `interrupted`), `duration_ms` |
| Stop | `stop_hook_active`, `last_assistant_message`, `background_tasks`, `session_crons` |
| Notification | `message`, `notification_type` (`idle_prompt` after about 60 s waiting for input) |
| UserPromptSubmit | `prompt`, `prompt_id`, `permission_mode` |
| SessionStart | `source` |

`tool_input.file_path` is absolute, with backslashes. A PreToolUse hook blocks a call by printing `{"hookSpecificOutput": {"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": "..."}}`; the agent sees the reason.

**Deny rules.** Put the wildcard inside the rule: `Bash(unity *test run*)` also catches `--project-path` before the subcommand, `cd . && …`, `echo …; …` and `VAR=1 …`. A prefix rule (`Bash(unity command test run*)`) misses the `--project-path` form. Bash rules do not apply to the PowerShell tool, which is on by default on Windows, so deny that tool. `bash -c "…"` asks the human.

## Codex CLI

**Daemon** (verified 2026-12-04, Codex 0.173). The TUI runs sessions through a shared background app server (`codex app-server daemon`, state in `~/.codex/app-server-daemon/`). The daemon runs the session's shell commands and hooks with the environment it started with, not the terminal's. After a PATH change (such as adding `cfas` on first setup), commands and hooks still fail with "not recognized" until the daemon is restarted (`codex app-server daemon restart`) from a terminal with the new PATH. Restarting the terminal or Herdr alone does not help.

**Wake.** A command's exit does not wake an idle session. `codex queue --thread <id> --message <text>` does: the text arrives as a `UserPromptSubmit` and starts a turn within seconds. Commands see their thread id as `CODEX_THREAD_ID`. Inside the `workspace-write` sandbox `codex queue` fails ("Access is denied" on `~/.codex`), and `unity` cannot find the Editor.

**Hooks.** Configured in `~/.codex/hooks.json`, `<repo>/.codex/hooks.json` (trusted projects only) or `[hooks]` in `config.toml`, in the same JSON shape as Claude Code. Each new or changed hook must be trusted once by the human with `/hooks`. Payloads carry `session_id`, `turn_id`, `transcript_path`, `cwd`, `hook_event_name`, `model`, `permission_mode`, and for tools `tool_name`, `tool_input`, `tool_use_id` (`tool_response` on PostToolUse). Shell commands are `Bash` with `tool_input.command`. File edits are `apply_patch` with the patch text in `tool_input.command` (`*** Update File: <relative path>`). The same `permissionDecision: "deny"` output blocks a call. There is no Notification event.

**Session ID** (verified 2026-12-03). A hook's `session_id` is the thread ID: the same value commands see as `CODEX_THREAD_ID` and the ID in the rollout file's name. Hooks themselves do not get `CODEX_THREAD_ID` in their environment, so they must read `session_id` from the payload. `codex resume` keeps the thread ID: after a resume, commands see the same `CODEX_THREAD_ID`, and the hooks get the same `session_id` (SessionStart with `source: "resume"`). Resuming a thread that is still open elsewhere fails ("already has an active writer").

## Usage records

- **Claude Code:** `transcript_path` (`~/.claude/projects/<cwd-slug>/<session>.jsonl`). Each assistant line has `message.model` and `message.usage` (input, output, cache read, cache creation).
- **Codex:** `transcript_path` (`~/.codex/sessions/YYYY/MM/DD/rollout-…-<thread>.jsonl`). `token_count` events carry `total_token_usage` and `last_token_usage` (input, cached input, output, reasoning). Hook payloads carry `model`.

Both paths are in every hook payload.
