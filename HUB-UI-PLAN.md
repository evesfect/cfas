# Hub UI Plan

## 1. Principles
- A developer tool, not a website: compact, low-chrome and non-distracting. Small type, thin borders, no large rounded cards, no decorative space.
- References: Blender, Adobe Premiere and Unity for layout (panels, sidebars, docking); Postman for minimal yet readable, and for the default colours.
- Components: Blueprint.js, used for every control, list, menu and form rather than hand-built ones.
- Icons: iconoir's outline set (`iconoir-react/regular`) only; lint rejects Blueprint icon names and iconoir's solid set.
- Theme: dark by default. Every colour is a named variable in one theme file; presets can be added later (§11).
- Presentation only: the web client shows the hub's state and sends user actions through the hub API (PLAN §6.4). A button press is exactly one API call a human could make.
- "State" always means the orchestrator's state from the API (§9), except on the Issues page, which shows a GitHub Project's columns.

## 2. Screen structure
```
┌──┬───────────────────────────────────────────────────────────────┐
│  │ [Workspace 1] [Workspace 2] [+]       [⋯] ● ● ● health [▤]     │ top bar
│T ├───────────────────────────────────────────────────┬───────────┤
│o │ Window panel of the active workspace              │ Sidebar   │
│o │ ┌──────────┬──────────┬──────────┐                │ (hidden   │
│l │ │ window   │ window   │ window   │                │  by       │
│b │ ├──────────┤          ├──────────┤                │  default) │
│a │ │ window   │          │ ▭ min.   │                │           │
│r │ └──────────┴──────────┴──────────┘                │           │
└──┴───────────────────────────────────────────────────┴───────────┘
```

## 3. Top bar
- Left: tabs. Inactive tabs are dimmed. There are three kinds:
  - Workspace: its own window panel (§5). Any number.
  - Work: `workreg`'s tasks (state, what each waits for, scope, stale flag, blocker), write-holds and the scope audit, with every human `workreg` action: claim (with a conflict check and override), scope add and remove (with override), answer or unblock, approve, reject, release, recover, audit, owner of a path and history.
    - What a task waits for is read from its state and blocker. Whether its agent is really inside `workreg wait` is agent activity (PLAN §4.4).
    - `workreg` does not record overlaps a human forced, so conflicts show as the holders a claim or scope change would hit, and as foreign or unattributed files in the audit.
    - A task's owner links to its agent session's window, in whichever workspace shows it, or a new window in the active workspace.
  - Testing: round status: the current round, who the barrier waits for, the turn queue, end turn and emergency stop.
- A small page icon after the last tab opens a new tab: a new, empty workspace, or the Work or Testing tab. Work and Testing open at most once; opening one again switches to it.
- Double-clicking a workspace tab renames it. Closing a workspace tab closes only its windows; sessions keep running. Closing the last workspace leaves one empty workspace.
- When tabs do not fit, a menu button at the right lists the hidden ones.
- Right: service health indicators (one per service) and the sidebar toggle.

## 4. Toolbar (left edge, vertical strip like Blender)
- Groups of toggle buttons separated by thin lines; more groups are added as features arrive.
- View mode: Mixed (default) · Terminal · Task · Stats. Terminal, Task or Stats switch every window to that view; Mixed returns each window to its own view.
- Editor priority: User · Agents (PLAN §5.4).

## 5. Sessions and windows
- A session is a running terminal in the hub:
  - Agent session: Claude Code or Codex, with or without an issue.
  - Shell session: a plain terminal running as the user, with no agent, for free use (e.g. `workreg approve T12`).
- A window shows one session. Closing a window never affects the session.
- One session can be shown in several windows, in one workspace or across workspaces.
- Opening windows: drag a session from the sidebar's Sessions page onto the window panel. A newly started session gets a window in the active workspace, in the column with the fewest windows.
- Moving between workspaces: drag a window onto a workspace tab.
- Clicking a window makes it the active window, shown with an outline.

### 5.1 Layout grid
- The panel is a row of columns; each column stacks windows as rows of adjustable proportions.
- Windows sit in grid slots and keep no size of their own; when two windows swap, each takes the other's slot size.

### 5.2 Resizing and moving (standard split-pane rules, as in VS Code and tmux)
- Dragging the border between two windows, or two columns, resizes only those two; everything else keeps its size. Corners move both borders. Windows have a minimum size.
- Drop onto a window: the two windows swap.
- Drop onto a window's top or bottom edge: that window is split in half and the dropped window takes one half.
- Drop onto the panel's or a column's left or right edge: a new column is created there, split off from the neighbouring column.
- While dragging, a thin outline shows where the window will land.
- Closing a window gives its space to its neighbour in the same column, or to the neighbouring column if it was alone.

