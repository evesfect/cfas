# Herdr findings

Verified on Windows 11 with Herdr 0.9.5 (TUI server, protocol 22), Claude Code 2.1.334 and the Codex CLI, on 2026-12-03.

**Socket.** A named pipe whose name is the socket path, e.g. `\\.\pipe\C:\Users\<user>\AppData\Roaming\herdr\herdr.sock` (default session) or `...\herdr\sessions\<name>\herdr.sock`. The `.sock` file only holds `<pid>:<nonce>`. The server answers one newline-delimited JSON request per connection and then closes it; `events.subscribe` keeps its connection open and streams. `ping` returns the version, protocol and capabilities.

**Access.** The pipe admits processes of the same user with a normal interactive token. A process whose token lacks the logon-session SID (as the Claude desktop app's tool shell has) gets "Access is denied", which Herdr words as "elevated server"; such a process can only reach a Herdr server it started itself.

**Events.** `pane.agent_status_changed` (also `pane.output_matched`, `pane.scroll_changed`) requires a `pane_id`; one invalid entry rejects the whole request. `pane.created`, `pane.closed`, `pane.exited`, `pane.agent_detected` and `pane.updated` take no `pane_id`. Observed for Claude: `pane_agent_detected`, then `working` and `idle` within a second of the real change. Event payloads carry `agent`, `agent_status`, `pane_id`, `workspace_id`.

**Agent identity.** With `herdr integration install claude`, `agent.list`/`agent.get` report `agent_session.value` equal to the `CLAUDE_CODE_SESSION_ID` the agent's commands see. `claude --resume <id>` keeps the same ID, and Herdr reports it again after the resume. The Codex integration is a `SessionStart` hook in `~/.codex/hooks.json` (it reports only when the payload's `session_id` equals `CODEX_THREAD_ID`); Codex runs it only after the user trusts it with `/hooks`, and until then Codex agents have no `agent_session`.

**Starting agents.** `workspace.create` and `tab.create` take `cwd` and `env`; the pane's processes see the env and `HERDR_PANE_ID`. `agent.start --kind claude|codex -- <args>` passes the arguments to the CLI, so a first prompt works; it returns in about 8 s once Claude is ready. The pane shell is Windows PowerShell, so the agent CLI must be on the Windows `PATH` (Claude's `~\.local\bin` was only on Git Bash's). A startup screen that needs the user (Codex folder trust) returns `agent_not_ready` and stays for the user to answer.

**Prompting and showing.** `agent.prompt` delivers a one-line prompt to an idle agent; `agent.focus` brings its pane to the front; `pane.report_metadata --token summary=...` shows a value on the agent's row (`tokens.summary` in `agent.get`).

**Codex environment.** In Codex's default sandbox, commands saw `CODEX_THREAD_ID` but not the pane's `HERDR_PANE_ID` or other env. Not checked with `--sandbox danger-full-access`.

**Exiting.** Herdr starts an `.exe` agent with `Start-Process -NoNewWindow -Wait`; after Claude exited, the pane stayed busy (no shell prompt, `agent.start` refused it) until Ctrl+C.
