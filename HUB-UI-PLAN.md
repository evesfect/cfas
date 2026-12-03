# Hub UI Plan

## 1. Principles
- A developer tool, not a website: compact, low-chrome and non-distracting. Small type, thin borders, no large rounded cards, no decorative space.
- References: Blender, Adobe Premiere and Unity for layout (panels, sidebars); Postman for minimal yet readable, and for the default colours.
- Components: Blueprint.js, used for every control, list, menu and form rather than hand-built ones.
- Icons: iconoir's outline set (`iconoir-react/regular`) only; lint rejects Blueprint icon names and iconoir's solid set.
- Theme: dark by default. Every colour is a named variable in one theme file; presets can be added later (§10).
- Presentation only: the web client shows the hub's state and sends user actions through the hub API (PLAN §6.4). A button press is exactly one API call a human could make.
- No terminals: agents run in the user's own terminals or in a runtime such as Herdr (PLAN §6.6). The hub shows them and, where the runtime allows, shows their terminal there.
- "State" always means the orchestrator's state from the API (§8), except on the Issues page, which shows a GitHub Project's columns.

## 2. Screen structure
```
┌──┬───────────────────────────────────────────────────────────────┐
│  │ Page title                 [User | Agents] ● ● ● ● health      │ top bar
│P ├───────────────────────────────────────────────────────────────┤
│a │                                                               │
│g │ The selected page                                             │
│e │                                                               │
│s │                                                               │
└──┴───────────────────────────────────────────────────────────────┘
```
- Left: a vertical strip of page icons (like Blender's Properties editor), with a badge on a page that needs attention (approvals waiting, a round waiting for "Run now", a sync error).
- Top bar: the page title; the priority switch User · Agents (PLAN §5.4); health indicators for `workreg`, `validator`, GitHub and the runtime. A missing or unconfigured one is shown as such, never hidden.

## 3. Pages

| Page | Contents |
|---|---|
| Agents | §4. |
| Work | `workreg`'s tasks (state, what each waits for, scope, stale flag, blocker), write-holds and the scope audit, with every human `workreg` action: claim (with a conflict check and override), scope add and remove (with override), answer or unblock, approve, reject, release, recover, audit, owner of a path and history. What a task waits for is read from its state and blocker; whether its agent is really waiting is its activity (PLAN §4.4). `workreg` does not record overlaps a human forced, so conflicts show as the holders a claim or scope change would hit, and as foreign or unattributed files in the audit. A task's owner links to its row on the Agents page. |
| Testing | The current round, who the barrier waits for, the turn queue, end turn and emergency stop, compile and setup results, turn reports and evidence, history. |
| Issues | The game repo's open issues, or one added GitHub Project's, chosen in the page's Project selector and filterable by that Project's columns, with the latest sync error. The selector's menu adds a Project from those GitHub lists, edits its settings (the field holding its columns, the column for each task state; PLAN §6.4) and removes it. Assign an issue to a new Claude or Codex agent, or an idle one (PLAN §6.4): with a runtime it starts or prompts the agent; without one it shows the command or prompt with a copy button. New issue and Edit (title, body, column in the shown Project), and Open on GitHub. |
| Notifications | Attention events: a round waiting for "Run now", an engine dialog, auto-refresh turned on, a stale task, a question, an approval. Each links to the page that acts on it. |
| Stats | Metrics (PLAN S20). |
| Settings | The hub's settings, shared by everyone using the hub: owner; runtime (`none` or `herdr`, Herdr's session name) with its connection state. Then this browser's appearance (§10). |
| Keybinds | Every keyboard shortcut. |

## 4. Agents page
- One row per registered participant (agents and registered shells; PLAN §3.6): ID (`claude:3`), kind, where it runs (the runtime's place, e.g. Herdr `w1:p2`, or "own terminal"), the state word (§8), its task (issue number and title, shortened), time on task.
- Row actions:
  - Show: brings the agent's terminal to the front in the runtime (Herdr `agent.focus`). Absent without a runtime.
  - Approve and Reject when its task awaits approval (§5).
  - Review: opens the review view (§5).
  - Unregister (PLAN §3.6), refused while it owns an active task.
- A row that awaits input or approval takes the approval colour.
- Agents that are running but never registered are not listed: CFAS does not see them.

## 5. Approval and review
- Approve approves the task as the user (`workreg approve`). Reject opens a one-line feedback field in the same row and sends it with the rejection (`workreg reject --feedback`).
- The review view of an `awaiting-approval` task (PLAN S18): the diff of its files, summary and notes, turn report and evidence, with Approve and Reject.
- Approving and rejecting from a shell (`workreg approve`, `workreg reject`) works the same way.

## 6. Keyboard and mouse

| Shortcut | Action |
|---|---|
| Alt+1 … Alt+8 | Open the page in the strip's order |
| / | Focus the current page's filter |

## 7. Saved per user
The selected page, filters and the appearance (§10) are saved in the browser. This is presentation state; the server never stores it.

## 8. States shown (Agents page, Work page links)
One word, combined from the task's state (`workreg`) and the agent's activity (PLAN §4.4):

| Shown | When |
|---|---|
| Awaiting input | A question is open, the task awaits approval, or the agent needs input in its own UI |
| Working | Implementing and the agent is active |
| Idle | Implementing and the agent is idle |
| Blocked | Blocked with a reason (not a question) |
| Waiting to test | Awaiting test |
| Testing | In its testing turn |
| Failed | A compile, setup or turn failure, or a rejection, not yet picked up by the agent |
| Done / Released | Finished |
| No task | The participant has not claimed a task |
| Gone | The agent has ended |

## 9. Colours with meaning
- Approval colour: rows awaiting input or approval (§4).
- One colour per state in §8, and one per `workreg` task state for the Work page.

## 10. Theme
- Named colour variables, defaulting to Postman's dark greys with its orange accent: background, panel, border, text, dimmed text, accent, approval, and one per state in §8. Blueprint's own colour variables are set from them. A preset is another set of values for the same names.
- Appearance, per browser, on the Settings page: the theme preset and font size.