### 5.3 Window topbar (thin)
- Left: the window's views as icons: Terminal · Task · Stats (agent sessions only).
- Right:
  - Hide others: a closed eye while the other windows show; an open eye while this window alone fills the panel. Click again to restore the layout.
  - Drag handle.
  - Minimize, which becomes Expand while minimized.
  - Close: closes the window only.

### 5.4 Window views (agent sessions)
- Terminal: the agent's live terminal. Questions are answered here; Ctrl+C ends the agent.
- Task: issue number and title (shortened if long), state, the session's commits for this issue, and one line of key figures (time on task, tokens used).
- Stats: active and idle time, turns, tokens used, failed rounds. Full metrics come with S18.
- A shell session has only the Terminal view.

### 5.5 Approval in the window
- When an agent's task awaits approval, its window topbar takes the approval colour.
- A line at the bottom of the window, in the same colour, shows the request with Approve and Reject buttons, in every view.
- Approve approves the task as the user (`workreg approve`). Reject opens a one-line feedback field in the same line and sends it with the rejection (`workreg reject --feedback`).
- Review happens in the agent's terminal: ask the agent for its diff, summary and test report.
- A minimized window shows only the approval colour; the line appears when it is expanded.
- Approving and rejecting from a shell session (`workreg approve`, `workreg reject`) works the same way.

### 5.6 Minimized windows
- A fixed small height; the column sets the width.
- Essentials only, e.g. `#12 · Working`, `#12 · Waiting to test`. The view icons are hidden.

### 5.7 Selection
- Alt + drag: lasso that selects every window it touches; repeated lassos add to the selection.
- Alt + click: adds a window to the selection.
- Alt+A: selects all windows in the workspace.
- A view button in any selected window's topbar, or Alt+1/2/3, applies to every selected window.

## 6. Sidebar (one, on the right)
- Hidden by default; opened with the top-bar button or Alt+]. The window panel shrinks to make room.
- Several pages, switched with a strip of page icons on its left edge, like Blender's Properties editor:

| Page | Contents |
|---|---|
| Sessions | All agent and shell sessions with their state. Drag one onto the window panel to open a window. New agent (Claude or Codex, no issue needed) and New shell. Terminate a session here. |
| Issues | The game repo's open issues, or one added GitHub Project's, chosen in the page's Project selector and filterable by that Project's columns, with the latest sync error. The selector's menu adds a Project from those GitHub lists, edits its settings (the field holding its columns, the column for each task state; PLAN §6.4) and removes it. Assigning an issue to a new Claude or Codex session, or an idle one (PLAN §6.4), starts the agent and opens its window. New issue and Edit (title, body, column in the shown Project), and Open on GitHub. |
| General notifications | Attention events not about one session: a round waiting for "Run now", an Editor dialog, auto-refresh turned on, a stale task. Session-specific attention shows in that session's window. |
| Settings | The hub's settings, shared by everyone using the hub: owner, scrollback, default shell. Then this browser's appearance (§11). |
| Keybinds | Every keyboard shortcut. |

## 7. Keyboard and mouse
The hub uses Alt so that Ctrl stays with the terminals. It claims only these combinations; every other key goes to the terminal.

| Shortcut | Action |
|---|---|
| Alt+] | Toggle the sidebar |
| Alt+A | Select all windows |
| Alt+1 / 2 / 3 | Terminal / Task / Stats for the active or selected windows |
| Alt+click / Alt+drag | Add to selection / lasso |

## 8. Saved per user
Workspaces, layouts, view choices and the appearance (§11) are saved in the browser. This is presentation state; the server never stores it.

## 9. States shown (window status, Sessions page, Task view)
One word, combined from the task's state (`workreg`) and the agent's activity (hub):

| Shown | When |
|---|---|
| Awaiting input | A question is open, the task awaits approval, or the agent waits on a permission prompt |
| Working | Implementing and the agent is active |
| Idle | Implementing and the agent is idle |
| Blocked | Blocked with a reason (not a question) |
| Waiting to test | Awaiting test |
| Testing | In its testing turn |
| Failed | A compile, setup or turn failure, or a rejection, not yet picked up by the agent |
| Done / Released | Finished |
| No task | The session has not claimed a task |
| Exited / Crashed | The agent's process has ended |

## 10. Colours with meaning
- Approval colour: window topbar and approval line (§5.5).
- One colour per state in §9, and one per `workreg` task state for the Work tab.

## 11. Theme
- Named colour variables, defaulting to Postman's dark greys with its orange accent: background, panel, border, text, dimmed text, accent, approval, and one per state in §9. Blueprint's own colour variables are set from them. A preset is another set of values for the same names.
- Appearance, per browser, on the Settings page:
  - Terminal colours: built-in schemes, and Windows Terminal schemes the user pastes in (one scheme, a list, or a `settings.json`).
  - Terminal font, size, line height and cursor style.
  - Terminal opacity, and a background image behind the window panel that shows through it. No blur.
- Only the terminal scrolls: a window never shows a scrollbar of its own.